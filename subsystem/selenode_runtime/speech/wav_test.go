package speech

import "testing"

// TestLoadWAVMono24kRejectsTruncatedFmt 畸形 WAV（fmt 块被截断）必须返回错误而不是越界崩溃。
func TestLoadWAVMono24kRejectsTruncatedFmt(t *testing.T) {
	data := make([]byte, 32)
	copy(data[0:4], "RIFF")
	copy(data[8:12], "WAVE")
	copy(data[12:16], "fmt ")
	// 声明 fmt 块 16 字节，但文件在块头后只剩 4 字节。
	data[16] = 16
	_, err := loadWAVMono24k(data)
	if err == nil {
		t.Fatal("截断的 fmt 块应返回错误")
	}
}

// TestLoadWAVMono24kDecodesPCM16 基本 PCM16 单声道解码路径保持正确。
func TestLoadWAVMono24kDecodesPCM16(t *testing.T) {
	pcm := []byte{0x00, 0x00, 0x00, 0x40, 0x00, 0xC0} // 0, 0.5, -0.5
	data := make([]byte, 0, 44+len(pcm))
	data = append(data, "RIFF"...)
	data = append(data, uint32ToLE(36+len(pcm))...)
	data = append(data, "WAVE"...)
	data = append(data, "fmt "...)
	data = append(data, 16, 0, 0, 0)
	data = append(data, 1, 0)             // PCM
	data = append(data, 1, 0)             // mono
	data = append(data, 0xC0, 0x5D, 0, 0) // 24000 Hz
	data = append(data, 0, 0, 0, 0)       // byte rate
	data = append(data, 2, 0)             // block align
	data = append(data, 16, 0)            // 16 bits
	data = append(data, "data"...)
	data = append(data, uint32ToLE(len(pcm))...)
	data = append(data, pcm...)

	samples, err := loadWAVMono24k(data)
	if err != nil {
		t.Fatalf("解码失败: %v", err)
	}
	if len(samples) != 3 {
		t.Fatalf("期望 3 个采样，得到 %d", len(samples))
	}
	if samples[0] != 0 || samples[1] != 0.5 || samples[2] != -0.5 {
		t.Fatalf("采样值错误: %v", samples)
	}
}

func uint32ToLE(v int) []byte {
	return []byte{byte(v), byte(v >> 8), byte(v >> 16), byte(v >> 24)}
}
