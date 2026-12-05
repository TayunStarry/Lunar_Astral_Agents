package speech

// reference_cache.go 参考音频派生物的磁盘缓存：解码采样与 speaker embedding 存在同一个文件里。
//
// 两者都由同一段参考音频决定，合成前只需要一个 SHA256 就能取到：
//   - 解码采样：供 OmniVoice 直接使用 24kHz 单声道 float32；
//   - speaker embedding：Qwen 音色克隆的 audio encoder 产物（一次约 6 秒），
//     首次由原生层计算并回传，之后重启也直接下发，不再重编码。
//
// 落盘用二进制格式（见 reference_cache_codec.go），进程内保留一层内存副本；
// 写入时整体落盘，按条目数上限淘汰最久未用的条目。

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"sync"
	"time"

	"LunarSubsystem/LunarHarness/engine/console/logger"
	"LunarSubsystem/LunarHarness/engine/persistence"
)

const (
	// referenceCacheFile 统一缓存文件（相对 LocalDir）。
	referenceCacheFile = "cache/tts_reference.bin"
	// referenceCacheVersion 缓存文件版本；结构或 embedding 语义变更时递增，旧文件按空缓存处理。
	// v2：统一引擎修正 TTS 文本条件后，旧引擎产出的 speaker embedding 不再复用。
	referenceCacheVersion = 2
	// referenceSampleLimit 解码采样最多保留的参考音频数。
	referenceSampleLimit = 8
	// referenceSpeakerLimit speaker embedding 最多保留的条数。
	referenceSpeakerLimit = 32
	// referenceCacheModule 日志模块名。
	referenceCacheModule = "TTSReference"
)

// referenceSample 一段参考音频的解码结果。
type referenceSample struct {
	// Rate 采样率（统一为 24kHz 单声道）。
	Rate int
	// PCM 24kHz 单声道采样。
	PCM []float32
	// UsedAt 最近使用时间（Unix 秒），用于淘汰。
	UsedAt int64
}

// referenceSpeaker 一段参考音频的 speaker embedding。
type referenceSpeaker struct {
	// Values embedding 向量。
	Values []float32
	// UsedAt 最近使用时间（Unix 秒），用于淘汰。
	UsedAt int64
}

// referenceCacheState 缓存文件的持久化结构。
type referenceCacheState struct {
	Version  int
	Samples  map[string]referenceSample
	Speakers map[string]referenceSpeaker
}

// referenceCache 统一缓存实例：首次访问时读盘，写入时整体落盘。
var referenceCache struct {
	mu     sync.Mutex
	loaded bool
	state  referenceCacheState
}

// cachedRefSamples 解码参考音频并按内容哈希缓存 24kHz 单声道采样。
func cachedRefSamples(data []byte) ([]float32, error) {
	key := referenceHash(data)
	referenceCache.mu.Lock()
	ensureReferenceCacheLocked()
	if entry, ok := referenceCache.state.Samples[key]; ok {
		entry.UsedAt = time.Now().Unix()
		referenceCache.state.Samples[key] = entry
		referenceCache.mu.Unlock()
		return append([]float32(nil), entry.PCM...), nil
	}
	referenceCache.mu.Unlock()

	samples, err := loadWAVMono24k(data)
	if err != nil {
		return nil, err
	}

	referenceCache.mu.Lock()
	if referenceCache.state.Samples == nil {
		referenceCache.state.Samples = make(map[string]referenceSample)
	}
	referenceCache.state.Samples[key] = referenceSample{
		Rate:   SampleRate,
		PCM:    append([]float32(nil), samples...),
		UsedAt: time.Now().Unix(),
	}
	evictReferenceSamplesLocked()
	saveReferenceCacheLocked()
	referenceCache.mu.Unlock()
	return samples, nil
}

// speakerCacheKey 一段参考音频在指定模型下的 speaker 缓存键。
func speakerCacheKey(modelID string, refAudio []byte) string {
	return modelID + "|" + referenceHash(refAudio)
}

// lookupSpeakerEmbedding 取已缓存的 speaker embedding。
func lookupSpeakerEmbedding(key string) ([]float32, bool) {
	referenceCache.mu.Lock()
	ensureReferenceCacheLocked()
	entry, ok := referenceCache.state.Speakers[key]
	if ok {
		entry.UsedAt = time.Now().Unix()
		referenceCache.state.Speakers[key] = entry
	}
	referenceCache.mu.Unlock()
	if !ok || len(entry.Values) == 0 {
		return nil, false
	}
	return append([]float32(nil), entry.Values...), true
}

// storeSpeakerEmbedding 写入 speaker embedding（同键覆盖）。
func storeSpeakerEmbedding(key string, embedding []float32) {
	if key == "" || len(embedding) == 0 {
		return
	}
	referenceCache.mu.Lock()
	defer referenceCache.mu.Unlock()
	ensureReferenceCacheLocked()
	if referenceCache.state.Speakers == nil {
		referenceCache.state.Speakers = make(map[string]referenceSpeaker)
	}
	referenceCache.state.Speakers[key] = referenceSpeaker{
		Values: append([]float32(nil), embedding...),
		UsedAt: time.Now().Unix(),
	}
	evictReferenceSpeakersLocked()
	saveReferenceCacheLocked()
}

// parseSpeakerEmbedding 从原生返回的 JSON 里取出 speaker_embedding_b64。
func parseSpeakerEmbedding(raw string) ([]float32, bool) {
	var out struct {
		EmbeddingB64 string `json:"speaker_embedding_b64"`
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, false
	}
	if out.EmbeddingB64 == "" {
		return nil, false
	}
	values, err := decodePCM(out.EmbeddingB64)
	if err != nil || len(values) == 0 {
		return nil, false
	}
	return values, true
}

// referenceHash 参考音频字节的内容哈希。
func referenceHash(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// decodePCM 把 base64 的小端 float32 数组还原为采样。
func decodePCM(b64 string) ([]float32, error) {
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return nil, fmt.Errorf("PCM base64 解码失败: %w", err)
	}
	if len(raw)%4 != 0 {
		return nil, fmt.Errorf("PCM 长度非法: %d", len(raw))
	}
	out := make([]float32, len(raw)/4)
	for i := range out {
		out[i] = math.Float32frombits(binary.LittleEndian.Uint32(raw[i*4:]))
	}
	return out, nil
}

// ensureReferenceCacheLocked 首次访问时读盘；调用方需持有锁。
func ensureReferenceCacheLocked() {
	if referenceCache.loaded {
		return
	}
	referenceCache.loaded = true
	referenceCache.state = referenceCacheState{Version: referenceCacheVersion}
	raw, ok := persistence.ReadFileBytes(referenceCacheFile)
	if !ok {
		return
	}
	saved, err := decodeReferenceCache(raw)
	if err != nil {
		logger.Warn(referenceCacheModule, "缓存文件不可用，按空缓存继续: %v", err)
		return
	}
	if saved.Samples == nil {
		saved.Samples = make(map[string]referenceSample)
	}
	if saved.Speakers == nil {
		saved.Speakers = make(map[string]referenceSpeaker)
	}
	saved.Version = referenceCacheVersion
	referenceCache.state = saved
}

// saveReferenceCacheLocked 整体落盘；调用方需持有锁。
func saveReferenceCacheLocked() {
	referenceCache.state.Version = referenceCacheVersion
	if err := persistence.WriteFileAtomic(referenceCacheFile, encodeReferenceCache(referenceCache.state)); err != nil {
		logger.Warn(referenceCacheModule, "缓存写入失败: %v", err)
	}
}

// evictReferenceSamplesLocked 按最近使用时间淘汰超限的解码采样。
func evictReferenceSamplesLocked() {
	keys := make([]string, 0, len(referenceCache.state.Samples))
	for key := range referenceCache.state.Samples {
		keys = append(keys, key)
	}
	evictByUsedAt(keys, referenceSampleLimit, func(k string) int64 {
		return referenceCache.state.Samples[k].UsedAt
	}, func(k string) {
		delete(referenceCache.state.Samples, k)
	})
}

// evictReferenceSpeakersLocked 按最近使用时间淘汰超限的 speaker embedding。
func evictReferenceSpeakersLocked() {
	keys := make([]string, 0, len(referenceCache.state.Speakers))
	for key := range referenceCache.state.Speakers {
		keys = append(keys, key)
	}
	evictByUsedAt(keys, referenceSpeakerLimit, func(k string) int64 {
		return referenceCache.state.Speakers[k].UsedAt
	}, func(k string) {
		delete(referenceCache.state.Speakers, k)
	})
}

// evictByUsedAt 条目超限时删除最久未用的条目。
func evictByUsedAt(keys []string, limit int, usedAt func(string) int64, remove func(string)) {
	if len(keys) <= limit {
		return
	}
	sort.Slice(keys, func(i, j int) bool { return usedAt(keys[i]) < usedAt(keys[j]) })
	for i := 0; i < len(keys)-limit; i++ {
		remove(keys[i])
	}
}
