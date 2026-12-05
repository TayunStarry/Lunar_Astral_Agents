package Vision

// video_audio.go 视频音轨：抽音轨 → 人声分离 → 语音识别 → 强制对齐
//
// 观看一个切片时顺带把这一片的声音听一遍：原生媒体层按切片时间窗抽出 16kHz
// 单声道音轨，人声分离去掉伴奏，短时能量检测确认这一段确实有人说话，再交给
// ASR 识别；识别出的文本按逐字送强制对齐拿真实时间点。
// 结果以「【本片语音】…」并入该切片的观看材料，和画面一起交给视觉模型，
// 因此写回资源描述时声音与画面是同一份记忆。
//
// 任一步（抽音轨 / 分离 / 识别 / 对齐）不可用都只是少一段声音材料，
// 不影响画面观看，也不阻断调用链。

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"strings"

	"LunarSubsystem/LunarHarness/agents/AudioAligner"
	"LunarSubsystem/LunarHarness/agents/AudioTranscriber"
	"LunarSubsystem/LunarHarness/engine/console/logger"
	"LunarSubsystem/LunarHarness/engine/lyricsync"
	"LunarSubsystem/LunarHarness/engine/resource"
	"LunarSubsystem/LunarHarness/engine/selenode/runtime"
	"LunarSubsystem/LunarHarness/protocol/agentbase"
)

const (
	// speechSampleRate 音轨抽取、分离、对齐三处统一使用 16kHz 单声道。
	speechSampleRate = 16000
	// separationResultRate 原生人声分离固定返回 16kHz。
	separationResultRate = 16000
)

// sliceSpeech 听一个视频切片的音轨，返回可并入观看材料的语音段落；
// 没有音轨、没有人声或链路不可用时返回空串。
func sliceSpeech(res resource.Resource, start, end float64) string {
	// 动图没有音轨，直接跳过。
	if res.Kind != resource.KindVideo {
		return ""
	}
	source := mediaURLFor(res)
	wavB64, err := runtime.MediaAudioWindow(source, int64(math.Round(start*1000)),
		int64(math.Round(end*1000)))
	if err != nil || strings.TrimSpace(wavB64) == "" {
		if err != nil {
			logger.Warn("CrystalAstral", "语音理解：%s 第 %.0f–%.0f 秒抽音轨失败: %v", res.Handle,
				start, end, err)
		}
		return ""
	}
	wav, err := base64.StdEncoding.DecodeString(wavB64)
	if err != nil {
		return ""
	}
	sliceSamples := decodePCM16Wav(wav)
	if len(sliceSamples) == 0 {
		logger.Warn("CrystalAstral", "语音理解：%s 第 %.0f–%.0f 秒音轨为空", res.Handle, start, end)
		return ""
	}

	// 人声分离：分离不可用时退回原始音轨，只是失去降伴奏这一步。
	voiceWav, voiceSamples := separateSlice(wav, sliceSamples)
	if len(voiceSamples) == 0 {
		return ""
	}
	spanStart, spanEnd, hasSpeech := lyricsync.SpeechSpan(voiceSamples, separationResultRate)
	if !hasSpeech {
		// 整片没有人声（纯音乐/环境音）：不当成转写失败，只是没有语音材料。
		return ""
	}

	transcript := transcribeSlice(voiceWav)
	if transcript == "" {
		return ""
	}
	firstWord, aligned := alignSlice(sliceSamples, transcript)
	return formatSliceSpeech(transcript, spanStart, spanEnd, firstWord, aligned)
}

// separateSlice 把切片音轨拆出人声，返回人声 WAV（base64）与 16kHz 采样。
// 分离不可用或失败时退回原始音轨（wav 与 sliceSamples 原样返回）。
func separateSlice(wav []byte, sliceSamples []float32) (string, []float32) {
	fallback := base64.StdEncoding.EncodeToString(wav)
	if !agentbase.NativeSeparateEnabled() {
		return fallback, sliceSamples
	}
	path, err := writeTempWav(wav)
	if err != nil {
		return fallback, sliceSamples
	}
	defer os.Remove(path)

	payload := fmt.Sprintf(`{"audio_path":%q}`, path)
	raw, err := agentbase.SeparateVocals(context.Background(), payload)
	if err != nil {
		logger.Warn("CrystalAstral", "语音理解：人声分离失败，改用原始音轨: %v", err)
		return fallback, sliceSamples
	}
	var result struct {
		SampleRate int    `json:"sample_rate"`
		SamplesB64 string `json:"samples_b64"`
	}
	if err := json.Unmarshal([]byte(raw), &result); err != nil || result.SampleRate <= 0 ||
		result.SampleRate != separationResultRate {
		logger.Warn("CrystalAstral", "语音理解：人声分离结果不可用，改用原始音轨")
		return fallback, sliceSamples
	}
	samples, err := decodeSamples(result.SamplesB64)
	if err != nil || len(samples) == 0 {
		return fallback, sliceSamples
	}
	return base64.StdEncoding.EncodeToString(encodePCM16Wav(samples)), samples
}

// transcribeSlice 用 ASR 模型识别一段 16kHz 单声道 WAV（base64）。
func transcribeSlice(wavB64 string) string {
	text, err := AudioTranscriber.Transcribe(wavB64)
	if err != nil {
		logger.Warn("CrystalAstral", "语音理解：转写失败: %v", err)
		return ""
	}
	return strings.TrimSpace(text)
}

// alignSlice 用强制对齐给整片音轨上的转写文本打时间点，返回首字起唱秒。
// ok=false 表示对齐不可用或结果不可信，调用方只保留文本。
func alignSlice(sliceSamples []float32, transcript string) (first float64, ok bool) {
	norm := lyricsync.Normalize(transcript)
	if norm == "" {
		return 0, false
	}
	chars := make([]string, 0, len([]rune(norm)))
	for _, r := range norm {
		chars = append(chars, string(r))
	}
	words, err := AudioAligner.Align(context.Background(), lyricsync.AlignRequest{
		Samples: sliceSamples,
		Text:    strings.Join(chars, " "),
	})
	if err != nil || len(words) != len(chars) {
		return 0, false
	}
	start := words[0].Start
	if math.IsNaN(start) || math.IsInf(start, 0) || start < 0 {
		return 0, false
	}
	return start, true
}

// formatSliceSpeech 把转写文本与时间信息拼成交给视觉模型的一段材料。
func formatSliceSpeech(transcript string, spanStart, spanEnd, firstWord float64, aligned bool) string {
	var b strings.Builder
	b.WriteString("【本片语音】")
	b.WriteString(transcript)
	if spanEnd > spanStart {
		fmt.Fprintf(&b, "\n（本片人声 %.1f–%.1f 秒", spanStart, spanEnd)
		if aligned {
			fmt.Fprintf(&b, "，首句起于 %.1f 秒", firstWord)
		}
		b.WriteString("）")
	}
	return b.String()
}

// writeTempWav 把人声分离需要的 WAV 字节落到临时文件，返回路径。
func writeTempWav(data []byte) (string, error) {
	f, err := os.CreateTemp("", "slice_*.wav")
	if err != nil {
		return "", err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		os.Remove(f.Name())
		return "", err
	}
	if err := f.Close(); err != nil {
		os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

// decodePCM16Wav 读 16kHz 单声道 PCM16 WAV 的采样为 float32。
func decodePCM16Wav(data []byte) []float32 {
	payload := wavPayload(data, 16)
	if len(payload) < 2 {
		return nil
	}
	out := make([]float32, len(payload)/2)
	for i := range out {
		v := int16(binary.LittleEndian.Uint16(payload[i*2:]))
		out[i] = float32(v) / 32768.0
	}
	return out
}

// encodePCM16Wav 把 16kHz 单声道 float32 采样打包成 PCM16 WAV。
func encodePCM16Wav(samples []float32) []byte {
	data := make([]byte, len(samples)*2)
	for i, v := range samples {
		scaled := math.Max(-1, math.Min(1, float64(v)))
		binary.LittleEndian.PutUint16(data[i*2:], uint16(int16(math.Round(scaled*32767))))
	}
	out := make([]byte, 44+len(data))
	copy(out[0:4], "RIFF")
	binary.LittleEndian.PutUint32(out[4:8], uint32(36+len(data)))
	copy(out[8:12], "WAVE")
	copy(out[12:16], "fmt ")
	binary.LittleEndian.PutUint32(out[16:20], 16)
	binary.LittleEndian.PutUint16(out[20:22], 1) // PCM
	binary.LittleEndian.PutUint16(out[22:24], 1) // 单声道
	binary.LittleEndian.PutUint32(out[24:28], speechSampleRate)
	binary.LittleEndian.PutUint32(out[28:32], speechSampleRate*2)
	binary.LittleEndian.PutUint16(out[32:34], 2)
	binary.LittleEndian.PutUint16(out[34:36], 16)
	copy(out[36:40], "data")
	binary.LittleEndian.PutUint32(out[40:44], uint32(len(data)))
	copy(out[44:], data)
	return out
}

// wavPayload 取出 WAV 的 data 段；位深与预期不一致时返回 nil。
func wavPayload(data []byte, bits int) []byte {
	if len(data) < 12 || string(data[0:4]) != "RIFF" || string(data[8:12]) != "WAVE" {
		return nil
	}
	pos := 12
	for pos+8 <= len(data) {
		id := string(data[pos : pos+4])
		size := int(binary.LittleEndian.Uint32(data[pos+4 : pos+8]))
		body := pos + 8
		if id == "fmt " && body+16 <= len(data) {
			if int(binary.LittleEndian.Uint16(data[body+14:body+16])) != bits {
				return nil
			}
		}
		if id == "data" {
			if body+size > len(data) {
				size = len(data) - body
			}
			return data[body : body+size]
		}
		pos = body + size
		if size%2 == 1 {
			pos++
		}
	}
	return nil
}

// decodeSamples 解码小端 base64 的 float32 音频（人声分离的返回格式）。
func decodeSamples(text string) ([]float32, error) {
	raw, err := base64.StdEncoding.DecodeString(text)
	if err != nil {
		return nil, err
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
