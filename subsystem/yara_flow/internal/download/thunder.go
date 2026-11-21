//go:build windows

package download

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"YaraFlow/internal/logger"
	"YaraFlow/internal/paths"

	"github.com/go-ole/go-ole"
	"github.com/go-ole/go-ole/oleutil"
	"golang.org/x/sys/windows/registry"
)

// COM 错误码
const (
	comSFalse         = 0x00000001 // S_FALSE
	comRPCChangedMode = 0x80010106 // RPC_E_CHANGED_MODE
)

// Thunder 下载任务超时
const (
	thunderTaskTimeout  = 30 * time.Minute      // 单个任务最大等待时间
	thunderPollInterval = 1 * time.Second       // 进度轮询间隔
	thunderStatusFile   = "thunder_status.json" // 迅雷检测结果持久化文件
)

// ThunderProgressFn 进度回调：已下载字节数, 总大小
type ThunderProgressFn func(downloaded, total int64)

// ThunderDownloadJob 迅雷下载任务
type ThunderDownloadJob struct {
	URL          string
	FileName     string
	SavePath     string
	GroupID      string
	ExpectedSize int64             // 预期文件大小（0=未知）
	ProgressFn   ThunderProgressFn // 进度回调
	ResultCh     chan ThunderJobResult
}

// ThunderJobResult 迅雷下载任务结果
type ThunderJobResult struct {
	FilePath string
	FileSize int64
	Err      error
}

// ThunderWorker 迅雷 COM 管家，单 goroutine + LockOSThread
type ThunderWorker struct {
	jobQueue chan ThunderDownloadJob
	stopCh   chan struct{}
	once     sync.Once
}

var (
	thunderWorker      *ThunderWorker
	thunderWorkerOnce  sync.Once
	thunderAvailable   bool
	thunderMu          sync.Mutex
	thunderDownloadDir string // 持久化文件保存目录，由 LoadThunderStatus 设置
)

// CheckThunderAvailable 检测迅雷是否可用（注册表 + COM 双重验证）
// 结果持久化到磁盘，下次启动自动加载
func CheckThunderAvailable() bool {
	thunderMu.Lock()
	defer thunderMu.Unlock()

	thunderAvailable = detectThunder()
	saveThunderStatus(thunderAvailable)
	return thunderAvailable
}

// IsThunderAvailable 返回缓存的迅雷可用状态
func IsThunderAvailable() bool {
	thunderMu.Lock()
	defer thunderMu.Unlock()
	return thunderAvailable
}

// thunderStatusData 持久化的迅雷状态
type thunderStatusData struct {
	Available bool   `json:"available"`
	Version   string `json:"version,omitempty"`
	CheckedAt string `json:"checked_at"`
}

// LoadThunderStatus 从磁盘加载上次检测的迅雷状态
// 避免每次启动都需要用户手动检测
func LoadThunderStatus(downloadDir string) {
	thunderMu.Lock()
	defer thunderMu.Unlock()

	// 记住下载目录，供 saveThunderStatus 使用，确保保存和加载路径一致
	thunderDownloadDir = downloadDir

	statusPath := filepath.Join(downloadDir, thunderStatusFile)
	data, err := os.ReadFile(statusPath)
	if err != nil {
		return
	}

	var status thunderStatusData
	if err := json.Unmarshal(data, &status); err != nil {
		return
	}

	thunderAvailable = status.Available
	if thunderAvailable {
		logger.Sugar.Infow("[迅雷] 从磁盘加载上次检测结果", "available", true, "checkedAt", status.CheckedAt)
	}
}

// saveThunderStatus 持久化迅雷检测结果到磁盘
func saveThunderStatus(available bool) {
	status := thunderStatusData{
		Available: available,
		CheckedAt: time.Now().Format("2006-01-02 15:04:05"),
	}

	data, err := json.Marshal(status)
	if err != nil {
		return
	}

	// 使用 LoadThunderStatus 设置的下载目录，与加载路径保持一致
	dir := thunderDownloadDir
	if dir == "" {
		dir = paths.Join("data", "downloads")
	}
	statusPath := filepath.Join(dir, thunderStatusFile)
	os.MkdirAll(filepath.Dir(statusPath), 0755)
	os.WriteFile(statusPath, data, 0644)

	logger.Sugar.Infow("[迅雷] 检测结果已保存", "available", available, "path", statusPath)
}

// detectThunder 执行实际检测（注册表 + COM）
// 必须在独立 goroutine 中调用，使用 LockOSThread 绑定 STA 线程模型
func detectThunder() bool {
	logger.Sugar.Info("[迅雷] 开始检测...")

	// 1. 检查注册表
	installed := checkThunderRegistry()
	if !installed {
		logger.Sugar.Info("[迅雷] 注册表中未检测到迅雷安装信息")
		return false
	}

	logger.Sugar.Info("[迅雷] 注册表通过，开始 COM 验证...")

	// COM 检测必须在 STA 线程模型下运行，用 channel 传回结果
	resultCh := make(chan bool, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()

		if err := ole.CoInitializeEx(0, ole.COINIT_APARTMENTTHREADED); err != nil {
			code := uintptr(0)
			if oleErr, ok := err.(*ole.OleError); ok {
				code = oleErr.Code()
			}
			if code != comSFalse && code != comRPCChangedMode {
				logger.Sugar.Warnw("[迅雷] COM 初始化失败", "error", err)
				resultCh <- false
				return
			}
		}
		defer ole.CoUninitialize()

		// 尝试多个 COM 对象名
		progIDs := []string{
			"ThunderAgent.Agent64.1",
			"ThunderAgent.Agent.1",
			"Thunder.Agent",
			"ThunderAgent.Agent64",
			"ThunderAgent.Agent",
		}
		var unknown *ole.IUnknown
		var lastErr error
		for _, progID := range progIDs {
			unknown, lastErr = oleutil.CreateObject(progID)
			if lastErr == nil {
				logger.Sugar.Infow("[迅雷] COM 对象创建成功", "progID", progID)
				break
			}
		}
		if unknown == nil {
			logger.Sugar.Warnw("[迅雷] 无法创建迅雷 COM 对象", "error", lastErr)
			resultCh <- false
			return
		}
		defer unknown.Release()

		// COM 对象创建成功即视为可用
		// 不再调用 QueryInterface/GetInfo（可能在 OEM 版上卡死）
		logger.Sugar.Info("[迅雷] 迅雷 COM 检测通过")
		resultCh <- true
	}()

	// 等待检测结果，加超时防止卡死
	select {
	case result := <-resultCh:
		return result
	case <-time.After(10 * time.Second):
		logger.Sugar.Warn("[迅雷] COM 检测超时（10秒），判定为不可用")
		return false
	}
}

// checkThunderRegistry 检查注册表中是否有迅雷安装信息
func checkThunderRegistry() bool {
	// 尝试多个可能的注册表路径（覆盖旧版、新版、32位、64位、OEM版）
	paths := []string{
		// 新版迅雷（迅雷11、迅雷X、迅雷12）常用路径
		`SOFTWARE\Thunder Network\Thunder`,
		`SOFTWARE\WOW6432Node\Thunder Network\Thunder`,
		// OEM 版迅雷（thunder_backwnd）
		`SOFTWARE\Thunder Network\ThunderOem\thunder_backwnd`,
		`SOFTWARE\WOW6432Node\Thunder Network\ThunderOem\thunder_backwnd`,
		// 直接 Thunder 键
		`SOFTWARE\Thunder`,
		`SOFTWARE\WOW6432Node\Thunder`,
		// 旧版迅雷
		`SOFTWARE\Thunder Network\XunLei`,
		`SOFTWARE\WOW6432Node\Thunder Network\XunLei`,
		// 卸载信息（几乎所有版本都会在这里注册）
		`SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\Thunder`,
		`SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall\Thunder`,
	}

	valueNames := []string{"Path", "path", "InstallDir", "instdir", "InstallPath", "InstallLocation", "DisplayIcon", "dir"}

	for _, path := range paths {
		key, err := registry.OpenKey(registry.LOCAL_MACHINE, path, registry.QUERY_VALUE)
		if err != nil {
			continue
		}

		found := false
		for _, name := range valueNames {
			if val, _, err := key.GetStringValue(name); err == nil && val != "" {
				logger.Sugar.Infow("[迅雷] 注册表命中", "path", path, "key", name, "value", val)
				found = true
				break
			}
		}
		key.Close() // 立即关闭，不在循环中 defer

		if found {
			return true
		}
	}

	// 如果 HKLM 都找不到，尝试 HKCU（用户级安装）
	hcuPaths := []string{
		`Software\Thunder Network\Thunder`,
		`Software\Thunder`,
	}
	for _, path := range hcuPaths {
		key, err := registry.OpenKey(registry.CURRENT_USER, path, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		found := false
		for _, name := range valueNames {
			if val, _, err := key.GetStringValue(name); err == nil && val != "" {
				logger.Sugar.Infow("[迅雷] 注册表命中(HKCU)", "path", path, "key", name, "value", val)
				found = true
				break
			}
		}
		key.Close()
		if found {
			return true
		}
	}

	return false
}

// GetThunderWorker 获取迅雷管家单例（懒加载）
func GetThunderWorker() *ThunderWorker {
	thunderWorkerOnce.Do(func() {
		thunderWorker = &ThunderWorker{
			jobQueue: make(chan ThunderDownloadJob, 10),
			stopCh:   make(chan struct{}),
		}
	})
	return thunderWorker
}

// Start 启动迅雷管家 goroutine（懒加载，第一次下载时调用）
func (w *ThunderWorker) Start() {
	w.once.Do(func() {
		go w.run()
		logger.Sugar.Info("[迅雷] ThunderWorker 管家已启动")
	})
}

// Stop 停止迅雷管家
func (w *ThunderWorker) Stop() {
	close(w.stopCh)
}

// Submit 提交下载任务到管家队列
func (w *ThunderWorker) Submit(job ThunderDownloadJob) {
	w.jobQueue <- job
}

// run 管家主循环，绑定到固定 OS 线程
func (w *ThunderWorker) run() {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	// 初始化 COM（STA 模式）
	if err := ole.CoInitializeEx(0, ole.COINIT_APARTMENTTHREADED); err != nil {
		code := uintptr(0)
		if oleErr, ok := err.(*ole.OleError); ok {
			code = oleErr.Code()
		}
		if code != comSFalse && code != comRPCChangedMode {
			logger.Sugar.Errorw("[迅雷] ThunderWorker COM 初始化失败", "error", err)
			return
		}
	}
	defer ole.CoUninitialize()

	for {
		select {
		case <-w.stopCh:
			logger.Sugar.Info("[迅雷] ThunderWorker 管家已停止")
			return
		case job := <-w.jobQueue:
			w.processJob(job)
		}
	}
}

// processJob 处理单个下载任务
// 阶段1：COM 启动迅雷下载 → 阶段2：文件系统监控进度和完成
func (w *ThunderWorker) processJob(job ThunderDownloadJob) {
	defer func() {
		if r := recover(); r != nil {
			logger.Sugar.Errorw("[迅雷] ThunderWorker 处理任务 panic", "url", job.URL, "panic", r)
			job.ResultCh <- ThunderJobResult{Err: fmt.Errorf("迅雷管家异常: %v", r)}
		}
	}()

	logger.Sugar.Infow("[迅雷] 开始迅雷下载", "url", job.URL, "file", job.FileName)

	// 确保迅雷进程在运行——COM 只负责提交任务，不负责启动迅雷
	launchThunder()

	// 目标保存目录（我们的目录）
	targetDir := filepath.Dir(job.SavePath)
	absTargetDir, _ := filepath.Abs(targetDir)

	// 迅雷下载目录：COM AddTask 传的 savePath 在 OEM 版上会被忽略
	// 收集所有可能的下载目录——config.json 不一定反映实际下载位置
	monitorDirs := findAllThunderDownloadDirs()
	if len(monitorDirs) == 0 {
		job.ResultCh <- ThunderJobResult{Err: fmt.Errorf("未找到迅雷下载目录，请检查迅雷是否正常安装")}
		return
	}
	logger.Sugar.Infow("[迅雷] 监控目录", "targetDir", absTargetDir, "monitorDirs", monitorDirs)

	// 确保目标目录存在
	os.MkdirAll(absTargetDir, 0755)

	// === 阶段1：通过 COM 向迅雷添加任务 ===
	// 记录所有监控目录中已有文件，用于后续识别新下载的文件
	existingFiles := make(map[string]bool)
	for _, dir := range monitorDirs {
		if entries, err := os.ReadDir(dir); err == nil {
			for _, e := range entries {
				existingFiles[e.Name()] = true
			}
		}
	}

	// 创建 COM 对象并添加任务
	unknown, err := oleutil.CreateObject("ThunderAgent.Agent64.1")
	if err != nil {
		unknown, err = oleutil.CreateObject("ThunderAgent.Agent.1")
		if err != nil {
			job.ResultCh <- ThunderJobResult{Err: fmt.Errorf("创建迅雷 COM 对象失败: %w", err)}
			return
		}
	}
	defer unknown.Release()

	agent, err := unknown.QueryInterface(ole.IID_IDispatch)
	if err != nil {
		job.ResultCh <- ThunderJobResult{Err: fmt.Errorf("获取迅雷接口失败: %w", err)}
		return
	}
	defer agent.Release()

	taskIDVar, err := oleutil.CallMethod(agent, "AddTask", job.URL, job.FileName, absTargetDir, "", "", 1, 0, 5)
	if err != nil {
		job.ResultCh <- ThunderJobResult{Err: fmt.Errorf("添加迅雷任务失败: %w", err)}
		return
	}
	taskID := int(taskIDVar.Val)

	_, err = oleutil.CallMethod(agent, "CommitTasks2", 1)
	if err != nil {
		job.ResultCh <- ThunderJobResult{Err: fmt.Errorf("提交迅雷任务失败: %w", err)}
		return
	}

	// 任务提交后等 2 秒，让迅雷内部处理一下，再查询任务状态
	time.Sleep(2 * time.Second)

	// 通过 COM 查询任务状态：如果迅雷已判定失败，直接返回，不用等文件监控超时
	// COM 对象由 defer 统一释放，这里不手动 Release 避免 double-release
	taskFailed := checkThunderTaskStatus(agent, taskID)
	if taskFailed {
		job.ResultCh <- ThunderJobResult{Err: fmt.Errorf("迅雷报告任务失败（原始资源不存在或无法下载）")}
		return
	}

	logger.Sugar.Infow("[迅雷] 迅雷任务已提交，开始文件监控", "url", job.URL, "monitorDirs", monitorDirs)

	// COM 对象在 defer 中统一释放，不要手动释放避免 double-release 崩溃
	// agent.Release() 和 unknown.Release() 会在函数返回时由 defer 自动调用

	// === 阶段2：文件系统监控，等待下载完成 ===
	filePath, fileSize, err := w.monitorDownload(monitorDirs, job, existingFiles)
	if err != nil {
		job.ResultCh <- ThunderJobResult{Err: err}
		return
	}

	// 下载完成，把文件从迅雷目录剪切到我们的目标目录
	finalPath := filepath.Join(absTargetDir, filepath.Base(filePath))
	if filePath != finalPath {
		logger.Sugar.Infow("[迅雷] 剪切文件到目标目录", "from", filePath, "to", finalPath)
		if err := moveFileCrossDisk(filePath, finalPath); err != nil {
			job.ResultCh <- ThunderJobResult{Err: fmt.Errorf("剪切文件失败: %w", err)}
			return
		}
	}

	// 尝试从 Content-Disposition 获取更好的文件名
	if respName := extractFilenameFromHEAD(job.URL); respName != "" {
		currentName := filepath.Base(finalPath)
		logger.Sugar.Debugw("[迅雷] 重命名检查", "headResult", respName, "currentName", currentName)
		if currentName != respName {
			finalPath = renameWithBetterExtension(finalPath, respName)
			logger.Sugar.Infow("[迅雷] 重命名成功", "from", currentName, "to", filepath.Base(finalPath))
		}
	} else {
		logger.Sugar.Debugw("[迅雷] HEAD 请求未获取到文件名，跳过重命名", "url", job.URL)
	}

	job.ResultCh <- ThunderJobResult{FilePath: finalPath, FileSize: fileSize}
}

// checkThunderTaskStatus 通过 COM 查询迅雷任务状态
// 返回 true 表示任务已失败（如"原始资源不存在"）
func checkThunderTaskStatus(agent *ole.IDispatch, taskID int) bool {
	// OEM 版迅雷 AddTask 可能返回 taskID=0（无效 ID），跳过查询
	if taskID == 0 {
		logger.Sugar.Debug("[迅雷] taskID=0（OEM版迅雷可能不支持），跳过 COM 任务状态查询")
		return false
	}

	// 尝试 GetTaskInfo 获取任务详情
	taskInfoVar, err := oleutil.CallMethod(agent, "GetTaskInfo", taskID)
	if err != nil {
		logger.Sugar.Debugw("[迅雷] GetTaskInfo 调用失败（可能不支持此接口）", "taskID", taskID, "error", err)
		return false
	}
	if taskInfoVar == nil {
		return false
	}

	taskInfo := taskInfoVar.ToString()
	logger.Sugar.Debugw("[迅雷] 任务状态查询结果", "taskID", taskID, "info", taskInfo)

	// 检测失败关键词
	lower := strings.ToLower(taskInfo)
	failKeywords := []string{
		"failed", "fail", "error", "错误",
		"不存在", "无法下载", "找不到", "失效",
		"原始资源不存在", "候选资源",
	}
	for _, kw := range failKeywords {
		if strings.Contains(lower, kw) {
			logger.Sugar.Warnw("[迅雷] 检测到任务失败", "taskID", taskID, "info", taskInfo)
			return true
		}
	}
	return false
}

// thunderConfig 迅雷 Profiles/config.json 的结构
type thunderConfig struct {
	TaskDefaultSettings struct {
		DefaultPath string `json:"DefaultPath"`
		InitPath    string `json:"InitPath"`
	} `json:"TaskDefaultSettings"`
	// 迅雷可能把上次下载路径存在这些字段
	DownloadSetting struct {
		DefaultPath string `json:"DefaultPath"`
		SavePath    string `json:"SavePath"`
	} `json:"DownloadSetting"`
	NewTaskDownloadDir string `json:"NewTaskDownloadDir"`
	DownloadDir        string `json:"DownloadDir"`
	SavePath           string `json:"SavePath"`
	DefaultPath        string `json:"DefaultPath"`
}

// launchThunder 尝试启动迅雷进程
// COM AddTask 只是写入任务队列，不会自动拉起迅雷，需要先确保进程在运行
func launchThunder() {
	installDir := getThunderInstallDir()
	if installDir == "" {
		logger.Sugar.Warn("[迅雷] 未找到安装目录，无法启动迅雷")
		return
	}

	// 构造 Thunder.exe 路径
	exePath := filepath.Join(installDir, "Thunder.exe")
	if _, err := os.Stat(exePath); os.IsNotExist(err) {
		// 也试试 Program 子目录
		exePath = filepath.Join(installDir, "Program", "Thunder.exe")
		if _, err := os.Stat(exePath); os.IsNotExist(err) {
			logger.Sugar.Warnw("[迅雷] 找不到 Thunder.exe", "installDir", installDir)
			return
		}
	}

	// 检查迅雷是否已经在运行
	if isThunderRunning() {
		logger.Sugar.Info("[迅雷] 迅雷已在运行，无需启动")
		return
	}

	// 启动迅雷（后台运行，不等待）
	cmd := exec.Command(exePath)
	cmd.Dir = filepath.Dir(exePath)
	if err := cmd.Start(); err != nil {
		logger.Sugar.Warnw("[迅雷] 启动迅雷失败", "path", exePath, "error", err)
		return
	}

	logger.Sugar.Infow("[迅雷] 已启动迅雷进程", "path", exePath)
	// 给迅雷一点启动时间
	time.Sleep(2 * time.Second)
}

// isThunderRunning 检查迅雷进程是否在运行
func isThunderRunning() bool {
	cmd := exec.Command("tasklist", "/FI", "IMAGENAME eq Thunder.exe", "/NH")
	output, err := cmd.Output()
	if err != nil {
		return false
	}
	return strings.Contains(string(output), "Thunder.exe")
}

// moveFileCrossDisk 跨磁盘移动文件
// os.Rename 在 Windows 上不能跨盘移动，改用复制+删除
func moveFileCrossDisk(src, dst string) error {
	// 先尝试直接 rename（同盘最快）
	if err := os.Rename(src, dst); err == nil {
		return nil
	}

	// 跨盘：复制 + 删除
	srcFile, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("打开源文件失败: %w", err)
	}
	defer srcFile.Close()

	dstFile, err := os.Create(dst)
	if err != nil {
		return fmt.Errorf("创建目标文件失败: %w", err)
	}
	defer dstFile.Close()

	if _, err := io.Copy(dstFile, srcFile); err != nil {
		os.Remove(dst) // 清理失败的目标文件
		return fmt.Errorf("复制文件失败: %w", err)
	}

	// 确保数据写入磁盘
	if err := dstFile.Sync(); err != nil {
		os.Remove(dst)
		return fmt.Errorf("同步文件失败: %w", err)
	}
	srcFile.Close()
	dstFile.Close()

	// 删除源文件
	if err := os.Remove(src); err != nil {
		logger.Sugar.Warnw("[迅雷] 删除源文件失败（目标已复制成功）", "src", src, "error", err)
	}

	return nil
}

// findThunderDownloadDir 从迅雷自身配置中探测下载目录
// 优先级：config.json > 注册表安装目录推测 > 常见路径
func findThunderDownloadDir() string {
	dirs := findAllThunderDownloadDirs()
	if len(dirs) > 0 {
		return dirs[0]
	}
	return ""
}

// findAllThunderDownloadDirs 收集迅雷所有可能的下载目录
// 迅雷实际下载位置可能跟 config.json 不一致（用户手动改过、多磁盘等），
// 所以把所有候选目录都列出来，监控时全部扫描
func findAllThunderDownloadDirs() []string {
	seen := make(map[string]bool)
	var result []string

	addDir := func(dir string) {
		// 规范化路径（统一大小写和分隔符）
		abs, err := filepath.Abs(dir)
		if err != nil {
			abs = dir
		}
		abs = strings.ToLower(abs)
		if seen[abs] {
			return
		}
		seen[abs] = true
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			result = append(result, dir)
		}
	}

	installDir := getThunderInstallDir()

	// 1. config.json（权威来源，放第一位）
	if installDir != "" {
		configPaths := []string{
			filepath.Join(installDir, "Profiles", "config.json"),
			filepath.Join(filepath.Dir(installDir), "Profiles", "config.json"),
			filepath.Join(installDir, "..", "Profiles", "config.json"),
		}
		for _, configPath := range configPaths {
			if dir := readThunderDownloadDir(configPath); dir != "" {
				addDir(dir)
			}
		}
	}

	// 2. 安装目录附近的常见下载子目录
	if installDir != "" {
		parentDir := filepath.Dir(installDir)
		for _, candidate := range []string{
			filepath.Join(parentDir, "Download"),
			filepath.Join(parentDir, "迅雷下载"),
		} {
			addDir(candidate)
		}
	}

	// 3. 所有常见默认下载目录（不管 config.json 说什么，都扫一遍）
	for _, dir := range []string{
		`D:\迅雷下载`, `E:\迅雷下载`, `C:\迅雷下载`,
		`D:\Thunder Download`, `E:\Thunder Download`,
		`D:\Downloads`, `E:\Downloads`,
		`D:\TDDownload`, `E:\TDDownload`,
	} {
		addDir(dir)
	}

	// 4. 从 HKCU 注册表读取用户级别的下载目录（迅雷"记住上次下载位置"功能）
	if dir := getThunderDownloadDirFromRegistry(); dir != "" {
		addDir(dir)
	}

	return result
}

// getThunderDownloadDirFromRegistry 从 HKCU 注册表读取迅雷的下载目录
// 迅雷可能在 HKCU 存储用户级别的下载路径（如"记住上次下载位置"）
func getThunderDownloadDirFromRegistry() string {
	// HKCU 路径：迅雷可能把下载目录存在 CurrentVersion 或 Download 子键
	paths := []string{
		`Software\Thunder Network\Thunder\Download`,
		`Software\Thunder Network\Thunder\Profiles`,
		`Software\Thunder Network\Thunder`,
		`Software\Thunder Network\ThunderOem`,
		`Software\Thunder Network\ThunderMini`,
	}
	valueNames := []string{"DownloadDir", "download_dir", "DefaultPath", "SavePath", "InitPath", "LastDir", "last_dir", "NewTaskDir"}

	for _, path := range paths {
		key, err := registry.OpenKey(registry.CURRENT_USER, path, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		for _, name := range valueNames {
			if val, _, err := key.GetStringValue(name); err == nil && val != "" {
				key.Close()
				if info, err := os.Stat(val); err == nil && info.IsDir() {
					logger.Sugar.Infow("[迅雷] 从注册表(HKCU)读取下载目录", "path", path, "key", name, "dir", val)
					return val
				}
			}
		}
		key.Close()
	}
	return ""
}

// readThunderDownloadDir 从 config.json 读取下载目录
func readThunderDownloadDir(configPath string) string {
	data, err := os.ReadFile(configPath)
	if err != nil {
		return ""
	}

	var cfg thunderConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return ""
	}

	// 优先使用 TaskDefaultSettings.DefaultPath，其次 InitPath
	// 再尝试其他可能的字段（迅雷版本不同，字段名可能不同）
	dir := cfg.TaskDefaultSettings.DefaultPath
	if dir == "" {
		dir = cfg.TaskDefaultSettings.InitPath
	}
	if dir == "" {
		dir = cfg.DownloadSetting.DefaultPath
	}
	if dir == "" {
		dir = cfg.DownloadSetting.SavePath
	}
	if dir == "" {
		dir = cfg.NewTaskDownloadDir
	}
	if dir == "" {
		dir = cfg.DownloadDir
	}
	if dir == "" {
		dir = cfg.SavePath
	}
	if dir == "" {
		dir = cfg.DefaultPath
	}
	if dir == "" {
		return ""
	}

	// 验证目录是否存在
	if info, err := os.Stat(dir); err == nil && info.IsDir() {
		logger.Sugar.Infow("[迅雷] 从 config.json 读取下载目录", "configPath", configPath, "downloadDir", dir)
		return dir
	}

	return ""
}

// getThunderInstallDir 从注册表读取迅雷安装目录
func getThunderInstallDir() string {
	paths := []string{
		`SOFTWARE\Thunder Network\ThunderOem\thunder_backwnd`,
		`SOFTWARE\WOW6432Node\Thunder Network\ThunderOem\thunder_backwnd`,
		`SOFTWARE\Thunder Network\Thunder`,
		`SOFTWARE\WOW6432Node\Thunder Network\Thunder`,
	}
	valueNames := []string{"Path", "path", "InstallDir", "instdir", "dir"}

	for _, path := range paths {
		key, err := registry.OpenKey(registry.LOCAL_MACHINE, path, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		for _, name := range valueNames {
			if val, _, err := key.GetStringValue(name); err == nil && val != "" {
				key.Close()
				// 如果是 exe 路径，取目录
				if strings.HasSuffix(strings.ToLower(val), ".exe") {
					return filepath.Dir(val)
				}
				return val
			}
		}
		key.Close()
	}
	return ""
}

// monitorDownload 监控多个下载目录，通过文件大小变化追踪进度和检测完成
func (w *ThunderWorker) monitorDownload(dirs []string, job ThunderDownloadJob, existingFiles map[string]bool) (string, int64, error) {
	deadline := time.Now().Add(thunderTaskTimeout)
	noActivityDeadline := time.Now().Add(1 * time.Minute) // 1分钟无文件出现 = 迅雷没在下载
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()

	var lastSize int64
	var stableCount int
	var tickCount int
	lastLogTick := 0

	for time.Now().Before(deadline) {
		<-ticker.C
		tickCount++

		// 扫描所有监控目录，找最大的新文件
		var candidatePath string
		var candidateSize int64
		for _, saveDir := range dirs {
			entries, err := os.ReadDir(saveDir)
			if err != nil {
				continue
			}
			for _, e := range entries {
				if e.IsDir() || existingFiles[e.Name()] {
					continue
				}
				lower := strings.ToLower(e.Name())
				// 排除迅雷临时文件
				if strings.HasSuffix(lower, ".td") ||
					strings.HasSuffix(lower, ".tmp") ||
					strings.HasSuffix(lower, ".xltd") ||
					strings.HasSuffix(lower, ".cfg") {
					continue
				}
				// 排除 JSON 记录文件
				if strings.HasSuffix(lower, ".json") {
					continue
				}
				info, err := e.Info()
				if err != nil {
					continue
				}
				// 排除太小的文件（< 1KB）
				if info.Size() < 1024 {
					continue
				}
				if info.Size() > candidateSize {
					candidateSize = info.Size()
					candidatePath = filepath.Join(saveDir, e.Name())
				}
			}
		}

		if candidatePath == "" {
			// 无活动超时：1分钟了还没看到任何文件，迅雷大概率没在下载
			if time.Now().After(noActivityDeadline) {
				logger.Sugar.Warnw("[迅雷] 1分钟无下载文件出现，迅雷可能未启动下载，回退内置下载",
					"url", job.URL, "monitorDirs", dirs)
				return "", 0, fmt.Errorf("迅雷未启动下载（1分钟内无文件出现）")
			}
			// 每30秒输出一次等待日志
			if tickCount-lastLogTick >= 60 { // 60 ticks × 500ms = 30秒
				lastLogTick = tickCount
				logger.Sugar.Debugw("[迅雷] 等待下载文件出现...",
					"url", job.URL, "elapsed", time.Since(noActivityDeadline.Add(-3*time.Minute)).Round(time.Second))
			}
			continue
		}

		// 找到文件了，重置无活动计时器
		noActivityDeadline = time.Now().Add(1 * time.Minute)

		// 推送进度到前端
		if job.ProgressFn != nil {
			job.ProgressFn(candidateSize, job.ExpectedSize)
		}

		// 检测文件大小是否稳定（连续 6 次 ≈ 3 秒不变 = 下载完成）
		if candidateSize == lastSize && candidateSize > 0 {
			stableCount++
			if stableCount >= 6 {
				logger.Sugar.Infow("[迅雷] 文件大小稳定，判定下载完成",
					"path", candidatePath, "size", candidateSize)
				return candidatePath, candidateSize, nil
			}
		} else {
			stableCount = 0
			lastSize = candidateSize
		}
	}

	return "", 0, fmt.Errorf("迅雷下载超时（超过 %v）", thunderTaskTimeout)
}

// findDownloadedFile 在保存目录中查找与预期大小匹配的文件
func findDownloadedFile(dir, expectedName string, expectedSize int64) (string, error) {
	// 先尝试直接找预期文件名
	directPath := filepath.Join(dir, expectedName)
	if info, err := os.Stat(directPath); err == nil {
		if expectedSize <= 0 || info.Size() == expectedSize {
			return directPath, nil
		}
	}

	// 遍历目录，找最近修改且大小匹配的文件
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", fmt.Errorf("读取下载目录失败: %w", err)
	}

	var bestMatch string
	var bestTime time.Time

	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}

		// 排除 downloaded.json
		if entry.Name() == downloadedRecordFile {
			continue
		}

		// 如果知道文件大小，精确匹配
		if expectedSize > 0 && info.Size() != expectedSize {
			continue
		}

		// 找最近修改的文件
		if info.ModTime().After(bestTime) {
			bestTime = info.ModTime()
			bestMatch = filepath.Join(dir, entry.Name())
		}
	}

	if bestMatch != "" {
		logger.Sugar.Infow("[迅雷] 文件大小匹配成功", "expected", expectedName, "found", filepath.Base(bestMatch))
		return bestMatch, nil
	}

	return "", fmt.Errorf("在 %s 中未找到匹配的文件", dir)
}

// ThunderProgressQuery 查询迅雷下载进度
// 返回：百分比(0-100), 已下载字节数, 总大小, 状态, 错误
func ThunderProgressQuery(agent *ole.IDispatch, url string) (percent int, downloaded int64, total int64, status string, err error) {
	// 查询状态
	stateResult, err := oleutil.CallMethod(agent, "GetTaskInfo", url, "TaskState")
	if err != nil {
		return 0, 0, 0, "", err
	}
	status = stateResult.Value().(string)

	// 查询进度
	percentResult, err := oleutil.CallMethod(agent, "GetTaskInfo", url, "Percent")
	if err == nil {
		if pctStr, ok := percentResult.Value().(string); ok {
			fmt.Sscanf(pctStr, "%d", &percent)
		}
	}

	// 查询文件大小
	sizeResult, err := oleutil.CallMethod(agent, "GetTaskInfo", url, "FileSize")
	if err == nil {
		if sizeStr, ok := sizeResult.Value().(string); ok {
			fmt.Sscanf(sizeStr, "%d", &total)
		}
	}

	// 计算已下载字节数
	downloaded = int64(float64(total) * float64(percent) / 100.0)

	return percent, downloaded, total, status, nil
}
