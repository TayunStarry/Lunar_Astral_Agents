// Package lyricsync 用本地 ASR 校准歌曲里歌词的实际演唱位置。
//
// 时间轴不能只按字词权重按比例铺：Music 3 的前奏 / 尾声长度由结构段决定，
// 与整曲时长的比例无关（实测 66 秒曲子前奏约 16 秒、尾声约 10 秒），
// 按比例分配会让歌词整体提前一句甚至更多。这里不再猜：把 WAV 按窗口切片，
// 交给 engine/selenode 的 Qwen3-ASR 转写，用每行开头两个字定位真实起点，
// 再用最后一行里独有的二元组定位演唱结束，最后在区间内按权重分配。
//
// 只扫描首尾各 40 秒与每行 ±4 秒的窗口，不整曲逐窗口转写；调用次数有上限，
// 任何一步失败都返回 ok=false，交给调用方退回固定器乐段的估算方案。
package lyricsync

import (
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"strings"
	"unicode"

	"LunarSubsystem/LunarHarness/engine/selenode/runtime"
)

const (
	// windowSeconds 单个转写窗口长度
	windowSeconds = 2.0
	// scanSpanSeconds 首尾各自最多扫描的范围
	scanSpanSeconds = 40.0
	// maxTranscribes 单次对齐的转写调用上限，超出即停止细化
	maxTranscribes = 160
)

// clip 解码后的 PCM16 音频。
type clip struct {
	samples  []int16
	rate     int
	channels int
}

// duration 音频时长（秒）。
func (c clip) duration() float64 {
	if c.rate <= 0 || c.channels <= 0 {
		return 0
	}
	return float64(len(c.samples)) / float64(c.rate*c.channels)
}

// Align 返回每行歌词的实际开始秒数与演唱结束秒数。
// ok=false 表示 ASR 不可用或扫描没有找到可靠锚点，调用方应退回估算时间轴。
func Align(trackPath string, lines []string) (starts []float64, vocalEnd float64, ok bool) {
	if runtime.Scheduler() == nil || len(lines) == 0 {
		return nil, 0, false
	}
	c, err := readPCM16(trackPath)
	if err != nil || c.duration() < 6 {
		return nil, 0, false
	}
	norm := make([]string, len(lines))
	prefix := make([]string, len(lines))
	for i, line := range lines {
		norm[i] = normalizeText(line)
		prefix[i] = firstRunes(norm[i], 2)
		if prefix[i] == "" {
			return nil, 0, false
		}
	}

	calls := 0
	transcribeAt := func(start float64) (string, bool) {
		if calls >= maxTranscribes {
			return "", false
		}
		text, err := transcribeWindow(c, start, windowSeconds)
		if err != nil {
			return "", false
		}
		calls++
		return normalizeText(text), true
	}

	// 1) 前奏之后第一句：最早的、含首行开头两个字的窗口。
	dur := c.duration()
	vocalStart := math.NaN()
	scanEnd := math.Min(scanSpanSeconds, dur-windowSeconds)
	for t := 0.0; t <= scanEnd; t += 1.0 {
		if text, good := transcribeAt(t); good && strings.Contains(text, prefix[0]) {
			vocalStart = t
			break
		}
	}
	if math.IsNaN(vocalStart) {
		return nil, 0, false
	}
	// 粗扫命中的窗口可能比真实起点早 1 秒，局部再细扫一次。
	refineFrom := math.Max(0, vocalStart-1.5)
	for t := refineFrom; t < vocalStart; t += 0.25 {
		if text, good := transcribeAt(t); good && strings.Contains(text, prefix[0]) {
			vocalStart = t
			break
		}
	}
	if calls >= maxTranscribes {
		return nil, 0, false
	}

	// 2) 尾奏之前最后一句：最后一行独有的二元组最后出现的位置。
	grams := uniqueBigrams(norm[len(norm)-1], norm[:len(norm)-1])
	if len(grams) == 0 {
		return nil, 0, false
	}
	vocalEnd = math.NaN()
	scanStart := math.Max(vocalStart+6, dur-scanSpanSeconds)
	for t := dur - windowSeconds; t >= scanStart; t -= 1.0 {
		if text, good := transcribeAt(t); good && containsAny(text, grams) {
			vocalEnd = math.Min(dur, t+windowSeconds)
			break
		}
	}
	if math.IsNaN(vocalEnd) || vocalEnd <= vocalStart+2 {
		return nil, 0, false
	}
	// 尾部的窗口是按 2 秒窗口命中的，向前收到最后一句结尾附近。
	for t := math.Max(scanStart, vocalEnd-windowSeconds-1.5); t < vocalEnd; t += 0.25 {
		if text, good := transcribeAt(t); good && containsAny(text, grams) {
			vocalEnd = math.Min(dur, t+windowSeconds)
			break
		}
	}

	// 3) 在 [vocalStart, vocalEnd] 内按权重分配，并逐行用开头两个字校正。
	weights := make([]float64, len(norm))
	for i, line := range lines {
		w := float64(len([]rune(normalizeText(line))))
		if w < 1 {
			w = 1
		}
		weights[i] = w
	}
	starts = make([]float64, len(norm))
	cursor := vocalStart
	remaining := 0.0
	for _, w := range weights {
		remaining += w
	}
	starts[0] = cursor
	remaining -= weights[0]
	for i := 1; i < len(norm); i++ {
		if remaining <= 0 {
			break
		}
		predicted := cursor + (vocalEnd-cursor)*weights[i]/remaining
		low := math.Max(cursor+0.5, predicted-4)
		high := math.Min(vocalEnd-0.5, predicted+4)
		refined := math.NaN()
		for t := low; t <= high; t += 1.0 {
			if text, good := transcribeAt(t); good && strings.Contains(text, prefix[i]) {
				// 取窗口内最早出现的一次：前两字重复出现在后面句子里时，
				// 「最早」就是这一句真正的起唱点。
				refined = t
				break
			}
		}
		if math.IsNaN(refined) {
			// 前两字没被识别出来时退回首字，只在预测点附近 ±2.5 秒内找：
			// 容忍 ASR 吞字，又不至于被别处同字带偏。
			first := string([]rune(norm[i])[:1])
			bestGap := math.Inf(1)
			for off := 0.0; off <= 2.5; off += 1.0 {
				for _, t := range []float64{predicted - off, predicted + off} {
					if t < cursor+0.5 || t > vocalEnd-0.5 {
						continue
					}
					if text, good := transcribeAt(t); good && strings.Contains(text, first) {
						if gap := math.Abs(t - predicted); gap < bestGap {
							refined, bestGap = t, gap
						}
					}
				}
			}
		}
		if math.IsNaN(refined) {
			refined = predicted
		}
		if refined < cursor+0.5 {
			refined = cursor + 0.5
		}
		starts[i] = refined
		cursor = refined
		remaining -= weights[i]
	}
	if starts[len(starts)-1] >= vocalEnd {
		return nil, 0, false
	}
	return starts, vocalEnd, true
}

// transcribeWindow 截取 [start, start+length) 的 PCM 片段并交给 ASR。
func transcribeWindow(c clip, start, length float64) (string, error) {
	from := int(math.Round(start * float64(c.rate)))
	if from < 0 {
		from = 0
	}
	count := int(math.Round(length*float64(c.rate))) * c.channels
	to := from*c.channels + count
	if to > len(c.samples) {
		to = len(c.samples)
	}
	if from*c.channels >= to {
		return "", fmt.Errorf("音频片段越界")
	}
	data := encodeWAV16(c.samples[from*c.channels:to], c.rate, c.channels)
	text, err := runtime.Transcribe("", base64.StdEncoding.EncodeToString(data), "wav")
	if err != nil {
		return "", err
	}
	return asrText(text), nil
}

// asrText 取出 <asr_text> 之后的正文，去掉语言标签。
func asrText(raw string) string {
	if idx := strings.Index(raw, "<asr_text>"); idx >= 0 {
		raw = raw[idx+len("<asr_text>"):]
	}
	return strings.TrimSpace(raw)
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

// firstRunes 取前 n 个字符。
func firstRunes(text string, n int) string {
	runes := []rune(text)
	if len(runes) < n {
		return string(runes)
	}
	return string(runes[:n])
}

// uniqueBigrams 取 line 中所有二元组，且排除出现在其它行中的二元组。
func uniqueBigrams(line string, others []string) []string {
	runes := []rune(line)
	if len(runes) < 2 {
		return nil
	}
	all := make([]string, 0, len(others))
	for _, other := range others {
		all = append(all, other)
	}
	out := make([]string, 0, len(runes)-1)
	for i := 0; i+1 < len(runes); i++ {
		gram := string(runes[i : i+2])
		shared := false
		for _, other := range all {
			if strings.Contains(other, gram) {
				shared = true
				break
			}
		}
		if !shared {
			out = append(out, gram)
		}
	}
	return out
}

func containsAny(text string, grams []string) bool {
	for _, gram := range grams {
		if strings.Contains(text, gram) {
			return true
		}
	}
	return false
}

// readPCM16 读取 16 位 PCM WAV（音乐引擎输出的就是 44.1kHz 立体声 16 位）。
func readPCM16(path string) (clip, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return clip{}, err
	}
	if len(raw) < 44 || string(raw[0:4]) != "RIFF" || string(raw[8:12]) != "WAVE" {
		return clip{}, fmt.Errorf("不是 RIFF/WAVE 文件")
	}
	var out clip
	pos := 12
	for pos+8 <= len(raw) {
		id := string(raw[pos : pos+4])
		size := int(binary.LittleEndian.Uint32(raw[pos+4 : pos+8]))
		body := pos + 8
		if body+size > len(raw) {
			size = len(raw) - body
		}
		switch id {
		case "fmt ":
			if size < 16 {
				return clip{}, fmt.Errorf("fmt 块过短")
			}
			format := binary.LittleEndian.Uint16(raw[body : body+2])
			channels := int(binary.LittleEndian.Uint16(raw[body+2 : body+4]))
			rate := int(binary.LittleEndian.Uint32(raw[body+4 : body+8]))
			bits := int(binary.LittleEndian.Uint16(raw[body+14 : body+16]))
			if format != 1 || bits != 16 || channels < 1 {
				return clip{}, fmt.Errorf("仅支持 16 位 PCM（format=%d bits=%d）", format, bits)
			}
			out.channels = channels
			out.rate = rate
		case "data":
			pcm := raw[body : body+size]
			n := len(pcm) / 2
			samples := make([]int16, n)
			for i := 0; i < n; i++ {
				samples[i] = int16(binary.LittleEndian.Uint16(pcm[i*2 : i*2+2]))
			}
			out.samples = samples
		}
		pos = body + size
		if size%2 == 1 {
			pos++
		}
	}
	if out.samples == nil || out.rate <= 0 {
		return clip{}, fmt.Errorf("WAV 缺少 fmt/data 块")
	}
	return out, nil
}

// encodeWAV16 生成一段 16 位 PCM 的 WAV。
func encodeWAV16(samples []int16, rate, channels int) []byte {
	dataBytes := len(samples) * 2
	out := make([]byte, 44+dataBytes)
	copy(out[0:4], "RIFF")
	binary.LittleEndian.PutUint32(out[4:8], uint32(36+dataBytes))
	copy(out[8:12], "WAVE")
	copy(out[12:16], "fmt ")
	binary.LittleEndian.PutUint32(out[16:20], 16)
	binary.LittleEndian.PutUint16(out[20:22], 1)
	binary.LittleEndian.PutUint16(out[22:24], uint16(channels))
	binary.LittleEndian.PutUint32(out[24:28], uint32(rate))
	binary.LittleEndian.PutUint32(out[28:32], uint32(rate*channels*2))
	binary.LittleEndian.PutUint16(out[32:34], uint16(channels*2))
	binary.LittleEndian.PutUint16(out[34:36], 16)
	copy(out[36:40], "data")
	binary.LittleEndian.PutUint32(out[40:44], uint32(dataBytes))
	for i, sample := range samples {
		binary.LittleEndian.PutUint16(out[44+i*2:46+i*2], uint16(sample))
	}
	return out
}
