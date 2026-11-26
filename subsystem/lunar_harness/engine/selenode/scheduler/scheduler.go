// Package scheduler 负责统一引擎的模型装载槽位与轮换。
//
// 槽位约束（同一时间）：
//   - gpu_generate：整套生成模型只允许一个（LLM / VLM / 音乐 / 图像互斥）
//   - cpu_embed：嵌入模型常驻（仅 CPU）
//   - cpu_asr：ASR 模型（仅 CPU），空闲按 idle_unload_seconds 回收
//   - tts：语音合成模型
package scheduler

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"sync"
	"time"

	hconfig "LunarSubsystem/LunarHarness/engine/selenode/config"
	"LunarSubsystem/LunarHarness/engine/selenode/native"
)

// state 单个槽位的装载状态
type state struct {
	modelID  string
	handle   native.Handle
	loadedAt time.Time
	lastUsed time.Time
}

type slot struct {
	mu    sync.Mutex
	state state
}

// Scheduler 原生多模型调度器。
type Scheduler struct {
	lib      *native.Library
	imageLib *native.Library
	musicLib *native.Library
	alignLib *native.Library
	ttsLibs  map[string]*native.Library
	models   map[string]hconfig.Model

	slotsMu sync.Mutex
	slots   map[string]*slot
}

// New 创建调度器（lib 可为 nil，此时所有装载会返回明确错误）。
// ttsLibs 按 engine 名（qwen/omnivoice/gpt_sovits）索引语音原生库；
// musicLib 是 minimaxmusic.cpp（selenode_runtime_5），与图像库一样承载
// gpu_generate 槽位的模型，靠槽位锁与主推理互斥。
// alignLib 是 selenode_runtime_6，承载 cpu_align / cpu_separate 槽位的模型。
func New(f *hconfig.File, lib, imageLib, musicLib, alignLib *native.Library,
	ttsLibs map[string]*native.Library) (*Scheduler, error) {
	if f == nil {
		return nil, fmt.Errorf("模型配置为空")
	}
	models := make(map[string]hconfig.Model, len(f.Models))
	for _, m := range f.Models {
		models[m.ID] = m
	}
	return &Scheduler{
		lib:      lib,
		imageLib: imageLib,
		musicLib: musicLib,
		alignLib: alignLib,
		ttsLibs:  ttsLibs,
		models:   models,
		slots:    make(map[string]*slot),
	}, nil
}

// libFor 按模型类型选择承载它的原生库。
func (s *Scheduler) libFor(m hconfig.Model) *native.Library {
	switch m.Kind {
	case hconfig.KindImage:
		return s.imageLib
	case hconfig.KindMusic:
		// 音乐统一由 minimaxmusic.cpp（DLL5）承载。
		return s.musicLib
	case hconfig.KindTTS:
		return s.ttsLibs[m.Engine]
	case hconfig.KindAlign, hconfig.KindSeparate:
		return s.alignLib
	default:
		return s.lib
	}
}

// Models 返回全部模型配置。
func (s *Scheduler) Models() map[string]hconfig.Model { return s.models }

// Model 按 id 取配置。
func (s *Scheduler) Model(id string) (hconfig.Model, bool) {
	m, ok := s.models[id]
	return m, ok
}

func (s *Scheduler) slotFor(name string) *slot {
	s.slotsMu.Lock()
	defer s.slotsMu.Unlock()
	sl, ok := s.slots[name]
	if !ok {
		sl = &slot{}
		s.slots[name] = sl
	}
	return sl
}

// Acquire 获取指定模型的独占使用句柄；必要时加载或切换。
// 返回的 release 必须在推理结束后调用。
func (s *Scheduler) Acquire(modelID string) (native.Handle, func(), error) {
	m, ok := s.models[modelID]
	if !ok {
		return 0, nil, fmt.Errorf("模型未在 models.yaml 中定义: %s", modelID)
	}
	sl := s.slotFor(m.Slot)
	sl.mu.Lock()

	lib := s.libFor(m)
	if sl.state.modelID != modelID || sl.state.handle == 0 {
		prevKind := ""
		if sl.state.handle != 0 {
			if prev, ok := s.models[sl.state.modelID]; ok {
				prevKind = prev.Kind
			}
			prevLib := s.lib
			if prev, ok := s.models[sl.state.modelID]; ok {
				prevLib = s.libFor(prev)
			}
			if prevLib != nil {
				if err := prevLib.UnloadModel(sl.state.handle); err != nil {
					sl.mu.Unlock()
					return 0, nil, fmt.Errorf("卸载模型 %s 失败: %w", sl.state.modelID, err)
				}
			}
			sl.state = state{}
		}
		// 绘图 / 音乐模型体量大，装载前把语音槽一起腾空：TTS 占着独立的
		// tts 槽，不随 gpu_generate 切换自动释放，留着只会白占显存。
		// 仅当上一份模型是语言模型（或本就空闲）时执行，避免打断正在进行的合成。
		if (m.Kind == hconfig.KindImage || m.Kind == hconfig.KindMusic) &&
			(prevKind == "" || prevKind == hconfig.KindLLM || prevKind == hconfig.KindVLM) {
			s.unloadTTSSlotBestEffort()
		}
		if lib == nil {
			sl.mu.Unlock()
			return 0, nil, fmt.Errorf("原生推理库未加载，无法加载模型 %s", modelID)
		}
		params, err := ParamsJSON(m)
		if err != nil {
			sl.mu.Unlock()
			return 0, nil, err
		}
		h, err := lib.LoadModel(modelID, params)
		if err != nil {
			sl.mu.Unlock()
			return 0, nil, fmt.Errorf("加载模型 %s 失败: %w", modelID, err)
		}
		sl.state = state{modelID: modelID, handle: h, loadedAt: time.Now(), lastUsed: time.Now()}
	} else {
		sl.state.lastUsed = time.Now()
	}

	h := sl.state.handle
	var once sync.Once
	release := func() {
		once.Do(func() {
			sl.state.lastUsed = time.Now()
			sl.mu.Unlock()
		})
	}
	return h, release, nil
}

// Unload 卸载指定模型（若已装载）。
func (s *Scheduler) Unload(modelID string) (bool, error) {
	m, ok := s.models[modelID]
	if !ok {
		return false, fmt.Errorf("模型未定义: %s", modelID)
	}
	sl := s.slotFor(m.Slot)
	sl.mu.Lock()
	defer sl.mu.Unlock()
	if sl.state.modelID != modelID || sl.state.handle == 0 {
		return false, nil
	}
	if lib := s.libFor(m); lib != nil {
		if err := lib.UnloadModel(sl.state.handle); err != nil {
			return false, err
		}
	}
	sl.state = state{}
	return true, nil
}

// UnloadSlot 卸载指定槽位当前模型。
func (s *Scheduler) UnloadSlot(slotName string) (string, error) {
	sl := s.slotFor(slotName)
	sl.mu.Lock()
	defer sl.mu.Unlock()
	if sl.state.handle == 0 {
		return "", nil
	}
	id := sl.state.modelID
	lib := s.lib
	if m, ok := s.models[id]; ok {
		lib = s.libFor(m)
	}
	if lib != nil {
		if err := lib.UnloadModel(sl.state.handle); err != nil {
			return id, err
		}
	}
	sl.state = state{}
	return id, nil
}

// unloadTTSSlotBestEffort 在装载绘图 / 音乐模型前顺手清空语音槽。
//
// 用 TryLock 而不是 Lock：语音正在合成时不强行打断（也无法安全卸载），
// 让这次切换先继续，下一次再释放。返回被卸载的模型 id，未卸载时为空。
func (s *Scheduler) unloadTTSSlotBestEffort() string {
	sl := s.slotFor(hconfig.SlotTTS)
	if !sl.mu.TryLock() {
		return ""
	}
	defer sl.mu.Unlock()
	if sl.state.handle == 0 {
		return ""
	}
	id := sl.state.modelID
	lib := s.lib
	if m, ok := s.models[id]; ok {
		lib = s.libFor(m)
	}
	if lib != nil {
		if err := lib.UnloadModel(sl.state.handle); err != nil {
			return ""
		}
	}
	sl.state = state{}
	return id
}

// EnsureFreeVRAM 释放 GPU 生成槽（供画图等场景使用）。
func (s *Scheduler) EnsureFreeVRAM() (string, error) {
	return s.UnloadSlot(hconfig.SlotGPUGenerate)
}

// SlotStatus 单个槽位状态快照。
type SlotStatus struct {
	Slot     string `json:"slot"`
	Model    string `json:"model"`
	Loaded   bool   `json:"loaded"`
	LoadedAt string `json:"loaded_at,omitempty"`
	LastUsed string `json:"last_used,omitempty"`
}

// Status 返回全部槽位状态。
func (s *Scheduler) Status() []SlotStatus {
	names := []string{hconfig.SlotGPUGenerate, hconfig.SlotCPUEmbed, hconfig.SlotCPUASR,
		hconfig.SlotTTS, hconfig.SlotCPUAlign, hconfig.SlotCPUSeparate}
	out := make([]SlotStatus, 0, len(names))
	for _, name := range names {
		sl := s.slotFor(name)
		sl.mu.Lock()
		st := SlotStatus{Slot: name, Model: sl.state.modelID, Loaded: sl.state.handle != 0}
		if !sl.state.loadedAt.IsZero() {
			st.LoadedAt = sl.state.loadedAt.Format(time.RFC3339)
		}
		if !sl.state.lastUsed.IsZero() {
			st.LastUsed = sl.state.lastUsed.Format(time.RFC3339)
		}
		sl.mu.Unlock()
		out = append(out, st)
	}
	return out
}

// StartIdleUnloader 按各模型的 idle_unload_seconds 定期卸载空闲槽位。
func (s *Scheduler) StartIdleUnloader(stop <-chan struct{}) {
	go func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				s.unloadIdle()
			}
		}
	}()
}

func (s *Scheduler) unloadIdle() {
	for _, name := range []string{hconfig.SlotGPUGenerate, hconfig.SlotTTS,
		hconfig.SlotCPUASR, hconfig.SlotCPUAlign, hconfig.SlotCPUSeparate} {
		sl := s.slotFor(name)
		if !sl.mu.TryLock() {
			continue
		}
		id := sl.state.modelID
		if id == "" || sl.state.handle == 0 {
			sl.mu.Unlock()
			continue
		}
		m, ok := s.models[id]
		if !ok || m.IdleUnloadSeconds <= 0 || time.Since(sl.state.lastUsed) < time.Duration(m.IdleUnloadSeconds)*time.Second {
			sl.mu.Unlock()
			continue
		}
		if s.lib != nil {
			lib := s.lib
			if m, ok := s.models[id]; ok {
				lib = s.libFor(m)
			}
			if lib != nil {
				_ = lib.UnloadModel(sl.state.handle)
			}
		}
		sl.state = state{}
		sl.mu.Unlock()
	}
}

// ParamsJSON 把模型配置编码为原生层加载参数。
func ParamsJSON(m hconfig.Model) (string, error) {
	kvPrefixMB := hconfig.DefaultKVPrefixCacheMB
	if m.KVPrefixCacheMB != nil {
		kvPrefixMB = *m.KVPrefixCacheMB
	}
	normalize := true
	if m.Normalize != nil {
		normalize = *m.Normalize
	}
	p := map[string]any{
		"model_path":  m.Model,
		"mmproj_path": m.MMProj,
		"draft_path":  m.Draft,
		"ctx":         m.Ctx,
		"ngl":         m.NGL,
		"backend":     m.Backend,
		"flash_attn":  m.FlashAttn,
		"kv_k":        m.KVCache.K,
		"kv_v":        m.KVCache.V,
		"n_batch":     m.Batch.NBatch,
		"n_ubatch":    m.Batch.NUbatch,
		"threads":     m.Threads,
		"embedding":   m.Embedding,
		"pooling":     m.Pooling,
		"normalize":   normalize,

		// 采样默认值：请求里没写的字段由原生回落到这里。
		"sampling": map[string]any{
			"temperature":       m.Sampling.Temperature,
			"top_p":             m.Sampling.TopP,
			"top_k":             m.Sampling.TopK,
			"min_p":             m.Sampling.MinP,
			"repeat_penalty":    m.Sampling.RepeatPenalty,
			"presence_penalty":  m.Sampling.PresencePenalty,
			"frequency_penalty": m.Sampling.FrequencyPenalty,
		},

		"spec_draft_max":     m.SpecDraftMax,
		"kv_prefix_cache_mb": kvPrefixMB,
		// 图像生成专属
		"vae":     m.VAE,
		"clip_l":  m.ClipL,
		"t5xxl":   m.T5XXL,
		"llm":     m.LLM,
		"upscale": m.Upscale,
		"steps":   m.Steps,
		"cfg":     m.CFGScale,
		"sampler": m.Sampler,
		"vram": map[string]any{
			"max_gib":     m.VRAM.MaxGiB,
			"offload_cpu": m.VRAM.OffloadCPU,
			"vae_decode":  m.VRAM.VAEDecode,
		},
	}
	// 留空时不表态，让原生沿用默认值（mmap 默认开启、seed 默认随机）。
	if m.Mmap != nil {
		p["mmap"] = *m.Mmap
	}
	if m.Sampling.Seed > 0 {
		p["seed"] = m.Sampling.Seed
	}

	// 语音模型：原生层只接收 model_dir 下的文件名。
	if m.Kind == hconfig.KindTTS {
		p["engine"] = m.Engine
		p["model_dir"] = m.ModelDir
		p["model"] = filepath.Base(m.Model)
		if m.Codec != "" {
			p["codec"] = filepath.Base(m.Codec)
		}
		// GPT-SoVITS 的 G2P 资源目录（bert_tokenizer.json、词典等）。
		if m.Resources != "" {
			p["resources"] = m.Resources
		}
		p["voice_design"] = m.VoiceDesign
		p["use_fa"] = m.UseFA
		p["clamp_fp16"] = m.ClampFP16
	}

	// 音乐模型（minimaxmusic.cpp）：五件 GGUF 各自单独给文件名，
	// 由原生层按 model_dir 解析；装载惰性，权重在首次生成时才读入。
	if m.Kind == hconfig.KindMusic && m.Engine == hconfig.EngineMiniMaxMusic {
		p["engine"] = m.Engine
		p["model_dir"] = m.ModelDir
		p["model"] = filepath.Base(m.Model)
		p["depth"] = filepath.Base(m.Depth)
		p["cond"] = filepath.Base(m.Cond)
		p["dit"] = filepath.Base(m.Dit)
		p["vocoder"] = filepath.Base(m.Vocoder)
		p["steps"] = m.Steps
		p["duration"] = m.Duration
		p["lm_cfg"] = m.LmCfg
		p["lm_top_k"] = m.LmTopK
		p["dit_cfg"] = m.DitCfg
		p["peak_clip"] = m.PeakClip
		p["max_batch"] = m.MaxBatch
		p["use_fa"] = m.UseFA
		p["keep_loaded"] = m.KeepLoaded
	}
	// 歌词对齐 / 人声分离（selenode_runtime_6）：原生按 kind 分派，
	// 对齐只接 model_path，分离再接 accompaniment。
	if m.Kind == hconfig.KindAlign {
		p["kind"] = "align"
		p["model_path"] = m.Model
	}
	if m.Kind == hconfig.KindSeparate {
		p["kind"] = "separate"
		p["vocals"] = m.Model
		p["accompaniment"] = m.Accompaniment
	}
	b, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	return string(b), nil
}
