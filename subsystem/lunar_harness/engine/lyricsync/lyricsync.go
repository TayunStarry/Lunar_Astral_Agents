// Package lyricsync 用强制对齐模型校准歌曲里歌词的实际演唱位置。
//
// 时间轴不能只按字词权重按比例铺：音乐生成模型的前奏 / 尾声长度由结构段
// 决定，与整曲时长的比例无关（实测 66 秒曲子前奏约 16 秒、尾声约 8 秒），
// 按比例分配会让歌词整体提前一句甚至更多。
//
// 这里改为「强制对齐」：
//  1. 人声分离（可选）把整曲拆出人声音轨，用语音活动检测确定真正的人声区间；
//  2. 歌词逐字（字与字之间加空格）与整曲一起交给 Qwen3-ForcedAligner，
//     模型一次前向为每个字预测起止时间；
//  3. 按行聚合：每行第一个字的起点就是这一行的起唱时间；
//  4. 任何一步失败都返回 ok=false，由调用方退回按字词权重的估算时间轴。
//
// 人声只用于定位人声区间与校正首行：实测把伴奏完全去掉后，对齐模型对
// 前段的字会成片退回 0 秒（LIS 后处理把整段判成同一时刻），而带伴奏的
// 整曲反而稳定，所以时间戳仍以整曲推理结果为准。
package lyricsync

import (
	"context"
	"encoding/binary"
	"math"
	"os"
	"strings"
	"unicode"
)

// minVocalSpanSeconds 人声区间短于该值时视为分离/检测不可靠。
const minVocalSpanSeconds = 1.0

// vadFrameSeconds 语音活动检测的帧长。
const vadFrameSeconds = 0.02

// vadThresholdRatio 帧能量阈值：相对最响帧的比例。
const vadThresholdRatio = 0.04

// Align 返回每行歌词的实际开始秒数与演唱结束秒数。
// ok=false 表示对齐能力不可用、模型输出不可信或上下文已取消，
// 调用方应退回估算时间轴。
func Align(ctx context.Context, trackPath string, lines []string) (starts []float64, vocalEnd float64, ok bool) {
	if AlignFunc == nil || len(lines) == 0 {
		return nil, 0, false
	}
	if ctx.Err() != nil {
		return nil, 0, false
	}

	norm := make([]string, len(lines))
	totalChars := 0
	for i, line := range lines {
		norm[i] = normalizeText(line)
		if norm[i] == "" {
			return nil, 0, false
		}
		totalChars += len([]rune(norm[i]))
	}

	// 1) 人声分离只用于定位人声区间：分离失败不影响主流程，
	//    只是失去首行校正能力。
	spanStart, spanEnd := 0.0, 0.0
	if SeparateFunc != nil {
		if vocals, err := SeparateFunc(ctx, trackPath); err == nil {
			if s, e, good := vocalSpan(vocals, 16000); good {
				spanStart, spanEnd = s, e
			}
		}
	}

	// 2) 整曲强制对齐。
	text := strings.Join(splitChars(norm), " ")
	words, err := AlignFunc(ctx, AlignRequest{TrackPath: trackPath, Text: text})
	if err != nil || len(words) != totalChars {
		return nil, 0, false
	}

	// 3) 按行聚合：每行第一个字的起点。
	starts = make([]float64, len(lines))
	index := 0
	for i := range lines {
		chars := len([]rune(norm[i]))
		if index+chars > len(words) {
			return nil, 0, false
		}
		start := words[index].Start
		if math.IsNaN(start) || math.IsInf(start, 0) {
			return nil, 0, false
		}
		starts[i] = start
		index += chars
	}

	// 4) 校验：单调递增、落在整曲范围内。
	duration := wavDuration(trackPath)
	for i := 1; i < len(starts); i++ {
		if starts[i] < starts[i-1]-0.5 {
			return nil, 0, false
		}
	}
	if starts[0] < 0 {
		return nil, 0, false
	}
	if duration > 0 && starts[0] > duration-1 {
		return nil, 0, false
	}

	// 分离成功时用语音活动起点校正首行：模型偶尔把首句放到 0 秒，
	// 而人声区间是可靠的客观依据。
	if spanEnd-spanStart >= minVocalSpanSeconds && spanStart > 1 &&
		starts[0] < spanStart-2 {
		starts[0] = spanStart
		for i := 1; i < len(starts); i++ {
			if starts[i] < starts[0] {
				starts[i] = starts[0]
			}
		}
	}

	vocalEnd = words[len(words)-1].End
	if math.IsNaN(vocalEnd) || math.IsInf(vocalEnd, 0) || vocalEnd <= starts[len(starts)-1] {
		return nil, 0, false
	}
	if duration > 0 && vocalEnd > duration {
		vocalEnd = duration
	}
	return starts, vocalEnd, true
}

// Normalize 归一化单行歌词：转小写，只留文字与数字，去掉标点、空格与模板标记。
func Normalize(text string) string {
	return normalizeText(text)
}

// NormalizeLines 归一化歌词文本：按行去掉标点、空格与模板标记，空行丢弃。
// 返回的每行只含文字与数字，供强制对齐与按行聚合使用。
func NormalizeLines(text string) []string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	raw := strings.Split(text, "\n")
	out := make([]string, 0, len(raw))
	for _, line := range raw {
		if norm := normalizeText(line); norm != "" {
			out = append(out, norm)
		}
	}
	return out
}

// splitChars 把每行切成单个字符并合并成一个逐字列表。
func splitChars(norm []string) []string {
	out := make([]string, 0, 64)
	for _, line := range norm {
		for _, r := range line {
			out = append(out, string(r))
		}
	}
	return out
}

// SpeechSpan 用短时能量检测一段 16kHz 单声道音频里真正有声的区间（秒）。
// ok=false 表示没有可用的语音区间（全程静音或时长过短）。
func SpeechSpan(samples []float32, rate int) (start, end float64, ok bool) {
	return vocalSpan(samples, rate)
}

// vocalSpan 用短时能量检测人声区间，返回起止秒。
func vocalSpan(samples []float32, rate int) (start, end float64, ok bool) {
	if rate <= 0 || len(samples) == 0 {
		return 0, 0, false
	}
	frame := int(math.Round(vadFrameSeconds * float64(rate)))
	if frame < 1 {
		frame = 1
	}
	frames := len(samples) / frame
	if frames < 5 {
		return 0, 0, false
	}
	energy := make([]float64, frames)
	peak := 0.0
	for i := 0; i < frames; i++ {
		sum := 0.0
		base := i * frame
		for j := 0; j < frame; j++ {
			v := float64(samples[base+j])
			sum += v * v
		}
		rms := math.Sqrt(sum / float64(frame))
		energy[i] = rms
		if rms > peak {
			peak = rms
		}
	}
	if peak <= 0 {
		return 0, 0, false
	}
	threshold := peak * vadThresholdRatio
	first, last := -1, -1
	for i, v := range energy {
		if v >= threshold {
			if first < 0 {
				first = i
			}
			last = i
		}
	}
	if first < 0 || last <= first {
		return 0, 0, false
	}
	start = float64(first) * vadFrameSeconds
	end = float64(last+1) * vadFrameSeconds
	if end-start < minVocalSpanSeconds {
		return 0, 0, false
	}
	return start, end, true
}

// normalizeText 只保留文字与数字，去掉标点、空格与模板标记。
func normalizeText(text string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(text) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// wavDuration 读取 WAV 头，返回时长（秒）；解析失败返回 0。
func wavDuration(path string) float64 {
	f, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer f.Close()
	header := make([]byte, 4096)
	n, err := f.Read(header)
	if err != nil && n < 12 {
		return 0
	}
	header = header[:n]
	if n < 12 || string(header[0:4]) != "RIFF" || string(header[8:12]) != "WAVE" {
		return 0
	}
	channels, rate, bits := 0, 0, 0
	dataSize := 0
	pos := 12
	for pos+8 <= len(header) {
		id := string(header[pos : pos+4])
		size := int(binary.LittleEndian.Uint32(header[pos+4 : pos+8]))
		body := pos + 8
		switch id {
		case "fmt ":
			if body+16 <= len(header) {
				channels = int(binary.LittleEndian.Uint16(header[body+2 : body+4]))
				rate = int(binary.LittleEndian.Uint32(header[body+4 : body+8]))
				bits = int(binary.LittleEndian.Uint16(header[body+14 : body+16]))
			}
		case "data":
			dataSize = size
		}
		if id == "data" {
			break
		}
		pos = body + size
		if size%2 == 1 {
			pos++
		}
	}
	if channels <= 0 || rate <= 0 || bits <= 0 || dataSize <= 0 {
		return 0
	}
	return float64(dataSize) / float64(channels*bits/8) / float64(rate)
}
