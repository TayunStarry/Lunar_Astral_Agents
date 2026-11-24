package speech

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"math"
)

// loadWAVMono24k 把 WAV 字节转为 24kHz 单声道 float32 采样（[-1,1]）。
// 支持 PCM16 / Float32，多声道混单，其他采样率线性重采样。
func loadWAVMono24k(data []byte) ([]float32, error) {
	if len(data) < 44 {
		return nil, fmt.Errorf("数据过小，不是有效的 WAV")
	}
	if string(data[0:4]) != "RIFF" || string(data[8:12]) != "WAVE" {
		return nil, fmt.Errorf("不是 RIFF/WAVE 文件")
	}

	var audioFormat, channels, bitsPerSample uint16
	var sampleRate uint32
	var pcm []byte
	var isFloat bool
	off := 12
	for off+8 <= len(data) {
		id := string(data[off : off+4])
		size := int(binary.LittleEndian.Uint32(data[off+4 : off+8]))
		body := off + 8
		if body+size > len(data) {
			size = len(data) - body
		}
		switch id {
		case "fmt ":
			audioFormat = binary.LittleEndian.Uint16(data[body:])
			channels = binary.LittleEndian.Uint16(data[body+2:])
			sampleRate = binary.LittleEndian.Uint32(data[body+4:])
			bitsPerSample = binary.LittleEndian.Uint16(data[body+14:])
			isFloat = audioFormat == 3
		case "data":
			pcm = data[body : body+size]
		}
		off = body + size
		if size%2 == 1 {
			off++
		}
	}
	if len(pcm) == 0 {
		return nil, fmt.Errorf("缺少 data 块")
	}
	if channels == 0 {
		return nil, fmt.Errorf("无效的声道数")
	}

	var samples []float32
	switch {
	case isFloat && bitsPerSample == 32:
		n := len(pcm) / 4
		samples = make([]float32, n)
		for i := 0; i < n; i++ {
			samples[i] = math.Float32frombits(binary.LittleEndian.Uint32(pcm[i*4:]))
		}
	case !isFloat && bitsPerSample == 16:
		n := len(pcm) / 2
		samples = make([]float32, n)
		for i := 0; i < n; i++ {
			samples[i] = float32(int16(binary.LittleEndian.Uint16(pcm[i*2:]))) / 32768.0
		}
	default:
		return nil, fmt.Errorf("不支持的格式: format=%d bits=%d（仅支持 PCM16/Float32）", audioFormat, bitsPerSample)
	}

	if channels > 1 {
		n := len(samples) / int(channels)
		mono := make([]float32, n)
		for i := 0; i < n; i++ {
			var sum float32
			for c := 0; c < int(channels); c++ {
				sum += samples[i*int(channels)+c]
			}
			mono[i] = sum / float32(channels)
		}
		samples = mono
	}

	if sampleRate != SampleRate {
		samples = resampleLinear(samples, int(sampleRate), SampleRate)
	}
	return samples, nil
}

// cachedRefSamples 解码参考音频并按内容哈希缓存 24kHz 单声道采样。
func cachedRefSamples(data []byte) ([]float32, error) {
	sum := sha256.Sum256(data)
	key := hex.EncodeToString(sum[:])

	refSampleCache.mu.Lock()
	if samples, ok := refSampleCache.items[key]; ok {
		refSampleCache.mu.Unlock()
		return samples, nil
	}
	refSampleCache.mu.Unlock()

	samples, err := loadWAVMono24k(data)
	if err != nil {
		return nil, err
	}

	refSampleCache.mu.Lock()
	if refSampleCache.items == nil {
		refSampleCache.items = make(map[string][]float32)
	}
	refSampleCache.items[key] = samples
	refSampleCache.mu.Unlock()
	return samples, nil
}

// resampleLinear 线性插值重采样。
func resampleLinear(src []float32, from, to int) []float32 {
	if from <= 0 || to <= 0 || len(src) == 0 || from == to {
		return src
	}
	outLen := int(float64(len(src)) * float64(to) / float64(from))
	out := make([]float32, outLen)
	ratio := float64(from) / float64(to)
	for i := range out {
		pos := float64(i) * ratio
		i0 := int(pos)
		if i0 >= len(src)-1 {
			out[i] = src[len(src)-1]
			continue
		}
		frac := float32(pos - float64(i0))
		out[i] = src[i0]*(1-frac) + src[i0+1]*frac
	}
	return out
}
