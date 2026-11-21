package extension

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"YaraFlow/internal/logger"
	"YaraFlow/internal/paths"
)

// Scanner 扫描 extensions/ 目录，发现所有扩展模块的 manifest.json
type Scanner struct {
	extDir string
}

// NewScanner 创建扩展模块扫描器
func NewScanner(extDir string) *Scanner {
	return &Scanner{extDir: extDir}
}

// Scan 扫描 extensions/ 目录，返回所有发现的扩展模块 manifest
func (s *Scanner) Scan() ([]*Manifest, error) {
	entries, err := os.ReadDir(s.extDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil // extensions/ 目录不存在不算错误
		}
		return nil, fmt.Errorf("扫描扩展模块目录失败: %w", err)
	}

	var manifests []*Manifest
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}

		extPath := filepath.Join(s.extDir, entry.Name())
		manifestPath := filepath.Join(extPath, "manifest.json")

		data, err := os.ReadFile(manifestPath)
		if err != nil {
			if os.IsNotExist(err) {
				continue // 没有 manifest.json 的目录跳过
			}
			logger.Sugar.Warnw("[Extension] 读取 manifest.json 失败",
				"path", manifestPath, "error", err)
			continue
		}

		var manifest Manifest
		if err := json.Unmarshal(data, &manifest); err != nil {
			logger.Sugar.Warnw("[Extension] 解析 manifest.json 失败",
				"path", manifestPath, "error", err)
			continue
		}

		if manifest.ID == "" {
			logger.Sugar.Warnw("[Extension] manifest.json 缺少 id 字段",
				"path", manifestPath)
			continue
		}

		if manifest.Entry == "" {
			logger.Sugar.Warnw("[Extension] manifest.json 缺少 entry 字段",
				"path", manifestPath, "id", manifest.ID)
			continue
		}

		manifests = append(manifests, &manifest)
		logger.Sugar.Infow("[Extension] 发现扩展模块",
			"id", manifest.ID, "name", manifest.Name, "entry", manifest.Entry)
	}

	return manifests, nil
}

// ProcessManager 管理扩展模块子进程的生命周期
// 负责：启动、监控、崩溃重启、优雅关闭
type ProcessManager struct {
	mu        sync.RWMutex
	processes map[string]*ProcessInfo // moduleID -> 进程信息
	extDir    string
	yaraURL   string
	portBase  int // 起始端口号

	// 回调：扩展模块在线状态变化时通知
	onStatusChange func(moduleID string, online bool, info *ProcessInfo)
	// 回调：扩展模块崩溃时通知 Planner
	onCrashNotify func(moduleID string, reason string)

	// shuttingDown 标记程序正在关闭中：关闭期间子进程退出属正常停止，禁止自动重启。
	// 修复竞态：StopAll 把 stopCh 置位与发停止信号之间，子进程可能先退出被误判崩溃而拉回。
	shuttingDown atomic.Bool
}

// NewProcessManager 创建扩展模块进程管理器
func NewProcessManager(extDir, yaraURL string, portBase int) *ProcessManager {
	return &ProcessManager{
		processes: make(map[string]*ProcessInfo),
		extDir:    extDir,
		yaraURL:   yaraURL,
		portBase:  portBase,
	}
}

// SetOnStatusChange 设置状态变化回调
func (pm *ProcessManager) SetOnStatusChange(fn func(moduleID string, online bool, info *ProcessInfo)) {
	pm.mu.Lock()
	defer pm.mu.Unlock()
	pm.onStatusChange = fn
}

// SetOnCrashNotify 设置崩溃通知回调
func (pm *ProcessManager) SetOnCrashNotify(fn func(moduleID string, reason string)) {
	pm.mu.Lock()
	defer pm.mu.Unlock()
	pm.onCrashNotify = fn
}

// LoadAll 扫描并启动所有扩展模块
func (pm *ProcessManager) LoadAll() error {
	scanner := NewScanner(pm.extDir)
	manifests, err := scanner.Scan()
	if err != nil {
		return err
	}

	if len(manifests) == 0 {
		logger.Sugar.Info("[Extension] 未发现任何扩展模块")
		return nil
	}

	for _, manifest := range manifests {
		if !manifest.ShouldAutoStart() {
			// manifest 声明了 autoStart:false：留待前端扩展模块开关手动启动
			logger.Sugar.Infow("[Extension] 按配置跳过自动启动",
				"id", manifest.ID, "name", manifest.Name)
			continue
		}
		if err := pm.StartExtension(manifest); err != nil {
			logger.Sugar.Errorw("[Extension] 启动失败",
				"id", manifest.ID, "name", manifest.Name, "error", err)
			// 不阻塞其他扩展模块的启动
		}
	}

	return nil
}

// StartExtension 启动单个扩展模块子进程
func (pm *ProcessManager) StartExtension(manifest *Manifest) error {
	pm.mu.Lock()
	defer pm.mu.Unlock()

	// 检查是否已在运行
	if existing, ok := pm.processes[manifest.ID]; ok {
		if existing.Status == StatusOnline {
			logger.Sugar.Infow("[Extension] 已在运行，跳过", "id", manifest.ID)
			return nil
		}
	}

	extPath := filepath.Join(pm.extDir, manifest.ID)
	// 如果目录名不是 ID（比如是 com.yaraflow.music-dlc），尝试用目录名匹配
	if _, err := os.Stat(extPath); os.IsNotExist(err) {
		// 扫描所有子目录找匹配的 manifest
		entries, _ := os.ReadDir(pm.extDir)
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			candidatePath := filepath.Join(pm.extDir, entry.Name())
			manifestPath := filepath.Join(candidatePath, "manifest.json")
			data, err := os.ReadFile(manifestPath)
			if err != nil {
				continue
			}
			var m Manifest
			if json.Unmarshal(data, &m) == nil && m.ID == manifest.ID {
				extPath = candidatePath
				break
			}
		}
	}

	entryPath := filepath.Join(extPath, manifest.Entry)

	// 检查可执行文件是否存在
	if _, err := os.Stat(entryPath); os.IsNotExist(err) {
		return fmt.Errorf("可执行文件不存在: %s", entryPath)
	}

	// 分配端口
	port, err := pm.allocatePort()
	if err != nil {
		return fmt.Errorf("分配端口失败: %w", err)
	}

	// 创建进程信息
	info := &ProcessInfo{
		ModuleID:    manifest.ID,
		Name:        manifest.Name,
		Port:        port,
		Entry:       manifest.Entry, // 只存文件名，工作目录由 cmd.Dir 指定
		DirPath:     extPath,
		Status:      StatusOffline,
		MaxRestarts: 3,
		stopCh:      make(chan struct{}),
	}

	// 启动子进程
	if err := pm.startProcess(info); err != nil {
		return fmt.Errorf("启动进程失败: %w", err)
	}

	pm.processes[manifest.ID] = info

	logger.Sugar.Infow("[Extension] 子进程已启动",
		"id", manifest.ID, "name", manifest.Name,
		"port", port, "pid", info.PID)

	return nil
}

// startProcess 启动子进程并开始监控
func (pm *ProcessManager) startProcess(info *ProcessInfo) error {
	// 必须用绝对路径，Go 在 Windows 上不允许相对路径 + cmd.Dir 的组合
	absDir, err := filepath.Abs(info.DirPath)
	if err != nil {
		return fmt.Errorf("解析扩展模块目录绝对路径失败: %w", err)
	}
	absEntry := filepath.Join(absDir, info.Entry)

	cmd := exec.Command(absEntry,
		"--port", fmt.Sprintf("%d", info.Port),
		"--yara-url", pm.yaraURL,
	)

	// 设置工作目录为扩展模块所在目录（绝对路径）
	cmd.Dir = absDir

	// 下发 WebUI 令牌：只走环境变量，不放进命令行参数，避免被进程列表/诊断日志看到。
	// 扩展模块凭此访问 /api/local-chat 与 /api/status；令牌未配置（WebUI 关闭鉴权）时不下发。
	cmd.Env = os.Environ()
	if token, tokenFile := webuiTokenSource(); token != "" {
		cmd.Env = append(cmd.Env, "YARAFLOW_WEBUI_TOKEN="+token)
		if tokenFile != "" {
			cmd.Env = append(cmd.Env, "YARAFLOW_WEBUI_TOKEN_FILE="+tokenFile)
		}
	}

	// 将扩展模块的标准输出和标准错误重定向到主程序的日志
	stdoutPipe, _ := cmd.StdoutPipe()
	stderrPipe, _ := cmd.StderrPipe()
	go pipeToLogger(stdoutPipe, info.ModuleID, false)
	go pipeToLogger(stderrPipe, info.ModuleID, true)

	if err := cmd.Start(); err != nil {
		info.Status = StatusOffline
		return fmt.Errorf("启动子进程失败: %w", err)
	}

	info.PID = cmd.Process.Pid
	info.Status = StatusOnline
	info.cmd = cmd

	// 启动 goroutine 监控进程状态
	go pm.monitorProcess(info)

	return nil
}

// monitorProcess 监控子进程，崩溃时自动重启
func (pm *ProcessManager) monitorProcess(info *ProcessInfo) {
	cmd, ok := info.cmd.(*exec.Cmd)
	if !ok || cmd == nil {
		return
	}

	// 等待进程退出
	err := cmd.Wait()

	pm.mu.Lock()
	defer pm.mu.Unlock()

	// 检查是否是正常退出（通过 stopCh）
	select {
	case <-info.stopCh:
		// 正常关闭，不重启
		logger.Sugar.Infow("[Extension] 进程正常退出",
			"id", info.ModuleID, "name", info.Name)
		info.Status = StatusOffline
		pm.notifyStatusChange(info.ModuleID, false, info)
		return
	default:
	}

	// 退出码 0 视为扩展主动正常退出（如桌宠被用户从桌面关闭），不触发重启
	if err == nil {
		logger.Sugar.Infow("[Extension] 进程主动退出（退出码 0），不重启",
			"id", info.ModuleID, "name", info.Name)
		info.Status = StatusOffline
		delete(pm.processes, info.ModuleID)
		pm.notifyStatusChange(info.ModuleID, false, info)
		return
	}

	// 异常退出
	exitMsg := "进程异常退出"
	if err != nil {
		exitMsg = err.Error()
	}

	logger.Sugar.Errorw("[Extension] 进程崩溃",
		"id", info.ModuleID, "name", info.Name,
		"error", exitMsg, "restart_count", info.RestartCount)

	info.Status = StatusOffline
	pm.notifyStatusChange(info.ModuleID, false, info)

	// 崩溃通知
	pm.mu.Unlock()
	pm.notifyCrash(info.ModuleID, fmt.Sprintf("扩展模块「%s」进程异常退出: %s", info.Name, exitMsg))
	pm.mu.Lock()

	// 程序关闭中：子进程退出属正常停止，不自动重启
	if pm.shuttingDown.Load() {
		info.Status = StatusOffline
		delete(pm.processes, info.ModuleID)
		return
	}

	// 尝试重启
	if info.RestartCount < info.MaxRestarts {
		info.RestartCount++
		logger.Sugar.Infow("[Extension] 尝试重启",
			"id", info.ModuleID, "attempt", info.RestartCount, "max", info.MaxRestarts)

		// 等待 2 秒再重启，避免快速循环
		time.Sleep(2 * time.Second)

		// 重新分配端口（旧端口可能还在占用中）
		newPort, portErr := pm.allocatePort()
		if portErr != nil {
			logger.Sugar.Errorw("[Extension] 重启失败，无法分配端口",
				"id", info.ModuleID, "error", portErr)
			info.Status = StatusOffline
			return
		}
		info.Port = newPort

		if startErr := pm.startProcess(info); startErr != nil {
			logger.Sugar.Errorw("[Extension] 重启失败",
				"id", info.ModuleID, "error", startErr)
			info.Status = StatusOffline
			return
		}

		logger.Sugar.Infow("[Extension] 重启成功",
			"id", info.ModuleID, "new_port", newPort)
		pm.notifyStatusChange(info.ModuleID, true, info)
	} else {
		logger.Sugar.Errorw("[Extension] 已达最大重启次数，放弃",
			"id", info.ModuleID, "max_restarts", info.MaxRestarts)
		info.Status = StatusOffline
		pm.notifyCrash(info.ModuleID,
			fmt.Sprintf("扩展模块「%s」已崩溃 %d 次，自动恢复失败，请手动检查", info.Name, info.MaxRestarts))
	}
}

// StopExtension 停止指定扩展模块并清理
// 先尝试优雅关闭（发送中断信号），等待超时后强制 Kill
func (pm *ProcessManager) StopExtension(moduleID string) error {
	pm.mu.Lock()
	info, ok := pm.processes[moduleID]
	if !ok {
		pm.mu.Unlock()
		return fmt.Errorf("扩展模块未找到: %s", moduleID)
	}

	// 发送停止信号（通知 monitorProcess 这是正常退出）
	close(info.stopCh)

	// 优雅关闭进程
	if cmd, ok := info.cmd.(*exec.Cmd); ok && cmd != nil && cmd.Process != nil {
		// 先尝试发送中断信号（Windows 下为 CTRL_BREAK_EVENT）
		if err := cmd.Process.Signal(os.Interrupt); err == nil {
			// 等待进程优雅退出，超时 5 秒
			done := make(chan struct{})
			go func() {
				cmd.Wait()
				close(done)
			}()
			select {
			case <-done:
				logger.Sugar.Infow("[Extension] 进程优雅退出",
					"id", moduleID, "name", info.Name)
			case <-time.After(5 * time.Second):
				logger.Sugar.Warnw("[Extension] 进程超时未退出，强制终止",
					"id", moduleID, "name", info.Name)
				cmd.Process.Kill()
			}
		} else {
			// 信号发送失败，直接 Kill
			cmd.Process.Kill()
		}
	}

	info.Status = StatusOffline
	delete(pm.processes, moduleID)
	pm.mu.Unlock()

	pm.notifyStatusChange(moduleID, false, info)

	logger.Sugar.Infow("[Extension] 已停止", "id", moduleID, "name", info.Name)
	return nil
}

// StopAll 停止所有扩展模块进程
func (pm *ProcessManager) StopAll() {
	// 前置：标记正在关闭，防止 monitorProcess 把刚停止的子进程误判崩溃而重启
	pm.shuttingDown.Store(true)

	pm.mu.Lock()
	ids := make([]string, 0, len(pm.processes))
	for id := range pm.processes {
		ids = append(ids, id)
	}
	pm.mu.Unlock()

	for _, id := range ids {
		pm.StopExtension(id)
	}
}

// GetProcessInfo 获取扩展模块进程信息
func (pm *ProcessManager) GetProcessInfo(moduleID string) *ProcessInfo {
	pm.mu.RLock()
	defer pm.mu.RUnlock()
	return pm.processes[moduleID]
}

// IsOnline 检查扩展模块是否在线
func (pm *ProcessManager) IsOnline(moduleID string) bool {
	pm.mu.RLock()
	defer pm.mu.RUnlock()
	info, ok := pm.processes[moduleID]
	return ok && info.Status == StatusOnline
}

// ListProcesses 列出所有扩展模块进程
func (pm *ProcessManager) ListProcesses() []*ProcessInfo {
	pm.mu.RLock()
	defer pm.mu.RUnlock()

	result := make([]*ProcessInfo, 0, len(pm.processes))
	for _, info := range pm.processes {
		clone := *info
		clone.cmd = nil
		clone.stopCh = nil
		result = append(result, &clone)
	}
	return result
}

// DiscoverModules 扫描扩展目录，返回所有已安装的模块（含未启动的）
func (pm *ProcessManager) DiscoverModules() ([]*Manifest, error) {
	return NewScanner(pm.extDir).Scan()
}

// StartByID 按模块 ID 手动启动（供前端扩展模块开关使用）
func (pm *ProcessManager) StartByID(moduleID string) error {
	manifests, err := pm.DiscoverModules()
	if err != nil {
		return err
	}
	for _, manifest := range manifests {
		if manifest.ID == moduleID {
			return pm.StartExtension(manifest)
		}
	}
	return fmt.Errorf("扩展模块未安装: %s", moduleID)
}

// allocatePort 分配一个空闲端口
func (pm *ProcessManager) allocatePort() (int, error) {
	// 从 portBase 开始扫描，找第一个空闲端口
	for port := pm.portBase; port < pm.portBase+100; port++ {
		// 检查是否已被其他扩展模块使用
		used := false
		for _, info := range pm.processes {
			if info.Port == port && info.Status == StatusOnline {
				used = true
				break
			}
		}
		if used {
			continue
		}

		// 尝试监听
		listener, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
		if err == nil {
			listener.Close()
			return port, nil
		}
	}
	return 0, fmt.Errorf("端口范围 %d-%d 内无可用端口", pm.portBase, pm.portBase+100)
}

// notifyStatusChange 通知状态变化
func (pm *ProcessManager) notifyStatusChange(moduleID string, online bool, info *ProcessInfo) {
	if pm.onStatusChange != nil {
		pm.onStatusChange(moduleID, online, info)
	}
}

// notifyCrash 通知崩溃
func (pm *ProcessManager) notifyCrash(moduleID string, reason string) {
	if pm.onCrashNotify != nil {
		pm.onCrashNotify(moduleID, reason)
	}
}

// webuiTokenSource 解析可下发给扩展模块的 WebUI 令牌与令牌文件路径。
// 优先取主程序自身的环境变量；否则读取 WebUI 的持久化令牌文件
// （路径与 internal/webui 的 tokenFilePath 保持一致，主程序按同一工作目录启动）。
// 返回值 token 为空表示未启用鉴权，不下发。
func webuiTokenSource() (token, file string) {
	if t := strings.TrimSpace(os.Getenv("YARAFLOW_WEBUI_TOKEN")); t != "" {
		return t, strings.TrimSpace(os.Getenv("YARAFLOW_WEBUI_TOKEN_FILE"))
	}
	path := paths.Join("data", "auth_token")
	data, err := os.ReadFile(path)
	if err != nil {
		return "", ""
	}
	return strings.TrimSpace(string(data)), path
}

// pipeToLogger 将扩展模块子进程的输出管道重定向到主程序日志
func pipeToLogger(pipe io.Reader, moduleID string, isStderr bool) {
	scanner := bufio.NewScanner(pipe)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024) // 支持长行
	for scanner.Scan() {
		line := scanner.Text()
		if isStderr {
			logger.Sugar.Warnw("[Extension] "+moduleID, "stderr", line)
		} else {
			logger.Sugar.Debugw("[Extension] "+moduleID, "stdout", line)
		}
	}
	if err := scanner.Err(); err != nil {
		logger.Sugar.Errorw("[Extension] 扫描管道错误", "module", moduleID, "error", err)
	}
}
