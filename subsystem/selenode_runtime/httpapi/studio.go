package httpapi

// studio.go 音频创作类 /agent 端点：整曲生成、歌词强制对齐、人声分离。
//
// 三者与图像/转写同属统一引擎的对外非流式面：
//   - 音乐生成经 musicgen 装配请求并登记产物（GPU 生成槽）；
//   - 对齐 / 分离经 runtime 的进程内入口交给原生库（CPU 槽），
//     页面只上传 WAV，落临时文件后由原生层完成解码与 16k 重采样。

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"LunarSubsystem/SelenodeRuntime/broadcaster"
	"LunarSubsystem/SelenodeRuntime/host"
	"LunarSubsystem/SelenodeRuntime/musicgen"
	"LunarSubsystem/SelenodeRuntime/runtime"
)

// audioMaxBodyBytes 音频请求体上限：96 MiB base64 约合 10 分钟 44.1kHz 立体声 WAV。
const audioMaxBodyBytes = 96 << 20

// artTaskKey 把前端创作任务 id 归一为宿主进度表 key；空 id 表示不登记进度。
func artTaskKey(taskID string) string {
	id := strings.TrimSpace(taskID)
	if id == "" {
		return ""
	}
	return "art:" + id
}

// MusicHandler 整曲生成（POST /agent/music/generations）。
func MusicHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		Model    string  `json:"model"`
		Caption  string  `json:"caption"`
		Lyrics   string  `json:"lyrics"`
		Duration float64 `json:"duration"`
		Steps    int     `json:"steps"`
		Seed     *int64  `json:"seed"`
		// 下列采样参数省略时使用与 models.yaml 一致的默认值。
		LMCfg    float64 `json:"lm_cfg"`
		LMTopK   int     `json:"lm_top_k"`
		DitCfg   float64 `json:"dit_cfg"`
		PeakClip int     `json:"peak_clip"`
		Name     string  `json:"name"`
		TaskID   string  `json:"task_id"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "请求体不是有效 JSON")
		return
	}
	if strings.TrimSpace(body.Caption) == "" {
		writeError(w, http.StatusBadRequest, "caption 不能为空")
		return
	}
	if strings.TrimSpace(body.Lyrics) == "" {
		writeError(w, http.StatusBadRequest, "lyrics 不能为空")
		return
	}

	if body.Duration <= 0 {
		body.Duration = 60
	}
	if body.Duration < 5 {
		body.Duration = 5
	}
	if body.Duration > 300 {
		body.Duration = 300
	}
	if body.Steps <= 0 {
		body.Steps = 30
	}
	if body.Steps > 100 {
		body.Steps = 100
	}
	if body.LMCfg <= 0 {
		body.LMCfg = 1.5
	}
	if body.LMTopK <= 0 {
		body.LMTopK = 50
	}
	if body.DitCfg <= 0 {
		body.DitCfg = 1.7
	}
	if body.PeakClip <= 0 {
		body.PeakClip = 10
	}
	seedValue := int64(-1)
	if body.Seed != nil {
		seedValue = *body.Seed
	}
	name := strings.TrimSpace(body.Name)
	if name == "" {
		name = "studio-" + time.Now().Format("20060102-150405")
	}

	result, err := musicgen.Generate(r.Context(), musicgen.Request{
		Model:    strings.TrimSpace(body.Model),
		Caption:  strings.TrimSpace(body.Caption),
		Lyrics:   body.Lyrics,
		Duration: body.Duration,
		Steps:    body.Steps,
		Seed:     seedValue,
		LMCfg:    body.LMCfg,
		LMTopK:   body.LMTopK,
		DitCfg:   body.DitCfg,
		PeakClip: body.PeakClip,
		Name:     name,
		TaskID:   strings.TrimSpace(body.TaskID),
	})
	if err != nil {
		host.Warn(module, "整曲生成失败: %v", err)
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"success":          true,
		"url":              result.URL,
		"path":             result.RelPath,
		"handle":           result.Handle,
		"name":             name,
		"duration_seconds": result.Duration,
		"sample_rate":      result.SampleRate,
		"seed":             result.Seed,
	})
}

// AlignmentsHandler 歌词强制对齐（POST /agent/audio/alignments）。
//
// 请求：{"audio_b64","format":"wav","text":"歌词文本（按行）"}
// 响应：{"words":[{"text","start","end"}],"lines":[{"text","start","end","chars"}],"total_ms"}
func AlignmentsHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !runtime.AlignEnabled() {
		writeError(w, http.StatusNotImplemented, "歌词对齐引擎未启用")
		return
	}
	var body struct {
		AudioB64 string `json:"audio_b64"`
		Format   string `json:"format"`
		Text     string `json:"text"`
		TaskID   string `json:"task_id"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, audioMaxBodyBytes)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "请求体不是有效 JSON")
		return
	}
	if strings.TrimSpace(body.Text) == "" {
		writeError(w, http.StatusBadRequest, "text 不能为空")
		return
	}
	// 原文按行保留用于展示；送去对齐的是逐字归一化文本（标点与空格会被丢弃）。
	type lyricLine struct {
		display string
		norm    string
	}
	rawLines := strings.Split(strings.ReplaceAll(body.Text, "\r\n", "\n"), "\n")
	lines := make([]lyricLine, 0, len(rawLines))
	for _, raw := range rawLines {
		display := strings.TrimSpace(raw)
		// [verse] / [chorus] / 【副歌】 这类结构标签只用于歌词编排，不参与演唱，也不送进对齐器。
		if isLyricStructureTag(display) {
			continue
		}
		norm := normalizeLyric(display)
		if norm == "" {
			continue
		}
		lines = append(lines, lyricLine{display: display, norm: norm})
	}
	if len(lines) == 0 {
		writeError(w, http.StatusBadRequest, "歌词没有可用文字")
		return
	}
	format := strings.ToLower(strings.TrimSpace(body.Format))
	if format == "" {
		format = "wav"
	}
	if format != "wav" {
		writeError(w, http.StatusBadRequest, "歌词对齐只支持 WAV（原生层按 PCM 解码并重采样到 16 kHz）")
		return
	}

	taskKey := artTaskKey(body.TaskID)
	failTask := func(reason string) {
		if taskKey != "" {
			host.FailTask(taskKey, reason)
		}
	}
	if taskKey != "" {
		host.BeginTask(taskKey, "歌词对齐")
		host.ReportTask(taskKey, "读取并解码音频", 12, 100)
	}

	path, cleanup, err := writeTempAudio(body.AudioB64, "align")
	if err != nil {
		failTask(err.Error())
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	defer cleanup()

	chars := 0
	norms := make([]string, 0, len(lines))
	for _, line := range lines {
		chars += len([]rune(line.norm))
		norms = append(norms, line.norm)
	}
	payload, _ := json.Marshal(map[string]any{
		"text":       strings.Join(splitLineChars(norms), " "),
		"audio_path": path,
	})
	if taskKey != "" {
		host.ReportTask(taskKey, "强制对齐人声与歌词", 35, 100)
	}
	raw, err := runtime.Align("", string(payload))
	if err != nil {
		failTask(err.Error())
		host.Warn(module, "歌词对齐失败: %v", err)
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	if taskKey != "" {
		host.ReportTask(taskKey, "整理时间轴", 90, 100)
	}

	var result struct {
		Words []struct {
			Word  string  `json:"w"`
			Start float64 `json:"s"`
			End   float64 `json:"e"`
		} `json:"words"`
		TotalMS float64 `json:"total_ms"`
	}
	if err := json.Unmarshal([]byte(raw), &result); err != nil {
		failTask("解析对齐结果失败")
		writeError(w, http.StatusBadGateway, "解析对齐结果失败")
		return
	}
	if len(result.Words) != chars {
		reason := fmt.Sprintf("对齐结果与歌词字数不一致（%d / %d）", len(result.Words), chars)
		failTask(reason)
		writeError(w, http.StatusBadGateway, reason)
		return
	}

	words := make([]map[string]any, 0, len(result.Words))
	for _, item := range result.Words {
		words = append(words, map[string]any{
			"text":  item.Word,
			"start": item.Start,
			"end":   item.End,
		})
	}

	// 按行聚合：每行第一个字的起点到最后一个字的终点，供 SRT 按句切分。
	linesOut := make([]map[string]any, 0, len(lines))
	index := 0
	for _, line := range lines {
		count := len([]rune(line.norm))
		if index+count > len(result.Words) {
			break
		}
		first := result.Words[index]
		last := result.Words[index+count-1]
		linesOut = append(linesOut, map[string]any{
			"text":  line.display,
			"start": first.Start,
			"end":   last.End,
			"chars": count,
		})
		index += count
	}

	duration := 0.0
	if len(result.Words) > 0 {
		duration = result.Words[len(result.Words)-1].End
	}
	// 对齐模型在纯伴奏/人声不清或歌词与演唱内容不符时仍会返回 success，
	// 但所有时间戳为 0（或尾部出现零时长行）。这类结果不能作为时间轴交给
	// 前端保存，否则会看到整篇 0:00 的假关联；直接明确报错让用户换曲重试。
	// 对齐模型对演唱音频偶尔会给个别行分配零时长（例如重复段、伴奏间隙或漏唱行），
	// 但其余行仍有有效时间轴。只过滤这些零时长行，不能因为个别行把整首歌判成失败；
	// 演唱曲目的人声段落常比朗读稀疏，只要至少三分之一的行得到有效时间轴、且时间跨度与
	// 覆盖时长足够，就返回有效行（前端会提示跳过的行数）；完全没有正值或只对齐到个别行
	// 时才视为对齐失败并明确报错。
	validLines := make([]map[string]any, 0, len(linesOut))
	skippedLines := 0
	covered := 0.0
	firstValid, lastValid := math.Inf(1), 0.0
	for _, line := range linesOut {
		start, _ := line["start"].(float64)
		end, _ := line["end"].(float64)
		if math.IsNaN(start) || math.IsNaN(end) || !(end > start) {
			skippedLines++
			continue
		}
		validLines = append(validLines, line)
		covered += end - start
		if start < firstValid {
			firstValid = start
		}
		if end > lastValid {
			lastValid = end
		}
	}
	validSpan := 0.0
	if len(validLines) > 0 {
		validSpan = lastValid - firstValid
	}
	validTimeline := duration > 0 && len(validLines) > 0
	if validTimeline {
		timelineSpan := lastValid - firstValid
		validTimeline = len(validLines)*3 >= len(linesOut) &&
			timelineSpan >= duration*0.35 &&
			covered >= duration*0.15
	}
	if !validTimeline {
		failTask("未能从音频中识别出与歌词匹配的人声（时间轴无效）")
		host.Warn(module, "歌词对齐未产生有效时间轴（末尾 %.2fs，%d 字/%d 行，有效行 %d，跳过行 %d，有效跨度 %.2fs，覆盖 %.2fs）",
			duration, chars, len(linesOut), len(validLines), skippedLines, validSpan, covered)
		writeError(w, http.StatusUnprocessableEntity,
			"未能从音频中识别出与歌词匹配的人声（时间轴无效）；请确认曲目包含清晰的人声演唱或朗读，且歌词内容与演唱一致。")
		return
	}
	if skippedLines > 0 {
		host.Info(module, "歌词对齐完成：%d 字 / %d 行有效（跳过 %d 行零时长），有效跨度 %.2fs，覆盖 %.2fs",
			chars, len(validLines), skippedLines, validSpan, covered)
	}
	if taskKey != "" {
		host.EndTask(taskKey)
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"success":  true,
		"words":    words,
		"lines":    validLines,
		"total_ms": result.TotalMS,
		"duration": duration,
	})
}

// SeparationsHandler 人声分离（POST /agent/audio/separations）。
//
// 请求：{"audio_b64","format":"wav","name":"可选输出名"}
// 响应：{"url","path","duration_seconds","sample_rate","n_samples"}
//
// 原生侧只回人声 16k 单声道，伴奏轨不在当前 ABI 返回范围内；页面按「人声轨」呈现。
func SeparationsHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !runtime.SeparateEnabled() {
		writeError(w, http.StatusNotImplemented, "人声分离引擎未启用")
		return
	}
	var body struct {
		AudioB64 string `json:"audio_b64"`
		Format   string `json:"format"`
		Name     string `json:"name"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, audioMaxBodyBytes)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "请求体不是有效 JSON")
		return
	}
	format := strings.ToLower(strings.TrimSpace(body.Format))
	if format == "" {
		format = "wav"
	}
	if format != "wav" {
		writeError(w, http.StatusBadRequest, "人声分离只支持 WAV（原生层按 WAV 读取整曲）")
		return
	}

	path, cleanup, err := writeTempAudio(body.AudioB64, "separate")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	defer cleanup()

	payload, _ := json.Marshal(map[string]string{"audio_path": path})
	raw, err := runtime.Separate("", string(payload))
	if err != nil {
		host.Warn(module, "人声分离失败: %v", err)
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}

	var result struct {
		SampleRate int    `json:"sample_rate"`
		NSamples   int    `json:"n_samples"`
		SamplesB64 string `json:"samples_b64"`
	}
	if err := json.Unmarshal([]byte(raw), &result); err != nil {
		writeError(w, http.StatusBadGateway, "解析分离结果失败")
		return
	}
	if result.SampleRate != 16000 {
		writeError(w, http.StatusBadGateway, fmt.Sprintf("分离音频采样率异常：%d", result.SampleRate))
		return
	}
	samples, err := decodeFloat32Samples(result.SamplesB64)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}

	outRel, err := saveSeparatedVocals(body.Name, samples, result.SampleRate)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	duration := 0.0
	if result.SampleRate > 0 {
		duration = float64(len(samples)) / float64(result.SampleRate)
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"success":          true,
		"url":              "/file/read/" + outRel,
		"path":             outRel,
		"duration_seconds": duration,
		"sample_rate":      result.SampleRate,
		"n_samples":        len(samples),
	})
}

// normalizeLyric 只保留文字与数字并转小写，供强制对齐的逐字文本使用。
// 与 engine/lyricsync 的归一化口径一致；放在运行时模块内避免推理实现反向依赖编排模块。
func isLyricStructureTag(line string) bool {
	for _, pair := range [][2]string{{"[", "]"}, {"【", "】"}} {
		if len(line) > len(pair[0])+len(pair[1]) && strings.HasPrefix(line, pair[0]) && strings.HasSuffix(line, pair[1]) {
			return true
		}
	}
	return false
}

func normalizeLyric(text string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(text) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// writeTempAudio 把 base64（可带 data URL 前缀）写成临时 WAV，返回绝对路径与清理函数。
// 原生对齐/分离都按文件路径读取，并由原生层完成解码与 16k 重采样。
func writeTempAudio(audioB64, prefix string) (string, func(), error) {
	data, err := decodeBase64Audio(audioB64)
	if err != nil {
		return "", nil, err
	}
	if len(data) < 12 || string(data[0:4]) != "RIFF" || string(data[8:12]) != "WAVE" {
		return "", nil, fmt.Errorf("音频不是 WAV 容器")
	}
	dir, err := filepath.Abs(filepath.Join(host.LocalDir(), "tmp", "studio-audio"))
	if err != nil {
		return "", nil, fmt.Errorf("解析临时目录失败：%w", err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", nil, fmt.Errorf("创建临时目录失败：%w", err)
	}
	file, err := os.CreateTemp(dir, prefix+"-*.wav")
	if err != nil {
		return "", nil, fmt.Errorf("创建临时音频失败：%w", err)
	}
	if _, err := file.Write(data); err != nil {
		file.Close()
		os.Remove(file.Name())
		return "", nil, fmt.Errorf("写入临时音频失败：%w", err)
	}
	file.Close()
	return file.Name(), func() { _ = os.Remove(file.Name()) }, nil
}

// decodeBase64Audio 解码 base64 音频，兼容 data URL 前缀与换行空白。
func decodeBase64Audio(text string) ([]byte, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, fmt.Errorf("audio_b64 不能为空")
	}
	if strings.HasPrefix(text, "data:") {
		if idx := strings.Index(text, ","); idx >= 0 {
			text = text[idx+1:]
		}
	}
	text = strings.NewReplacer("\n", "", "\r", "", " ", "").Replace(text)
	data, err := base64.StdEncoding.DecodeString(text)
	if err != nil {
		return nil, fmt.Errorf("audio_b64 不是合法 base64")
	}
	return data, nil
}

// decodeFloat32Samples 把小端 base64 的 float32 PCM 解成样本。
func decodeFloat32Samples(text string) ([]float32, error) {
	data, err := base64.StdEncoding.DecodeString(strings.TrimSpace(text))
	if err != nil {
		return nil, fmt.Errorf("解码分离音频失败")
	}
	if len(data)%4 != 0 {
		return nil, fmt.Errorf("分离音频字节数不是 4 的倍数")
	}
	samples := make([]float32, len(data)/4)
	for i := range samples {
		samples[i] = math.Float32frombits(binary.LittleEndian.Uint32(data[i*4:]))
	}
	if len(samples) == 0 {
		return nil, fmt.Errorf("分离结果为空")
	}
	return samples, nil
}

// saveSeparatedVocals 把 16k 人声写成 WAV 存进 multimedia/separated 并登记资源。
func saveSeparatedVocals(name string, samples []float32, sampleRate int) (string, error) {
	base := safeAudioBase(name)
	if base == "" {
		base = "separated-" + time.Now().Format("20060102-150405")
	}
	relDir := filepath.ToSlash(filepath.Join("multimedia", "separated"))
	absDir, err := filepath.Abs(filepath.Join(host.LocalDir(), filepath.FromSlash(relDir)))
	if err != nil {
		return "", fmt.Errorf("解析输出目录失败：%w", err)
	}
	if err := os.MkdirAll(absDir, 0o755); err != nil {
		return "", fmt.Errorf("创建输出目录失败：%w", err)
	}

	rel := filepath.ToSlash(filepath.Join(relDir, base+"-vocals.wav"))
	abs := filepath.Join(absDir, base+"-vocals.wav")
	if _, err := os.Stat(abs); err == nil {
		stamp := time.Now().Format("150405")
		rel = filepath.ToSlash(filepath.Join(relDir, base+"-vocals-"+stamp+".wav"))
		abs = filepath.Join(absDir, base+"-vocals-"+stamp+".wav")
	}
	wav := broadcaster.EncodePCMToWAV(samples, sampleRate)
	if err := os.WriteFile(abs, wav, 0o644); err != nil {
		return "", fmt.Errorf("写入人声音轨失败：%w", err)
	}
	if canonical, handle := host.RegisterMedia(abs); handle != "" && canonical != "" {
		rel = filepath.ToSlash(canonical)
	}
	return rel, nil
}

// safeAudioBase 只接受单层文件名，去掉扩展名与路径分隔符。
func safeAudioBase(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return ""
	}
	name = filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	ext := filepath.Ext(name)
	base := strings.TrimSuffix(name, ext)
	var b strings.Builder
	for _, r := range base {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		case r > 127:
			b.WriteRune(r)
		}
	}
	out := strings.Trim(b.String(), "-_")
	if len([]rune(out)) > 40 {
		out = string([]rune(out)[:40])
	}
	return out
}

// splitLineChars 把每行切成单字并合并，供强制对齐的逐字文本使用。
func splitLineChars(lines []string) []string {
	out := make([]string, 0, 128)
	for _, line := range lines {
		for _, r := range line {
			out = append(out, string(r))
		}
	}
	return out
}
