package tts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	"gopkg.in/yaml.v3"
)

type EngineHealth struct {
	Path     string `yaml:"path"`
	Timeout  int    `yaml:"timeout"`
	Interval int    `yaml:"interval"`
}

type EngineResourceHint struct {
	VramMB  int `yaml:"vram_mb"`
	RssMB   int `yaml:"rss_mb"`
	LoadSec int `yaml:"load_sec"`
}

type EnginePrewarm struct {
	Enabled  bool   `yaml:"enabled"`
	Text     string `yaml:"text"`
	Language string `yaml:"language"`
}

// EngineSpec engines/<id>/engine.yaml 的解析结果；未知字段忽略。
type EngineSpec struct {
	ID           string             `yaml:"id"`
	DisplayName  string             `yaml:"display_name"`
	Type         string             `yaml:"type"`
	Command      string             `yaml:"command"`
	Args         []string           `yaml:"args"`
	Cwd          string             `yaml:"cwd"`
	Port         int                `yaml:"port"`
	Health       EngineHealth       `yaml:"health"`
	ModelsDir    string             `yaml:"models_dir"`
	VoicesDir    string             `yaml:"voices_dir"`
	DefaultVoice string             `yaml:"default_voice"`
	Capabilities []string           `yaml:"capabilities"`
	Languages    []string           `yaml:"languages"`
	ResourceHint EngineResourceHint `yaml:"resource_hint"`
	IdleTimeout  int                `yaml:"idle_timeout_sec"`
	UnloadMode   string             `yaml:"unload_mode"` // process=空闲杀进程；weights=保留进程只卸权重
	Prewarm      EnginePrewarm      `yaml:"prewarm"`
	Priority     int                `yaml:"priority"`
	SourcePath   string             `yaml:"-"`
}

// LoadEngines 扫描 engines/*/engine.yaml；缺失/损坏只告警并跳过，不阻塞启动。
func LoadEngines(root string) []EngineSpec {
	dir := strings.TrimSpace(root)
	if dir == "" {
		dir = "engines"
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		logger.Sugar.Infow("[TTS引擎] 未发现 engines 目录", "dir", dir)
		return nil
	}
	var specs []EngineSpec
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		path := filepath.Join(dir, entry.Name(), "engine.yaml")
		raw, err := os.ReadFile(path)
		if err != nil {
			logger.Sugar.Warnw("[TTS引擎] engine.yaml 读取失败", "path", path, "error", err)
			continue
		}
		var spec EngineSpec
		if err := yaml.Unmarshal(raw, &spec); err != nil {
			logger.Sugar.Warnw("[TTS引擎] engine.yaml 解析失败", "path", path, "error", err)
			continue
		}
		spec.SourcePath = path
		if spec.Cwd == "" {
			// 默认在引擎自己的目录里执行启动脚本，部署位置变化时无需改 engine.yaml。
			spec.Cwd = filepath.Dir(path)
		}
		if spec.ID == "" {
			entries := strings.Split(filepath.ToSlash(path), "/")
			if len(entries) >= 2 {
				spec.ID = entries[len(entries)-2]
			}
		}
		if spec.Command == "" || spec.Port <= 0 || spec.Health.Path == "" {
			logger.Sugar.Warnw("[TTS引擎] 描述缺少 command/port/health", "path", path, "id", spec.ID)
			continue
		}
		if spec.Health.Timeout <= 0 {
			spec.Health.Timeout = 60
		}
		if spec.Health.Interval <= 0 {
			spec.Health.Interval = 3
		}
		if spec.IdleTimeout == 0 {
			spec.IdleTimeout = 300
		}
		spec.UnloadMode = strings.ToLower(strings.TrimSpace(spec.UnloadMode))
		if spec.UnloadMode != "weights" {
			spec.UnloadMode = "process"
		}
		specs = append(specs, spec)
	}
	sort.Slice(specs, func(i, j int) bool { return specs[i].Priority < specs[j].Priority })
	logger.Sugar.Infow("[TTS引擎] 已注册", "count", len(specs), "ids", engineIDs(specs))
	return specs
}

func engineIDs(specs []EngineSpec) string {
	ids := make([]string, 0, len(specs))
	for _, spec := range specs {
		ids = append(ids, spec.ID)
	}
	return strings.Join(ids, ",")
}

var (
	ErrInsufficientVram = errors.New("insufficient vram")
	ErrEngineCooldown   = errors.New("engine cooling down")
)

type engineProcess struct {
	cmd           *exec.Cmd
	managed       bool // true 表示进程由本管理器启动；外部已运行的引擎接管后不负责杀进程
	weightsLoaded bool // weights 模式下，false 表示空壳进程（torch 仍在，权重已卸）
	started       time.Time
	lastUsed      time.Time
	// waitCh 由启动时的 Wait goroutine 关闭；Stop 通过它等进程真正退出，避免重复 Wait。
	waitCh  chan error
	exitErr error
	logPath string
}

type EngineManagerOptions struct {
	HealthCheck   func(ctx context.Context, spec EngineSpec) error
	VramFreeMB    func() (int, error)
	Warmup        func(ctx context.Context, spec EngineSpec) error
	LoadWeights   func(ctx context.Context, spec EngineSpec) error
	UnloadWeights func(ctx context.Context, spec EngineSpec) error
	WeightsLoaded func(ctx context.Context, spec EngineSpec) (bool, error)
	Now           func() time.Time
	// LogDir 引擎子进程 stdout/stderr 落盘目录；默认 YaraFlow/log。
	LogDir string
}

// EngineStatus 供页面展示引擎卡。
type EngineStatus struct {
	ID            string   `json:"id"`
	DisplayName   string   `json:"display_name"`
	Type          string   `json:"type"`
	Port          int      `json:"port"`
	State         string   `json:"state"` // running / idle(权重已卸) / cooling / stopped
	Managed       bool     `json:"managed"`
	UnloadMode    string   `json:"unload_mode"`
	WeightsLoaded bool     `json:"weights_loaded"`
	VramMB        int      `json:"vram_mb"`
	RssMB         int      `json:"rss_mb"`
	LoadSec       int      `json:"load_sec"`
	IdleTimeout   int      `json:"idle_timeout_sec"`
	Prewarm       bool     `json:"prewarm"`
	PrewarmText   string   `json:"prewarm_text"`
	HealthPath    string   `json:"health_path"`
	Capabilities  []string `json:"capabilities"`
	Languages     []string `json:"languages"`
	Priority      int      `json:"priority"`
	ErrorMessage  string   `json:"error_message,omitempty"`
}

// EngineManager 进程生命周期：按需启动、空闲卸载、显存不足按优先级卸载、连续失败冷却。
type EngineManager struct {
	// opMu 串行化启动/停止，避免启动中的引擎被并发请求误判为“外部接管”，
	// 从而导致之后 Stop 只解除接管、不回收真正的进程树。
	opMu     sync.Mutex
	mu       sync.Mutex
	specs    map[string]EngineSpec
	running  map[string]*engineProcess
	failures map[string]int
	cooldown map[string]time.Time
	lastUsed map[string]time.Time
	// prewarmErr 记录最近一次预热失败，供状态展示与调用方快速降级（成功即清除）。
	prewarmErr map[string]error
	opts       EngineManagerOptions
	startup    time.Duration
	stopCh     chan struct{}
}

func NewEngineManager(specs []EngineSpec, opts EngineManagerOptions) *EngineManager {
	m := &EngineManager{
		specs:      make(map[string]EngineSpec, len(specs)),
		running:    make(map[string]*engineProcess),
		failures:   make(map[string]int),
		cooldown:   make(map[string]time.Time),
		lastUsed:   make(map[string]time.Time),
		prewarmErr: make(map[string]error),
		opts:       opts,
		stopCh:     make(chan struct{}),
	}
	for _, spec := range specs {
		m.specs[spec.ID] = spec
	}
	if m.opts.Now == nil {
		m.opts.Now = time.Now
	}
	if m.opts.VramFreeMB == nil {
		m.opts.VramFreeMB = nvidiaFreeMiB
	}
	if m.opts.HealthCheck == nil {
		m.opts.HealthCheck = defaultEngineHealth
	}
	if m.opts.LoadWeights == nil {
		m.opts.LoadWeights = defaultLoadWeights
	}
	if m.opts.UnloadWeights == nil {
		m.opts.UnloadWeights = defaultUnloadWeights
	}
	if m.opts.WeightsLoaded == nil {
		m.opts.WeightsLoaded = defaultWeightsLoaded
	}
	return m
}

// Touch 标记一次使用，空闲计时从这里开始。
func (m *EngineManager) Touch(id string) {
	m.mu.Lock()
	m.lastUsed[id] = m.opts.Now()
	m.mu.Unlock()
}

// Start 启动引擎并等待健康探针；连续 2 次失败进入冷却。
func (m *EngineManager) Start(ctx context.Context, id string) error {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	spec, ok := m.specs[id]
	if !ok {
		return fmt.Errorf("未知引擎 %s", id)
	}
	m.mu.Lock()
	if proc := m.running[id]; proc != nil {
		if proc.weightsLoaded {
			proc.lastUsed = m.opts.Now()
			m.mu.Unlock()
			return nil
		}
		m.mu.Unlock()
		return m.loadWeightsLocked(ctx, id, spec)
	}
	if until := m.cooldown[id]; !until.IsZero() && m.opts.Now().Before(until) {
		m.mu.Unlock()
		return fmt.Errorf("%w: %s", ErrEngineCooldown, id)
	}
	m.mu.Unlock()

	// 服务已经由用户或其他进程启动时直接接管，避免重复拉一份占显存。
	probeCtx, probeCancel := context.WithTimeout(ctx, time.Duration(spec.Health.Interval)*time.Second)
	adoptErr := m.opts.HealthCheck(probeCtx, spec)
	probeCancel()
	if adoptErr == nil {
		loaded := m.probeWeightsLoaded(ctx, spec)
		m.mu.Lock()
		if proc := m.running[id]; proc == nil {
			m.running[id] = &engineProcess{managed: false, weightsLoaded: loaded, started: m.opts.Now(), lastUsed: m.opts.Now()}
		}
		m.lastUsed[id] = m.opts.Now()
		m.failures[id] = 0
		m.mu.Unlock()
		logger.Sugar.Infow("[TTS引擎] 接管已运行实例", "id", id, "port", spec.Port, "weights_loaded", loaded)
		if loaded {
			m.runPrewarm(ctx, spec)
		}
		return nil
	}

	// 端口已被占用但还没通过健康探针：多半是外部实例正在加载，等待而不是再拉一份。
	if portListening(spec.Port) {
		startup := m.startupTimeout(spec)
		deadline := time.Now().Add(startup)
		for {
			probeCtx, cancel := context.WithTimeout(ctx, time.Duration(spec.Health.Interval)*time.Second)
			err := m.opts.HealthCheck(probeCtx, spec)
			cancel()
			if err == nil {
				loaded := m.probeWeightsLoaded(ctx, spec)
				m.mu.Lock()
				if proc := m.running[id]; proc == nil {
					m.running[id] = &engineProcess{managed: false, weightsLoaded: loaded, started: m.opts.Now(), lastUsed: m.opts.Now()}
				}
				m.lastUsed[id] = m.opts.Now()
				m.failures[id] = 0
				m.mu.Unlock()
				if loaded {
					m.runPrewarm(ctx, spec)
				}
				return nil
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("端口 %d 已被占用但健康探针未通过: %w", spec.Port, err)
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(spec.Health.Interval) * time.Second):
			}
		}
	}

	if err := validateEngineSpec(spec); err != nil {
		m.recordFailure(id)
		return err
	}
	command := engineCommand(spec)
	logPath := m.engineLogPath(id)
	logFile, err := openEngineLog(logPath, command, spec)
	if err != nil {
		m.recordFailure(id)
		return err
	}
	cmd := exec.Command(command, spec.Args...)
	if spec.Cwd != "" {
		cmd.Dir = spec.Cwd
	}
	cmd.Env = engineProcessEnv(spec)
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	startTimeout := m.startupTimeout(spec)
	interval := time.Duration(spec.Health.Interval) * time.Second
	if interval <= 0 {
		interval = 3 * time.Second
	}
	logger.Sugar.Infow("[TTS引擎] 启动进程",
		"id", id, "command", command, "cwd", spec.Cwd, "port", spec.Port,
		"health_path", spec.Health.Path, "startup_timeout_sec", int(startTimeout.Seconds()),
		"probe_timeout_sec", int(interval.Seconds()), "log", logPath)
	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		m.recordFailure(id)
		return fmt.Errorf("启动引擎失败: %w（日志: %s）", err, logPath)
	}
	// 子进程已继承日志句柄；父进程可以关闭自己的句柄，失败时再从磁盘读最后 20 行。
	_ = logFile.Close()
	proc := &engineProcess{
		cmd: cmd, managed: true, weightsLoaded: true,
		started: m.opts.Now(), lastUsed: m.opts.Now(),
		logPath: logPath, waitCh: make(chan error, 1),
	}
	go func() {
		err := cmd.Wait()
		proc.exitErr = err
		proc.waitCh <- err
		close(proc.waitCh)
	}()

	started := m.opts.Now()
	deadline := started.Add(startTimeout)
	nextProgress := started.Add(5 * time.Second)
	for {
		// 进程先退出就不必再等 HTTP：直接把退出码和最后 20 行带回去。
		select {
		case exitErr := <-proc.waitCh:
			tail := tailLogFile(logPath, 20)
			m.recordFailure(id)
			return fmt.Errorf("引擎进程已退出，退出码 %d（启动等待 %.1fs）\n日志: %s\n最后 20 行:\n%s",
				engineExitCode(exitErr), m.opts.Now().Sub(started).Seconds(), logPath, tail)
		default:
		}

		probeCtx, cancel := context.WithTimeout(ctx, interval)
		probeErr := m.opts.HealthCheck(probeCtx, spec)
		cancel()
		if probeErr == nil {
			break
		}
		if m.opts.Now().After(deadline) {
			killProcessTree(cmd.Process.Pid)
			waitProcessExit(proc, 2*time.Second)
			tail := tailLogFile(logPath, 20)
			m.recordFailure(id)
			return fmt.Errorf("引擎健康探针失败（等待 %s，端口 %d，路径 %s）: %w\n日志: %s\n最后 20 行:\n%s",
				startTimeout, spec.Port, spec.Health.Path, probeErr, logPath, tail)
		}
		if m.opts.Now().After(nextProgress) {
			logger.Sugar.Infow("[TTS引擎] 启动等待中",
				"id", id, "port", spec.Port,
				"elapsed_ms", m.opts.Now().Sub(started).Milliseconds(),
				"remaining_sec", int(deadline.Sub(m.opts.Now()).Seconds()),
				"last_error", probeErr)
			nextProgress = m.opts.Now().Add(5 * time.Second)
		}
		select {
		case <-ctx.Done():
			killProcessTree(cmd.Process.Pid)
			waitProcessExit(proc, 2*time.Second)
			return ctx.Err()
		case exitErr := <-proc.waitCh:
			tail := tailLogFile(logPath, 20)
			m.recordFailure(id)
			return fmt.Errorf("引擎进程已退出，退出码 %d（启动等待 %.1fs）\n日志: %s\n最后 20 行:\n%s",
				engineExitCode(exitErr), m.opts.Now().Sub(started).Seconds(), logPath, tail)
		case <-time.After(interval):
		}
	}

	m.mu.Lock()
	m.running[id] = proc
	m.lastUsed[id] = m.opts.Now()
	m.mu.Unlock()
	m.failures[id] = 0

	m.runPrewarm(ctx, spec)
	return nil
}

// loadWeightsLocked 在 weights 模式下把空壳进程重新装满权重；调用方需持有 opMu。
func (m *EngineManager) loadWeightsLocked(ctx context.Context, id string, spec EngineSpec) error {
	started := m.opts.Now()
	if err := m.opts.LoadWeights(ctx, spec); err != nil {
		m.recordFailure(id)
		return fmt.Errorf("加载引擎权重失败: %w", err)
	}
	m.mu.Lock()
	if proc := m.running[id]; proc != nil {
		proc.weightsLoaded = true
		proc.lastUsed = m.opts.Now()
	}
	m.lastUsed[id] = m.opts.Now()
	m.failures[id] = 0
	m.mu.Unlock()
	logger.Sugar.Infow("[TTS引擎] 权重重载完成",
		"id", id, "reload_ms", time.Since(started).Milliseconds(), "mode", spec.UnloadMode)
	m.runPrewarm(ctx, spec)
	return nil
}

// AdoptIfRunning 只接管已通过健康探针的外部实例并预热；不会主动启动进程。
// 启动时用它吃掉“服务已在跑”的首条冷启动，同时保持“用时加载”。
func (m *EngineManager) AdoptIfRunning(ctx context.Context, id string) {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	spec, ok := m.specs[id]
	if !ok {
		return
	}
	m.mu.Lock()
	if proc := m.running[id]; proc != nil {
		proc.lastUsed = m.opts.Now()
		m.lastUsed[id] = proc.lastUsed
		m.mu.Unlock()
		return
	}
	m.mu.Unlock()

	probeCtx, cancel := context.WithTimeout(ctx, time.Duration(spec.Health.Interval)*time.Second)
	err := m.opts.HealthCheck(probeCtx, spec)
	cancel()
	if err != nil {
		return
	}
	loaded := m.probeWeightsLoaded(ctx, spec)
	m.mu.Lock()
	m.running[id] = &engineProcess{managed: false, weightsLoaded: loaded, started: m.opts.Now(), lastUsed: m.opts.Now()}
	m.lastUsed[id] = m.opts.Now()
	m.failures[id] = 0
	m.mu.Unlock()
	logger.Sugar.Infow("[TTS引擎] 启动时接管已运行实例", "id", id, "port", spec.Port, "weights_loaded", loaded)
	if loaded {
		m.runPrewarm(ctx, spec)
	}
}

// probeWeightsLoaded 仅在 weights 模式询问服务是否已装载权重；其他模式视为已装载。
func (m *EngineManager) probeWeightsLoaded(ctx context.Context, spec EngineSpec) bool {
	if spec.UnloadMode != "weights" {
		return true
	}
	probeCtx, cancel := context.WithTimeout(ctx, time.Duration(spec.Health.Interval)*time.Second)
	defer cancel()
	loaded, err := m.opts.WeightsLoaded(probeCtx, spec)
	if err != nil {
		logger.Sugar.Warnw("[TTS引擎] 权重状态查询失败，按已装载处理", "id", spec.ID, "error", err)
		return true
	}
	return loaded
}

// SetWarmup 允许语音输出层在管理器初始化之后再注入预热实现。
func (m *EngineManager) SetWarmup(fn func(ctx context.Context, spec EngineSpec) error) {
	m.mu.Lock()
	m.opts.Warmup = fn
	m.mu.Unlock()
}

// SetStartupTimeout 设置冷启动等待上限；<=0 时回落到 engine.yaml 的 health.timeout。
func (m *EngineManager) SetStartupTimeout(timeout time.Duration) {
	m.mu.Lock()
	m.startup = timeout
	m.mu.Unlock()
}

func (m *EngineManager) startupTimeout(spec EngineSpec) time.Duration {
	m.mu.Lock()
	value := m.startup
	m.mu.Unlock()
	if value <= 0 {
		value = time.Duration(spec.Health.Timeout) * time.Second
	}
	if value <= 0 {
		value = 60 * time.Second
	}
	return value
}

func (m *EngineManager) runPrewarm(ctx context.Context, spec EngineSpec) {
	if !spec.Prewarm.Enabled {
		return
	}
	m.mu.Lock()
	warmup := m.opts.Warmup
	m.mu.Unlock()
	if warmup == nil {
		return
	}
	if err := warmup(ctx, spec); err != nil {
		// 预热失败意味着第一条真实语音大概率也会失败；记录原因供状态展示，
		// 调用方据此直接降级文字，而不是等到合成超时。
		m.mu.Lock()
		m.prewarmErr[spec.ID] = err
		m.mu.Unlock()
		logger.Sugar.Warnw("[TTS引擎] 预热失败，语音已降级",
			"id", spec.ID, "reason", PrewarmReason(err), "error", err)
		return
	}
	m.mu.Lock()
	delete(m.prewarmErr, spec.ID)
	m.mu.Unlock()
}

// PrewarmError 返回最近一次预热失败原因；成功或未预热时返回 nil。
func (m *EngineManager) PrewarmError(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.prewarmErr[id]
}

// PrewarmReason 把预热错误归一成固定原因，便于日志检索与页面提示。
func PrewarmReason(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, ErrVoiceNotConfigured):
		return "voice_not_configured"
	case errors.Is(err, ErrNotReady):
		return "tts_not_ready"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	default:
		return "tts_error"
	}
}

func (m *EngineManager) recordFailure(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.failures[id]++
	if m.failures[id] >= 2 {
		m.cooldown[id] = m.opts.Now().Add(10 * time.Minute)
		m.failures[id] = 0
	}
}

// Stop 停止引擎并回收进程树。
func (m *EngineManager) Stop(id string) {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.mu.Lock()
	proc := m.running[id]
	delete(m.running, id)
	delete(m.lastUsed, id)
	m.mu.Unlock()
	// 只回收自己启动的进程；外部实例只解除接管，不替用户关服务。
	if proc != nil && proc.managed && proc.cmd != nil && proc.cmd.Process != nil {
		killProcessTree(proc.cmd.Process.Pid)
		// waitCh 由启动时的 Wait goroutine 关闭；taskkill 失败时最多等 5 秒，避免卡死生命周期。
		if proc.waitCh != nil {
			select {
			case <-proc.waitCh:
			case <-time.After(5 * time.Second):
			}
		} else {
			done := make(chan struct{})
			go func() {
				_, _ = proc.cmd.Process.Wait()
				close(done)
			}()
			select {
			case <-done:
			case <-time.After(5 * time.Second):
			}
		}
	}
}

func (m *EngineManager) Running(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.running[id]
	return ok
}

// Ready 进程存在且权重已装载；weights 模式下空壳进程返回 false。
func (m *EngineManager) Ready(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	proc := m.running[id]
	return proc != nil && proc.weightsLoaded
}

// Ensure 启动前查显存；不足时按优先级卸载低优先级引擎，等 3s 复查。
func (m *EngineManager) Ensure(ctx context.Context, id string) error {
	spec, ok := m.specs[id]
	if !ok {
		return fmt.Errorf("未知引擎 %s", id)
	}
	m.mu.Lock()
	if proc := m.running[id]; proc != nil {
		loaded := proc.weightsLoaded
		proc.lastUsed = m.opts.Now()
		m.lastUsed[id] = proc.lastUsed
		m.mu.Unlock()
		if loaded {
			return nil
		}
		return m.Start(ctx, id)
	}
	m.mu.Unlock()
	need := spec.ResourceHint.VramMB
	if need <= 0 {
		return m.Start(ctx, id)
	}
	if free, err := m.opts.VramFreeMB(); err != nil {
		// 非 NVIDIA 或没有 nvidia-smi 时无法测量显存；不要因此阻止引擎启动。
		return m.Start(ctx, id)
	} else if free >= need {
		return m.Start(ctx, id)
	}

	m.mu.Lock()
	type candidate struct {
		id       string
		priority int
	}
	var victims []candidate
	for otherID := range m.running {
		if otherID == id {
			continue
		}
		if other, ok := m.specs[otherID]; ok {
			victims = append(victims, candidate{id: otherID, priority: other.Priority})
		}
	}
	m.mu.Unlock()
	sort.Slice(victims, func(i, j int) bool { return victims[i].priority > victims[j].priority })
	for _, victim := range victims {
		m.Stop(victim.id)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(3 * time.Second):
		}
		free, err := m.opts.VramFreeMB()
		if err == nil && free >= need {
			return m.Start(ctx, id)
		}
	}
	return ErrInsufficientVram
}

// IdleLoop 定期卸载空闲引擎；idle_timeout_sec=0 表示不卸载。
func (m *EngineManager) IdleLoop(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = 30 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-m.stopCh:
			return
		case <-ticker.C:
			m.unloadIdle()
		}
	}
}

func (m *EngineManager) unloadIdle() {
	now := m.opts.Now()
	ids := m.idleVictims(now)
	for _, id := range ids {
		spec, ok := m.Spec(id)
		if !ok {
			continue
		}
		if spec.UnloadMode == "weights" {
			_ = m.unloadWeights(id, spec)
			continue
		}
		logger.Sugar.Infow("[TTS引擎] 空闲卸载", "id", id, "mode", "process")
		m.Stop(id)
	}
}

// unloadWeights 空闲卸载只清模型权重，保留解释器/torch/CUDA 上下文。
func (m *EngineManager) unloadWeights(id string, spec EngineSpec) error {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.mu.Lock()
	proc := m.running[id]
	if proc == nil || !proc.weightsLoaded {
		m.mu.Unlock()
		return nil
	}
	m.mu.Unlock()

	started := m.opts.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := m.opts.UnloadWeights(ctx, spec); err != nil {
		logger.Sugar.Warnw("[TTS引擎] 权重卸载失败", "id", id, "error", err)
		return err
	}
	m.mu.Lock()
	if p := m.running[id]; p != nil {
		p.weightsLoaded = false
		p.lastUsed = m.opts.Now()
	}
	m.lastUsed[id] = m.opts.Now()
	m.mu.Unlock()
	logger.Sugar.Infow("[TTS引擎] 空闲卸载", "id", id, "mode", "weights",
		"unload_ms", time.Since(started).Milliseconds())
	return nil
}

// UnloadWeights 页面/API 显式卸载权重，保留空壳进程。
func (m *EngineManager) UnloadWeights(id string) error {
	spec, ok := m.Spec(id)
	if !ok {
		return fmt.Errorf("未知引擎 %s", id)
	}
	if spec.UnloadMode != "weights" {
		return fmt.Errorf("引擎 %s 未启用 weights 卸载策略", id)
	}
	return m.unloadWeights(id, spec)
}

func (m *EngineManager) idleVictims(now time.Time) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var ids []string
	for id, proc := range m.running {
		spec := m.specs[id]
		if spec.IdleTimeout <= 0 {
			continue
		}
		last := m.lastUsed[id]
		if last.IsZero() {
			last = proc.lastUsed
		}
		if now.Sub(last) >= time.Duration(spec.IdleTimeout)*time.Second {
			ids = append(ids, id)
		}
	}
	return ids
}

func (m *EngineManager) Close() {
	select {
	case <-m.stopCh:
	default:
		close(m.stopCh)
	}
	m.mu.Lock()
	ids := make([]string, 0, len(m.running))
	for id := range m.running {
		ids = append(ids, id)
	}
	m.mu.Unlock()
	for _, id := range ids {
		m.Stop(id)
	}
}

// Statuses 返回所有引擎的实时状态。
func (m *EngineManager) Statuses() []EngineStatus {
	now := m.opts.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]EngineStatus, 0, len(m.specs))
	for id, spec := range m.specs {
		state := "stopped"
		managed := false
		weightsLoaded := false
		if proc := m.running[id]; proc != nil {
			managed = proc.managed
			weightsLoaded = proc.weightsLoaded
			if proc.weightsLoaded {
				state = "running"
			} else {
				state = "idle"
			}
		} else if until := m.cooldown[id]; !until.IsZero() && now.Before(until) {
			state = "cooling"
		}
		errorMessage := ""
		if err := m.prewarmErr[id]; err != nil {
			errorMessage = "预热失败: " + err.Error()
		}
		out = append(out, EngineStatus{
			ID:            spec.ID,
			DisplayName:   spec.DisplayName,
			Type:          spec.Type,
			Port:          spec.Port,
			State:         state,
			Managed:       managed,
			UnloadMode:    spec.UnloadMode,
			WeightsLoaded: weightsLoaded,
			VramMB:        spec.ResourceHint.VramMB,
			RssMB:         spec.ResourceHint.RssMB,
			LoadSec:       spec.ResourceHint.LoadSec,
			IdleTimeout:   spec.IdleTimeout,
			Prewarm:       spec.Prewarm.Enabled,
			PrewarmText:   spec.Prewarm.Text,
			HealthPath:    spec.Health.Path,
			Capabilities:  spec.Capabilities,
			Languages:     spec.Languages,
			Priority:      spec.Priority,
			ErrorMessage:  errorMessage,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Priority < out[j].Priority })
	return out
}

// Spec 返回引擎描述副本。
func (m *EngineManager) Spec(id string) (EngineSpec, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	spec, ok := m.specs[id]
	return spec, ok
}

// UpdateSpec 更新单个引擎的运行期参数（页面修改空闲/预热后立即生效）。
func (m *EngineManager) UpdateSpec(spec EngineSpec) {
	m.mu.Lock()
	m.specs[spec.ID] = spec
	m.mu.Unlock()
}

// ReloadSpecs 扫描到新的 engine.yaml 后替换描述表，不打断正在运行的进程。
// 翻译资产由 AddSharedEngineSpecs 动态注册，重新扫描 TTS 引擎时保留它们。
func (m *EngineManager) ReloadSpecs(specs []EngineSpec) {
	m.mu.Lock()
	defer m.mu.Unlock()
	next := make(map[string]EngineSpec, len(specs))
	for _, spec := range specs {
		next[spec.ID] = spec
	}
	for id, existing := range m.specs {
		if existing.Type == "translate" {
			next[id] = existing
		}
	}
	m.specs = next
}

// AddSpec 把翻译等按需引擎合并进现有管理器，不覆盖正在运行的 TTS 引擎。
func (m *EngineManager) AddSpec(spec EngineSpec) {
	m.mu.Lock()
	m.specs[spec.ID] = spec
	m.mu.Unlock()
}

// AddSharedEngineSpecs 向进程级管理器追加描述；管理器未初始化时顺带启动空闲循环。
func AddSharedEngineSpecs(specs []EngineSpec) *EngineManager {
	if len(specs) == 0 {
		return SharedEngineManager()
	}
	sharedMu.Lock()
	defer sharedMu.Unlock()
	if sharedManager == nil {
		sharedManager = NewEngineManager(specs, EngineManagerOptions{})
		go sharedManager.IdleLoop(context.Background(), 30*time.Second)
		return sharedManager
	}
	for _, spec := range specs {
		sharedManager.AddSpec(spec)
	}
	return sharedManager
}

// StopEngine 是页面"停止"入口：显式停止时外部接管的实例也解除接管（不杀进程）。
func (m *EngineManager) StopEngine(id string) {
	m.Stop(id)
}

var (
	sharedMu      sync.Mutex
	sharedManager *EngineManager
)

// InitSharedEngineManager 初始化进程级引擎管理器；重复调用只刷新描述表。
func InitSharedEngineManager(specs []EngineSpec, opts EngineManagerOptions) *EngineManager {
	sharedMu.Lock()
	defer sharedMu.Unlock()
	if sharedManager != nil {
		sharedManager.ReloadSpecs(specs)
		return sharedManager
	}
	sharedManager = NewEngineManager(specs, opts)
	go sharedManager.IdleLoop(context.Background(), 30*time.Second)
	return sharedManager
}

// SharedEngineManager 返回已初始化的管理器；未初始化返回 nil。
func SharedEngineManager() *EngineManager {
	sharedMu.Lock()
	defer sharedMu.Unlock()
	return sharedManager
}

func (m *EngineManager) engineLogPath(id string) string {
	dir := strings.TrimSpace(m.opts.LogDir)
	if dir == "" {
		dir = paths.Join("log")
	}
	safe := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			return r
		default:
			return '-'
		}
	}, id)
	return filepath.Join(dir, "tts-engine-"+safe+".log")
}

func openEngineLog(path, command string, spec EngineSpec) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, fmt.Errorf("创建引擎日志目录失败: %w", err)
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return nil, fmt.Errorf("创建引擎日志失败: %w", err)
	}
	fmt.Fprintf(file, "[tts-engine] %s id=%s\ncommand=%s\nargs=%s\ncwd=%s\nport=%d health=%s\n\n",
		time.Now().Format(time.RFC3339), spec.ID, command, strings.Join(spec.Args, " "), spec.Cwd, spec.Port, spec.Health.Path)
	return file, nil
}

func tailLogFile(path string, lines int) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Sprintf("（日志读取失败: %v）", err)
	}
	text := strings.TrimRight(string(data), "\r\n")
	if text == "" {
		return "（日志为空）"
	}
	parts := strings.Split(text, "\n")
	if lines > 0 && len(parts) > lines {
		parts = parts[len(parts)-lines:]
	}
	return strings.Join(parts, "\n")
}

func waitProcessExit(proc *engineProcess, timeout time.Duration) {
	if proc == nil || proc.waitCh == nil {
		return
	}
	select {
	case <-proc.waitCh:
	case <-time.After(timeout):
	}
}

func engineExitCode(err error) int {
	if err == nil {
		return 0
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode()
	}
	return -1
}

// validateEngineSpec 在拉进程前做依赖/路径校验，避免用户只看到 dial refused。
func validateEngineSpec(spec EngineSpec) error {
	base := spec.Cwd
	if base == "" {
		base, _ = os.Getwd()
	}
	if spec.Cwd != "" {
		info, err := os.Stat(spec.Cwd)
		if err != nil || !info.IsDir() {
			return fmt.Errorf("引擎工作目录不存在: %s（检查 engine.yaml 的 cwd）", spec.Cwd)
		}
	}
	command := engineCommand(spec)
	if strings.TrimSpace(command) == "" {
		return fmt.Errorf("engine.yaml 缺少 command")
	}
	if filepath.IsAbs(command) || strings.ContainsAny(command, `/\`) {
		if _, err := os.Stat(command); err != nil {
			return fmt.Errorf("启动命令不存在: %s（检查 engine.yaml 的 command/venv）", command)
		}
	} else if _, err := exec.LookPath(command); err != nil {
		return fmt.Errorf("找不到启动命令 %q，请安装或改成绝对路径: %w", command, err)
	}
	if strings.EqualFold(spec.Type, "python") {
		return fmt.Errorf("engine.yaml 不再支持 Python 引擎，请改为直接配置可执行文件 command")
	}
	for _, arg := range spec.Args {
		lower := strings.ToLower(arg)
		isScript := false
		for _, ext := range []string{".ps1", ".bat", ".cmd", ".sh"} {
			if strings.HasSuffix(lower, ext) {
				isScript = true
				break
			}
		}
		if !isScript {
			continue
		}
		script := arg
		if !filepath.IsAbs(script) {
			script = filepath.Join(base, script)
		}
		if _, err := os.Stat(script); err != nil {
			return fmt.Errorf("启动脚本不存在: %s（检查 engine.yaml 的 args）", script)
		}
	}
	return nil
}

func engineProcessEnv(spec EngineSpec) []string {
	env := os.Environ()
	if spec.Port > 0 {
		env = append(env, "YARAFLOW_ENGINE_PORT="+strconv.Itoa(spec.Port))
	}
	return env
}

func engineCommand(spec EngineSpec) string {
	return spec.Command
}

func callWeightsCommand(ctx context.Context, spec EngineSpec, command string) error {
	url := fmt.Sprintf("http://127.0.0.1:%d/control/weights?command=%s", spec.Port, command)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("weights %s status %d", command, resp.StatusCode)
	}
	return nil
}

func defaultLoadWeights(ctx context.Context, spec EngineSpec) error {
	return callWeightsCommand(ctx, spec, "load")
}

func defaultUnloadWeights(ctx context.Context, spec EngineSpec) error {
	return callWeightsCommand(ctx, spec, "unload")
}

func defaultWeightsLoaded(ctx context.Context, spec EngineSpec) (bool, error) {
	url := fmt.Sprintf("http://127.0.0.1:%d/control/weights?command=status", spec.Port)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return false, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return false, fmt.Errorf("weights status %d", resp.StatusCode)
	}
	var body struct {
		WeightsLoaded bool `json:"weights_loaded"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return false, err
	}
	return body.WeightsLoaded, nil
}

func defaultEngineHealth(ctx context.Context, spec EngineSpec) error {
	url := fmt.Sprintf("http://127.0.0.1:%d%s", spec.Port, spec.Health.Path)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("health status %d", resp.StatusCode)
	}
	return nil
}

// NvidiaFreeMiB 暴露空闲显存查询给页面；非 NVIDIA 环境返回错误。
func NvidiaFreeMiB() (int, error) {
	return nvidiaFreeMiB()
}

func nvidiaFreeMiB() (int, error) {
	out, err := exec.Command("nvidia-smi", "--query-gpu=memory.free", "--format=csv,noheader,nounits").Output()
	if err != nil {
		return 0, err
	}
	line := strings.TrimSpace(strings.Split(string(out), "\n")[0])
	var free int
	if _, err := fmt.Sscanf(line, "%d", &free); err != nil {
		return 0, err
	}
	return free, nil
}

func portListening(port int) bool {
	if port <= 0 {
		return false
	}
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), time.Second)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func killProcessTree(pid int) {
	if pid <= 0 {
		return
	}
	if runtime.GOOS == "windows" {
		_ = exec.Command("taskkill", "/PID", fmt.Sprintf("%d", pid), "/T", "/F").Run()
		return
	}
	_ = exec.Command("kill", "-TERM", fmt.Sprintf("%d", pid)).Run()
}
