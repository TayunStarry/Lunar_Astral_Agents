package AudioAligner

// agent.go 音频对齐与人声分离智能体。
//
// 两者都是 CPU 侧确定性推理，不经聊天模板：歌词逐字文本与时频数据由本包
// 组织成 JSON，经 protocol/agentbase 的统一协议入口交给主库 selenode_runtime.dll；
// 引擎只负责取回结果，不在 engine 层直接发起模型调用。

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"os"

	"LunarSubsystem/LunarHarness/engine/lyricsync"
	"LunarSubsystem/LunarHarness/protocol/agentbase"
)

// AgentID 智能体标识
const AgentID = "audio_aligner"

// alignResult 原生对齐返回的词级时间戳。
type alignResult struct {
	Words []struct {
		Word  string  `json:"w"`
		Start float64 `json:"s"`
		End   float64 `json:"e"`
	} `json:"words"`
	TotalMS float64 `json:"total_ms"`
}

// Align 强制对齐：Samples 非空时按 16kHz 单声道直接送音频，
// 否则由原生层读取 TrackPath 并重采样切片。
func Align(ctx context.Context, req lyricsync.AlignRequest) ([]lyricsync.Word, error) {
	body := map[string]any{"text": req.Text}
	if len(req.Samples) > 0 {
		body["audio_b64"] = encodeSamples(req.Samples)
	} else {
		body["audio_path"] = req.TrackPath
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("组装对齐请求失败: %w", err)
	}
	raw, err := agentbase.AlignLyrics(ctx, string(payload))
	if err != nil {
		return nil, fmt.Errorf("歌词强制对齐失败: %w", err)
	}
	var result alignResult
	if err := json.Unmarshal([]byte(raw), &result); err != nil {
		return nil, fmt.Errorf("解析对齐结果失败: %w", err)
	}
	words := make([]lyricsync.Word, 0, len(result.Words))
	for _, item := range result.Words {
		words = append(words, lyricsync.Word{Text: item.Word, Start: item.Start, End: item.End})
	}
	return words, nil
}

// Separate 人声分离：经统一 type=spleeter 提取人声，返回 16kHz 单声道采样。
func Separate(ctx context.Context, trackPath string) ([]float32, error) {
	if trackPath == "" {
		return nil, fmt.Errorf("缺少整曲路径")
	}
	vocalsPath, err := agentbase.PriorSeparate(ctx, trackPath, "")
	if err != nil {
		return nil, fmt.Errorf("人声分离失败: %w", err)
	}
	defer os.Remove(vocalsPath)
	raw, err := os.ReadFile(vocalsPath)
	if err != nil {
		return nil, fmt.Errorf("读取人声文件失败: %w", err)
	}
	return decodePCM16WAV16k(raw)
}

// decodePCM16WAV16k 解析 16kHz 单声道 PCM16 WAV 为 float32 采样。
func decodePCM16WAV16k(data []byte) ([]float32, error) {
	if len(data) < 44 || string(data[0:4]) != "RIFF" || string(data[8:12]) != "WAVE" {
		return nil, fmt.Errorf("人声文件不是有效 WAV")
	}
	sampleRate, channels, bits := 0, 0, 0
	var pcm []byte
	for offset := 12; offset+8 <= len(data); {
		chunkID := string(data[offset : offset+4])
		chunkSize := int(binary.LittleEndian.Uint32(data[offset+4 : offset+8]))
		bodyStart := offset + 8
		bodyEnd := bodyStart + chunkSize
		if chunkSize < 0 || bodyEnd > len(data) {
			bodyEnd = len(data)
		}
		switch chunkID {
		case "fmt ":
			if bodyEnd-bodyStart >= 16 {
				channels = int(binary.LittleEndian.Uint16(data[bodyStart+2 : bodyStart+4]))
				sampleRate = int(binary.LittleEndian.Uint32(data[bodyStart+4 : bodyStart+8]))
				bits = int(binary.LittleEndian.Uint16(data[bodyStart+14 : bodyStart+16]))
			}
		case "data":
			pcm = data[bodyStart:bodyEnd]
		}
		if chunkSize%2 == 1 {
			chunkSize++
		}
		offset = bodyStart + chunkSize
	}
	if sampleRate != 16000 || channels != 1 || bits != 16 {
		return nil, fmt.Errorf("人声格式异常: rate=%d channels=%d bits=%d", sampleRate, channels, bits)
	}
	if len(pcm)%2 != 0 || len(pcm) == 0 {
		return nil, fmt.Errorf("人声 PCM 长度异常: %d", len(pcm))
	}
	out := make([]float32, len(pcm)/2)
	for i := range out {
		v := int16(binary.LittleEndian.Uint16(pcm[i*2 : i*2+2]))
		out[i] = float32(v) / 32768.0
	}
	return out, nil
}

// encodeSamples 把 float32 音频编码为小端 base64。
func encodeSamples(samples []float32) string {
	buf := make([]byte, len(samples)*4)
	for i, v := range samples {
		binary.LittleEndian.PutUint32(buf[i*4:], math.Float32bits(v))
	}
	return base64.StdEncoding.EncodeToString(buf)
}