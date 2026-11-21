package llm

import (
	"archive/zip"
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"YaraFlow/internal/logger"
	"YaraFlow/internal/paths"
)

// ── 本地推理服务（llama.cpp 路由模式）──
//
// 设计：主程序只托管一个 llama-server 进程，模型清单由 --models-preset 声明；
// 权重不在启动时加载，首次请求由路由服务自动加载，空闲后由 --sleep-idle-seconds 卸载。
// 这样"用时加载、不用卸载"由 llama.cpp 自身完成，主程序不重复实现调度。

// LocalRouterModel 路由服务 /models 返回的单个模型状态
type LocalRouterModel struct {
	ID       string   `json:"id"`
	Status   string   `json:"status"` // unloaded / loading / loaded / sleeping
	Args     []string `json:"args"`
	Failed   bool     `json:"failed"`
	ExitCode int      `json:"exit_code,omitempty"`
	Message  string   `json:"message,omitempty"`
}

// LocalModelFile 扫描到的本地模型文件
type LocalModelFile struct {
	Name       string `json:"name"`
	Path       string `json:"path"`
	SizeMB     int64  `json:"size_mb"`
	ModelType  string `json:"model_type"`
	Registered bool   `json:"registered"`
	ModelName  string `json:"model_name,omitempty"`
}

type localServer struct {
	mu         sync.Mutex
	cmd        *exec.Cmd
	running    bool
	stopping   bool
	lastErr    string
	startedAt  time.Time
	crashCount int
}

var defaultLocalServer = &localServer{}

// LocalServerConfig 返回补齐默认值后的本地模型服务配置。
func LocalServerConfig() LocalModelsConfig {
	cfg := GlobalLLMConfig.YaraFlow.LocalModels
	def := DefaultLocalModelsConfig()

	// 旧版配置没有 local_models 运行字段（全空）时，整体视为默认配置，避免功能被空值永久关闭
	if cfg.EnginePath == "" && cfg.ModelsDir == "" && cfg.PresetFile == "" && cfg.Port == 0 {
		return def
	}
	if cfg.EnginePath == "" {
		cfg.EnginePath = def.EnginePath
	}
	if cfg.ModelsDir == "" {
		cfg.ModelsDir = def.ModelsDir
	}
	if cfg.PresetFile == "" {
		cfg.PresetFile = def.PresetFile
	}
	if cfg.Port <= 0 {
		cfg.Port = def.Port
	}
	if cfg.MaxLoaded <= 0 {
		cfg.MaxLoaded = def.MaxLoaded
	}
	if cfg.StartTimeoutSec <= 0 {
		cfg.StartTimeoutSec = def.StartTimeoutSec
	}
	if cfg.CtxSize <= 0 {
		cfg.CtxSize = def.CtxSize
	}
	if cfg.CacheTypeK == "" {
		cfg.CacheTypeK = def.CacheTypeK
	}
	if cfg.CacheTypeV == "" {
		cfg.CacheTypeV = def.CacheTypeV
	}
	// 0 视为旧配置缺省（保持 MTP 默认开启）；-1 明确关闭 MTP
	if cfg.SpecDraftNMax == 0 {
		cfg.SpecDraftNMax = def.SpecDraftNMax
	}
	return cfg
}

// LocalServerBaseURL 返回本地服务地址（即使服务未启动也返回配置端口）。
func LocalServerBaseURL() string {
	cfg := LocalServerConfig()
	return fmt.Sprintf("http://127.0.0.1:%d", cfg.Port)
}

// LocalServerRunning 本地服务是否可连接（也包含用户自行启动的外部 llama-server）。
func LocalServerRunning() bool {
	cfg := LocalServerConfig()
	return portOpen(cfg.Port)
}

// LocalServerLastError 返回最近一次启动失败原因。
func LocalServerLastError() string {
	defaultLocalServer.mu.Lock()
	defer defaultLocalServer.mu.Unlock()
	return defaultLocalServer.lastErr
}

// EnsureLocalServer 确保本地推理服务在线；未启用/引擎缺失时返回明确错误。
// 只负责拉起进程，不预加载任何模型权重。
func EnsureLocalServer() error {
	cfg := LocalServerConfig()
	if !cfg.Enabled {
		return fmt.Errorf("本地模型服务未启用（yara_flow.local_models.enabled=false）")
	}

	s := defaultLocalServer
	s.mu.Lock()
	defer s.mu.Unlock()

	// 端口已在监听：可能是上次启动的进程，也可能是用户自己拉起的外部服务，直接复用
	if portOpen(cfg.Port) {
		if s.cmd == nil {
			logger.Sugar.Infow("[本地模型] 检测到外部推理服务，直接复用", "port", cfg.Port)
			// 复用的服务不归本进程管理，需要探活：它被上一代进程带走后要及时自己补一个
			watchExternalServer(cfg.Port)
		}
		s.running = true
		return nil
	}
	s.running = false
	s.lastErr = ""

	enginePath := absPath(cfg.EnginePath)
	if _, err := os.Stat(enginePath); err != nil {
		s.lastErr = fmt.Sprintf("未找到推理引擎: %s", enginePath)
		return fmt.Errorf("%s", s.lastErr)
	}

	presetPath, err := ensurePresetFile(cfg)
	if err != nil {
		s.lastErr = err.Error()
		return err
	}

	args := []string{
		"--models-preset", presetPath,
		"--host", "127.0.0.1",
		"--port", strconv.Itoa(cfg.Port),
		"--models-max", strconv.Itoa(cfg.MaxLoaded),
		"--no-ui",
		// 启用 Flash Attention，降低长上下文显存占用
		"--flash-attn", "on",
		// 启用 jinja 模板，本地模型才能正确走原生工具调用
		"--jinja",
		"--parallel", "1",
		"--batch-size", "2048",
		"--ubatch-size", "1024",
		"--threads", strconv.Itoa(runtime.NumCPU() / 2),
	}
	// 本地有多模态模型时，准备好媒体目录并告知 ffmpeg 位置（视频抽帧靠它）。
	mediaDir := paths.Join("data", "multimedia")
	_ = os.MkdirAll(mediaDir, 0o755)
	// 优先用随程序分发的 ffmpeg，不再要求用户装到 PATH。
	if ffmpegDir := FFmpegDir(); ffmpegDir != "" {
		args = append(args, "--video-ffmpeg-dir", ffmpegDir)
	}
	if cfg.IdleUnloadSec > 0 {
		args = append(args, "--sleep-idle-seconds", strconv.Itoa(cfg.IdleUnloadSec))
	}
	// 指定推理设备：留空时自动优先独显，避免把模型拆到核显上
	device := strings.TrimSpace(cfg.Device)
	if device == "" {
		device = preferredDevice(enginePath)
	}
	if device != "" {
		args = append(args, "--device", device)
	}
	args = append(args, cfg.ExtraArgs...)

	logger.Sugar.Infow("[本地模型] 启动推理服务", "engine", enginePath, "port", cfg.Port, "preset", presetPath)

	cmd := exec.Command(enginePath, args...)
	cmd.Dir = workDir()
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		s.lastErr = fmt.Sprintf("创建标准输出管道失败: %v", err)
		return fmt.Errorf("%s", s.lastErr)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		s.lastErr = fmt.Sprintf("创建标准错误管道失败: %v", err)
		return fmt.Errorf("%s", s.lastErr)
	}
	if err := cmd.Start(); err != nil {
		s.lastErr = fmt.Sprintf("启动 llama-server 失败: %v", err)
		return fmt.Errorf("%s", s.lastErr)
	}

	s.cmd = cmd
	s.startedAt = time.Now()
	go pipeLocalServerOutput(stdout, "STDOUT")
	go pipeLocalServerOutput(stderr, "STDERR")
	exitCh := make(chan error, 1)
	go monitorLocalServerExit(cmd, exitCh)

	// 等路由接口真正可用（端口先监听不代表 /models 已就绪）；进程提前退出则立刻报错
	deadline := time.Now().Add(time.Duration(cfg.StartTimeoutSec) * time.Second)
	for time.Now().Before(deadline) {
		select {
		case exitErr := <-exitCh:
			s.lastErr = friendlyEngineExit(exitErr, cmd.ProcessState)
			s.cmd = nil
			s.running = false
			return fmt.Errorf("%s", s.lastErr)
		default:
		}
		if routerReady(cfg.Port) {
			s.running = true
			s.stopping = false
			logger.Sugar.Infow("[本地模型] 推理服务已就绪", "port", cfg.Port)
			return nil
		}
		time.Sleep(300 * time.Millisecond)
	}

	s.lastErr = fmt.Sprintf("推理服务启动超时（%d 秒，端口 %d）", cfg.StartTimeoutSec, cfg.Port)
	killProcessTree(cmd)
	s.cmd = nil
	return fmt.Errorf("%s", s.lastErr)
}

// StopLocalServer 停止本地推理服务进程。
func StopLocalServer() {
	s := defaultLocalServer
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cmd == nil || s.cmd.Process == nil {
		// 复用的是外部/上一代进程遗留的推理服务，本进程没有句柄；用户点停止时要真正把端口释放掉
		if cfg := LocalServerConfig(); portOpen(cfg.Port) && killProcessOnPort(cfg.Port) {
			logger.Sugar.Infow("[本地模型] 已停止外部推理服务", "port", cfg.Port)
		}
		s.running = false
		return
	}
	logger.Sugar.Info("[本地模型] 正在停止推理服务")
	s.stopping = true
	killProcessTree(s.cmd)
	s.cmd = nil
	s.running = false
}

// killProcessOnPort 结束监听指定端口的进程（清理遗留/外部推理服务）。
func killProcessOnPort(port int) bool {
	if runtime.GOOS != "windows" {
		return false
	}
	out, err := exec.Command("netstat", "-ano", "-p", "tcp").Output()
	if err != nil {
		return false
	}
	suffix := fmt.Sprintf(":%d", port)
	killed := false
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 5 || !strings.EqualFold(fields[3], "LISTENING") {
			continue
		}
		if !strings.HasSuffix(fields[1], suffix) {
			continue
		}
		pid, convErr := strconv.Atoi(fields[4])
		if convErr != nil || pid <= 0 || pid == os.Getpid() {
			continue
		}
		if taskErr := exec.Command("taskkill", "/PID", strconv.Itoa(pid), "/T", "/F").Run(); taskErr == nil {
			killed = true
		}
	}
	return killed
}

var externalWatch struct {
	mu   sync.Mutex
	port int
}

// watchExternalServer 探活复用的外部推理服务。
// 上一代进程退出时可能顺手把它一并杀掉，端口消失后本进程必须以自己的身份重新拉起，
// 否则后续每次加载都会直接失败，而且日志里看不到原因。
func watchExternalServer(port int) {
	externalWatch.mu.Lock()
	if externalWatch.port == port {
		externalWatch.mu.Unlock()
		return
	}
	externalWatch.port = port
	externalWatch.mu.Unlock()

	go func() {
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for range ticker.C {
			cfg := LocalServerConfig()
			if cfg.Port != port || !cfg.Enabled {
				break
			}
			if portOpen(port) {
				continue
			}
			logger.Sugar.Warnw("[本地模型] 外部推理服务已消失，重新拉起", "port", port)
			if err := EnsureLocalServer(); err != nil {
				logger.Sugar.Errorw("[本地模型] 重新拉起推理服务失败", "error", err)
			}
			break
		}
		externalWatch.mu.Lock()
		if externalWatch.port == port {
			externalWatch.port = 0
		}
		externalWatch.mu.Unlock()
	}()
}

// killProcessTree 杀掉推理服务及其子进程。
// llama-server 路由模式会为每个模型再起一个子进程，只杀父进程会留下占显存的孤儿进程。
func killProcessTree(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	if runtime.GOOS == "windows" {
		_ = exec.Command("taskkill", "/PID", strconv.Itoa(cmd.Process.Pid), "/T", "/F").Run()
		return
	}
	_ = cmd.Process.Kill()
}

// LocalServerModels 查询路由服务当前托管的模型及加载状态。
func LocalServerModels() ([]LocalRouterModel, error) {
	cfg := LocalServerConfig()
	if !portOpen(cfg.Port) {
		return nil, fmt.Errorf("本地推理服务未运行")
	}

	resp, err := localHTTP(http.MethodGet, "/models", nil, 10*time.Second)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	var payload struct {
		Data []struct {
			ID     string `json:"id"`
			Status struct {
				Value    string   `json:"value"`
				Args     []string `json:"args"`
				Failed   bool     `json:"failed"`
				ExitCode int      `json:"exit_code"`
				Message  string   `json:"message"`
			} `json:"status"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, fmt.Errorf("解析模型列表失败: %w", err)
	}

	models := make([]LocalRouterModel, 0, len(payload.Data))
	for _, item := range payload.Data {
		models = append(models, LocalRouterModel{
			ID:       item.ID,
			Status:   item.Status.Value,
			Args:     item.Status.Args,
			Failed:   item.Status.Failed,
			ExitCode: item.Status.ExitCode,
			Message:  item.Status.Message,
		})
	}
	sort.Slice(models, func(i, j int) bool { return models[i].ID < models[j].ID })
	return models, nil
}

// UnloadLocalModel 卸载指定模型释放显存；模型不存在或本就未加载时返回 false。
func UnloadLocalModel(modelID string) (bool, error) {
	cfg := LocalServerConfig()
	if !portOpen(cfg.Port) {
		return false, fmt.Errorf("本地推理服务未运行")
	}
	body, _ := json.Marshal(map[string]string{"model": modelID})
	resp, err := localHTTP(http.MethodPost, "/models/unload", body, 60*time.Second)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return false, fmt.Errorf("卸载接口返回 %d: %s", resp.StatusCode, strings.TrimSpace(string(data)))
	}
	return true, nil
}

// LoadLocalModel 显式加载指定模型（通用加载入口，任何本地模型都走同一路径）。
func LoadLocalModel(modelID string) error {
	cfg := LocalServerConfig()
	if err := EnsureLocalServer(); err != nil {
		return err
	}
	body, _ := json.Marshal(map[string]string{"model": modelID})
	// 首次加载大模型可能持续数分钟，等待路由接口返回
	resp, err := localHTTP(http.MethodPost, "/models/load", body, 10*time.Minute)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("加载接口返回 %d: %s", resp.StatusCode, strings.TrimSpace(string(data)))
	}
	// 路由接口接受请求不等于权重已经进显存：真失败（如显存不足）时它只把状态标成 failed，
	// 接口本身仍然 200。这里必须等到 loaded，失败才能把子进程的退出码/原因带回页面。
	if err := waitModelLoaded(modelID, 5*time.Minute); err != nil {
		logger.Sugar.Warnw("[本地模型] 模型加载失败", "model", modelID, "error", err)
		return err
	}
	logger.Sugar.Infow("[本地模型] 已加载模型", "model", modelID, "port", cfg.Port)
	return nil
}

// waitModelLoaded 轮询模型状态，直到加载完成或失败。
func waitModelLoaded(modelID string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	last := "unknown"
	for time.Now().Before(deadline) {
		models, err := LocalServerModels()
		if err == nil {
			for _, m := range models {
				if m.ID != modelID {
					continue
				}
				last = m.Status
				switch m.Status {
				case "loaded", "sleeping":
					return nil
				case "unloaded":
					if m.Failed {
						reason := m.Message
						if reason == "" {
							reason = "推理子进程异常退出"
						}
						if m.ExitCode != 0 {
							reason = fmt.Sprintf("%s（exit_code=%d）", reason, m.ExitCode)
						}
						return fmt.Errorf("模型 %s 加载失败: %s", modelID, reason)
					}
				}
			}
		}
		time.Sleep(500 * time.Millisecond)
	}
	return fmt.Errorf("模型 %s 加载超时（最后状态: %s）", modelID, last)
}

// UnloadAllLocalModels 卸载所有已加载的模型。
func UnloadAllLocalModels() ([]string, error) {
	models, err := LocalServerModels()
	if err != nil {
		return nil, err
	}
	var unloaded []string
	for _, m := range models {
		if m.Status != "loaded" && m.Status != "loading" {
			continue
		}
		if _, err := UnloadLocalModel(m.ID); err != nil {
			logger.Sugar.Warnw("[本地模型] 卸载失败", "model", m.ID, "error", err)
			continue
		}
		unloaded = append(unloaded, m.ID)
	}
	return unloaded, nil
}

// ListLocalModelFiles 递归扫描模型目录，返回 gguf 文件及注册状态。
func ListLocalModelFiles() []LocalModelFile {
	cfg := LocalServerConfig()
	root := absPath(cfg.ModelsDir)
	files := make([]LocalModelFile, 0)

	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			// 跳过推理引擎自身的目录，避免把自带资源当模型
			if strings.EqualFold(d.Name(), "llama.cpp") {
				return filepath.SkipDir
			}
			return nil
		}
		name := d.Name()
		if !strings.HasSuffix(strings.ToLower(name), ".gguf") {
			return nil
		}
		// mmproj / TTS 配套文件不是独立可加载模型
		if isIgnoredModelFile(name) {
			return nil
		}

		modelName := strings.TrimSuffix(name, filepath.Ext(name))
		info, statErr := d.Info()
		var sizeMB int64
		if statErr == nil {
			sizeMB = info.Size() / (1024 * 1024)
		}
		regName, registered := findRegisteredLocalByPath(absPath(path))
		if !registered {
			regName = modelName
		}
		files = append(files, LocalModelFile{
			Name:       name,
			Path:       path,
			SizeMB:     sizeMB,
			ModelType:  detectModelType(name),
			Registered: registered,
			ModelName:  regName,
		})
		return nil
	})

	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	return files
}

// RegisterLocalModel 把指定 gguf 文件注册进模型池（不自动加入任务列表，由用户选择）。
func RegisterLocalModel(filePath string) (string, error) {
	filePath = absPath(filePath)
	if _, err := os.Stat(filePath); err != nil {
		return "", fmt.Errorf("模型文件不存在: %s", filePath)
	}
	if isIgnoredModelFile(filepath.Base(filePath)) {
		return "", fmt.Errorf("该文件不是独立可加载的模型（MTP 草稿 / 投影 / TTS 配套文件）")
	}

	name, isNew, err := registerModelFile(filePath)
	if err != nil {
		return "", err
	}
	if !isNew {
		return name, nil
	}
	if err := SaveRegisteredModels(); err != nil {
		return name, fmt.Errorf("保存配置失败: %w", err)
	}
	RefreshLocalPreset()
	return name, nil
}

// UnregisterLocalModel 从模型池与任务列表中移除本地模型。
func UnregisterLocalModel(name string) error {
	if _, exists := GlobalLLMConfig.YaraFlow.Models[name]; !exists {
		return fmt.Errorf("模型 %s 不存在", name)
	}
	delete(GlobalLLMConfig.YaraFlow.Models, name)
	removeModelFromTaskLists(name)
	if err := SaveRegisteredModels(); err != nil {
		return err
	}
	RefreshLocalPreset()
	return nil
}

// LocalModelsRegistered 返回当前模型池中 client_type=local 的模型名。
func LocalModelsRegistered() []string {
	localProviders := make(map[string]bool)
	for _, p := range GlobalLLMConfig.YaraFlow.APIProviders {
		if strings.EqualFold(p.ClientType, "local") {
			localProviders[p.Name] = true
		}
	}
	var names []string
	for name, entry := range GlobalLLMConfig.YaraFlow.Models {
		m, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		provider, _ := m["api_provider"].(string)
		if localProviders[provider] {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

// LocalModelsWithDraft 返回挂了 MTP 草稿模型的本地模型名，供 WebUI 标注投机解码状态。
func LocalModelsWithDraft() []string {
	localProviders := localProviderSet()
	var names []string
	for name, entry := range GlobalLLMConfig.YaraFlow.Models {
		m, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		provider, _ := m["api_provider"].(string)
		if !localProviders[provider] {
			continue
		}
		if draft, _ := m["draft_path"].(string); draft != "" {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

// ── 引擎版本与更新 ──

// LocalDevice 推理引擎可用的设备。
type LocalDevice struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	VRAMMiB int    `json:"vram_mib"`
}

var (
	deviceMu   sync.Mutex
	deviceList []LocalDevice
	deviceAt   time.Time
	devicePath string
)

// ListLocalDevices 返回引擎识别到的设备列表（缓存 60 秒）。
func ListLocalDevices() []LocalDevice {
	cfg := LocalServerConfig()
	return listDevicesFor(absPath(cfg.EnginePath))
}

func listDevicesFor(enginePath string) []LocalDevice {
	deviceMu.Lock()
	if devicePath == enginePath && time.Since(deviceAt) < time.Minute {
		cached := append([]LocalDevice(nil), deviceList...)
		deviceMu.Unlock()
		return cached
	}
	deviceMu.Unlock()

	result := queryDevices(enginePath)
	deviceMu.Lock()
	deviceList, deviceAt, devicePath = result, time.Now(), enginePath
	deviceMu.Unlock()
	return append([]LocalDevice(nil), result...)
}

// PreferredLocalDevice 返回自动模式下会使用的设备 ID。
func PreferredLocalDevice() string {
	return preferredDevice(absPath(LocalServerConfig().EnginePath))
}

// preferredDevice 优先独显（NVIDIA / AMD），否则取第一个设备。
func preferredDevice(enginePath string) string {
	devices := listDevicesFor(enginePath)
	for _, d := range devices {
		upper := strings.ToUpper(d.Name)
		if strings.Contains(upper, "NVIDIA") || strings.Contains(upper, "GEFORCE") ||
			strings.Contains(upper, "RTX") || strings.Contains(upper, "RADEON") {
			return d.ID
		}
	}
	if len(devices) > 0 {
		return devices[0].ID
	}
	return ""
}

func queryDevices(enginePath string) []LocalDevice {
	cmd := exec.Command(enginePath, "--list-devices")
	cmd.Dir = workDir()
	output, err := cmd.CombinedOutput()
	if err != nil {
		return nil
	}
	return parseDeviceOutput(string(output))
}

// parseDeviceOutput 解析 llama-server --list-devices 的输出。
func parseDeviceOutput(output string) []LocalDevice {
	var devices []LocalDevice
	scanner := bufio.NewScanner(strings.NewReader(output))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		colon := strings.Index(line, ":")
		if colon <= 0 {
			continue
		}
		id := strings.TrimSpace(line[:colon])
		if id == "" || strings.ContainsAny(id, " ()") {
			continue
		}
		rest := strings.TrimSpace(line[colon+1:])
		name := rest
		vram := 0
		if idx := strings.Index(rest, " ("); idx >= 0 {
			name = strings.TrimSpace(rest[:idx])
			meta := strings.TrimSpace(rest[idx+2:])
			meta = strings.TrimPrefix(meta, "(")
			fields := strings.Fields(meta)
			if len(fields) > 0 {
				if n, convErr := strconv.Atoi(strings.TrimSuffix(fields[0], "MiB")); convErr == nil {
					vram = n
				}
			}
		}
		devices = append(devices, LocalDevice{ID: id, Name: name, VRAMMiB: vram})
	}
	return devices
}

var (
	engineVersionMu   sync.Mutex
	engineVersionText string
	engineVersionAt   time.Time
	engineVersionPath string
)

// LocalEngineVersion 返回内置 llama-server 的版本信息（结果缓存 5 分钟）。
func LocalEngineVersion() string {
	cfg := LocalServerConfig()
	enginePath := absPath(cfg.EnginePath)

	engineVersionMu.Lock()
	if engineVersionPath == enginePath && time.Since(engineVersionAt) < 5*time.Minute {
		cached := engineVersionText
		engineVersionMu.Unlock()
		return cached
	}
	engineVersionMu.Unlock()

	if _, err := os.Stat(enginePath); err != nil {
		version := "未找到引擎: " + enginePath
		engineVersionMu.Lock()
		engineVersionText, engineVersionAt, engineVersionPath = version, time.Now(), enginePath
		engineVersionMu.Unlock()
		return version
	}
	timeout := 10 * time.Second
	done := make(chan struct{})
	var output []byte
	var runErr error
	var exitCode = -1
	go func() {
		cmd := exec.Command(enginePath, "--version")
		cmd.Dir = workDir()
		output, runErr = cmd.CombinedOutput()
		if cmd.ProcessState != nil {
			exitCode = cmd.ProcessState.ExitCode()
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(timeout):
		return "版本检测超时"
	}
	version := "版本未知"
	if runErr != nil && len(output) == 0 {
		version = friendlyEngineError(runErr, exitCode)
	} else {
		scanner := bufio.NewScanner(bytes.NewReader(output))
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line != "" {
				version = line
				break
			}
		}
		if runErr != nil && version == "版本未知" {
			version = friendlyEngineError(runErr, exitCode)
		}
	}
	engineVersionMu.Lock()
	engineVersionText, engineVersionAt, engineVersionPath = version, time.Now(), enginePath
	engineVersionMu.Unlock()
	return version
}

// InstallEngineZip 用上传的 llama.cpp 发布包（zip）更新内置引擎。
// 支持压缩包内带一层顶层目录；更新前会停止正在运行的服务。
func InstallEngineZip(zipPath string) error {
	if !strings.HasSuffix(strings.ToLower(zipPath), ".zip") {
		return fmt.Errorf("仅支持 zip 格式的引擎发布包")
	}

	cfg := LocalServerConfig()
	engineDir := filepath.Dir(absPath(cfg.EnginePath))

	StopLocalServer()
	// 等端口真正释放，否则替换 exe 会被占用
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && portOpen(cfg.Port) {
		time.Sleep(100 * time.Millisecond)
	}
	if LocalServerRunning() {
		return fmt.Errorf("推理服务仍在运行（可能是外部启动），请先关闭后再更新引擎")
	}

	tempDir, err := os.MkdirTemp("", "llama-engine-*")
	if err != nil {
		return fmt.Errorf("创建临时目录失败: %w", err)
	}
	defer os.RemoveAll(tempDir)

	if err := extractEngineZip(zipPath, tempDir); err != nil {
		return err
	}
	// 只保留引擎目录下的文件，避免压缩包顶层目录套娃
	srcRoot := tempDir
	if entries, readErr := os.ReadDir(tempDir); readErr == nil && len(entries) == 1 && entries[0].IsDir() {
		srcRoot = filepath.Join(tempDir, entries[0].Name())
	}
	if err := copyEngineTree(srcRoot, engineDir); err != nil {
		return err
	}
	if _, err := os.Stat(absPath(cfg.EnginePath)); err != nil {
		return fmt.Errorf("更新包中缺少 %s", filepath.Base(cfg.EnginePath))
	}
	// 清空版本/设备缓存，页面立刻显示新版本
	engineVersionMu.Lock()
	engineVersionAt = time.Time{}
	engineVersionText = ""
	engineVersionPath = ""
	engineVersionMu.Unlock()
	deviceMu.Lock()
	deviceAt = time.Time{}
	deviceList = nil
	devicePath = ""
	deviceMu.Unlock()
	logger.Sugar.Infow("[本地模型] 引擎已更新", "dir", engineDir)
	return nil
}

// FreeVRAMMiB 查询当前空闲显存（MiB），无 NVIDIA 显卡或 nvidia-smi 时返回 -1。
func FreeVRAMMiB() int {
	smiPath, err := exec.LookPath("nvidia-smi")
	if err != nil {
		smiPath = filepath.Join(os.Getenv("SystemRoot"), "System32", "nvidia-smi.exe")
		if _, statErr := os.Stat(smiPath); statErr != nil {
			return -1
		}
	}
	output, err := exec.Command(smiPath, "--query-gpu=memory.free", "--format=csv,noheader,nounits").Output()
	if err != nil {
		return -1
	}
	maxMiB := -1
	for _, line := range strings.Split(string(output), "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) == 0 {
			continue
		}
		mib, convErr := strconv.Atoi(strings.TrimSuffix(fields[0], "MiB"))
		if convErr != nil {
			continue
		}
		if mib > maxMiB {
			maxMiB = mib
		}
	}
	return maxMiB
}

// ── 内部实现 ──

const localProviderName = "LocalLLM"

func ensureLocalProvider() {
	for _, p := range GlobalLLMConfig.YaraFlow.APIProviders {
		if p.Name == localProviderName {
			return
		}
	}
	cfg := LocalServerConfig()
	GlobalLLMConfig.YaraFlow.APIProviders = append(GlobalLLMConfig.YaraFlow.APIProviders, APIProvider{
		Name:          localProviderName,
		BaseURL:       fmt.Sprintf("http://127.0.0.1:%d", cfg.Port),
		ClientType:    "local",
		MaxRetry:      0,
		Timeout:       300,
		RetryInterval: 0,
	})
}

func findMmprojFor(modelPath string) string {
	dir := filepath.Dir(modelPath)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	for _, entry := range entries {
		name := strings.ToLower(entry.Name())
		if !entry.IsDir() && strings.Contains(name, "mmproj") && strings.HasSuffix(name, ".gguf") {
			return filepath.Join(dir, entry.Name())
		}
	}
	return ""
}

// findDraftFor 在同目录找 MTP 草稿模型（如 mtp-gemma-4-E4B-it.gguf），供推测解码使用。
func findDraftFor(modelPath string) string {
	dir := filepath.Dir(modelPath)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	for _, entry := range entries {
		name := strings.ToLower(entry.Name())
		if entry.IsDir() || !strings.HasSuffix(name, ".gguf") || strings.Contains(name, "mmproj") {
			continue
		}
		if strings.HasPrefix(name, "mtp-") || strings.Contains(name, "-mtp-") || strings.HasSuffix(name, "-mtp") {
			return filepath.Join(dir, entry.Name())
		}
	}
	return ""
}

// ensurePresetFile 返回可用的模型预设 INI；用户自建的预设原样使用，自动生成的每次启动重建。
func ensurePresetFile(cfg LocalModelsConfig) (string, error) {
	presetPath := absPath(cfg.PresetFile)
	if _, err := os.Stat(presetPath); err == nil && !isAutoPreset(presetPath) {
		return presetPath, nil
	}
	if err := GeneratePresetFile(presetPath); err != nil {
		return "", err
	}
	return presetPath, nil
}

const autoPresetMarker = "# generated by YaraFlow (local models preset)"

// isAutoPreset 判断预设文件是否由本程序自动生成。
func isAutoPreset(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	buf := make([]byte, len(autoPresetMarker))
	if _, err := io.ReadFull(f, buf); err != nil {
		return false
	}
	return string(buf) == autoPresetMarker
}

// RefreshLocalPreset 本地模型池变化后重建自动预设；服务在线时停止，下次调用按新清单重启。
func RefreshLocalPreset() {
	cfg := LocalServerConfig()
	presetPath := absPath(cfg.PresetFile)
	if _, statErr := os.Stat(presetPath); os.IsNotExist(statErr) || isAutoPreset(presetPath) {
		if err := GeneratePresetFile(presetPath); err != nil {
			logger.Sugar.Warnw("[本地模型] 重建预设失败", "error", err)
		}
	}
	if LocalServerRunning() {
		StopLocalServer()
	}
}

// localModelCtxSize 计算本地模型实际启动时使用的上下文窗口。
// 预设生成（llama-server 真正拿到的值）和办公预算必须共用这一份规则，
// 否则会出现"服务窗口和预算各说各话"的错位。
//
// 优先级：模型单独配置 > 类型默认 > 全局默认。
//   - 普通 llm / 多模态：跟随全局默认（默认 16384）；
//   - embedding / asr / reranker：4096，它们处理的是短片段，不需要长上下文。
func localModelCtxSize(cfg LocalModelsConfig, kind string, override int) int {
	ctxSize := cfg.CtxSize
	switch kind {
	case "embedding", "asr", "reranker":
		ctxSize = 4096
	case "multimodal":
		// 多模态不单独写死窗口：页面上的默认上下文对视觉模型同样生效。
		// 全局也没配时才回到代码默认值。
		if ctxSize <= 0 {
			ctxSize = DefaultLocalModelsConfig().CtxSize
		}
	}
	if override > 0 {
		ctxSize = override
	}
	return ctxSize
}

// localReasoningConfig 把模型配置页的 thinking 翻译成 llama-server 参数。
//
// 引擎支持（llama-server --help 实测）：
//   - reasoning = on/off/auto：是否使用思考，auto 由模型模板决定；
//   - reasoning-effort = minimal/low/medium/high/xhigh/max：思考强度；
//   - reasoning-budget = N：思考 token 预算，-1 不限，0 立即结束。
//
// 映射：
//   - "" / auto      → reasoning = auto，由模型模板决定；
//   - enabled        → reasoning = on，预算不限；
//   - disabled       → 普通 llm 用 budget 0（保住工具调用，实测比 reasoning=off 好），
//     多模态用 reasoning = off；
//   - low/high/...   → reasoning = on + reasoning-effort = 档位，预算不限。
//
// embedding/asr/reranker 不思考，统一 reasoning = off。
// 不再给多模态偷偷设"默认关闭"：没配置就是 auto，要关请在模型页显式选"关闭"。
func localReasoningConfig(thinking, kind string) (reasoning string, effort string, budget int, hasBudget bool) {
	switch kind {
	case "embedding", "asr", "reranker":
		return "off", "", 0, false
	}
	mode := strings.ToLower(strings.TrimSpace(thinking))
	switch mode {
	case "disabled":
		if kind == "multimodal" {
			return "off", "", 0, false
		}
		return "", "", 0, true
	case "enabled":
		return "on", "", -1, true
	case "low", "minimal", "medium", "high", "xhigh", "max":
		return "on", mode, -1, true
	default:
		return "auto", "", 0, false
	}
}

// GeneratePresetFile 根据模型池中的本地模型生成 llama-server 预设 INI。
func GeneratePresetFile(presetPath string) error {
	cfg := LocalServerConfig()
	if presetPath == "" {
		presetPath = absPath(cfg.PresetFile)
	}

	localProviders := make(map[string]bool)
	for _, p := range GlobalLLMConfig.YaraFlow.APIProviders {
		if strings.EqualFold(p.ClientType, "local") {
			localProviders[p.Name] = true
		}
	}

	type presetEntry struct {
		id        string
		path      string
		kind      string
		mmp       string
		draft     string
		ctxSize   int
		ngl       int
		cacheK    string
		cacheV    string
		draftN    int
		reasoning string // on / off / auto；空 = 不写，跟随模型模板
		effort    string // minimal / low / medium / high / xhigh / max
		budget    int    // 思考 token 预算：-1 不限，0 立即结束
		hasBudget bool
	}
	var entries []presetEntry
	for name, raw := range GlobalLLMConfig.YaraFlow.Models {
		m, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		provider, _ := m["api_provider"].(string)
		if !localProviders[provider] {
			continue
		}
		modelPath, _ := m["model_path"].(string)
		if modelPath == "" {
			continue
		}
		id, _ := m["model_identifier"].(string)
		if id == "" {
			id = name
		}
		kind, _ := m["model_type"].(string)
		mmp, _ := m["mmproj_path"].(string)
		draft, _ := m["draft_path"].(string)
		if mmp != "" && (kind == "" || kind == "llm") {
			kind = "multimodal"
		}
		thinking, _ := m["thinking"].(string)
		reasoning, effort, budget, hasBudget := localReasoningConfig(thinking, kind)

		// 按模型类型给合适的默认参数；模型条目可用 ctx_size / context_window / n_gpu_layers 覆盖。
		// context_window 是模型配置页暴露的字段，本地模型也应该认它，否则页面上改了窗口
		// 实际 llama-server 仍按全局默认启动。
		override, _ := modelInt(m["ctx_size"])
		if override <= 0 {
			if v, ok := modelInt(m["context_window"]); ok && v > 0 {
				override = v
			}
		}
		ctxSize := localModelCtxSize(cfg, kind, override)
		ngl := cfg.NGpuLayers
		if kind == "embedding" || kind == "asr" || kind == "reranker" {
			ngl = 0 // 小模型放 CPU，给生成模型让出显存
		}
		if v, ok := modelInt(m["n_gpu_layers"]); ok && v >= 0 {
			ngl = v
		}
		// KV 缓存类型与 MTP 草稿数也按"模型单独配置优先，否则用全局默认"。
		cacheK, cacheV := cfg.CacheTypeK, cfg.CacheTypeV
		if v, ok := m["cache_type_k"].(string); ok && strings.TrimSpace(v) != "" {
			cacheK = strings.TrimSpace(v)
		}
		if v, ok := m["cache_type_v"].(string); ok && strings.TrimSpace(v) != "" {
			cacheV = strings.TrimSpace(v)
		}
		draftN := cfg.SpecDraftNMax
		if v, ok := modelInt(m["spec_draft_n_max"]); ok && v != 0 {
			// 0 = 跟随全局默认；-1 = 这个模型明确关闭 MTP。
			draftN = v
		}

		entries = append(entries, presetEntry{
			id: id, path: absPath(modelPath), kind: kind, mmp: mmp, draft: draft,
			ctxSize: ctxSize, ngl: ngl, cacheK: cacheK, cacheV: cacheV, draftN: draftN,
			reasoning: reasoning, effort: effort, budget: budget, hasBudget: hasBudget,
		})
	}

	if len(entries) == 0 {
		return fmt.Errorf("模型池中没有已注册的本地模型（缺少 model_path）")
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].id < entries[j].id })

	var b strings.Builder
	b.WriteString(autoPresetMarker)
	b.WriteString("\n")
	for i, e := range entries {
		if i > 0 {
			b.WriteString("\n")
		}
		fmt.Fprintf(&b, "[%s]\n", e.id)
		fmt.Fprintf(&b, "model = %s\n", filepath.ToSlash(e.path))
		if e.mmp != "" {
			fmt.Fprintf(&b, "mmproj = %s\n", filepath.ToSlash(absPath(e.mmp)))
		}
		if e.kind == "multimodal" {
			mediaRoot := paths.Join("data", "multimedia")
			// 目录不存在时 llama-server 可能起不来；顺手建好。
			_ = os.MkdirAll(mediaRoot, 0o755)
			fmt.Fprintf(&b, "media-path = %s\n", filepath.ToSlash(mediaRoot))
		}
		// 思考相关参数：未配置的模型不写，跟随模型模板（llama-server 默认 auto）；
		// 配置了 enabled/强度就显式打开，disabled 时普通 llm 用 budget 0（保住工具调用），
		// 多模态用 reasoning=off（心灵侧要直接产出 JSON）。
		if e.reasoning != "" {
			fmt.Fprintf(&b, "reasoning = %s\n", e.reasoning)
		}
		if e.effort != "" {
			fmt.Fprintf(&b, "reasoning-effort = %s\n", e.effort)
		}
		if e.hasBudget {
			fmt.Fprintf(&b, "reasoning-budget = %d\n", e.budget)
		}
		if e.draft != "" && e.draftN > 0 {
			fmt.Fprintf(&b, "model-draft = %s\n", filepath.ToSlash(absPath(e.draft)))
			b.WriteString("spec-type = draft-mtp\n")
			fmt.Fprintf(&b, "spec-draft-n-max = %d\n", e.draftN)
		}
		if e.kind == "embedding" {
			b.WriteString("embeddings = true\n")
		}
		if e.ctxSize > 0 {
			fmt.Fprintf(&b, "ctx-size = %d\n", e.ctxSize)
		}
		if e.ngl >= 0 {
			fmt.Fprintf(&b, "n-gpu-layers = %d\n", e.ngl)
		}
		if e.cacheK != "" {
			fmt.Fprintf(&b, "cache-type-k = %s\n", e.cacheK)
		}
		if e.cacheV != "" {
			fmt.Fprintf(&b, "cache-type-v = %s\n", e.cacheV)
		}
	}

	if err := os.MkdirAll(filepath.Dir(presetPath), 0755); err != nil {
		return fmt.Errorf("创建预设目录失败: %w", err)
	}
	if err := os.WriteFile(presetPath, []byte(b.String()), 0644); err != nil {
		return fmt.Errorf("写入预设文件失败: %w", err)
	}
	logger.Sugar.Infow("[本地模型] 已生成模型预设", "path", presetPath, "models", len(entries))
	return nil
}

func modelInt(v any) (int, bool) {
	switch n := v.(type) {
	case float64:
		return int(n), true
	case int:
		return n, true
	case int64:
		return int(n), true
	case json.Number:
		i, err := n.Int64()
		if err != nil {
			return 0, false
		}
		return int(i), true
	}
	return 0, false
}

func localHTTP(method, path string, body []byte, timeout time.Duration) (*http.Response, error) {
	cfg := LocalServerConfig()
	url := fmt.Sprintf("http://127.0.0.1:%d%s", cfg.Port, path)
	req, err := http.NewRequest(method, url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	client := NewPooledClient(timeout)
	return client.Do(req)
}

// friendlyEngineError 把 Windows 常见退出码翻译成可操作的提示。
func friendlyEngineError(err error, code int) string {
	if code == 3221225781 || code == -1073741515 { // 0xC0000135 STATUS_DLL_NOT_FOUND
		return "引擎缺少依赖 DLL（0xc0000135），请上传完整的 llama.cpp 发布包（zip 内含 DLL）"
	}
	if code > 0 {
		return fmt.Sprintf("引擎无法运行（退出码 0x%X）: %v", uint32(code), err)
	}
	return "引擎无法运行: " + err.Error()
}

func friendlyEngineExit(err error, state *os.ProcessState) string {
	if state != nil {
		return friendlyEngineError(err, state.ExitCode())
	}
	if err != nil {
		return "引擎进程已退出: " + err.Error()
	}
	return "引擎进程已退出"
}

func monitorLocalServerExit(cmd *exec.Cmd, exitCh chan<- error) {
	err := cmd.Wait()
	// 先通知启动等待方（它可能正持有锁），再处理善后
	select {
	case exitCh <- err:
	default:
	}
	s := defaultLocalServer
	s.mu.Lock()
	own := s.cmd == cmd
	shouldRestart := false
	if own {
		uptime := time.Since(s.startedAt)
		s.cmd = nil
		s.running = false
		if uptime > 2*time.Minute {
			s.crashCount = 0
		}
		unexpected := err != nil && !strings.Contains(err.Error(), "signal: killed")
		if unexpected {
			s.crashCount++
			s.lastErr = friendlyEngineExit(err, cmd.ProcessState)
			logger.Sugar.Warnw("[本地模型] 推理服务异常退出", "error", err, "crash_count", s.crashCount)
		}
		// 崩溃自动恢复：非主动停止、已启用、且连续崩溃不超过 3 次
		if !s.stopping && unexpected && LocalServerConfig().Enabled && s.crashCount <= 3 {
			shouldRestart = true
		}
	}
	s.mu.Unlock()

	if shouldRestart {
		time.Sleep(2 * time.Second)
		if restartErr := EnsureLocalServer(); restartErr != nil {
			logger.Sugar.Errorw("[本地模型] 崩溃后自动重启失败", "error", restartErr)
		} else {
			logger.Sugar.Info("[本地模型] 崩溃后已自动重启推理服务")
		}
	}
}

func pipeLocalServerOutput(reader io.ReadCloser, prefix string) {
	defer reader.Close()
	buf := make([]byte, 4096)
	for {
		n, err := reader.Read(buf)
		if n > 0 {
			line := strings.TrimSpace(string(buf[:n]))
			if line != "" {
				logger.Sugar.Debugw("[本地模型] "+prefix, "line", line)
			}
		}
		if err != nil {
			return
		}
	}
}

func portOpen(port int) bool {
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 600*time.Millisecond)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// routerReady 判断路由接口是否真正可用（/models 返回 200）。
func routerReady(port int) bool {
	client := NewPooledClient(2 * time.Second)
	resp, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/models", port))
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

// extractEngineZip 安全解压引擎发布包（禁止路径穿越）。
func extractEngineZip(zipPath, dest string) error {
	reader, err := zip.OpenReader(zipPath)
	if err != nil {
		return fmt.Errorf("打开引擎压缩包失败: %w", err)
	}
	defer reader.Close()

	for _, file := range reader.File {
		name := filepath.Clean(file.Name)
		if name == "." || filepath.IsAbs(name) || strings.HasPrefix(name, "..") {
			continue
		}
		target := filepath.Join(dest, name)
		if file.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
			return err
		}
		src, err := file.Open()
		if err != nil {
			return err
		}
		dst, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, file.Mode())
		if err != nil {
			src.Close()
			return err
		}
		_, copyErr := io.Copy(dst, src)
		src.Close()
		dst.Close()
		if copyErr != nil {
			return copyErr
		}
	}
	return nil
}

// copyEngineTree 把解压后的引擎文件覆盖到目标目录。
func copyEngineTree(srcRoot, destRoot string) error {
	if err := os.MkdirAll(destRoot, 0755); err != nil {
		return fmt.Errorf("创建引擎目录失败: %w", err)
	}
	return filepath.WalkDir(srcRoot, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(srcRoot, path)
		if err != nil {
			return err
		}
		target := filepath.Join(destRoot, rel)
		if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
			return err
		}
		src, err := os.Open(path)
		if err != nil {
			return err
		}
		dst, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0644)
		if err != nil {
			src.Close()
			return err
		}
		_, copyErr := io.Copy(dst, src)
		src.Close()
		if copyErr != nil {
			dst.Close()
			return copyErr
		}
		return dst.Close()
	})
}

func absPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return p
	}
	if filepath.IsAbs(p) {
		return filepath.Clean(p)
	}
	return filepath.Join(workDir(), p)
}

func workDir() string {
	return paths.AppDir()
}
