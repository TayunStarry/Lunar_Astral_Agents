package AudioAligner

// agent.go 音频对齐与人声分离智能体。
//
// 两者都是 CPU 侧确定性推理，不经聊天模板：歌词逐字文本与时频数据由本包
// 组织成 JSON，经 protocol/agentbase 的进程内入口交给主库 selenode_runtime.dll；
// 引擎只负责取回结果，不在 engine 层直接发起模型调用。

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"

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

// separateResult 原生人声分离返回的 16kHz 单声道音频。
type separateResult struct {
	SampleRate int    `json:"sample_rate"`
	NSamples   int64  `json:"n_samples"`
	SamplesB64 string `json:"samples_b64"`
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

// Separate 人声分离：返回 16kHz 单声道人声。
func Separate(ctx context.Context, trackPath string) ([]float32, error) {
	if trackPath == "" {
		return nil, fmt.Errorf("缺少整曲路径")
	}
	payload, err := json.Marshal(map[string]string{"audio_path": trackPath})
	if err != nil {
		return nil, err
	}
	raw, err := agentbase.SeparateVocals(ctx, string(payload))
	if err != nil {
		return nil, fmt.Errorf("人声分离失败: %w", err)
	}
	var result separateResult
	if err := json.Unmarshal([]byte(raw), &result); err != nil {
		return nil, fmt.Errorf("解析分离结果失败: %w", err)
	}
	if result.SampleRate != 16000 {
		return nil, fmt.Errorf("分离音频采样率异常: %d", result.SampleRate)
	}
	return decodeSamples(result.SamplesB64)
}

// encodeSamples 把 float32 音频编码为小端 base64。
func encodeSamples(samples []float32) string {
	buf := make([]byte, len(samples)*4)
	for i, v := range samples {
		binary.LittleEndian.PutUint32(buf[i*4:], math.Float32bits(v))
	}
	return base64.StdEncoding.EncodeToString(buf)
}

// decodeSamples 解码小端 base64 的 float32 音频。
func decodeSamples(text string) ([]float32, error) {
	raw, err := base64.StdEncoding.DecodeString(text)
	if err != nil {
		return nil, fmt.Errorf("解码音频失败: %w", err)
	}
	if len(raw)%4 != 0 {
		return nil, fmt.Errorf("音频字节数不是 4 的倍数")
	}
	out := make([]float32, len(raw)/4)
	for i := range out {
		out[i] = math.Float32frombits(binary.LittleEndian.Uint32(raw[i*4:]))
	}
	return out, nil
}
