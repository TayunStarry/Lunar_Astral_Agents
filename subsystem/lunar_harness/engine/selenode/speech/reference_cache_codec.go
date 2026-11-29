package speech

// reference_cache_codec.go 参考音频缓存的二进制编解码。
//
// 文件布局（全部小端）：
//
//	magic   "LTTS"（4 字节）
//	version uint32
//	samples uint32   条目数
//	speakers uint32  条目数
//	samples[i]:  key(string) rate(uint32) usedAt(int64) count(uint32) float32[count]
//	speakers[i]: key(string) usedAt(int64) count(uint32) float32[count]
//	string: uint32 字节长度 + UTF-8 字节
//
// 浮点采样直接按 float32 落盘，不再经过 base64：体积约为 JSON 的三分之一，
// 读取时也少一次解码，连续合成与重启后取用都更快。

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
)

// referenceCacheMagic 文件标识：四个字节便于人工与工具识别缓存类型。
const referenceCacheMagic = "LTTS"

// referenceCacheReader 二进制读取游标；任一读取失败后保持 err，后续调用返回零值。
type referenceCacheReader struct {
	raw []byte
	pos int
	err error
}

// u32 读取一个 uint32。
func (r *referenceCacheReader) u32() uint32 {
	if r.err != nil {
		return 0
	}
	if r.pos+4 > len(r.raw) {
		r.err = fmt.Errorf("缓存文件被截断")
		return 0
	}
	value := binary.LittleEndian.Uint32(r.raw[r.pos:])
	r.pos += 4
	return value
}

// i64 读取一个 int64。
func (r *referenceCacheReader) i64() int64 {
	if r.err != nil {
		return 0
	}
	if r.pos+8 > len(r.raw) {
		r.err = fmt.Errorf("缓存文件被截断")
		return 0
	}
	value := int64(binary.LittleEndian.Uint64(r.raw[r.pos:]))
	r.pos += 8
	return value
}

// str 读取一个长度前缀字符串。
func (r *referenceCacheReader) str() string {
	n := int(r.u32())
	if r.err != nil {
		return ""
	}
	if n < 0 || r.pos+n > len(r.raw) {
		r.err = fmt.Errorf("缓存文件字符串越界")
		return ""
	}
	value := string(r.raw[r.pos : r.pos+n])
	r.pos += n
	return value
}

// floats 读取一段 float32 采样。
func (r *referenceCacheReader) floats() []float32 {
	n := int(r.u32())
	if r.err != nil {
		return nil
	}
	if n < 0 || r.pos+4*n > len(r.raw) {
		r.err = fmt.Errorf("缓存文件采样越界")
		return nil
	}
	out := make([]float32, n)
	for i := 0; i < n; i++ {
		out[i] = math.Float32frombits(binary.LittleEndian.Uint32(r.raw[r.pos+i*4:]))
	}
	r.pos += 4 * n
	return out
}

// encodeReferenceCache 把缓存编码为二进制字节。
func encodeReferenceCache(state referenceCacheState) []byte {
	var buf bytes.Buffer
	buf.WriteString(referenceCacheMagic)
	writeU32(&buf, referenceCacheVersion)
	writeU32(&buf, uint32(len(state.Samples)))
	writeU32(&buf, uint32(len(state.Speakers)))
	for key, entry := range state.Samples {
		writeString(&buf, key)
		writeU32(&buf, uint32(entry.Rate))
		writeI64(&buf, entry.UsedAt)
		writeFloats(&buf, entry.PCM)
	}
	for key, entry := range state.Speakers {
		writeString(&buf, key)
		writeI64(&buf, entry.UsedAt)
		writeFloats(&buf, entry.Values)
	}
	return buf.Bytes()
}

// decodeReferenceCache 解码二进制字节；标识或版本不符时返回错误。
func decodeReferenceCache(raw []byte) (referenceCacheState, error) {
	state := referenceCacheState{}
	if len(raw) < len(referenceCacheMagic)+12 || !bytes.HasPrefix(raw, []byte(referenceCacheMagic)) {
		return state, fmt.Errorf("不是参考音频缓存文件")
	}
	r := &referenceCacheReader{raw: raw, pos: len(referenceCacheMagic)}
	if version := r.u32(); r.err == nil && version != referenceCacheVersion {
		return state, fmt.Errorf("缓存版本不匹配（文件 %d，当前 %d）", version, referenceCacheVersion)
	}
	nSamples := int(r.u32())
	nSpeakers := int(r.u32())
	if r.err != nil {
		return state, r.err
	}
	state.Samples = make(map[string]referenceSample, nSamples)
	for i := 0; i < nSamples && r.err == nil; i++ {
		key := r.str()
		rate := int(r.u32())
		usedAt := r.i64()
		pcm := r.floats()
		if r.err != nil {
			break
		}
		state.Samples[key] = referenceSample{Rate: rate, PCM: pcm, UsedAt: usedAt}
	}
	state.Speakers = make(map[string]referenceSpeaker, nSpeakers)
	for i := 0; i < nSpeakers && r.err == nil; i++ {
		key := r.str()
		usedAt := r.i64()
		values := r.floats()
		if r.err != nil {
			break
		}
		state.Speakers[key] = referenceSpeaker{Values: values, UsedAt: usedAt}
	}
	if r.err != nil {
		return referenceCacheState{}, r.err
	}
	return state, nil
}

// writeU32 写入一个 uint32。
func writeU32(buf *bytes.Buffer, value uint32) {
	var raw [4]byte
	binary.LittleEndian.PutUint32(raw[:], value)
	buf.Write(raw[:])
}

// writeI64 写入一个 int64。
func writeI64(buf *bytes.Buffer, value int64) {
	var raw [8]byte
	binary.LittleEndian.PutUint64(raw[:], uint64(value))
	buf.Write(raw[:])
}

// writeString 写入长度前缀字符串。
func writeString(buf *bytes.Buffer, value string) {
	writeU32(buf, uint32(len(value)))
	buf.WriteString(value)
}

// writeFloats 写入一段 float32 采样（长度前缀 + 小端字节）。
func writeFloats(buf *bytes.Buffer, values []float32) {
	writeU32(buf, uint32(len(values)))
	var raw [4]byte
	for _, value := range values {
		binary.LittleEndian.PutUint32(raw[:], math.Float32bits(value))
		buf.Write(raw[:])
	}
}
