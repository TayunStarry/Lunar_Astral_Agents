// Package runtime 是统一推理引擎的 Go 门面：装载原生库、持有调度器并暴露推理接口。
package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	hconfig "LunarSubsystem/LunarHarness/engine/holistic/config"
	"LunarSubsystem/LunarHarness/engine/holistic/native"
	"LunarSubsystem/LunarHarness/engine/holistic/scheduler"
)

// 默认模型名（与 models.yaml 的 id 一致）
const (
	DefaultChatModel  = "primary_reasoning"
	DefaultEmbedModel = "text_embedding"
	DefaultASRModel   = "audio_transcriber"
	DefaultImageModel = "image_generation"
)

var (
	mu       sync.RWMutex
	cfg      *hconfig.File
	lib      *native.Library
	imageLib *native.Library
	ttsLibs  map[string]*native.Library
	sched    *scheduler.Scheduler
	stopCh   chan struct{}
)

// Init 加载 models.yaml 与原生库，并启动空闲卸载。
func Init(modelsPath, dllPath string) error {
	f, err := hconfig.Load(modelsPath)
	if err != nil {
		return err
	}
	lib2, err := native.Load(dllPath)
	if err != nil {
		return err
	}
	if err := lib2.Init("{}"); err != nil {
		lib2.Shutdown()
		return fmt.Errorf("初始化原生引擎失败: %w", err)
	}
	// 图像库为可选组件：存在则加载，缺失时图像模型不可用但不影响其余能力。
	var imgLib *native.Library
	imageDLL := filepath.Join(filepath.Dir(dllPath), "holistic_thinking_2.dll")
	if _, statErr := os.Stat(imageDLL); statErr == nil {
		if l, loadErr := native.LoadSecondary(imageDLL); loadErr == nil {
			if l.Init("{}") == nil {
				imgLib = l
			} else {
				l.Shutdown()
			}
		}
	}
	// 语音库同为可选组件：DLL3 = Qwen3-TTS，DLL4 = OmniVoice。
	tts := make(map[string]*native.Library, 2)
	for engine, name := range map[string]string{
		"qwen":      "holistic_thinking_3.dll",
		"omnivoice": "holistic_thinking_4.dll",
	} {
		p := filepath.Join(filepath.Dir(dllPath), name)
		if _, statErr := os.Stat(p); statErr != nil {
			continue
		}
		l, loadErr := native.LoadSecondary(p)
		if loadErr != nil {
			continue
		}
		if l.Init("{}") == nil && l.SupportsSpeech() {
			tts[engine] = l
		} else {
			l.Shutdown()
		}
	}
	s, err := scheduler.New(f, lib2, imgLib, tts)
	if err != nil {
		lib2.Shutdown()
		if imgLib != nil {
			imgLib.Shutdown()
		}
		for _, l := range tts {
			l.Shutdown()
		}
		return err
	}
	stop := make(chan struct{})
	s.StartIdleUnloader(stop)

	mu.Lock()
	cfg, lib, imageLib, ttsLibs, sched, stopCh = f, lib2, imgLib, tts, s, stop
	mu.Unlock()
	return nil
}

// Enabled 报告统一引擎是否已就绪。
func Enabled() bool {
	mu.RLock()
	defer mu.RUnlock()
	return sched != nil
}

// Shutdown 关闭引擎。
func Shutdown() {
	mu.Lock()
	defer mu.Unlock()
	if stopCh != nil {
		close(stopCh)
		stopCh = nil
	}
	if lib != nil {
		lib.Shutdown()
	}
	if imageLib != nil {
		imageLib.Shutdown()
	}
	for _, l := range ttsLibs {
		l.Shutdown()
	}
	cfg, lib, imageLib, ttsLibs, sched = nil, nil, nil, nil, nil
}

// Scheduler 返回调度器（未初始化时为 nil）。
func Scheduler() *scheduler.Scheduler {
	mu.RLock()
	defer mu.RUnlock()
	return sched
}

// Models 返回配置中的全部模型。
func Models() map[string]hconfig.Model {
	mu.RLock()
	defer mu.RUnlock()
	if cfg == nil {
		return nil
	}
	out := make(map[string]hconfig.Model, len(cfg.Models))
	for _, m := range cfg.Models {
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

// SpeechEnabled 报告指定引擎的语音原生库是否可用。
func SpeechEnabled(engine string) bool {
	mu.RLock()
	defer mu.RUnlock()
	return ttsLibs[engine] != nil
}

// SpeechSynthesize 执行一次语音合成；返回原生 JSON（含 base64 PCM）。
func SpeechSynthesize(modelID, reqJSON string) (string, error) {
	mu.RLock()
	s, l := sched, lib
	if m, ok := lookupModelLocked(modelID); ok && m.Kind == hconfig.KindTTS {
		l = ttsLibs[m.Engine]
	}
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
	if m, ok := lookupModelLocked(modelID); ok && m.Kind == hconfig.KindTTS {
		l = ttsLibs[m.Engine]
	}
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
func SpeechVersion(modelID string) (string, error) {
	mu.RLock()
	s, l := sched, lib
	if m, ok := lookupModelLocked(modelID); ok && m.Kind == hconfig.KindTTS {
		l = ttsLibs[m.Engine]
	}
	mu.RUnlock()
	if s == nil || l == nil {
		return "", fmt.Errorf("语音合成引擎未启用")
	}
	h, release, err := s.Acquire(modelID)
	if err != nil {
		return "", err
	}
	defer release()
	return l.SpeechVersion(h)
}

// lookupModelLocked 在已持有读锁时查找模型（helper）。
func lookupModelLocked(id string) (hconfig.Model, bool) {
	if cfg == nil {
		return hconfig.Model{}, false
	}
	return cfg.Find(id)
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
	return imageLib != nil
}

// GenerateImage 执行一次图像生成；onProgress 接收进度事件。
func GenerateImage(modelID, reqJSON string, onProgress func(step, total int)) (string, error) {
	mu.RLock()
	s, l := sched, imageLib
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
	s, l := sched, imageLib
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

// Tokenize 返回文本的 token id 列表。
func Tokenize(modelID, text string) ([]int, error) {
	mu.RLock()
	s, l := sched, lib
	mu.RUnlock()
	if s == nil || l == nil {
		return nil, fmt.Errorf("统一推理引擎未初始化")
	}
	if modelID == "" {
		modelID = DefaultChatModel
	}
	h, release, err := s.Acquire(modelID)
	if err != nil {
		return nil, err
	}
	defer release()
	raw, err := l.Tokenize(h, text)
	if err != nil {
		return nil, err
	}
	var out struct {
		Tokens []int `json:"tokens"`
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, fmt.Errorf("解析分词结果失败: %w", err)
	}
	return out.Tokens, nil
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
