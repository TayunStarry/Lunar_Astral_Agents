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
	"strings"
	"sync"
	"time"

	hconfig "LunarSubsystem/SelenodeRuntime/config"
	"LunarSubsystem/SelenodeRuntime/host"
	"LunarSubsystem/SelenodeRuntime/native"
)

// schedulerModule 日志模块名（控制台按模块过滤）。
const schedulerModule = "SelenodeScheduler"

// 显存观测与等待参数（装载前后使用）。
const (
	// vramStableMiB 两次采样间空闲显存增长不超过该值即认为释放完成。
	vramStableMiB = 32
	// vramWaitStep / vramWaitMax 等待显存归还的轮询间隔与上限。
	vramWaitStep = 100 * time.Millisecond
	vramWaitMax  = 3 * time.Second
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
	lib    *native.Library
	models map[string]hconfig.Model

	slotsMu sync.Mutex
	slots   map[string]*slot
	// idleDone 在空闲卸载协程退出后关闭；Shutdown 先关 stop 再等它，
	// 避免释放原生库后协程还在调用 UnloadModel。
	idleDone chan struct{}
}

// New 创建调度器（lib 可为 nil，此时所有装载会返回明确错误）。
// 全部推理能力（文本 / 图像 / 语音 / 音乐 / 对齐 / 人声分离）都在 lib。
func New(f *hconfig.File, lib *native.Library) (*Scheduler, error) {
	if f == nil {
		return nil, fmt.Errorf("模型配置为空")
	}
	// 只装载「用途」条目（mapping 解析后的生效配置）与未被引用的备用模型：
	// 同一份权重经不同用途绑定不会出现两条装载键，避免重复装载。
	active := f.ActiveModels()
	models := make(map[string]hconfig.Model, len(active))
	for _, m := range active {
		models[m.ID] = m
	}
	return &Scheduler{
		lib:    lib,
		models: models,
		slots:  make(map[string]*slot),
	}, nil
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

	lib := s.lib
	if sl.state.modelID != modelID || sl.state.handle == 0 {
		if sl.state.handle != 0 {
			if lib != nil {
				if err := lib.UnloadModel(sl.state.handle); err != nil {
					sl.mu.Unlock()
					return 0, nil, fmt.Errorf("卸载模型 %s 失败: %w", sl.state.modelID, err)
				}
			}
			sl.state = state{}
		}
		// 切换模型前把显存真正腾空：语音槽（TTS）走独立槽位，不随
		// gpu_generate 切换自动释放，留着会白占显存；卸完再等显存归还驱动。
		// 显存没还回来就装载，放不下的层会被 WDDM 搬到共享内存，推理速度掉数倍。
		if m.Slot == hconfig.SlotGPUGenerate && strings.TrimSpace(m.Backend) != "cpu" {
			s.unloadTTSSlotBestEffort()
			s.waitVRAMRelease("装载 " + modelID)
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
		if m.Slot == hconfig.SlotGPUGenerate && strings.TrimSpace(m.Backend) != "cpu" {
			s.reportVRAM(modelID)
		}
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

// gpuFreeMiB 读取当前 GPU 设备的空闲/总显存（MiB）；查询不可用时返回 -1。
//
// 数字来自后端设备探测（CUDA 走 cudaMemGetInfo），是驱动侧的实时值，
// 用来判断上一位模型是否真的把显存还回去了。
func (s *Scheduler) gpuFreeMiB() (int, int) {
	if s.lib == nil {
		return -1, 0
	}
	raw, err := s.lib.BackendInfo()
	if err != nil || raw == "" {
		return -1, 0
	}
	type device struct {
		Free  int `json:"memory_free_mib"`
		Total int `json:"memory_total_mib"`
	}
	var info struct {
		CUDA struct {
			Devices []device `json:"devices"`
		} `json:"cuda"`
	}
	if err := json.Unmarshal([]byte(raw), &info); err != nil {
		return -1, 0
	}
	devices := info.CUDA.Devices
	free, total := 0, 0
	for _, d := range devices {
		free += d.Free
		total += d.Total
	}
	if total <= 0 {
		return -1, 0
	}
	return free, total
}

// waitVRAMRelease 等上一位模型的显存真正归还驱动后再装载。
//
// 卸载本身是同步释放，但驱动回收与 DLL 侧收尾可能滞后；显存没还回来就装载，
// 放不下的层会被搬到共享内存，推理速度掉数倍，比多等这一会儿贵得多。
func (s *Scheduler) waitVRAMRelease(reason string) {
	prev := -1
	deadline := time.Now().Add(vramWaitMax)
	for {
		free, total := s.gpuFreeMiB()
		if free < 0 {
			return // 查询不可用（CPU 后端或旧原生库）：不做额外等待
		}
		if prev >= 0 && free <= prev+vramStableMiB {
			host.Info(schedulerModule, "显存已释放，空闲 %d/%d MiB（%s）", free, total, reason)
			return
		}
		if time.Now().After(deadline) {
			host.Warn(schedulerModule, "等待显存释放超时，空闲 %d/%d MiB（%s）", free, total, reason)
			return
		}
		prev = free
		time.Sleep(vramWaitStep)
	}
}

// reportVRAM 记录装载后的显存余量，便于事后对照日志排查换出/换入。
func (s *Scheduler) reportVRAM(modelID string) {
	free, total := s.gpuFreeMiB()
	if free < 0 {
		return
	}
	host.Info(schedulerModule, "已装载 %s，空闲显存 %d/%d MiB", modelID, free, total)
}

// Peek 返回已加载模型的句柄；未加载时返回 false，不会触发装载。
//
// 供状态查询这类零副作用的观测使用：查询在位模型不能把闲置卸载的模型
// 重新拉回显存（否则状态轮询会让闲置卸载形同虚设）。
func (s *Scheduler) Peek(modelID string) (native.Handle, bool) {
	m, ok := s.models[modelID]
	if !ok {
		return 0, false
	}
	sl := s.slotFor(m.Slot)
	sl.mu.Lock()
	defer sl.mu.Unlock()
	if sl.state.modelID != modelID || sl.state.handle == 0 {
		return 0, false
	}
	return sl.state.handle, true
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
	if lib := s.lib; lib != nil {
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
	s.idleDone = make(chan struct{})
	go func() {
		defer close(s.idleDone)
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

// StopIdleUnloader 等待空闲卸载协程退出。调用方必须先关闭传给
// StartIdleUnloader 的 stop 通道，再调用本方法，最后才能释放原生库。
func (s *Scheduler) StopIdleUnloader() {
	if s.idleDone != nil {
		<-s.idleDone
		s.idleDone = nil
	}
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
			if _, ok := s.models[id]; ok {
				lib = s.lib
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
	opOffload := -1
	if m.OpOffload != nil {
		opOffload = *m.OpOffload
	}
	p := map[string]any{
		"model_path":     m.Model,
		"mmproj_path":    m.MMProj,
		"draft_path":     m.Draft,
		"ctx":            m.Ctx,
		"ngl":            m.NGL,
		"n_cpu_moe":      m.NCPUMoE,
		"expert_profile": m.ExpertProfile,
		"engram_path":    m.EngramPath,
		"experts_path":   m.ExpertsPath,
		"mtp_path":       m.MTPPath,
		"expert_cache":   m.ExpertCache,
		"expert_vram_mb": m.ExpertVRAMMB,
		"backend":        m.Backend,
		"flash_attn":     m.FlashAttn,
		"kv_k":           m.KVCache.K,
		"kv_v":           m.KVCache.V,
		"n_batch":        m.Batch.NBatch,
		"n_ubatch":       m.Batch.NUbatch,
		"threads":        m.Threads,
		"embedding":      m.Embedding,
		"pooling":        m.Pooling,
		"normalize":      normalize,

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
		// 普通权重无页缓存装载；PLE 大表仍单独映射并预取。
		"no_page_cache": m.NoPageCache,
		"op_offload":    opOffload,
		// 跨调用保留快照的子智能体白名单；空列表表示只有人格快照跨轮保留。
		// 名单按调用频次自动维护（装配层每跨百次调用重排一次），没有运行时名单时
		// 才回落到 yaml 里的静态名单。
		"kv_cache_hot_agents": hconfig.EffectiveKVCacheHotAgents(m.KVCacheHotAgents, m.KVCacheHotAgentsTopK),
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
	// 原生侧按 kind 分派到主库内的能力分支。
	switch m.Kind {
	case hconfig.KindImage:
		p["kind"] = "image"
	case hconfig.KindTTS:
		p["kind"] = "tts"
	case hconfig.KindMusic:
		p["kind"] = "music"
	case hconfig.KindAlign:
		p["kind"] = "align"
	case hconfig.KindSeparate:
		p["kind"] = "separate"
	default:
		p["kind"] = "text"
	}
	// 留空时不表态，让原生沿用默认值（seed 默认随机）。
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
	// qwen4exp 通道（qwen4 的唯一实现）：引擎编在主库里，原生侧只保留模板与分词，
	// 权重产物路径与开关原样下发。
	if m.Pack != "" {
		p["pack"] = m.Pack
		p["ple"] = m.PLE
		p["engram_placement"] = m.EngramPlacement
		p["engram_row_cache"] = m.EngramRowCache
		p["expert_cache_mode"] = m.ExpertCacheMode
		p["prefill_mode"] = m.PrefillMode
		p["spec_window"] = m.SpecWindow
		p["kv_snapshot_dir"] = m.KvSnapshotDir
		p["kv_snapshot_total_mb"] = m.KvSnapshotTotalMB
	}

	// 歌词对齐 / 人声分离（主库 selenode_runtime.dll）：原生按 kind 分派，
	// 两者都只接一份权重（分离的两个 stem 在同一个 GGUF 里）。
	if m.Kind == hconfig.KindAlign {
		p["kind"] = "align"
		p["model_path"] = m.Model
	}
	if m.Kind == hconfig.KindSeparate {
		p["kind"] = "separate"
		p["model_path"] = m.Model
	}
	b, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	return string(b), nil
}
