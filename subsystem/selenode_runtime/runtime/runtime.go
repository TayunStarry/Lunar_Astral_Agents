// Package runtime 是统一推理引擎的 Go 门面：装载原生库、持有调度器并暴露推理接口。
package runtime

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	hconfig "LunarSubsystem/SelenodeRuntime/config"
	"LunarSubsystem/SelenodeRuntime/host"
	"LunarSubsystem/SelenodeRuntime/kvcache"
	"LunarSubsystem/SelenodeRuntime/native"
	"LunarSubsystem/SelenodeRuntime/scheduler"
)

// 默认模型名（均为 models.yaml 的 mapping 用途键，不是物理模型 id）
const (
	DefaultChatModel  = hconfig.RoleDefaultReasoning
	DefaultEmbedModel = hconfig.RoleDefaultTool
	// DefaultASRModel 默认语音转写能力统一由先验路由工具承接
	DefaultASRModel   = hconfig.RoleDefaultTool
	DefaultImageModel = hconfig.RoleDefaultRender
	DefaultMusicModel = hconfig.RoleDefaultPerform
	// DefaultAlignerModel 歌词强制对齐模型（cpu_align 槽）。
	DefaultAlignerModel = hconfig.RoleDefaultAligner
	// DefaultSeparatorModel 人声分离由先验路由工具模型的同一句柄承接
	// （首次调用时从单文件的 spleeter 分区惰性装载，不再需要独立 separate 条目）。
	DefaultSeparatorModel = hconfig.RoleDefaultTool
)

var (
	mu              sync.RWMutex
	cfg             *hconfig.File
	modelConfigPath string
	lib             *native.Library
	sched           *scheduler.Scheduler
	stopCh          chan struct{}
	// lifecycleMu 串行化 Init / Shutdown：同进程重复 Init→Shutdown→Init 是
	// 实际会走到的路径（DLL 重载、后端重新探测、模型重新装载）。
	lifecycleMu sync.Mutex
	// backendSummaryJSON 启动时的后端探测结果（CUDA → CPU）。选定后端在进程内固定，
	// 这份摘要只用于界面展示；显存等实时量走 BackendInfo。
	backendSummaryJSON string
	// kvCatalog 统一 KV 快照的控制面（策略下发 + 目录对账 + 观测轮询）。
	// 它是旁路能力：目录打不开只丢可观测性，不阻止推理，原因留在 kvCatalogErr。
	kvCatalog    *kvcache.Manager
	kvCatalogErr error
	// shuttingDown 在 Shutdown 排空期间为 true，拒绝新调用进入原生库；
	// 与 inflight 的 Add 在同一把锁下变更，避免 Add 与 Wait 并发。
	shuttingDown bool
	inflight     sync.WaitGroup
)

// pinEngine 登记一次在途原生调用并返回引擎引用；引擎未就绪或正在关闭时返回 false。
//
// 调用方必须在原生调用结束后调用 leaveEngine。Shutdown 先置 shuttingDown 拒绝新调用，
// 再等 inflight 归零才释放原生库，避免在途推理踩到已卸载的引擎。
func pinEngine() (*scheduler.Scheduler, *native.Library, bool) {
	mu.RLock()
	defer mu.RUnlock()
	if shuttingDown || sched == nil || lib == nil {
		return nil, nil, false
	}
	inflight.Add(1)
	return sched, lib, true
}

// leaveEngine 结束一次由 pinEngine 登记的在途调用。
func leaveEngine() { inflight.Done() }

// BackendInfo 返回后端与设备的**实时**信息 JSON（含各设备空闲 / 总显存）。
//
// 每次调用都向原生库要一次，不回放启动快照：空闲显存随装载 / 卸载变化，
// 缓存启动值会让状态端点永远显示同一个数字，实时测量就成了摆设。
// 未启用时返回空串；原生库过旧（不支持探测）同样返回空串，调用方按「未知」展示。
func BackendInfo() string {
	_, core, ok := pinEngine()
	if !ok {
		return ""
	}
	defer leaveEngine()
	raw, err := core.BackendInfo()
	if err != nil {
		return ""
	}
	return raw
}

// BackendSummary 返回启动时探测到的后端摘要 JSON。
//
// 选定后端（cuda / cpu）在 ht_init 里探测一次后进程内固定，所以界面展示可以长期复用
// 这份值；它不含实时显存，也不该用来判断显存是否够用。
func BackendSummary() string {
	mu.RLock()
	defer mu.RUnlock()
	return backendSummaryJSON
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
	// ht_init 配置为 "{}"：媒体层的 ffmpeg 从 PATH 解析，无需外部注入。
	if err := lib2.Init("{}"); err != nil {
		lib2.Shutdown()
		return fmt.Errorf("初始化原生引擎失败: %w", err)
	}
	// 后端在 ht_init 内已按 CUDA → CPU 探测并固定；取回结果供状态端点展示。
	backendProbe := ""
	if info, infoErr := lib2.BackendInfo(); infoErr == nil {
		backendProbe = info
	}
	// 文本 / 图像 / 三套语音 / 音乐 / 对齐 / 人声分离全部在主库内，没有第二个运行时侧车。
	s, err := scheduler.New(f, lib2)
	if err != nil {
		lib2.Shutdown()
		return err
	}
	stop := make(chan struct{})
	s.StartIdleUnloader(stop)
	// 槽位状态快照后台刷新：控制台渲染与 HTTP 状态端点只读快照，
	// 无论推理是否在跑都不必去碰槽位锁。与控制台 Tick 同量级（200ms）。
	s.StartSnapshotRefresher(stop)

	configAbsPath, absErr := filepath.Abs(modelsPath)
	if absErr != nil {
		configAbsPath = modelsPath
	}
	storeTTSPolicy(f.TTS)
	resetTTSPolicyStamp()
	// KV 目录：下发策略、对账水位并开始 200ms 观测。失败不阻止启动，
	// 但错误要留给宿主记录一次，否则控制台的 KV 段会毫无理由地空着。
	catalog, catalogErr := kvcache.Start(lib2, kvcache.Options{
		Path: filepath.Join(host.LocalDir(), "database", "db", "kv_catalog.db"),
		Logf: func(format string, args ...any) { host.Warn("kvcache", format, args...) },
	})
	mu.Lock()
	cfg, modelConfigPath, lib, sched, stopCh = f, configAbsPath, lib2, s, stop
	backendSummaryJSON = backendProbe
	kvCatalog, kvCatalogErr = catalog, catalogErr
	shuttingDown = false
	mu.Unlock()
	return nil
}

// KVCatalog 返回统一 KV 快照目录（未启用时为 nil）。
func KVCatalog() *kvcache.Manager {
	mu.RLock()
	defer mu.RUnlock()
	return kvCatalog
}

// KVCatalogError 返回 KV 目录启动失败的原因（成功时为 nil）。
func KVCatalogError() error {
	mu.RLock()
	defer mu.RUnlock()
	return kvCatalogErr
}

// MediaAudioWav 用核心库媒体层把音视频来源转成 16kHz 单声道 WAV（base64）。
func MediaAudioWav(source string) (string, error) {
	_, core, ok := pinEngine()
	if !ok {
		return "", fmt.Errorf("统一引擎未就绪")
	}
	defer leaveEngine()
	return core.MediaAudioWav(source)
}

// MediaAudioWindow 取一段音轨（可来自视频容器）并转成 16kHz 单声道 WAV（base64）。
// 时间窗按毫秒传递，endMS <= startMS 表示整段。
func MediaAudioWindow(source string, startMS, endMS int64) (string, error) {
	_, core, ok := pinEngine()
	if !ok {
		return "", fmt.Errorf("统一引擎未就绪")
	}
	defer leaveEngine()
	return core.MediaAudioWindow(source, startMS, endMS)
}

// Enabled 报告统一引擎是否已就绪。
func Enabled() bool {
	mu.RLock()
	defer mu.RUnlock()
	return sched != nil
}

// Shutdown 关闭引擎。可重复调用：先拒绝新调用并停掉后台协程，等在途推理排空后再释放原生库，
// 避免释放后仍有协程 / 请求调用原生导出。
func Shutdown() {
	lifecycleMu.Lock()
	defer lifecycleMu.Unlock()

	mu.Lock()
	stop := stopCh
	schedulerRef := sched
	coreLib := lib
	catalog := kvCatalog
	shuttingDown = true
	stopCh = nil
	cfg, modelConfigPath, lib, sched = nil, "", nil, nil
	kvCatalog, kvCatalogErr = nil, nil
	backendSummaryJSON = ""
	mu.Unlock()

	if stop != nil {
		close(stop)
	}
	// 目录轮询先停：它会调原生库取水位，必须早于 Shutdown 释放引擎状态。
	if catalog != nil {
		catalog.Stop()
	}
	// 等所有在途推理结束：shuttingDown 已挡住新调用，inflight 只会减少。
	// 排空后再停后台协程，避免空闲卸载与在途推理争抢同一槽位。
	inflight.Wait()
	if schedulerRef != nil {
		schedulerRef.StopIdleUnloader()
		schedulerRef.StopSnapshotRefresher()
	}
	if coreLib != nil {
		coreLib.Shutdown()
	}
}

// Scheduler 返回调度器（未初始化时为 nil）。
func Scheduler() *scheduler.Scheduler {
	mu.RLock()
	defer mu.RUnlock()
	return sched
}

// SlotSnapshot 返回槽位状态快照（后台缓存，永不等待推理）。
//
// 控制台渲染与 HTTP 状态端点必须走这里：直接问调度器的实时状态虽然也不会阻塞，
// 但那要求「观测路径永远不碰执行锁」这条契约被每个调用方记住；读快照则是结构性保证。
func SlotSnapshot() []scheduler.SlotStatus {
	mu.RLock()
	s := sched
	mu.RUnlock()
	if s == nil {
		return nil
	}
	return s.Snapshot()
}

// ErrSlotBusy 槽位正被一次推理占用，控制指令在限时内没拿到执行权。
var ErrSlotBusy = scheduler.ErrSlotBusy

// TryLoad 限时把模型装载到所属槽位；槽位正忙时立刻返回 ErrSlotBusy。
//
// HTTP / TUI 的控制面入口用它：一次生成可能持续几分钟，控制指令不能挂在推理上。
// 模型已经在位时直接成功——「显式加载」对已装载的模型是幂等操作，
// 不该因为它正在推理就被判成失败。
func TryLoad(modelID string, wait time.Duration) error {
	s, _, ok := pinEngine()
	if !ok {
		return fmt.Errorf("统一推理引擎未初始化")
	}
	defer leaveEngine()
	if _, ok := s.Peek(modelID); ok {
		return nil
	}
	_, release, err := s.TryAcquire(modelID, wait)
	if err != nil {
		return err
	}
	release()
	return nil
}

// TryUnload 限时卸载模型；槽位正忙时立刻返回 ErrSlotBusy。
func TryUnload(modelID string, wait time.Duration) (bool, error) {
	s, _, ok := pinEngine()
	if !ok {
		return false, fmt.Errorf("统一推理引擎未初始化")
	}
	defer leaveEngine()
	return s.TryUnload(modelID, wait)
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

// Model 按 id 返回模型配置；接受 mapping 用途名与 models.id 物理模型名。
func Model(id string) (hconfig.Model, bool) {
	id = strings.TrimSpace(id)
	if id == "" {
		return hconfig.Model{}, false
	}
	return ModelKey(id)
}

// ModelKey 把调用方给的模型名解析成运行期可装载的键。
//
// 接受三类名字：用途名（default_reasoning / priori_routing 等，原样返回）、
// 被某个用途引用的物理 id（返回该用途名）、没被引用的备用模型物理 id（原样返回）。
// 调度器只认 ActiveModels 暴露的键，因此 HTTP 面必须先经这里解析再交给 Acquire。
func ModelKey(name string) (hconfig.Model, bool) {
	mu.RLock()
	defer mu.RUnlock()
	if cfg == nil {
		return hconfig.Model{}, false
	}
	name = strings.TrimSpace(name)
	if name == "" {
		name = DefaultChatModel
	}
	for _, m := range cfg.ActiveModels() {
		if m.ID == name {
			return m, true
		}
	}
	// 物理 id：映射到引用它的用途（同一权重被多个用途绑定时取书写顺序的第一个）。
	for _, m := range cfg.ActiveModels() {
		if m.Base == name {
			return m, true
		}
	}
	return hconfig.Model{}, false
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

// SpeechModel 返回指定语音引擎应使用的模型（default_voice / voice_design /
// voice_fallback 三个用途键各绑定一个物理模型）。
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
	s, l, ok := pinEngine()
	if !ok {
		return "", fmt.Errorf("语音合成引擎未启用")
	}
	defer leaveEngine()
	h, release, err := s.Acquire(modelID)
	if err != nil {
		return "", err
	}
	defer release()
	return l.SpeechSynthesize(h, reqJSON)
}

// SpeechLanguages 返回指定语音模型的语言列表。
func SpeechLanguages(modelID string) (string, error) {
	s, l, ok := pinEngine()
	if !ok {
		return "", fmt.Errorf("语音合成引擎未启用")
	}
	defer leaveEngine()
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
	s, l, ready := pinEngine()
	if !ready {
		return "", fmt.Errorf("语音合成引擎未启用")
	}
	defer leaveEngine()
	h, ok := s.Peek(modelID)
	if !ok {
		return "", fmt.Errorf("语音模型未加载")
	}
	return l.SpeechVersion(h)
}

// Prewarm 把指定模型装载到所属槽位；已加载时为空操作。
//
// 用于模型切换结束后的预热：轻量检索模型卸载后主动把主模型装回来，
// 下一次人格回合就不必在用户等待期间再付一次装载时间。
func Prewarm(modelID string) error {
	s, _, ok := pinEngine()
	if !ok {
		return fmt.Errorf("统一推理引擎未初始化")
	}
	defer leaveEngine()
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
	_, l, ok := pinEngine()
	if !ok {
		return fmt.Errorf("统一推理引擎未初始化")
	}
	defer leaveEngine()
	return l.SetKVHotAgents(ids)
}

// Chat 执行一次对话，onDelta 接收增量文本。
func Chat(modelID, reqJSON string, onDelta func(kind, text string) bool) (string, error) {
	s, l, ok := pinEngine()
	if !ok {
		return "", fmt.Errorf("统一推理引擎未初始化")
	}
	defer leaveEngine()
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

// Embedding 计算单条文本嵌入。工具模型（kind=tool）必须经唯一统一入口 PriorInvoke 调用。
func Embedding(modelID, text string) ([]float64, error) {
	if modelID == "" {
		modelID = DefaultEmbedModel
	}
	mu.RLock()
	resolvedKind := ""
	if cfg != nil {
		if m, ok := cfg.Resolve(modelID); ok {
			resolvedKind = m.Kind
		}
	}
	mu.RUnlock()
	if resolvedKind == hconfig.KindTool {
		var out struct {
			Embedding []float64 `json:"embedding"`
		}
		if err := priorInvokeDecode(context.Background(), map[string]any{
			"type":   "embed",
			"input":  map[string]any{"text": text},
			"params": map[string]any{"modality": "text"},
		}, &out); err != nil {
			return nil, err
		}
		if len(out.Embedding) == 0 {
			return nil, fmt.Errorf("先验路由 embed 返回空向量")
		}
		return out.Embedding, nil
	}
	return embedNative(modelID, text)
}

// embedNative 直接调用原生文本嵌入后端（工具模型 backend 与独立嵌入模型共用底层）。
func embedNative(modelID, text string) ([]float64, error) {
	s, l, ok := pinEngine()
	if !ok {
		return nil, fmt.Errorf("统一推理引擎未初始化")
	}
	defer leaveEngine()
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

// embedImageNativeJSON 调用 PR11 原生图像嵌入接口（ht_embed_image），返回原始 JSON。
func embedImageNativeJSON(modelID, imageDataURL string) (string, error) {
	s, l, ok := pinEngine()
	if !ok {
		return "", fmt.Errorf("统一推理引擎未初始化")
	}
	defer leaveEngine()
	if modelID == "" {
		modelID = DefaultEmbedModel
	}
	h, release, err := s.Acquire(modelID)
	if err != nil {
		return "", err
	}
	defer release()
	req, err := json.Marshal(map[string]any{"image": imageDataURL})
	if err != nil {
		return "", err
	}
	return l.EmbedImage(h, string(req))
}

// reverseConceptsNative 调用 PR11 原生逐向量反向概念接口（ht_reverse_concepts）。
func reverseConceptsNative(modelID, reqJSON string) (string, error) {
	s, l, ok := pinEngine()
	if !ok {
		return "", fmt.Errorf("统一推理引擎未初始化")
	}
	defer leaveEngine()
	if modelID == "" {
		modelID = DefaultEmbedModel
	}
	h, release, err := s.Acquire(modelID)
	if err != nil {
		return "", err
	}
	defer release()
	return l.ReverseConcepts(h, reqJSON)
}

// TokenCount 用模型分词器统计文本 token 数（用于 OpenAI usage 口径）。
func TokenCount(modelID, text string) (int, error) {
	s, l, ok := pinEngine()
	if !ok {
		return 0, fmt.Errorf("统一推理引擎未初始化")
	}
	defer leaveEngine()
	if modelID == "" {
		modelID = DefaultEmbedModel
	}
	h, release, err := s.Acquire(modelID)
	if err != nil {
		return 0, err
	}
	defer release()
	raw, err := l.Tokenize(h, text)
	if err != nil {
		return 0, err
	}
	var out struct {
		Tokens []json.RawMessage `json:"tokens"`
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return 0, fmt.Errorf("解析分词结果失败: %w", err)
	}
	return len(out.Tokens), nil
}

// TranscribeOptions OpenAI 语音转写可选项（language / prompt）。
type TranscribeOptions struct {
	Language string
	Prompt   string
}

// Transcribe 语音转写（WAV base64）。
func Transcribe(modelID, wavBase64, format string) (string, error) {
	return TranscribeWithOptions(modelID, wavBase64, format, TranscribeOptions{})
}

// defaultToolRole 返回某个工具子能力用途键：已绑定则用专属用途键，
// 否则回落到 default_tool（旧版单权重统一工具模型）。
func defaultToolRole(role string) string {
	mu.RLock()
	defer mu.RUnlock()
	if cfg != nil {
		if _, ok := cfg.Mapping[role]; ok {
			return role
		}
	}
	return hconfig.RoleDefaultTool
}

// TranscribeWithOptions 语音转写，支持语言提示与提示词。
func TranscribeWithOptions(modelID, wavBase64, format string, opts TranscribeOptions) (string, error) {
	s, l, ok := pinEngine()
	if !ok {
		return "", fmt.Errorf("统一推理引擎未初始化")
	}
	defer leaveEngine()
	if modelID == "" {
		modelID = defaultToolRole(hconfig.RoleDefaultToolASR)
	}
	// 先验路由工具（kind=tool）用同一 CPU 句柄的音频投影转写；它不是原生
	// ASR 句柄，不能直接送 ht_transcribe。拆分的独立 ASR 成员（tool_role=asr）
	// 则直接走原生转写。
	mu.RLock()
	resolvedKind := ""
	resolvedToolRole := ""
	if cfg != nil {
		if m, ok := cfg.Resolve(modelID); ok {
			resolvedKind = m.Kind
			resolvedToolRole = m.ToolRole
		}
	}
	mu.RUnlock()
	if resolvedKind == hconfig.KindTool && resolvedToolRole != hconfig.ToolRoleASR {
		var out struct {
			Text string `json:"text"`
		}
		params := map[string]any{}
		if lang := strings.TrimSpace(opts.Language); lang != "" {
			params["language"] = lang
		}
		if prompt := strings.TrimSpace(opts.Prompt); prompt != "" {
			params["prompt"] = prompt
		}
		reqPayload := map[string]any{
			"type": "asr",
			"input": map[string]any{
				"audio_base64": wavBase64,
				"audio_format": format,
			},
		}
		if len(params) > 0 {
			reqPayload["params"] = params
		}
		if err := priorInvokeDecode(context.Background(), reqPayload, &out); err != nil {
			return "", err
		}
		return strings.TrimSpace(out.Text), nil
	}
	h, release, err := s.Acquire(modelID)
	if err != nil {
		return "", err
	}
	defer release()
	req, err := json.Marshal(map[string]any{
		"audio":    wavBase64,
		"format":   format,
		"language": strings.TrimSpace(opts.Language),
		"prompt":   strings.TrimSpace(opts.Prompt),
	})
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

// SeparateEnabled 报告人声分离能力是否可用。
func SeparateEnabled() bool {
	mu.RLock()
	defer mu.RUnlock()
	return lib != nil && lib.SupportsSeparate()
}

// Align 执行歌词强制对齐；reqJSON 见原生 ht_align 的请求格式。
func Align(modelID, reqJSON string) (string, error) {
	s, l, ok := pinEngine()
	if !ok {
		return "", fmt.Errorf("歌词对齐引擎未启用")
	}
	defer leaveEngine()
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
// 工具模型（kind=tool）统一经 PriorInvoke type=spleeter 提取人声，再按原协议返回
// 16kHz 单声道 PCM16 样本；独立 spleeter 模型直接调用原生分离后端。
func Separate(modelID, reqJSON string) (string, error) {
	if modelID == "" {
		modelID = defaultToolRole(hconfig.RoleDefaultToolSpleeter)
	}
	mu.RLock()
	resolvedKind := ""
	resolvedToolRole := ""
	if cfg != nil {
		if m, ok := cfg.Resolve(modelID); ok {
			resolvedKind = m.Kind
			resolvedToolRole = m.ToolRole
		}
	}
	mu.RUnlock()
	if resolvedKind == hconfig.KindTool && resolvedToolRole != hconfig.ToolRoleSeparate {
		var req struct {
			AudioPath string `json:"audio_path"`
		}
		if err := json.Unmarshal([]byte(reqJSON), &req); err != nil || strings.TrimSpace(req.AudioPath) == "" {
			return "", fmt.Errorf("人声分离缺少 audio_path")
		}
		var out struct {
			VocalsPath string `json:"vocals_path"`
		}
		if err := priorInvokeDecode(context.Background(), map[string]any{
			"type":   "spleeter",
			"input":  map[string]any{"wav_path": req.AudioPath},
			"params": map[string]any{"stems": "vocals"},
		}, &out); err != nil {
			return "", err
		}
		if strings.TrimSpace(out.VocalsPath) == "" {
			return "", fmt.Errorf("人声提取未返回 vocals_path")
		}
		return vocalsWAVToLegacyJSON(out.VocalsPath)
	}
	return separateNative(modelID, reqJSON)
}

// vocalsWAVToLegacyJSON 读取 16kHz 单声道 PCM16 人声 WAV，并编码为宿主既有
// {sample_rate,n_samples,samples_b64} 响应（samples_b64 为小端 float32）。
func vocalsWAVToLegacyJSON(wavPath string) (string, error) {
	raw, err := os.ReadFile(wavPath)
	if err != nil {
		return "", fmt.Errorf("读取人声 WAV 失败: %w", err)
	}
	if len(raw) < 44 || string(raw[0:4]) != "RIFF" || string(raw[8:12]) != "WAVE" {
		return "", fmt.Errorf("人声文件不是有效 WAV")
	}
	sampleRate, channels, bits := 0, 0, 0
	var pcm []byte
	for offset := 12; offset+8 <= len(raw); {
		id := string(raw[offset : offset+4])
		size := int(binary.LittleEndian.Uint32(raw[offset+4 : offset+8]))
		body := offset + 8
		end := body + size
		if size < 0 || end > len(raw) {
			end = len(raw)
		}
		switch id {
		case "fmt ":
			if end-body >= 16 {
				channels = int(binary.LittleEndian.Uint16(raw[body+2 : body+4]))
				sampleRate = int(binary.LittleEndian.Uint32(raw[body+4 : body+8]))
				bits = int(binary.LittleEndian.Uint16(raw[body+14 : body+16]))
			}
		case "data":
			pcm = raw[body:end]
		}
		if size%2 == 1 {
			size++
		}
		offset = body + size
	}
	if sampleRate != 16000 || channels != 1 || bits != 16 || len(pcm)%2 != 0 {
		return "", fmt.Errorf("人声 WAV 格式异常: rate=%d channels=%d bits=%d", sampleRate, channels, bits)
	}
	n := len(pcm) / 2
	samples := make([]byte, n*4)
	for i := 0; i < n; i++ {
		v := int16(binary.LittleEndian.Uint16(pcm[i*2 : i*2+2]))
		binary.LittleEndian.PutUint32(samples[i*4:], math.Float32bits(float32(v)/32768.0))
	}
	_ = os.Remove(wavPath)
	body, err := json.Marshal(map[string]any{
		"sample_rate": 16000,
		"n_samples":   n,
		"samples_b64": base64.StdEncoding.EncodeToString(samples),
	})
	if err != nil {
		return "", err
	}
	return string(body), nil
}

// separateNative 直接调用原生人声分离后端。
func separateNative(modelID, reqJSON string) (string, error) {
	s, l, ok := pinEngine()
	if !ok {
		return "", fmt.Errorf("人声分离引擎未启用")
	}
	defer leaveEngine()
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
	s, l, ok := pinEngine()
	if !ok {
		return "", fmt.Errorf("图像生成引擎未启用")
	}
	defer leaveEngine()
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
	s, l, ok := pinEngine()
	if !ok {
		return "", fmt.Errorf("图像生成引擎未启用")
	}
	defer leaveEngine()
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
	s, l, ok := pinEngine()
	if !ok {
		return "", fmt.Errorf("音乐生成引擎未启用")
	}
	defer leaveEngine()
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
	s, l, ok := pinEngine()
	if !ok {
		return "", fmt.Errorf("统一推理引擎未初始化")
	}
	defer leaveEngine()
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
