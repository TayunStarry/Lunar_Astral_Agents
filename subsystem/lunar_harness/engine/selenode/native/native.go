// Package native 通过 C ABI 动态加载 Selenode 原生推理库。
package native

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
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
	KindLog      = 4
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
	ErrInternal    = 9
)

// Handle 原生模型句柄。
type Handle uintptr

// EventFunc 接收原生回调事件；返回 false 表示请求取消。
type EventFunc func(kind int, data []byte) bool

// Library 一个已加载的原生库。
type Library struct {
	mu   sync.Mutex
	dll  windows.Handle
	path string

	abiVersion    *windows.LazyProc
	init          *windows.LazyProc
	shutdown      *windows.LazyProc
	setLogCB      *windows.LazyProc
	loadModel     *windows.LazyProc
	unloadModel   *windows.LazyProc
	cancel        *windows.LazyProc
	status        *windows.LazyProc
	lastError     *windows.LazyProc
	freeString    *windows.LazyProc
	backendInfo   *windows.LazyProc
	chat          *windows.LazyProc
	embedding     *windows.LazyProc
	transcribe    *windows.LazyProc
	tokenize      *windows.LazyProc
	tokenComplete *windows.LazyProc
	imageGen      *windows.LazyProc
	imageUpscale  *windows.LazyProc
	musicGen      *windows.LazyProc
	speechSynth   *windows.LazyProc
	speechLangs   *windows.LazyProc
	speechVersion *windows.LazyProc
	align         *windows.LazyProc
	separate      *windows.LazyProc
	setKvHot      *windows.LazyProc

	cbMu     sync.Map // uint32 -> EventFunc
	cbSeq    atomic.Uint32
	cbPtr    uintptr
	logCB    uintptr
	logCBptr unsafe.Pointer
}

var (
	currentMu sync.RWMutex
	current   *Library
)

// Current 返回已加载的库（可能为 nil）。
func Current() *Library {
	currentMu.RLock()
	defer currentMu.RUnlock()
	return current
}

// Load 从 dllPath 加载原生库并解析导出函数。
func Load(dllPath string) (*Library, error) {
	return load(dllPath, true)
}

// LoadSecondary 加载不接管 current 的附属库（图像/语音）。
// 统一引擎的核心库仍由 current 指向，附属库只被 runtime 直接持有。
func LoadSecondary(dllPath string) (*Library, error) {
	return load(dllPath, false)
}

func load(dllPath string, setCurrent bool) (*Library, error) {
	if _, err := os.Stat(dllPath); err != nil {
		return nil, fmt.Errorf("原生推理库缺失: %s", dllPath)
	}
	abs, err := filepath.Abs(dllPath)
	if err != nil {
		return nil, fmt.Errorf("解析原生推理库路径失败: %w", err)
	}
	dll, err := windows.LoadLibraryEx(abs, 0, loadWithAlteredSearchPath)
	if err != nil {
		return nil, fmt.Errorf("加载 %s 失败: %w", abs, err)
	}
	lib := &Library{dll: dll, path: abs}
	if err := lib.bind(); err != nil {
		windows.FreeLibrary(dll)
		return nil, err
	}
	ver, _, _ := lib.abiVersion.Call()
	if int(ver) != 1 {
		windows.FreeLibrary(dll)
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
	if setCurrent {
		currentMu.Lock()
		current = lib
		currentMu.Unlock()
	}
	return lib, nil
}

func (l *Library) bind() error {
	lazy := windows.NewLazyDLL(l.path)
	// 必需导出：任一 DLL（核心或图像）都必须具备。
	required := []struct {
		name string
		dst  **windows.LazyProc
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
		proc := lazy.NewProc(d.name)
		if err := proc.Find(); err != nil {
			return fmt.Errorf("解析导出函数 %s 失败: %w", d.name, err)
		}
		*d.dst = proc
	}
	// 可选导出：按 DLL 能力解析，缺失时保持 nil。
	optional := []struct {
		name string
		dst  **windows.LazyProc
	}{
		{"ht_chat", &l.chat},
		{"ht_embedding", &l.embedding},
		{"ht_transcribe", &l.transcribe},
		{"ht_tokenize", &l.tokenize},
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
		{"ht_backend_info", &l.backendInfo},
	}
	for _, d := range optional {
		proc := lazy.NewProc(d.name)
		if err := proc.Find(); err == nil {
			*d.dst = proc
		}
	}
	return nil
}

// SupportsChat 报告该库是否提供对话能力。
func (l *Library) SupportsChat() bool { return l.chat != nil }

// SupportsImage 报告该库是否提供图像生成能力。
func (l *Library) SupportsImage() bool { return l.imageGen != nil }

// SupportsSpeech 报告该库是否提供语音合成能力。
func (l *Library) SupportsSpeech() bool { return l.speechSynth != nil }

// SupportsMusic 报告该库是否提供音乐生成能力。
func (l *Library) SupportsMusic() bool { return l.musicGen != nil }

// SupportsAlign 报告该库是否提供歌词强制对齐能力。
func (l *Library) SupportsAlign() bool { return l.align != nil }

// SupportsKVHotAgents 报告该库是否支持运行时推送热点智能体名单。
func (l *Library) SupportsKVHotAgents() bool { return l.setKvHot != nil }

// SetKVHotAgents 推送进程级热点智能体名单（跨调用保留 KV 快照的子智能体）。
// 名单与每个模型参数里的 kv_cache_hot_agents 取并集，运行时立即生效。
func (l *Library) SetKVHotAgents(ids []string) error {
	if l.setKvHot == nil {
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
	rc, _, _ := l.setKvHot.Call(uintptr(unsafe.Pointer(cp)))
	return l.check(rc)
}

// SupportsSeparate 报告该库是否提供人声分离能力。
func (l *Library) SupportsSeparate() bool { return l.separate != nil }

// Path 返回库文件绝对路径。
func (l *Library) Path() string { return l.path }

// Init 传入引擎配置 JSON（当前为 "{}"）。
func (l *Library) Init(cfgJSON string) error {
	cfg, err := windows.BytePtrFromString(cfgJSON)
	if err != nil {
		return err
	}
	rc, _, _ := l.init.Call(uintptr(unsafe.Pointer(cfg)))
	return l.check(rc)
}

// Shutdown 关闭引擎并卸载库。
func (l *Library) Shutdown() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.dll != 0 && l.shutdown != nil {
		l.shutdown.Call()
		windows.FreeLibrary(l.dll)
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
	rc, _, _ := l.loadModel.Call(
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
	rc, _, _ := l.unloadModel.Call(uintptr(h))
	return l.check(rc)
}

// Cancel 取消该句柄上正在进行的推理。
func (l *Library) Cancel(h Handle) error {
	rc, _, _ := l.cancel.Call(uintptr(h))
	return l.check(rc)
}

// Status 返回原生侧状态 JSON。
func (l *Library) Status(id string) string {
	cid, err := windows.BytePtrFromString(id)
	if err != nil {
		return ""
	}
	buf := make([]byte, 4096)
	rc, _, _ := l.status.Call(
		uintptr(unsafe.Pointer(cid)),
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(len(buf)),
	)
	if rc != OK {
		return ""
	}
	return string(buf[:clen(buf)])
}

// BackendInfo 返回启动时的 GPU 后端探测结果（CUDA → Vulkan → CPU）。
func (l *Library) BackendInfo() (string, error) {
	if l.backendInfo == nil {
		return "", fmt.Errorf("当前原生库不支持后端探测")
	}
	var out *byte
	rc, _, _ := l.backendInfo.Call(uintptr(unsafe.Pointer(&out)))
	if rc != OK {
		return "", l.err(rc)
	}
	return l.takeString(out), nil
}

// Chat 执行一次对话；onEvent 接收 token 增量。
func (l *Library) Chat(h Handle, reqJSON string, onEvent EventFunc) (string, error) {
	if l.chat == nil {
		return "", fmt.Errorf("当前原生库不支持对话推理")
	}
	return l.callWithCallback(h, reqJSON, onEvent, l.chat)
}

// ImageGenerate 执行一次图像生成；onEvent 接收进度事件。
func (l *Library) ImageGenerate(h Handle, reqJSON string, onEvent EventFunc) (string, error) {
	if l.imageGen == nil {
		return "", fmt.Errorf("当前原生库不支持图像生成")
	}
	return l.callWithCallback(h, reqJSON, onEvent, l.imageGen)
}

// ImageUpscale 执行一次图像放大；reqJSON 需含 base64 的 image。
func (l *Library) ImageUpscale(h Handle, reqJSON string) (string, error) {
	if l.imageUpscale == nil {
		return "", fmt.Errorf("当前原生库不支持图像放大")
	}
	cj, err := windows.BytePtrFromString(reqJSON)
	if err != nil {
		return "", err
	}
	var out *byte
	rc, _, _ := l.imageUpscale.Call(uintptr(h), uintptr(unsafe.Pointer(cj)), uintptr(unsafe.Pointer(&out)))
	if rc != OK {
		return "", l.err(rc)
	}
	return l.takeString(out), nil
}

// MusicGenerate 执行一次整曲生成；onEvent 接收进度事件。
// 结果 JSON 里每首歌一个 WAV 路径，returns_pcm 时另附交织 float32 的 base64。
func (l *Library) MusicGenerate(h Handle, reqJSON string, onEvent EventFunc) (string, error) {
	if l.musicGen == nil {
		return "", fmt.Errorf("当前原生库不支持音乐生成")
	}
	return l.callWithCallback(h, reqJSON, onEvent, l.musicGen)
}

// Embedding 计算文本嵌入。
func (l *Library) Embedding(h Handle, reqJSON string) (string, error) {
	cj, err := windows.BytePtrFromString(reqJSON)
	if err != nil {
		return "", err
	}
	var out *byte
	rc, _, _ := l.embedding.Call(uintptr(h), uintptr(unsafe.Pointer(cj)), uintptr(unsafe.Pointer(&out)))
	if rc != OK {
		return "", l.err(rc)
	}
	return l.takeString(out), nil
}

// Transcribe 语音转写。
func (l *Library) Transcribe(h Handle, reqJSON string) (string, error) {
	cj, err := windows.BytePtrFromString(reqJSON)
	if err != nil {
		return "", err
	}
	var out *byte
	rc, _, _ := l.transcribe.Call(uintptr(h), uintptr(unsafe.Pointer(cj)), uintptr(unsafe.Pointer(&out)))
	if rc != OK {
		return "", l.err(rc)
	}
	return l.takeString(out), nil
}

// Align 歌词强制对齐：输入 16kHz 单声道 float32 与逐字文本，返回词级时间戳。
func (l *Library) Align(h Handle, reqJSON string) (string, error) {
	if l.align == nil {
		return "", fmt.Errorf("当前原生库不支持歌词强制对齐")
	}
	cj, err := windows.BytePtrFromString(reqJSON)
	if err != nil {
		return "", err
	}
	var out *byte
	rc, _, _ := l.align.Call(uintptr(h), uintptr(unsafe.Pointer(cj)), uintptr(unsafe.Pointer(&out)))
	if rc != OK {
		return "", l.err(rc)
	}
	return l.takeString(out), nil
}

// Separate 人声分离：输入整曲 WAV 路径，返回 16kHz 单声道 float32。
func (l *Library) Separate(h Handle, reqJSON string) (string, error) {
	if l.separate == nil {
		return "", fmt.Errorf("当前原生库不支持人声分离")
	}
	cj, err := windows.BytePtrFromString(reqJSON)
	if err != nil {
		return "", err
	}
	var out *byte
	rc, _, _ := l.separate.Call(uintptr(h), uintptr(unsafe.Pointer(cj)), uintptr(unsafe.Pointer(&out)))
	if rc != OK {
		return "", l.err(rc)
	}
	return l.takeString(out), nil
}

// Tokenize 文本转 token id 列表（JSON）。
func (l *Library) Tokenize(h Handle, text string) (string, error) {
	ct, err := windows.BytePtrFromString(text)
	if err != nil {
		return "", err
	}
	var out *byte
	rc, _, _ := l.tokenize.Call(uintptr(h), uintptr(unsafe.Pointer(ct)), uintptr(unsafe.Pointer(&out)))
	if rc != OK {
		return "", l.err(rc)
	}
	return l.takeString(out), nil
}

// TokenCompletion 原始 token 补全（不经聊天模板，返回采样到的词表 id）。
func (l *Library) TokenCompletion(h Handle, reqJSON string) (string, error) {
	if l.tokenComplete == nil {
		return "", fmt.Errorf("当前原生库不支持 token 补全")
	}
	cj, err := windows.BytePtrFromString(reqJSON)
	if err != nil {
		return "", err
	}
	var out *byte
	rc, _, _ := l.tokenComplete.Call(uintptr(h), uintptr(unsafe.Pointer(cj)), uintptr(unsafe.Pointer(&out)))
	if rc != OK {
		return "", l.err(rc)
	}
	return l.takeString(out), nil
}

// SpeechSynthesize 执行一次语音合成；out_json 含 base64 的 float32 PCM。
func (l *Library) SpeechSynthesize(h Handle, reqJSON string) (string, error) {
	if l.speechSynth == nil {
		return "", fmt.Errorf("当前原生库不支持语音合成")
	}
	cj, err := windows.BytePtrFromString(reqJSON)
	if err != nil {
		return "", err
	}
	var out *byte
	rc, _, _ := l.speechSynth.Call(uintptr(h), uintptr(unsafe.Pointer(cj)), uintptr(unsafe.Pointer(&out)))
	if rc != OK {
		return "", l.err(rc)
	}
	return l.takeString(out), nil
}

// SpeechLanguages 返回引擎支持的语言列表 JSON。
func (l *Library) SpeechLanguages(h Handle) (string, error) {
	if l.speechLangs == nil {
		return "", fmt.Errorf("当前原生库不支持语言列表")
	}
	var out *byte
	rc, _, _ := l.speechLangs.Call(uintptr(h), uintptr(unsafe.Pointer(&out)))
	if rc != OK {
		return "", l.err(rc)
	}
	return l.takeString(out), nil
}

// SpeechVersion 返回引擎构建版本 JSON。
func (l *Library) SpeechVersion(h Handle) (string, error) {
	if l.speechVersion == nil {
		return "", fmt.Errorf("当前原生库不支持版本查询")
	}
	var out *byte
	rc, _, _ := l.speechVersion.Call(uintptr(h), uintptr(unsafe.Pointer(&out)))
	if rc != OK {
		return "", l.err(rc)
	}
	return l.takeString(out), nil
}

func (l *Library) callWithCallback(h Handle, reqJSON string, onEvent EventFunc, proc *windows.LazyProc) (string, error) {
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

	var out *byte
	rc, _, _ := proc.Call(
		uintptr(h),
		uintptr(unsafe.Pointer(cj)),
		l.cbPtr,
		uintptr(ctxID),
		0,
		uintptr(unsafe.Pointer(&out)),
	)
	if rc != OK {
		return "", l.err(rc)
	}
	return l.takeString(out), nil
}

func (l *Library) takeString(p *byte) string {
	if p == nil {
		return ""
	}
	s := windows.BytePtrToString(p)
	l.freeString.Call(uintptr(unsafe.Pointer(p)))
	return s
}

func (l *Library) err(rc uintptr) error {
	buf := make([]byte, 2048)
	code, _, _ := l.lastError.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	msg := ""
	if code == OK {
		msg = string(buf[:clen(buf)])
	}
	if msg == "" {
		msg = codeName(int(rc))
	}
	return fmt.Errorf("原生推理失败(%d): %s", rc, msg)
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
