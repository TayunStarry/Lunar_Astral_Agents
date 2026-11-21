package qwentts

import (
	"LunarSubsystem/LunarHarness/engine/console/logger"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// ==== DLL 动态加载 ====
// qwen3tts.dll 不再通过 cgo 导入库在进程启动时静态绑定，
// 而是运行时从模型目录加载（LOAD_WITH_ALTERED_SEARCH_PATH 使
// vulkan-1.dll / libgomp-1.dll / libwinpthread-1.dll 等依赖
// 自动从 qwen3tts.dll 同目录解析），引擎缺失时主程序可优雅降级。

// loadWithAlteredSearchPath 对应 LoadLibraryEx 的 LOAD_WITH_ALTERED_SEARCH_PATH 标志
const loadWithAlteredSearchPath = 0x0008

// ttsProcs 存储 qwen3tts.dll 导出函数地址（函数指针表）
var ttsProcs struct {
	// dll 为 qwen3tts.dll 的模块句柄
	dll windows.Handle
	// create 对应 qwen3_tts_create
	create uintptr
	// defaultParams 对应 qwen3_tts_default_params
	defaultParams uintptr
	// extractEmbeddingFile 对应 qwen3_tts_extract_embedding_file
	extractEmbeddingFile uintptr
	// extractEmbeddingMemory 对应 qwen3_tts_extract_embedding_memory（直接吃 WAV 字节）
	extractEmbeddingMemory uintptr
	// synthesizeWithEmbedding 对应 qwen3_tts_synthesize_with_embedding
	synthesizeWithEmbedding uintptr
	// freeAudio 对应 qwen3_tts_free_audio
	freeAudio uintptr
	// getError 对应 qwen3_tts_get_error
	getError uintptr
	// destroy 对应 qwen3_tts_destroy（销毁引擎实例，卸载流程使用）
	destroy uintptr
}

// loadTTSLibrary 从 modelDir 加载 qwen3tts.dll 并解析导出函数地址
func loadTTSLibrary(modelDir string) error {
	dllPath := filepath.Join(modelDir, "qwen3tts.dll")
	if _, err := os.Stat(dllPath); err != nil {
		return fmt.Errorf("TTS 引擎库缺失: %s", dllPath)
	}

	// 转绝对路径，保证 LOAD_WITH_ALTERED_SEARCH_PATH 的依赖搜索基准正确
	absPath, err := filepath.Abs(dllPath)
	if err != nil {
		return fmt.Errorf("解析 TTS 引擎库路径失败: %w", err)
	}

	dll, err := windows.LoadLibraryEx(absPath, 0, loadWithAlteredSearchPath)
	if err != nil {
		return fmt.Errorf("加载 %s 失败: %w", absPath, err)
	}

	exports := []struct {
		name string
		dst  *uintptr
	}{
		{"qwen3_tts_create", &ttsProcs.create},
		{"qwen3_tts_default_params", &ttsProcs.defaultParams},
		{"qwen3_tts_extract_embedding_file", &ttsProcs.extractEmbeddingFile},
		{"qwen3_tts_extract_embedding_memory", &ttsProcs.extractEmbeddingMemory},
		{"qwen3_tts_synthesize_with_embedding", &ttsProcs.synthesizeWithEmbedding},
		{"qwen3_tts_free_audio", &ttsProcs.freeAudio},
		{"qwen3_tts_get_error", &ttsProcs.getError},
		{"qwen3_tts_destroy", &ttsProcs.destroy},
	}
	for _, e := range exports {
		proc, err := windows.GetProcAddress(dll, e.name)
		if err != nil {
			windows.FreeLibrary(dll)
			return fmt.Errorf("解析导出函数 %s 失败: %w", e.name, err)
		}
		*e.dst = proc
	}

	ttsProcs.dll = dll
	return nil
}

// cBytes 将 Go 字符串转为 NUL 结尾的 UTF-8 缓冲，供 C ABI 调用使用
func cBytes(s string) []byte {
	b := make([]byte, len(s)+1)
	copy(b, s)
	return b
}

// cStringToGo 读取 C 侧返回的 NUL 结尾 UTF-8 字符串
func cStringToGo(s *byte) string {
	if s == nil {
		return ""
	}
	n := 0
	for *(*byte)(unsafe.Add(unsafe.Pointer(s), n)) != 0 {
		n++
	}
	return string(unsafe.Slice(s, n))
}

// ttsError 返回引擎最近一次错误信息
func ttsError(handle uintptr) string {
	if ttsProcs.getError == 0 {
		return ""
	}
	p, _, _ := syscall.SyscallN(ttsProcs.getError, handle)
	// 通过 Go 侧变量取址解引用 C 指针，避免 uintptr→unsafe.Pointer 的直接转换
	return cStringToGo(*(**byte)(unsafe.Pointer(&p)))
}

// cParams 与 qwen3tts_c_api.h 中 Qwen3TtsParams 的内存布局保持二进制一致
type cParams struct {
	// maxAudioTokens 最大音频 token 数
	maxAudioTokens int32
	// temperature 采样温度
	temperature float32
	// topP Top-P 采样
	topP float32
	// topK Top-K 采样
	topK int32
	// nThreads 线程数
	nThreads int32
	// repetitionPenalty 重复惩罚
	repetitionPenalty float32
	// languageID 语言 ID
	languageID int32
}

// cAudio 与 qwen3tts_c_api.h 中 Qwen3TtsAudio 的内存布局保持二进制一致
type cAudio struct {
	// samples 指向 PCM float32 单声道采样（C 侧内存，随 freeAudio 释放）
	samples *float32
	// nSamples 采样数
	nSamples int32
	// sampleRate 采样率（恒为 24000）
	sampleRate int32
}

// TTSEngine 用于存储TTS引擎实例
type TTSEngine struct {
	// handle 用于存储TTS引擎实例的句柄
	handle uintptr
	// modelDir 用于指定模型目录
	modelDir string
	// mu 用于保护TTSEngine的互斥锁
	mu sync.Mutex
	// languageID 用于指定语言ID
	languageID int32
}

// speakerEmbedCache 说话人特征缓存：键为参考音频字节的 SHA256。
// 相同参考音频重复合成时直接复用 embedding，避免重复解码与重复分配大块内存。
type speakerEmbedCache struct {
	// mu 用于保护speakerEmbedCache的互斥锁
	mu sync.Mutex
	// embeddings 参考音频内容哈希 → speaker embedding
	embeddings map[string][]float32
}

// TTSRequest 用于存储TTS请求
type TTSRequest struct {
	// Text 用于存储要转换的文本
	Text string `json:"text"`
	// RefAudio 参考音频字节（WAV 内容本身，不再使用文件路径）
	RefAudio []byte `json:"ref_audio,omitempty"`
	// LanguageID 用于存储语言ID
	LanguageID int32 `json:"language_id,omitempty"`
	// Temperature 用于控制生成随机性
	Temperature float32 `json:"temperature,omitempty"`
	// TopK 用于Top-K采样
	TopK int32 `json:"top_k,omitempty"`
	// TopP 用于Top-P采样
	TopP float32 `json:"top_p,omitempty"`
	// MaxTokens 用于设置最大生成token数
	MaxTokens int32 `json:"max_tokens,omitempty"`
	// RepetitionPenalty 用于控制重复惩罚
	RepetitionPenalty float32 `json:"repetition_penalty,omitempty"`
	// Threads 用于设置线程数
	Threads int32 `json:"threads,omitempty"`
}

// EnsureLoaded 惰性加载 TTS 引擎：已加载直接返回；失败返回错误且不锁死（下次调用重试）。
// 参考音不再随引擎加载：每次合成以 WAV 字节直接注入，由调用方按内容哈希缓存 embedding。
func EnsureLoaded(modelDir string) error {
	ttsMu.Lock()
	defer ttsMu.Unlock()
	if ttsLoaded && globalTTS != nil {
		return nil
	}

	// 运行时从模型目录加载 qwen3tts.dll（依赖 DLL 自动从同目录解析）
	if err := loadTTSLibrary(modelDir); err != nil {
		return err
	}

	nThreads := max(4, runtime.NumCPU()/2)
	cModelDir := cBytes(modelDir)
	handle, _, _ := syscall.SyscallN(
		ttsProcs.create,
		uintptr(unsafe.Pointer(&cModelDir[0])),
		uintptr(int32(nThreads)),
	)
	if handle == 0 {
		// 释放已加载的 DLL，避免失败重试累积模块引用计数
		windows.FreeLibrary(ttsProcs.dll)
		ttsProcs.dll = 0
		return fmt.Errorf("引擎初始化失败，模型目录: %s", modelDir)
	}

	globalTTS = &TTSEngine{
		handle:     handle,
		modelDir:   modelDir,
		languageID: 2055,
	}
	ttsLoaded = true

	logger.Info("QWEN-TTS", "引擎初始化成功（模型目录: %s）", modelDir)
	return nil
}

// UnloadTTSEngine 卸载引擎并释放模型占用：销毁引擎实例 → 释放 qwen3tts.dll。
// 等待进行中的合成完成后才销毁（合成持有 ttsMu 读锁）。未加载时为幂等空操作。
func UnloadTTSEngine() error {
	ttsMu.Lock()
	defer ttsMu.Unlock()
	if !ttsLoaded || globalTTS == nil {
		return nil
	}

	globalTTS.mu.Lock()
	if globalTTS.handle != 0 && ttsProcs.destroy != 0 {
		syscall.SyscallN(ttsProcs.destroy, globalTTS.handle)
	}
	globalTTS.mu.Unlock()

	globalTTS = nil
	ttsLoaded = false
	if ttsProcs.dll != 0 {
		windows.FreeLibrary(ttsProcs.dll)
		ttsProcs.dll = 0
	}
	logger.Info("QWEN-TTS", "引擎已卸载（闲置释放，下次调用时重新加载）")
	return nil
}

// getOrExtractEmbedding 按参考音频字节提取 speaker embedding。
// 缓存在内存中按内容哈希复用：相同参考音频只解码/提取一次，不重复分配大块内存。
func getOrExtractEmbedding(refAudio []byte) ([]float32, error) {
	if len(refAudio) == 0 {
		return nil, fmt.Errorf("参考音频为空")
	}
	sum := sha256.Sum256(refAudio)
	key := hex.EncodeToString(sum[:])

	embedCache.mu.Lock()
	if cached, ok := embedCache.embeddings[key]; ok {
		embedCache.mu.Unlock()
		logger.SubInfo("QWEN-TTS", "EmbedCache", "命中缓存 hash=%s", key[:16])
		return cached, nil
	}
	embedCache.mu.Unlock()

	const maxEmbedSize = 2048
	embedBuf := make([]float32, maxEmbedSize)

	logger.SubInfo("QWEN-TTS", "EmbedCache", "正在提取 speaker embedding（内存参考音频 %d 字节）", len(refAudio))
	embedSize, _, _ := syscall.SyscallN(
		ttsProcs.extractEmbeddingMemory,
		globalTTS.handle,
		uintptr(unsafe.Pointer(&refAudio[0])),
		uintptr(int32(len(refAudio))),
		uintptr(unsafe.Pointer(&embedBuf[0])),
		uintptr(int32(maxEmbedSize)),
	)

	if int32(embedSize) <= 0 {
		errStr := ttsError(globalTTS.handle)
		return nil, fmt.Errorf("提取 speaker embedding失败: %s", errStr)
	}

	embedding := make([]float32, embedSize)
	copy(embedding, embedBuf[:embedSize])

	embedCache.mu.Lock()
	embedCache.embeddings[key] = embedding
	embedCache.mu.Unlock()

	logger.SubInfo("QWEN-TTS", "EmbedCache", "已缓存 embedding（大小=%d, hash=%s）", embedSize, key[:16])
	return embedding, nil
}

// SynthesizeText 用参考音频字节合成语音；refAudio 为空时表示不使用声音克隆。
func SynthesizeText(text string, refAudio []byte, languageID int32, temperature float32, topK int32, topP float32, maxTokens int32, repetitionPenalty float32, threads int32) ([]float32, error) {
	// 更新最近合成时间（闲置卸载判据）并以读锁钉住引擎实例，防止合成中途被卸载
	touchEngine()
	ttsMu.RLock()
	defer ttsMu.RUnlock()

	if globalTTS == nil || globalTTS.handle == 0 {
		return nil, fmt.Errorf("TTS 引擎未初始化")
	}

	if len(refAudio) == 0 {
		return nil, fmt.Errorf("未提供参考音频")
	}
	if languageID == 0 {
		languageID = globalTTS.languageID
	}

	globalTTS.mu.Lock()
	defer globalTTS.mu.Unlock()

	embedding, err := getOrExtractEmbedding(refAudio)
	if err != nil {
		return nil, err
	}

	cText := cBytes(text)

	var params cParams
	syscall.SyscallN(ttsProcs.defaultParams, uintptr(unsafe.Pointer(&params)))
	if threads <= 0 {
		threads = int32(max(1, runtime.NumCPU()-1))
	}
	params.nThreads = threads
	params.languageID = languageID
	if temperature != 0 {
		params.temperature = temperature
	}
	if topK != 0 {
		params.topK = topK
	}
	if topP != 0 {
		params.topP = topP
	}
	if maxTokens != 0 {
		params.maxAudioTokens = maxTokens
	}
	if repetitionPenalty != 0 {
		params.repetitionPenalty = repetitionPenalty
	}

	result, _, _ := syscall.SyscallN(
		ttsProcs.synthesizeWithEmbedding,
		globalTTS.handle,
		uintptr(unsafe.Pointer(&cText[0])),
		uintptr(unsafe.Pointer(&embedding[0])),
		uintptr(int32(len(embedding))),
		uintptr(unsafe.Pointer(&params)),
	)

	if result == 0 {
		errStr := ttsError(globalTTS.handle)
		return nil, fmt.Errorf("TTS 合成失败: %s", errStr)
	}

	defer syscall.SyscallN(ttsProcs.freeAudio, result)

	// 通过 Go 侧变量取址解引用 C 结构体指针，避免 uintptr→unsafe.Pointer 的直接转换
	audio := *(**cAudio)(unsafe.Pointer(&result))
	nSamples := int(audio.nSamples)
	if nSamples == 0 {
		return nil, fmt.Errorf("TTS 合成结果为空")
	}

	samples := make([]float32, nSamples)
	copy(samples, unsafe.Slice(audio.samples, nSamples))

	return samples, nil
}

func EncodePCMToWAV(samples []float32, sampleRate int) []byte {
	numSamples := len(samples)
	byteRate := sampleRate * 2
	blockAlign := 2
	dataSize := numSamples * 2
	fileSize := 36 + dataSize

	buf := make([]byte, 44+dataSize)

	buf[0] = 'R'
	buf[1] = 'I'
	buf[2] = 'F'
	buf[3] = 'F'
	putUint32LE(buf[4:], uint32(fileSize))
	buf[8] = 'W'
	buf[9] = 'A'
	buf[10] = 'V'
	buf[11] = 'E'
	buf[12] = 'f'
	buf[13] = 'm'
	buf[14] = 't'
	buf[15] = ' '
	putUint32LE(buf[16:], 16)
	putUint16LE(buf[20:], 1)
	putUint16LE(buf[22:], 1)
	putUint32LE(buf[24:], uint32(sampleRate))
	putUint32LE(buf[28:], uint32(byteRate))
	putUint16LE(buf[32:], uint16(blockAlign))
	putUint16LE(buf[34:], 16)
	buf[36] = 'd'
	buf[37] = 'a'
	buf[38] = 't'
	buf[39] = 'a'
	putUint32LE(buf[40:], uint32(dataSize))

	for i, sample := range samples {
		val := int16(max(-32768, min(32767, int32(sample*32767.0))))
		offset := 44 + i*2
		buf[offset] = byte(val)
		buf[offset+1] = byte(val >> 8)
	}

	return buf
}

func putUint16LE(b []byte, v uint16) {
	b[0] = byte(v)
	b[1] = byte(v >> 8)
}

func putUint32LE(b []byte, v uint32) {
	b[0] = byte(v)
	b[1] = byte(v >> 8)
	b[2] = byte(v >> 16)
	b[3] = byte(v >> 24)
}
