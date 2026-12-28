// Package native 通过 C ABI 动态加载 Selenode 原生推理库。
package native

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// LOAD_WITH_ALTERED_SEARCH_PATH：让 DLL 的同目录依赖自动被解析。
const loadWithAlteredSearchPath = 0x0008

// 回调 kind
const (
	KindToken    = 0
	KindThink    = 1
	KindProgress = 2
	KindAudio    = 3
	KindDone     = 5
)

// 返回码
const (
	OK             = 0
	ErrArg         = 1
	ErrNotLoaded   = 2
	ErrBusy        = 3
	ErrCanceled    = 4
	ErrBackend     = 5
	ErrFatal       = 6
	ErrUnsupported = 7
	ErrIO          = 8
)

// Handle 原生模型句柄。
type Handle uintptr

// EventFunc 接收原生回调事件；返回 false 表示请求取消。
type EventFunc func(kind int, data []byte) bool

// Library 一个已加载的原生库。
//
// 导出函数以模块内地址保存，不持有额外的 LazyDLL：LazyProc 在首次调用时会再
// LoadLibrary 一次，那份额外的模块引用会让 FreeLibrary 失效，DLL 的静态状态与
// 显存池就无法随 Shutdown 复位（同进程二次 Init 会继承上一轮的状态）。
type Library struct {
	mu  sync.Mutex
	dll windows.Handle

	abiVersion       uintptr
	init             uintptr
	shutdown         uintptr
	setLogCB         uintptr
	loadModel        uintptr
	unloadModel      uintptr
	cancel           uintptr
	status           uintptr
	lastError        uintptr
	freeString       uintptr
	backendInfo      uintptr
	chat             uintptr
	embedding        uintptr
	embedImage       uintptr
	reverseConcepts  uintptr
	transcribe       uintptr
	tokenComplete    uintptr
	imageGen         uintptr
	imageUpscale     uintptr
	musicGen         uintptr
	speechSynth      uintptr
	speechLangs      uintptr
	speechVersion    uintptr
	align            uintptr
	separate         uintptr
	setKvHot         uintptr
	kvStats          uintptr
	kvInventory      uintptr
	kvPolicyGet      uintptr
	kvPolicySet      uintptr
	mediaAudio       uintptr
	mediaAudioWindow uintptr
	mediaProbe       uintptr
	tokenize         uintptr

	cbMu  sync.Map // uint32 -> EventFunc
	cbSeq atomic.Uint32
	cbPtr uintptr
}

var (
	// moduleCache 每个库文件进程内只装载一次。
	//
	// 共享内核的静态初始化（后端注册表、std::set_terminate 的一次性断言）不能在
	// 同一进程里重跑：卸载内核后再装载会命中 `prev != sn_uncaught_exception`
	// 断言并 abort。因此模块句柄常驻进程，引擎的 Init/Shutdown 只负责模型与寄存器状态。
	moduleMu    sync.Mutex
	moduleCache = map[string]windows.Handle{}
)

// loadModule 取库文件的进程级句柄（首次调用真实装载）。
func loadModule(abs string) (windows.Handle, error) {
	moduleMu.Lock()
	defer moduleMu.Unlock()
	if h, ok := moduleCache[abs]; ok && h != 0 {
		return h, nil
	}
	h, err := windows.LoadLibraryEx(abs, 0, loadWithAlteredSearchPath)
	if err != nil {
		return 0, err
	}
	moduleCache[abs] = h
	return h, nil
}

// Load 从 dllPath 加载原生库并解析导出函数。
func Load(dllPath string) (*Library, error) {
	return load(dllPath)
}

func load(dllPath string) (*Library, error) {
	if _, err := os.Stat(dllPath); err != nil {
		return nil, fmt.Errorf("原生推理库缺失: %s", dllPath)
	}
	abs, err := filepath.Abs(dllPath)
	if err != nil {
		return nil, fmt.Errorf("解析原生推理库路径失败: %w", err)
	}
	dll, err := loadModule(abs)
	if err != nil {
		return nil, fmt.Errorf("加载 %s 失败: %w", abs, err)
	}
	lib := &Library{dll: dll}
	if err := lib.bind(); err != nil {
		return nil, err
	}
	ver, _, _ := syscall.SyscallN(lib.abiVersion)
	if int(ver) != 1 {
		return nil, fmt.Errorf("原生推理库 ABI 版本不匹配: %d", ver)
	}
	// 全局唯一 trampoline：ctx_id 走第一个参数，避免每次请求新建 thunk。
	lib.cbPtr = windows.NewCallback(func(ctxID uintptr, kind uintptr, data uintptr, length uintptr, _ uintptr, _ uintptr) uintptr {
		fnAny, ok := lib.cbMu.Load(uint32(ctxID))
		if !ok {
			return 1
		}
		var payload []byte
		if data != 0 && length > 0 {
			payload = unsafe.Slice((*byte)(unsafe.Pointer(data)), int(length))
		}
		if fnAny.(EventFunc)(int(kind), payload) {
			return 0
		}
		return 1
	})
	return lib, nil
}

func (l *Library) bind() error {
	// 必需导出：任一 DLL（核心或图像）都必须具备。
	required := []struct {
		name string
		dst  *uintptr
	}{
		{"ht_abi_version", &l.abiVersion},
		{"ht_init", &l.init},
		{"ht_shutdown", &l.shutdown},
		{"ht_set_log_callback", &l.setLogCB},
		{"ht_load_model", &l.loadModel},
		{"ht_unload_model", &l.unloadModel},
		{"ht_cancel", &l.cancel},
		{"ht_status", &l.status},
		{"ht_last_error", &l.lastError},
		{"ht_free_string", &l.freeString},
	}
	for _, d := range required {
		addr, err := windows.GetProcAddress(l.dll, d.name)
		if err != nil || addr == 0 {
			return fmt.Errorf("解析导出函数 %s 失败: %w", d.name, err)
		}
		*d.dst = addr
	}
	// 可选导出：按 DLL 能力解析，缺失时保持 0。
	optional := []struct {
		name string
		dst  *uintptr
	}{
		{"ht_chat", &l.chat},
		{"ht_embedding", &l.embedding},
		{"ht_embed_image", &l.embedImage},
		{"ht_reverse_concepts", &l.reverseConcepts},
		{"ht_transcribe", &l.transcribe},
		{"ht_token_completion", &l.tokenComplete},
		{"ht_image_generate", &l.imageGen},
		{"ht_image_upscale", &l.imageUpscale},
		{"ht_music_generate", &l.musicGen},
		{"ht_speech_synthesize", &l.speechSynth},
		{"ht_speech_languages", &l.speechLangs},
		{"ht_speech_version", &l.speechVersion},
		{"ht_align", &l.align},
		{"ht_separate", &l.separate},
		{"ht_set_kv_hot_agents", &l.setKvHot},
		{"ht_kv_stats", &l.kvStats},
		{"ht_kv_inventory", &l.kvInventory},
		{"ht_kv_policy_get", &l.kvPolicyGet},
		{"ht_kv_policy_set", &l.kvPolicySet},
		{"ht_backend_info", &l.backendInfo},
		{"ht_media_audio_wav", &l.mediaAudio},
		{"ht_media_audio_window", &l.mediaAudioWindow},
		{"ht_media_probe", &l.mediaProbe},
		{"ht_tokenize", &l.tokenize},
	}
	for _, d := range optional {
		if addr, err := windows.GetProcAddress(l.dll, d.name); err == nil {
			*d.dst = addr
		}
	}
	return nil
}

// SupportsImage 报告该库是否提供图像生成能力。
func (l *Library) SupportsImage() bool { return l.imageGen != 0 }

// SupportsSpeech 报告该库是否提供语音合成能力。
func (l *Library) SupportsSpeech() bool { return l.speechSynth != 0 }

// SupportsMusic 报告该库是否提供音乐生成能力。
func (l *Library) SupportsMusic() bool { return l.musicGen != 0 }

// SupportsAlign 报告该库是否提供歌词强制对齐能力。
func (l *Library) SupportsAlign() bool { return l.align != 0 }

// SetKVHotAgents 推送进程级热点智能体名单（跨调用保留 KV 快照的子智能体）。
// 名单与每个模型参数里的 kv_cache_hot_agents 取并集，运行时立即生效。
func (l *Library) SetKVHotAgents(ids []string) error {
	if l.setKvHot == 0 {
		return fmt.Errorf("当前原生库不支持热点名单推送")
	}
	if ids == nil {
		ids = []string{}
	}
	payload, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	cp, err := windows.BytePtrFromString(string(payload))
	if err != nil {
		return err
	}
	rc, _, _ := syscall.SyscallN(l.setKvHot, uintptr(unsafe.Pointer(cp)))
	return l.check(rc)
}

// SupportsSeparate 报告该库是否提供人声分离能力。
func (l *Library) SupportsSeparate() bool { return l.separate != 0 }

// SupportsKVStore 报告该库是否提供并入统一快照观测与控制（kvstore）。
func (l *Library) SupportsKVStore() bool { return l.kvStats != 0 && l.kvInventory != 0 }

// KVStats 返回进程级 KV 复用结局计数与全部快照表的合计水位。
func (l *Library) KVStats() (string, error) {
	if l.kvStats == 0 {
		return "", fmt.Errorf("当前原生库不支持 KV 观测")
	}
	rc, out := l.callOut(l.kvStats)
	if rc != OK {
		return "", l.err(rc)
	}
	return l.takeString(out), nil
}

// KVInventory 返回逐模型（按指纹）的快照表水位清单，供宿主启动对账。
func (l *Library) KVInventory() (string, error) {
	if l.kvInventory == 0 {
		return "", fmt.Errorf("当前原生库不支持 KV 水位清单")
	}
	rc, out := l.callOut(l.kvInventory)
	if rc != OK {
		return "", l.err(rc)
	}
	return l.takeString(out), nil
}

// KVPolicy 返回当前生效的 KV 快照策略 JSON。
func (l *Library) KVPolicy() (string, error) {
	if l.kvPolicyGet == 0 {
		return "", fmt.Errorf("当前原生库不支持 KV 策略读取")
	}
	rc, out := l.callOut(l.kvPolicyGet)
	if rc != OK {
		return "", l.err(rc)
	}
	return l.takeString(out), nil
}

// SetKVPolicy 下发 KV 快照策略 JSON；非法策略返回错误且不改动现策略。
func (l *Library) SetKVPolicy(policyJSON string) error {
	if l.kvPolicySet == 0 {
		return fmt.Errorf("当前原生库不支持 KV 策略下发")
	}
	cp, err := windows.BytePtrFromString(policyJSON)
	if err != nil {
		return err
	}
	rc, _, _ := syscall.SyscallN(l.kvPolicySet, uintptr(unsafe.Pointer(cp)))
	return l.check(rc)
}

// Init 传入引擎配置 JSON（当前为 "{}"）。
func (l *Library) Init(cfgJSON string) error {
	cfg, err := windows.BytePtrFromString(cfgJSON)
	if err != nil {
		return err
	}
	rc, _, _ := syscall.SyscallN(l.init, uintptr(unsafe.Pointer(cfg)))
	return l.check(rc)
}

// Shutdown 关闭引擎并释放 Go 侧句柄。
//
// 模块本身常驻进程（见 moduleCache）：共享内核的静态初始化不允许在进程内重跑。
// 引擎状态由原生 ht_shutdown 清空，随后的 Init 从冷状态开始。
func (l *Library) Shutdown() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.dll != 0 && l.shutdown != 0 {
		syscall.SyscallN(l.shutdown)
		l.dll = 0
	}
}

// LoadModel 加载模型，paramsJSON 见 native.ModelParams。
func (l *Library) LoadModel(id, paramsJSON string) (Handle, error) {
	cid, err := windows.BytePtrFromString(id)
	if err != nil {
		return 0, err
	}
	cp, err := windows.BytePtrFromString(paramsJSON)
	if err != nil {
		return 0, err
	}
	var h Handle
	rc, _, _ := syscall.SyscallN(l.loadModel,
		uintptr(unsafe.Pointer(cid)),
		uintptr(unsafe.Pointer(cp)),
		uintptr(unsafe.Pointer(&h)),
	)
	if rc != OK {
		return 0, l.err(rc)
	}
	return h, nil
}

// UnloadModel 卸载模型。
func (l *Library) UnloadModel(h Handle) error {
	rc, _, _ := syscall.SyscallN(l.unloadModel, uintptr(h))
	return l.check(rc)
}

// Cancel 取消该句柄上正在进行的推理。
func (l *Library) Cancel(h Handle) error {
	rc, _, _ := syscall.SyscallN(l.cancel, uintptr(h))
	return l.check(rc)
}

// BackendInfo 返回启动时的 GPU 后端探测结果（CUDA → CPU）。
func (l *Library) BackendInfo() (string, error) {
	if l.backendInfo == 0 {
		return "", fmt.Errorf("当前原生库不支持后端探测")
	}
	rc, out := l.callOut(l.backendInfo)
	if rc != OK {
		return "", l.err(rc)
	}
	return l.takeString(out), nil
}

// Chat 执行一次对话；onEvent 接收 token 增量。
func (l *Library) Chat(h Handle, reqJSON string, onEvent EventFunc) (string, error) {
	if l.chat == 0 {
		return "", fmt.Errorf("当前原生库不支持对话推理")
	}
	return l.callWithCallback(h, reqJSON, onEvent, l.chat)
}

// ImageGenerate 执行一次图像生成；onEvent 接收进度事件。
func (l *Library) ImageGenerate(h Handle, reqJSON string, onEvent EventFunc) (string, error) {
	if l.imageGen == 0 {
		return "", fmt.Errorf("当前原生库不支持图像生成")
	}
	return l.callWithCallback(h, reqJSON, onEvent, l.imageGen)
}

// ImageUpscale 执行一次图像放大；reqJSON 需含 base64 的 image。
func (l *Library) ImageUpscale(h Handle, reqJSON string) (string, error) {
	if l.imageUpscale == 0 {
		return "", fmt.Errorf("当前原生库不支持图像放大")
	}
	cj, err := windows.BytePtrFromString(reqJSON)
	if err != nil {
		return "", err
	}
	rc, out := l.callOut(l.imageUpscale,
		uintptr(h), uintptr(unsafe.Pointer(cj)))
	if rc != OK {
		return "", l.err(rc)
	}
	return l.takeString(out), nil
}

// MusicGenerate 执行一次整曲生成；onEvent 接收进度事件。
// 结果 JSON 里每首歌一个 WAV 路径，returns_pcm 时另附交织 float32 的 base64。
func (l *Library) MusicGenerate(h Handle, reqJSON string, onEvent EventFunc) (string, error) {
	if l.musicGen == 0 {
		return "", fmt.Errorf("当前原生库不支持音乐生成")
	}
	return l.callWithCallback(h, reqJSON, onEvent, l.musicGen)
}

// Embedding 计算文本嵌入。
func (l *Library) Embedding(h Handle, reqJSON string) (string, error) {
	if l.embedding == 0 {
		return "", fmt.Errorf("当前原生库不支持文本嵌入")
	}
	cj, err := windows.BytePtrFromString(reqJSON)
	if err != nil {
		return "", err
	}
	rc, out := l.callOut(l.embedding,
		uintptr(h), uintptr(unsafe.Pointer(cj)))
	if rc != OK {
		return "", l.err(rc)
	}
	return l.takeString(out), nil
}

// EmbedImage 计算 PR11 图像嵌入（可返回多帧向量）。
func (l *Library) EmbedImage(h Handle, reqJSON string) (string, error) {
	if l.embedImage == 0 {
		return "", fmt.Errorf("当前原生库不支持 PR11 图像嵌入（缺 ht_embed_image）")
	}
	cj, err := windows.BytePtrFromString(reqJSON)
	if err != nil {
		return "", err
	}
	rc, out := l.callOut(l.embedImage, uintptr(h), uintptr(unsafe.Pointer(cj)))
	if rc != OK {
		return "", l.err(rc)
	}
	return l.takeString(out), nil
}

// ReverseConcepts 计算 PR11 逐向量反向概念结果（不生成文本）。
func (l *Library) ReverseConcepts(h Handle, reqJSON string) (string, error) {
	if l.reverseConcepts == 0 {
		return "", fmt.Errorf("当前原生库不支持 PR11 反向概念推理（缺 ht_reverse_concepts）")
	}
	cj, err := windows.BytePtrFromString(reqJSON)
	if err != nil {
		return "", err
	}
	rc, out := l.callOut(l.reverseConcepts, uintptr(h), uintptr(unsafe.Pointer(cj)))
	if rc != OK {
		return "", l.err(rc)
	}
	return l.takeString(out), nil
}

// Transcribe 语音转写。
func (l *Library) Transcribe(h Handle, reqJSON string) (string, error) {
	if l.transcribe == 0 {
		return "", fmt.Errorf("当前原生库不支持语音转写")
	}
	cj, err := windows.BytePtrFromString(reqJSON)
	if err != nil {
		return "", err
	}
	rc, out := l.callOut(l.transcribe,
		uintptr(h), uintptr(unsafe.Pointer(cj)))
	if rc != OK {
		return "", l.err(rc)
	}
	return l.takeString(out), nil
}

// MediaAudioWav 把任意音视频来源转成 16kHz 单声道 WAV（base64）。
func (l *Library) MediaAudioWav(source string) (string, error) {
	if l.mediaAudio == 0 {
		return "", fmt.Errorf("当前原生库不支持媒体音频转码")
	}
	cs, err := windows.BytePtrFromString(source)
	if err != nil {
		return "", err
	}
	rc, out := l.callOut(l.mediaAudio, uintptr(unsafe.Pointer(cs)))
	if rc != OK {
		return "", l.err(rc)
	}
	return l.takeString(out), nil
}

// MediaAudioWindow 取一段音轨（可来自视频容器），返回 16kHz 单声道 WAV（base64）。
// 时间窗按毫秒传递，endMS <= startMS 表示整段。
func (l *Library) MediaAudioWindow(source string, startMS, endMS int64) (string, error) {
	if l.mediaAudioWindow == 0 {
		return "", fmt.Errorf("当前原生库不支持片段音轨提取")
	}
	cs, err := windows.BytePtrFromString(source)
	if err != nil {
		return "", err
	}
	rc, out := l.callOut(l.mediaAudioWindow, uintptr(unsafe.Pointer(cs)),
		uintptr(startMS), uintptr(endMS))
	if rc != OK {
		return "", l.err(rc)
	}
	return l.takeString(out), nil
}

// MediaProbe 探测媒体来源的容器与流信息，返回 JSON。
func (l *Library) MediaProbe(source string) (string, error) {
	if l.mediaProbe == 0 {
		return "", fmt.Errorf("当前原生库不支持媒体探测")
	}
	cs, err := windows.BytePtrFromString(source)
	if err != nil {
		return "", err
	}
	rc, out := l.callOut(l.mediaProbe, uintptr(unsafe.Pointer(cs)))
	if rc != OK {
		return "", l.err(rc)
	}
	return l.takeString(out), nil
}

// Tokenize 用当前模型的分词器切分文本，返回 token 明细 JSON。
func (l *Library) Tokenize(h Handle, text string) (string, error) {
	if l.tokenize == 0 {
		return "", fmt.Errorf("当前原生库不支持分词")
	}
	cs, err := windows.BytePtrFromString(text)
	if err != nil {
		return "", err
	}
	rc, out := l.callOut(l.tokenize, uintptr(h), uintptr(unsafe.Pointer(cs)))
	if rc != OK {
		return "", l.err(rc)
	}
	return l.takeString(out), nil
}

// Align 歌词强制对齐：输入 16kHz 单声道 float32 与逐字文本，返回词级时间戳。
func (l *Library) Align(h Handle, reqJSON string) (string, error) {
	if l.align == 0 {
		return "", fmt.Errorf("当前原生库不支持歌词强制对齐")
	}
	cj, err := windows.BytePtrFromString(reqJSON)
	if err != nil {
		return "", err
	}
	rc, out := l.callOut(l.align,
		uintptr(h), uintptr(unsafe.Pointer(cj)))
	if rc != OK {
		return "", l.err(rc)
	}
	return l.takeString(out), nil
}

// Separate 人声分离：输入整曲 WAV 路径，返回 16kHz 单声道 float32。
func (l *Library) Separate(h Handle, reqJSON string) (string, error) {
	if l.separate == 0 {
		return "", fmt.Errorf("当前原生库不支持人声分离")
	}
	cj, err := windows.BytePtrFromString(reqJSON)
	if err != nil {
		return "", err
	}
	rc, out := l.callOut(l.separate,
		uintptr(h), uintptr(unsafe.Pointer(cj)))
	if rc != OK {
		return "", l.err(rc)
	}
	return l.takeString(out), nil
}

// TokenCompletion 原始 token 补全（不经聊天模板，返回采样到的词表 id）。
func (l *Library) TokenCompletion(h Handle, reqJSON string) (string, error) {
	if l.tokenComplete == 0 {
		return "", fmt.Errorf("当前原生库不支持 token 补全")
	}
	cj, err := windows.BytePtrFromString(reqJSON)
	if err != nil {
		return "", err
	}
	rc, out := l.callOut(l.tokenComplete,
		uintptr(h), uintptr(unsafe.Pointer(cj)))
	if rc != OK {
		return "", l.err(rc)
	}
	return l.takeString(out), nil
}

// SpeechSynthesize 执行一次语音合成；out_json 含 base64 的 float32 PCM。
func (l *Library) SpeechSynthesize(h Handle, reqJSON string) (string, error) {
	if l.speechSynth == 0 {
		return "", fmt.Errorf("当前原生库不支持语音合成")
	}
	cj, err := windows.BytePtrFromString(reqJSON)
	if err != nil {
		return "", err
	}
	rc, out := l.callOut(l.speechSynth,
		uintptr(h), uintptr(unsafe.Pointer(cj)))
	if rc != OK {
		return "", l.err(rc)
	}
	return l.takeString(out), nil
}

// SpeechLanguages 返回引擎支持的语言列表 JSON。
func (l *Library) SpeechLanguages(h Handle) (string, error) {
	if l.speechLangs == 0 {
		return "", fmt.Errorf("当前原生库不支持语言列表")
	}
	rc, out := l.callOut(l.speechLangs, uintptr(h))
	if rc != OK {
		return "", l.err(rc)
	}
	return l.takeString(out), nil
}

// SpeechVersion 返回引擎构建版本 JSON。
func (l *Library) SpeechVersion(h Handle) (string, error) {
	if l.speechVersion == 0 {
		return "", fmt.Errorf("当前原生库不支持版本查询")
	}
	rc, out := l.callOut(l.speechVersion, uintptr(h))
	if rc != OK {
		return "", l.err(rc)
	}
	return l.takeString(out), nil
}

// outSlot 原生调用的出参槽。
type outSlot struct {
	p *byte
}

// outSlotPool 出参槽池。
//
// 原生调用期间会通过回调重新进入 Go：回调可以触发栈增长，goroutine 的栈会被搬移，
// 栈上的出参地址随之失效（表现为原生返回成功但结果为空）。经 sync.Pool 取出的对象
// 一定分配在堆上，地址在调用期间稳定。
var outSlotPool = sync.Pool{
	New: func() any { return new(outSlot) },
}

// callOut 调用一个把字符串写到出参的原生函数。
func (l *Library) callOut(proc uintptr, args ...uintptr) (uintptr, *byte) {
	slot := outSlotPool.Get().(*outSlot)
	slot.p = nil
	full := make([]uintptr, 0, len(args)+1)
	full = append(full, args...)
	full = append(full, uintptr(unsafe.Pointer(&slot.p)))
	rc, _, _ := syscall.SyscallN(proc, full...)
	p := slot.p
	outSlotPool.Put(slot)
	return rc, p
}

func (l *Library) callWithCallback(h Handle, reqJSON string, onEvent EventFunc, proc uintptr) (string, error) {
	cj, err := windows.BytePtrFromString(reqJSON)
	if err != nil {
		return "", err
	}
	ctxID := l.cbSeq.Add(1)
	if onEvent == nil {
		onEvent = func(int, []byte) bool { return true }
	}
	l.cbMu.Store(ctxID, onEvent)
	defer l.cbMu.Delete(ctxID)

	rc, out := l.callOut(proc,
		uintptr(h),
		uintptr(unsafe.Pointer(cj)),
		l.cbPtr,
		uintptr(ctxID),
		0,
	)
	if rc != OK {
		return "", l.err(rc)
	}
	text := l.takeString(out)
	// 原生调用成功时结果必然是 JSON；空结果说明出参没写回来，按失败上报而不是静默返回空串。
	if text == "" {
		return "", fmt.Errorf("原生推理返回空结果（句柄 %d）", h)
	}
	return text, nil
}

func (l *Library) takeString(p *byte) string {
	if p == nil {
		return ""
	}
	s := windows.BytePtrToString(p)
	syscall.SyscallN(l.freeString, uintptr(unsafe.Pointer(p)))
	return s
}

func (l *Library) err(rc uintptr) error {
	buf := make([]byte, 2048)
	code, _, _ := syscall.SyscallN(l.lastError,
		uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	msg := ""
	if code == OK {
		msg = string(buf[:clen(buf)])
	}
	if msg == "" {
		msg = codeName(int(rc))
	}
	return &NativeError{Code: int(rc), Message: msg}
}

// NativeError 一次原生失败的返回码与引擎错误文本。
//
// 上层需要按返回码区分「请求写错了」与「服务端坏了」：上下文超限、模型不支持输入的
// 模态都属于前者，对外必须是 4xx。只拿字符串猜是不可靠的，返回码在这里随错误一起传。
type NativeError struct {
	Code    int
	Message string
}

// Error 保持既有文案（原生推理失败(<code>): <message>），日志与测试口径不变。
func (e *NativeError) Error() string {
	return fmt.Sprintf("原生推理失败(%d): %s", e.Code, e.Message)
}

func (l *Library) check(rc uintptr) error {
	if rc == OK {
		return nil
	}
	return l.err(rc)
}

func codeName(code int) string {
	switch code {
	case ErrArg:
		return "参数错误"
	case ErrNotLoaded:
		return "模型未加载"
	case ErrBusy:
		return "引擎忙"
	case ErrCanceled:
		return "请求已取消"
	case ErrBackend:
		return "后端或显存错误"
	case ErrFatal:
		return "引擎状态已损坏"
	case ErrUnsupported:
		return "能力未实现"
	case ErrIO:
		return "模型文件读写失败"
	default:
		return "内部错误"
	}
}

// clen 返回 NUL 之前的长度。
func clen(b []byte) int {
	for i, v := range b {
		if v == 0 {
			return i
		}
	}
	return len(b)
}
