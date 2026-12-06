// Package runtime 是统一推理引擎的 Go 门面：装载原生库、持有调度器并暴露推理接口。
package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	hconfig "LunarSubsystem/SelenodeRuntime/config"
	"LunarSubsystem/SelenodeRuntime/native"
	"LunarSubsystem/SelenodeRuntime/scheduler"
)

// 默认模型名（与 models.yaml 的 id 一致）
const (
	DefaultChatModel  = "primary_reasoning"
	DefaultEmbedModel = "text_embedding"
	DefaultASRModel   = "audio_transcriber"
	DefaultImageModel = "image_generation"
	DefaultMusicModel = "minimax_music3"
	// DefaultAlignerModel 歌词强制对齐模型（cpu_align 槽）。
	DefaultAlignerModel = "lyrics_aligner"
	// DefaultSeparatorModel 人声分离模型（cpu_separate 槽）。
	DefaultSeparatorModel = "vocal_separator"
)

var (
	mu     sync.RWMutex
	cfg    *hconfig.File
	lib    *native.Library
	ortLib *native.Library
	sched  *scheduler.Scheduler
	stopCh chan struct{}
	// lifecycleMu 串行化 Init / Shutdown：同进程重复 Init→Shutdown→Init 是
	// 实际会走到的路径（DLL 重载、后端重新探测、模型重新装载）。
	lifecycleMu sync.Mutex
	// backendInfoJSON 启动时的后端探测结果（CUDA → CPU）。
	backendInfoJSON string
)

// BackendInfo 返回启动时的 GPU 后端探测结果 JSON；未启用或原生库过旧时为空。
func BackendInfo() string {
	mu.RLock()
	defer mu.RUnlock()
	return backendInfoJSON
}

// engineInitConfig 组装 ht_init 配置。媒体层的 ffmpeg 从 PATH 解析，无需外部注入。
func engineInitConfig() string {
	return "{}"
}

// loadOptional 装载一个按能力启用的附属库：文件名缺失、装载失败或能力不匹配时返回 nil。
func loadOptional(dir, name string, usable func(*native.Library) bool) *native.Library {
	path := filepath.Join(dir, name)
	if _, err := os.Stat(path); err != nil {
		return nil
	}
	l, err := native.Load(path)
	if err != nil {
		return nil
	}
	if l.Init("{}") != nil || !usable(l) {
		l.Shutdown()
		return nil
	}
	return l
}

// Init 加载 models.yaml 与原生库，并启动空闲卸载。
//
// 模型清单缺失时使用内嵌默认清单并落盘（隔离环境裸启动不再因缺少 models.yaml 直接失败）；
// 清单存在但损坏时仍然报错，不静默覆盖用户配置。
func Init(modelsPath, dllPath string) error {
	lifecycleMu.Lock()
	defer lifecycleMu.Unlock()
	mu.RLock()
	initialized := sched != nil
	mu.RUnlock()
	if initialized {
		return fmt.Errorf("统一引擎已初始化，请先调用 Shutdown")
	}
	f, _, err := hconfig.LoadOrCreateDefault(modelsPath)
	if err != nil {
		return err
	}
	lib2, err := native.Load(dllPath)
	if err != nil {
		return err
	}
	if err := lib2.Init(engineInitConfig()); err != nil {
		lib2.Shutdown()
		return fmt.Errorf("初始化原生引擎失败: %w", err)
	}
	// 后端在 ht_init 内已按 CUDA → CPU 探测并固定；取回结果供状态端点展示。
	backendProbe := ""
	if info, infoErr := lib2.BackendInfo(); infoErr == nil {
		backendProbe = info
	}
	// 全部推理能力（文本 / 图像 / 三套语音 / 音乐 / 对齐）都在主库；
	// 只有 ONNX Runtime 的 Spleeter 在可选的 selenode_runtime_ort.dll 里。
	// 侧车缺失时只是人声分离不可用，不影响其余功能。
	dir := filepath.Dir(dllPath)
	ortSidecar := loadOptional(dir, "selenode_runtime_ort.dll", (*native.Library).SupportsSeparate)
	s, err := scheduler.New(f, lib2, ortSidecar)
	if err != nil {
		lib2.Shutdown()
		if ortSidecar != nil {
			ortSidecar.Shutdown()
		}
		return err
	}
	stop := make(chan struct{})
	s.StartIdleUnloader(stop)

	mu.Lock()
	cfg, lib, ortLib, sched, stopCh = f, lib2, ortSidecar, s, stop
	backendInfoJSON = backendProbe
	mu.Unlock()
	return nil
}

// MediaAudioWav 用核心库媒体层把音视频来源转成 16kHz 单声道 WAV（base64）。
func MediaAudioWav(source string) (string, error) {
	mu.RLock()
	core := lib
	mu.RUnlock()
	if core == nil {
		return "", fmt.Errorf("统一引擎未就绪")
	}
	return core.MediaAudioWav(source)
}

// MediaAudioWindow 取一段音轨（可来自视频容器）并转成 16kHz 单声道 WAV（base64）。
// 时间窗按毫秒传递，endMS <= startMS 表示整段。
func MediaAudioWindow(source string, startMS, endMS int64) (string, error) {
	mu.RLock()
	core := lib
	mu.RUnlock()
	if core == nil {
		return "", fmt.Errorf("统一引擎未就绪")
	}
	return core.MediaAudioWindow(source, startMS, endMS)
}

// Enabled 报告统一引擎是否已就绪。
func Enabled() bool {
	mu.RLock()
	defer mu.RUnlock()
	return sched != nil
}

// Shutdown 关闭引擎。可重复调用；会先停掉空闲卸载协程再释放原生库，
// 避免释放后仍有协程调用 UnloadModel。
func Shutdown() {
	lifecycleMu.Lock()
	defer lifecycleMu.Unlock()

	mu.Lock()
	stop := stopCh
	schedulerRef := sched
	coreLib, sidecar := lib, ortLib
	stopCh = nil
	cfg, lib, ortLib, sched = nil, nil, nil, nil
	backendInfoJSON = ""
	mu.Unlock()

	if stop != nil {
		close(stop)
	}
	if schedulerRef != nil {
		schedulerRef.StopIdleUnloader()
	}
	if coreLib != nil {
		coreLib.Shutdown()
	}
	if sidecar != nil {
		sidecar.Shutdown()
	}
}

// Scheduler 返回调度器（未初始化时为 nil）。
func Scheduler() *scheduler.Scheduler {
	mu.RLock()
	defer mu.RUnlock()
	return sched
}

// Models 返回运行期可装载的全部模型（用途条目 + 未绑定的备用模型）。
func Models() map[string]hconfig.Model {
	mu.RLock()
	defer mu.RUnlock()
	if cfg == nil {
		return nil
	}
	active := cfg.ActiveModels()
	out := make(map[string]hconfig.Model, len(active))
	for _, m := range active {
		out[m.ID] = m
	}
	return out
}

// Model 按 id 返回模型配置。
func Model(id string) (hconfig.Model, bool) {
	mu.RLock()
	defer mu.RUnlock()
	if cfg == nil {
		return hconfig.Model{}, false
	}
	return cfg.Find(id)
}

// DefaultTTSModel 返回默认语音合成模型。
func DefaultTTSModel() (hconfig.Model, bool) {
	mu.RLock()
	defer mu.RUnlock()
	if cfg == nil {
		return hconfig.Model{}, false
	}
	return cfg.DefaultTTSModel()
}

// SpeechModel 返回指定语音引擎应使用的模型（默认 / 音色设计 / OmniVoice
// 三者都从 speech_generation 这一个用途条目解析）。
func SpeechModel(engine string, voiceDesign bool) (hconfig.Model, bool) {
	mu.RLock()
	defer mu.RUnlock()
	if cfg == nil {
		return hconfig.Model{}, false
	}
	return cfg.SpeechModel(engine, voiceDesign)
}

// SpeechEnabled 报告指定引擎的语音能力是否可用。
func SpeechEnabled(engine string) bool {
	mu.RLock()
	defer mu.RUnlock()
	if lib == nil {
		return false
	}
	return engine == "qwen" || engine == "omnivoice"
}

// SpeechSynthesize 执行一次语音合成；返回原生 JSON（含 base64 PCM）。
func SpeechSynthesize(modelID, reqJSON string) (string, error) {
	mu.RLock()
	s, l := sched, lib
	mu.RUnlock()
	if s == nil || l == nil {
		return "", fmt.Errorf("语音合成引擎未启用")
	}
	h, release, err := s.Acquire(modelID)
	if err != nil {
		return "", err
	}
	defer release()
	return l.SpeechSynthesize(h, reqJSON)
}

// SpeechLanguages 返回指定语音模型的语言列表。
func SpeechLanguages(modelID string) (string, error) {
	mu.RLock()
	s, l := sched, lib
	mu.RUnlock()
	if s == nil || l == nil {
		return "", fmt.Errorf("语音合成引擎未启用")
	}
	h, release, err := s.Acquire(modelID)
	if err != nil {
		return "", err
	}
	defer release()
	return l.SpeechLanguages(h)
}

// SpeechVersion 返回指定语音模型的构建版本。
//
// 只读在位句柄：状态端点轮询不能把闲置卸载的语音模型重新装载回显存。
func SpeechVersion(modelID string) (string, error) {
	mu.RLock()
	s, l := sched, lib
	mu.RUnlock()
	if s == nil || l == nil {
		return "", fmt.Errorf("语音合成引擎未启用")
	}
	h, ok := s.Peek(modelID)
	if !ok {
		return "", fmt.Errorf("语音模型未加载")
	}
	return l.SpeechVersion(h)
}

// lookupModelLocked 在已持有读锁时查找模型（helper）。
func lookupModelLocked(id string) (hconfig.Model, bool) {
	if cfg == nil {
		return hconfig.Model{}, false
	}
	return cfg.Find(id)
}

// Prewarm 把指定模型装载到所属槽位；已加载时为空操作。
//
// 用于模型切换结束后的预热：轻量检索模型卸载后主动把主模型装回来，
// 下一次人格回合就不必在用户等待期间再付一次装载时间。
func Prewarm(modelID string) error {
	mu.RLock()
	s := sched
	mu.RUnlock()
	if s == nil {
		return fmt.Errorf("统一推理引擎未初始化")
	}
	if modelID == "" {
		modelID = DefaultChatModel
	}
	_, release, err := s.Acquire(modelID)
	if err != nil {
		return err
	}
	release()
	return nil
}

// SetKVHotAgents 推送进程级热点智能体名单（跨调用保留 KV 快照的子智能体）。
//
// 装配层按调用频次自动维护名单后调用这里：名单立即进引擎，
// 不必等下一次模型装载；老版本原生库不支持该导出时返回错误，由调用方忽略。
func SetKVHotAgents(ids []string) error {
	mu.RLock()
	l := lib
	mu.RUnlock()
	if l == nil {
		return fmt.Errorf("统一推理引擎未初始化")
	}
	return l.SetKVHotAgents(ids)
}

// Chat 执行一次对话，onDelta 接收增量文本。
func Chat(modelID, reqJSON string, onDelta func(kind, text string) bool) (string, error) {
	mu.RLock()
	s, l := sched, lib
	mu.RUnlock()
	if s == nil || l == nil {
		return "", fmt.Errorf("统一推理引擎未初始化")
	}
	if modelID == "" {
		modelID = DefaultChatModel
	}
	h, release, err := s.Acquire(modelID)
	if err != nil {
		return "", err
	}
	defer release()
	return l.Chat(h, reqJSON, func(kind int, data []byte) bool {
		switch kind {
		case native.KindToken:
			if onDelta != nil {
				return onDelta("content", string(data))
			}
		case native.KindThink:
			if onDelta != nil {
				return onDelta("think", string(data))
			}
		case native.KindDone:
			return true
		}
		return true
	})
}

// Embedding 计算单条文本嵌入。
func Embedding(modelID, text string) ([]float64, error) {
	mu.RLock()
	s, l := sched, lib
	mu.RUnlock()
	if s == nil || l == nil {
		return nil, fmt.Errorf("统一推理引擎未初始化")
	}
	if modelID == "" {
		modelID = DefaultEmbedModel
	}
	h, release, err := s.Acquire(modelID)
	if err != nil {
		return nil, err
	}
	defer release()
	req, err := json.Marshal(map[string]any{"input": text})
	if err != nil {
		return nil, err
	}
	raw, err := l.Embedding(h, string(req))
	if err != nil {
		return nil, err
	}
	var out struct {
		Embedding []float64 `json:"embedding"`
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, fmt.Errorf("解析嵌入结果失败: %w", err)
	}
	return out.Embedding, nil
}

// Transcribe 语音转写（WAV base64）。
func Transcribe(modelID, wavBase64, format string) (string, error) {
	mu.RLock()
	s, l := sched, lib
	mu.RUnlock()
	if s == nil || l == nil {
		return "", fmt.Errorf("统一推理引擎未初始化")
	}
	if modelID == "" {
		modelID = DefaultASRModel
	}
	h, release, err := s.Acquire(modelID)
	if err != nil {
		return "", err
	}
	defer release()
	req, err := json.Marshal(map[string]any{"audio": wavBase64, "format": format})
	if err != nil {
		return "", err
	}
	raw, err := l.Transcribe(h, string(req))
	if err != nil {
		return "", err
	}
	var out struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return "", fmt.Errorf("解析转写结果失败: %w", err)
	}
	return out.Text, nil
}

// ImageEnabled 报告图像生成能力是否可用。
func ImageEnabled() bool {
	mu.RLock()
	defer mu.RUnlock()
	return lib != nil && lib.SupportsImage()
}

// AlignEnabled 报告歌词强制对齐能力是否可用。
func AlignEnabled() bool {
	mu.RLock()
	defer mu.RUnlock()
	return lib != nil && lib.SupportsAlign()
}

// SeparateEnabled 报告人声分离能力是否可用（ORT 侧车已加载）。
func SeparateEnabled() bool {
	mu.RLock()
	defer mu.RUnlock()
	return ortLib != nil && ortLib.SupportsSeparate()
}

// Align 执行歌词强制对齐；reqJSON 见原生 ht_align 的请求格式。
func Align(modelID, reqJSON string) (string, error) {
	mu.RLock()
	s, l := sched, lib
	mu.RUnlock()
	if s == nil || l == nil {
		return "", fmt.Errorf("歌词对齐引擎未启用")
	}
	if modelID == "" {
		modelID = DefaultAlignerModel
	}
	h, release, err := s.Acquire(modelID)
	if err != nil {
		return "", err
	}
	defer release()
	return l.Align(h, reqJSON)
}

// Separate 执行人声分离；reqJSON 需含整曲 WAV 路径。
func Separate(modelID, reqJSON string) (string, error) {
	mu.RLock()
	s, l := sched, ortLib
	mu.RUnlock()
	if s == nil || l == nil {
		return "", fmt.Errorf("人声分离引擎未启用")
	}
	if modelID == "" {
		modelID = DefaultSeparatorModel
	}
	h, release, err := s.Acquire(modelID)
	if err != nil {
		return "", err
	}
	defer release()
	return l.Separate(h, reqJSON)
}

// GenerateImage 执行一次图像生成；onProgress 接收进度事件。
func GenerateImage(modelID, reqJSON string, onProgress func(step, total int)) (string, error) {
	mu.RLock()
	s, l := sched, lib
	mu.RUnlock()
	if s == nil || l == nil {
		return "", fmt.Errorf("图像生成引擎未启用")
	}
	if modelID == "" {
		modelID = DefaultImageModel
	}
	h, release, err := s.Acquire(modelID)
	if err != nil {
		return "", err
	}
	defer release()
	return l.ImageGenerate(h, reqJSON, func(kind int, data []byte) bool {
		if kind == native.KindProgress && onProgress != nil {
			var p struct {
				Step  int `json:"step"`
				Total int `json:"total"`
			}
			if json.Unmarshal(data, &p) == nil {
				onProgress(p.Step, p.Total)
			}
		}
		return true
	})
}

// UpscaleImage 执行一次图像放大；onProgress 不适用于纯放大流程。
func UpscaleImage(modelID, reqJSON string) (string, error) {
	mu.RLock()
	s, l := sched, lib
	mu.RUnlock()
	if s == nil || l == nil {
		return "", fmt.Errorf("图像生成引擎未启用")
	}
	if modelID == "" {
		modelID = DefaultImageModel
	}
	h, release, err := s.Acquire(modelID)
	if err != nil {
		return "", err
	}
	defer release()
	return l.ImageUpscale(h, reqJSON)
}

// GenerateMusic 执行一次整曲生成；原生侧每首歌写一个 WAV，返回 JSON 里给出路径。
// onProgress 的 stage 依次为 start / track。
func GenerateMusic(modelID, reqJSON string, onProgress func(stage string, index, total int)) (string, error) {
	mu.RLock()
	s, l := sched, lib
	mu.RUnlock()
	if s == nil || l == nil {
		return "", fmt.Errorf("音乐生成引擎未启用")
	}
	if modelID == "" {
		modelID = DefaultMusicModel
	}
	h, release, err := s.Acquire(modelID)
	if err != nil {
		return "", err
	}
	defer release()
	return l.MusicGenerate(h, reqJSON, func(kind int, data []byte) bool {
		if kind == native.KindProgress && onProgress != nil {
			var p struct {
				Stage string `json:"stage"`
				Index int    `json:"index"`
				Total int    `json:"total"`
			}
			if json.Unmarshal(data, &p) == nil {
				onProgress(p.Stage, p.Index, p.Total)
			}
		}
		return true
	})
}

// TokenCompletion 原始 token 补全：不经聊天模板，返回采样到的词表 id。
// ctx 取消时会调用原生 ht_cancel 中断当前生成。
func TokenCompletion(ctx context.Context, modelID, reqJSON string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	mu.RLock()
	s, l := sched, lib
	mu.RUnlock()
	if s == nil || l == nil {
		return "", fmt.Errorf("统一推理引擎未初始化")
	}
	if modelID == "" {
		modelID = DefaultChatModel
	}
	h, release, err := s.Acquire(modelID)
	if err != nil {
		return "", err
	}
	defer release()

	done := make(chan struct{})
	watcher := make(chan struct{})
	go func() {
		defer close(watcher)
		select {
		case <-ctx.Done():
			_ = l.Cancel(h)
		case <-done:
		}
	}()

	raw, err := l.TokenCompletion(h, reqJSON)
	// 先停掉取消监听再释放句柄，避免取消回调落在已卸载的句柄上。
	close(done)
	<-watcher
	if err != nil {
		return "", err
	}
	return raw, nil
}
