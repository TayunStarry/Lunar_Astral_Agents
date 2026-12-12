package broadcaster

import (
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"math"
)

// EncodePCMToWAV 将单声道 float32 采样编码为 16bit PCM WAV。
func EncodePCMToWAV(samples []float32, sampleRate int) []byte {
	pcm := make([]byte, len(samples)*2)
	for i, sample := range samples {
		v := int32(math.Round(float64(sample) * 32767.0))
		if v > 32767 {
			v = 32767
		} else if v < -32768 {
			v = -32768
		}
		binary.LittleEndian.PutUint16(pcm[i*2:], uint16(int16(v)))
	}
	return encodePCM16WAV(pcm, sampleRate)
}

// encodePCM16WAV 给已编码的单声道 16bit PCM 数据补一份标准 WAV 头。
func encodePCM16WAV(pcm []byte, sampleRate int) []byte {
	const channels = 1
	const bitsPerSample = 16
	byteRate := sampleRate * channels * bitsPerSample / 8
	blockAlign := channels * bitsPerSample / 8
	buf := make([]byte, 44+len(pcm))
	copy(buf[0:4], "RIFF")
	binary.LittleEndian.PutUint32(buf[4:], uint32(36+len(pcm)))
	copy(buf[8:12], "WAVE")
	copy(buf[12:16], "fmt ")
	binary.LittleEndian.PutUint32(buf[16:], 16)
	binary.LittleEndian.PutUint16(buf[20:], 1)
	binary.LittleEndian.PutUint16(buf[22:], channels)
	binary.LittleEndian.PutUint32(buf[24:], uint32(sampleRate))
	binary.LittleEndian.PutUint32(buf[28:], uint32(byteRate))
	binary.LittleEndian.PutUint16(buf[32:], uint16(blockAlign))
	binary.LittleEndian.PutUint16(buf[34:], bitsPerSample)
	copy(buf[36:40], "data")
	binary.LittleEndian.PutUint32(buf[40:], uint32(len(pcm)))
	copy(buf[44:], pcm)
	return buf
}

// decodeWAVPCM16 读取合成结果中的标准 PCM16 WAV 数据区。
// 只接受本模块 EncodePCMToWAV 产出的单声道 PCM，不引入额外音频格式解析。
func decodeWAVPCM16(encoded string) ([]byte, int, error) {
	wav, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, 0, fmt.Errorf("WAV base64 解码失败: %w", err)
	}
	if len(wav) < 44 || string(wav[0:4]) != "RIFF" || string(wav[8:12]) != "WAVE" {
		return nil, 0, fmt.Errorf("不是有效 WAV")
	}
	if binary.LittleEndian.Uint16(wav[20:22]) != 1 ||
		binary.LittleEndian.Uint16(wav[22:24]) != 1 ||
		binary.LittleEndian.Uint16(wav[34:36]) != 16 {
		return nil, 0, fmt.Errorf("仅支持单声道 PCM16 WAV")
	}
	rate := int(binary.LittleEndian.Uint32(wav[24:28]))
	if rate <= 0 {
		return nil, 0, fmt.Errorf("采样率非法: %d", rate)
	}
	dataSize := int(binary.LittleEndian.Uint32(wav[40:44]))
	if dataSize <= 0 || len(wav) < 44+dataSize {
		return nil, 0, fmt.Errorf("WAV 数据区长度非法: %d", dataSize)
	}
	pcm := make([]byte, dataSize)
	copy(pcm, wav[44:44+dataSize])
	return pcm, rate, nil
}
