package main

// video_compose.go：分镜故事成片合成（多段静音/原声视频 + TTS 配音对齐 + BGM 混音）。
//
// 输入为资源库里的视频片段、配音音频与可选背景音乐；ffmpeg 负责统一画幅/帧率、
// 视频硬切拼接、配音按镜头起点延迟混入、BGM 循环铺满并淡入淡出，最终输出 H.264/AAC MP4。

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type videoComposeVoice struct {
	Audio     string   `json:"audio"`
	Start     *float64 `json:"start"`
	GainDb    float64  `json:"gainDb"`
	ShotIndex int      `json:"shotIndex"`
	Text      string   `json:"text"`
}

type videoComposeRequest struct {
	TaskID      string              `json:"taskId"`
	Name        string              `json:"name"`
	Title       string              `json:"title"`
	Clips       []string            `json:"clips"`
	Voices      []videoComposeVoice `json:"voices"`
	BGM         string              `json:"bgm"`
	BGMVolume   float64             `json:"bgmVolume"`
	ClipsAudio  string              `json:"clipsAudio"`
	VoicePad    float64             `json:"voicePad"`
	VoiceGainDb float64             `json:"voiceGainDb"`
	FadeOut     float64             `json:"fadeOut"`
	Width       int                 `json:"width"`
	Height      int                 `json:"height"`
	FPS         int                 `json:"fps"`
	Label       string              `json:"label"`
}

type composeMediaInfo struct {
	Duration float64
	HasAudio bool
	Width    int
	Height   int
}

type composeClip struct {
	Abs      string
	Rel      string
	Duration float64
	HasAudio bool
	Width    int
	Height   int
}

type composeVoicePlan struct {
	TmpPath  string
	Start    float64
	GainDb   float64
	Duration float64
	ShotIdx  int
	Text     string
}

type composeBGMPlan struct {
	Present bool
	Path    string
	Volume  float64
	FadeOut float64
	FadeIn  float64
}

type composePlan struct {
	Clips     []composeClip
	Voices    []composeVoicePlan
	BGM       composeBGMPlan
	Total     float64
	Width     int
	Height    int
	FPS       int
	MuteClips bool
	Output    string
}

func (a *App) handleVideoCompose(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "只支持 POST")
		return
	}
	var body videoComposeRequest
	if err := decodeJSONBody(r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if len(body.Clips) == 0 {
		writeJSONError(w, http.StatusBadRequest, "至少需要连接 1 段视频片段")
		return
	}
	if len(body.Clips) > 8 {
		writeJSONError(w, http.StatusBadRequest, "单次成片最多拼接 8 段视频")
		return
	}
	if len(body.Voices) > 8 {
		writeJSONError(w, http.StatusBadRequest, "单次成片最多混入 8 条配音")
		return
	}

	clips := make([]composeClip, 0, len(body.Clips))
	for i, item := range body.Clips {
		rel, abs, err := composeMediaPath(a.DataRoot, item)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("第 %d 段视频无法读取：%v", i+1, err))
			return
		}
		clips = append(clips, composeClip{Abs: abs, Rel: rel})
	}

	ffmpeg := findFFmpeg(a.Root)
	if ffmpeg == "" {
		writeJSONError(w, http.StatusInternalServerError, "未找到支持 libx264/AAC 的 ffmpeg，请检查 PATH 或设置 LUNAR_FFMPEG")
		return
	}
	ffprobe := findFFprobe(ffmpeg, a.Root)
	if ffprobe == "" {
		writeJSONError(w, http.StatusInternalServerError, "未找到 ffprobe，无法读取片段时长与音轨信息")
		return
	}

	taskID := strings.TrimSpace(body.TaskID)
	if taskID == "" {
		taskID = newTaskID("compose")
	}
	label := strings.TrimSpace(body.Label)
	if label == "" {
		label = "视频配音成片"
	}
	a.Jobs.Begin(taskID, label)
	started := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()

	tempDir, err := os.MkdirTemp("", "art-video-compose-*")
	if err != nil {
		a.failJob(w, taskID, http.StatusInternalServerError, "创建合成临时目录失败："+err.Error())
		return
	}
	defer os.RemoveAll(tempDir)

	a.Jobs.Update(taskID, "解析视频片段与音轨…", 8, "ffmpeg")
	total := 0.0
	for i := range clips {
		pctx, pcancel := context.WithTimeout(ctx, 30*time.Second)
		info, perr := probeComposeMedia(pctx, ffprobe, clips[i].Abs, true)
		pcancel()
		if perr != nil {
			a.failJob(w, taskID, http.StatusBadRequest, fmt.Sprintf("第 %d 段视频无法解析（可能是格式损坏或无视频流）：%v", i+1, perr))
			return
		}
		if info.Duration <= 0.05 {
			a.failJob(w, taskID, http.StatusBadRequest, fmt.Sprintf("第 %d 段视频时长无效", i+1))
			return
		}
		clips[i].Duration = info.Duration
		clips[i].HasAudio = info.HasAudio
		clips[i].Width = info.Width
		clips[i].Height = info.Height
		total += info.Duration
	}

	width := body.Width
	if width <= 0 {
		width = 1024
		if clips[0].Width >= 64 {
			width = clips[0].Width
		}
	}
	height := body.Height
	if height <= 0 {
		height = 576
		if clips[0].Height >= 64 {
			height = clips[0].Height
		}
	}
	width = clampEven(width, 64, 4096)
	height = clampEven(height, 64, 4096)
	fps := body.FPS
	if fps <= 0 {
		fps = 24
	}
	if fps < 1 {
		fps = 1
	}
	if fps > 60 {
		fps = 60
	}

	clipStarts := make([]float64, len(clips))
	acc := 0.0
	for i, c := range clips {
		clipStarts[i] = acc
		acc += c.Duration
	}

	// —— 配音准备：读取资源库音频或 data URL，写入临时文件供 ffmpeg 混音 ——
	voices := make([]composeVoicePlan, 0, len(body.Voices))
	voiceStarts := make([]float64, 0, len(body.Voices))
	for i, item := range body.Voices {
		raw, ext, rerr := readRefAudioSource(a.DataRoot, item.Audio)
		if rerr != nil {
			a.failJob(w, taskID, http.StatusBadRequest, fmt.Sprintf("第 %d 条配音音频无法读取：%v", i+1, rerr))
			return
		}
		if len(raw) == 0 {
			a.failJob(w, taskID, http.StatusBadRequest, fmt.Sprintf("第 %d 条配音音频为空", i+1))
			return
		}
		if ext == "" {
			ext = ".wav"
		}
		tmpPath := filepath.Join(tempDir, fmt.Sprintf("voice-%02d%s", i, ext))
		if werr := os.WriteFile(tmpPath, raw, 0o600); werr != nil {
			a.failJob(w, taskID, http.StatusInternalServerError, "写入配音临时文件失败："+werr.Error())
			return
		}
		pctx, pcancel := context.WithTimeout(ctx, 30*time.Second)
		info, perr := probeComposeMedia(pctx, ffprobe, tmpPath, false)
		pcancel()
		if perr != nil || info.Duration <= 0.01 {
			a.failJob(w, taskID, http.StatusBadRequest, fmt.Sprintf("第 %d 条配音音频无法解析：%v", i+1, perr))
			return
		}
		start := 0.0
		if item.Start != nil && !math.IsNaN(*item.Start) && !math.IsInf(*item.Start, 0) {
			start = *item.Start
		} else if len(body.Voices) == 1 {
			start = body.VoicePad
		} else {
			idx := item.ShotIndex
			if idx < 0 || idx >= len(clips) {
				idx = i
				if idx >= len(clips) {
					idx = len(clips) - 1
				}
			}
			start = clipStarts[idx] + body.VoicePad
		}
		if start < 0 {
			start = 0
		}
		if start > total {
			start = math.Max(0, total-0.05)
		}
		gain := body.VoiceGainDb + item.GainDb
		if math.IsNaN(gain) || math.IsInf(gain, 0) {
			gain = 0
		}
		if gain < -60 {
			gain = -60
		}
		if gain > 24 {
			gain = 24
		}
		voices = append(voices, composeVoicePlan{
			TmpPath: tmpPath, Start: start, GainDb: gain, Duration: info.Duration,
			ShotIdx: item.ShotIndex, Text: item.Text,
		})
		voiceStarts = append(voiceStarts, start)
	}

	// —— 背景音乐准备：循环铺满、音量压低、淡入淡出 ——
	bgmPlan := composeBGMPlan{Present: false}
	if strings.TrimSpace(body.BGM) != "" {
		raw, ext, rerr := readRefAudioSource(a.DataRoot, body.BGM)
		if rerr != nil {
			a.failJob(w, taskID, http.StatusBadRequest, "背景音乐无法读取："+rerr.Error())
			return
		}
		if len(raw) == 0 {
			a.failJob(w, taskID, http.StatusBadRequest, "背景音乐为空")
			return
		}
		if ext == "" {
			ext = ".wav"
		}
		bgmPath := filepath.Join(tempDir, "bgm"+ext)
		if werr := os.WriteFile(bgmPath, raw, 0o600); werr != nil {
			a.failJob(w, taskID, http.StatusInternalServerError, "写入背景音乐临时文件失败："+werr.Error())
			return
		}
		pctx, pcancel := context.WithTimeout(ctx, 30*time.Second)
		info, perr := probeComposeMedia(pctx, ffprobe, bgmPath, false)
		pcancel()
		if perr != nil || info.Duration <= 0.01 {
			a.failJob(w, taskID, http.StatusBadRequest, fmt.Sprintf("背景音乐无法解析：%v", perr))
			return
		}
		bgmVol := body.BGMVolume
		if bgmVol <= 0 || math.IsNaN(bgmVol) || math.IsInf(bgmVol, 0) {
			bgmVol = 0.12
		}
		if bgmVol > 1 {
			bgmVol = 1
		}
		fadeOut := body.FadeOut
		if fadeOut <= 0 || math.IsNaN(fadeOut) || math.IsInf(fadeOut, 0) {
			fadeOut = 0.8
		}
		if fadeOut > total*0.5 {
			fadeOut = total * 0.5
		}
		if fadeOut < 0.05 {
			fadeOut = math.Min(0.05, total*0.25)
		}
		fadeIn := math.Min(0.6, total*0.25)
		if fadeIn < 0.05 {
			fadeIn = math.Min(0.05, total*0.25)
		}
		bgmPlan = composeBGMPlan{Present: true, Path: bgmPath, Volume: bgmVol, FadeOut: fadeOut, FadeIn: fadeIn}
	}

	outAbs, outRel, outName, err := reserveComposeOutputPath(a.DataRoot, body.Name, body.Title)
	if err != nil {
		a.failJob(w, taskID, http.StatusInternalServerError, "创建成片输出路径失败："+err.Error())
		return
	}
	tmpOut := outAbs + ".tmp.mp4"
	_ = os.Remove(tmpOut)
	muteClips := strings.EqualFold(strings.TrimSpace(body.ClipsAudio), "mute") || strings.TrimSpace(body.ClipsAudio) == ""

	plan := composePlan{
		Clips: clips, Voices: voices, BGM: bgmPlan, Total: total,
		Width: width, Height: height, FPS: fps, MuteClips: muteClips, Output: tmpOut,
	}
	args := buildComposeFFmpegArgs(plan)
	a.Jobs.Update(taskID, "合成视频并混音…", 35, "ffmpeg")
	cctx, ccancel := context.WithTimeout(ctx, 12*time.Minute)
	cmd := exec.CommandContext(cctx, ffmpeg, args...)
	output, runErr := cmd.CombinedOutput()
	ccancel()
	if runErr != nil {
		_ = os.Remove(tmpOut)
		msg := strings.TrimSpace(string(output))
		if len(msg) > 600 {
			msg = msg[len(msg)-600:]
		}
		a.failJob(w, taskID, http.StatusInternalServerError, fmt.Sprintf("ffmpeg 合成失败：%v（%s）", runErr, msg))
		return
	}
	if info, statErr := os.Stat(tmpOut); statErr != nil || info.Size() == 0 {
		_ = os.Remove(tmpOut)
		a.failJob(w, taskID, http.StatusInternalServerError, "ffmpeg 未产出有效成片文件")
		return
	}
	finalInfo, _ := probeComposeMedia(ctx, ffprobe, tmpOut, true)
	if finalInfo.Duration <= 0 {
		finalInfo.Duration = total
	}
	if finalInfo.Width <= 0 {
		finalInfo.Width = width
	}
	if finalInfo.Height <= 0 {
		finalInfo.Height = height
	}
	_ = os.Remove(outAbs)
	if renameErr := os.Rename(tmpOut, outAbs); renameErr != nil {
		_ = os.Remove(tmpOut)
		a.failJob(w, taskID, http.StatusInternalServerError, "保存成片失败："+renameErr.Error())
		return
	}
	stat, _ := os.Stat(outAbs)
	size := int64(0)
	mtime := time.Now().UnixMilli()
	if stat != nil {
		size = stat.Size()
		mtime = stat.ModTime().UnixMilli()
	}
	actualFPS := fps
	if finalInfo.Duration > 0 {
		actualFrames := int(math.Round(finalInfo.Duration * float64(fps)))
		if actualFrames < 1 {
			actualFrames = 1
		}
		finalInfo.Duration = float64(actualFrames) / float64(fps)
	}
	a.Jobs.Update(taskID, "写入资源库并整理结果…", 99, "ffmpeg")
	a.Jobs.Finish(taskID)

	videoOut := map[string]any{
		"url":      fileURLFor(outRel),
		"path":     outRel,
		"name":     outName,
		"width":    finalInfo.Width,
		"height":   finalInfo.Height,
		"frames":   int(math.Round(finalInfo.Duration * float64(actualFPS))),
		"fps":      actualFPS,
		"duration": finalInfo.Duration,
		"hasAudio": true,
		"mime":     "video/mp4",
		"size":     size,
		"mtime":    mtime,
		"kind":     "video",
	}
	clipDurations := make([]float64, 0, len(clips))
	for _, c := range clips {
		clipDurations = append(clipDurations, c.Duration)
	}
	meta := map[string]any{
		"title":           strings.TrimSpace(body.Title),
		"taskId":          taskID,
		"elapsedMs":       time.Since(started).Milliseconds(),
		"clipCount":       len(clips),
		"voiceCount":      len(voices),
		"hasBGM":          bgmPlan.Present,
		"bgmVolume":       bgmPlan.Volume,
		"clipsAudio":      map[bool]string{true: "mute", false: "keep"}[muteClips],
		"width":           finalInfo.Width,
		"height":          finalInfo.Height,
		"fps":             actualFPS,
		"frames":          videoOut["frames"],
		"duration":        finalInfo.Duration,
		"clipDurations":   clipDurations,
		"clipStartTimes":  clipStarts,
		"voiceStartTimes": voiceStarts,
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":    true,
		"video": videoOut,
		"meta":  meta,
	})
}

func clampEven(v, minV, maxV int) int {
	if v < minV {
		v = minV
	}
	if v > maxV {
		v = maxV
	}
	if v%2 != 0 {
		v--
	}
	if v < minV {
		v = minV
	}
	return v
}

func composeMediaPath(dataRoot, raw string) (string, string, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return "", "", fmt.Errorf("路径为空")
	}
	lower := strings.ToLower(value)
	if strings.HasPrefix(lower, "data:") {
		return "", "", fmt.Errorf("视频片段请使用资源库文件路径，不支持 data URL")
	}
	rel := value
	if idx := strings.Index(rel, "/api/library/file/"); idx >= 0 {
		rel = rel[idx+len("/api/library/file/"):]
	} else if idx := strings.Index(rel, "/file/read/"); idx >= 0 {
		rel = rel[idx+len("/file/read/"):]
	}
	rel = strings.SplitN(rel, "?", 2)[0]
	if unescaped, err := urlPathUnescape(rel); err == nil {
		rel = unescaped
	}
	rel = strings.TrimLeft(strings.ReplaceAll(rel, "\\", "/"), "/")
	lowerRel := strings.ToLower(rel)
	if strings.HasPrefix(lowerRel, "local_data/") {
		rel = rel[len("local_data/"):]
	}
	if rel == "" || strings.Contains(rel, "..") {
		return "", "", fmt.Errorf("非法的资源库路径")
	}
	abs := filepath.Join(dataRoot, filepath.FromSlash(rel))
	info, err := os.Stat(abs)
	if err != nil || info.IsDir() {
		return "", "", fmt.Errorf("资源库文件不存在：%s", rel)
	}
	return rel, abs, nil
}

func urlPathUnescape(s string) (string, error) {
	// 仅用于资源库相对路径；避免额外引入 net/url 依赖的调用方保持简单。
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+2 < len(s) {
			if v, err := strconv.ParseUint(s[i+1:i+3], 16, 8); err == nil {
				b.WriteByte(byte(v))
				i += 2
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String(), nil
}

func findFFprobe(ffmpeg, root string) string {
	candidates := []string{strings.TrimSpace(os.Getenv("LUNAR_FFPROBE"))}
	if ffmpeg != "" {
		dir := filepath.Dir(ffmpeg)
		candidates = append(candidates, filepath.Join(dir, "ffprobe.exe"), filepath.Join(dir, "ffprobe"))
	}
	if p, err := exec.LookPath("ffprobe"); err == nil {
		candidates = append(candidates, p)
	}
	if strings.TrimSpace(root) != "" {
		candidates = append(candidates,
			filepath.Join(filepath.Dir(root), "ffmpeg", "bin", "ffprobe.exe"),
			filepath.Join(root, "local_data", "engine", "ffmpeg", "ffprobe.exe"),
		)
	}
	seen := map[string]bool{}
	for _, c := range candidates {
		if c == "" || seen[c] {
			continue
		}
		seen[c] = true
		if info, err := os.Stat(c); err == nil && !info.IsDir() {
			return c
		}
	}
	return ""
}

func probeComposeMedia(ctx context.Context, ffprobe, abs string, requireVideo bool) (composeMediaInfo, error) {
	var info composeMediaInfo
	cmd := exec.CommandContext(ctx, ffprobe,
		"-v", "error", "-print_format", "json",
		"-show_entries", "format=duration:stream=codec_type,duration,width,height",
		abs,
	)
	out, err := cmd.Output()
	if err != nil {
		return info, fmt.Errorf("ffprobe 执行失败：%v", err)
	}
	var data struct {
		Format struct {
			Duration string `json:"duration"`
		} `json:"format"`
		Streams []struct {
			CodecType string `json:"codec_type"`
			Duration  string `json:"duration"`
			Width     int    `json:"width"`
			Height    int    `json:"height"`
		} `json:"streams"`
	}
	if err := json.Unmarshal(out, &data); err != nil {
		return info, fmt.Errorf("解析 ffprobe 输出失败：%v", err)
	}
	formatDur, _ := strconv.ParseFloat(strings.TrimSpace(data.Format.Duration), 64)
	videoDur := 0.0
	hasVideo := false
	for _, s := range data.Streams {
		switch s.CodecType {
		case "video":
			hasVideo = true
			if info.Width <= 0 && s.Width > 0 {
				info.Width = s.Width
			}
			if info.Height <= 0 && s.Height > 0 {
				info.Height = s.Height
			}
			if d, perr := strconv.ParseFloat(strings.TrimSpace(s.Duration), 64); perr == nil && d > videoDur {
				videoDur = d
			}
		case "audio":
			info.HasAudio = true
		}
	}
	if requireVideo && !hasVideo {
		return info, fmt.Errorf("文件不包含视频流")
	}
	if requireVideo && videoDur > 0 {
		info.Duration = videoDur
	} else if formatDur > 0 {
		info.Duration = formatDur
	} else if videoDur > 0 {
		info.Duration = videoDur
	}
	if !requireVideo && !info.HasAudio {
		return info, fmt.Errorf("文件不包含音频流")
	}
	return info, nil
}

func sanitizeComposeName(raw string) string {
	value := strings.TrimSpace(raw)
	if value == "" {
		return ""
	}
	var b strings.Builder
	lastDash := false
	for _, r := range value {
		invalid := r < 32 || strings.ContainsRune(`<>:"/\|?*`, r) || r == '\n' || r == '\r' || r == '\t'
		if invalid {
			if !lastDash {
				b.WriteRune('-')
				lastDash = true
			}
			continue
		}
		lastDash = false
		b.WriteRune(r)
	}
	out := strings.Trim(strings.TrimSpace(b.String()), " .-")
	runes := []rune(out)
	if len(runes) > 60 {
		out = string(runes[:60])
		out = strings.TrimSpace(out)
	}
	return out
}

func reserveComposeOutputPath(dataRoot, name, title string) (string, string, string, error) {
	base := sanitizeComposeName(name)
	if base == "" {
		base = sanitizeComposeName(title)
	}
	if base == "" {
		base = "故事成片-" + time.Now().Format("20060102-150405")
	}
	relDir := "multimedia/generated/videos"
	absDir := filepath.Join(dataRoot, filepath.FromSlash(relDir))
	if err := os.MkdirAll(absDir, 0o755); err != nil {
		return "", "", "", err
	}
	for attempt := 0; attempt < 1000; attempt++ {
		candidate := base
		if attempt > 0 {
			candidate = fmt.Sprintf("%s-%d", base, attempt+1)
		}
		fileName := candidate + ".mp4"
		abs := filepath.Join(absDir, fileName)
		if _, err := os.Stat(abs); os.IsNotExist(err) {
			return abs, relDir + "/" + fileName, fileName, nil
		}
	}
	return "", "", "", fmt.Errorf("同名成片文件过多")
}

func buildComposeFFmpegArgs(plan composePlan) []string {
	args := []string{"-y", "-v", "error"}
	for _, c := range plan.Clips {
		args = append(args, "-i", c.Abs)
	}
	for _, v := range plan.Voices {
		args = append(args, "-i", v.TmpPath)
	}
	if plan.BGM.Present {
		args = append(args, "-stream_loop", "-1", "-i", plan.BGM.Path)
	}
	filterParts := make([]string, 0, len(plan.Clips)*2+len(plan.Voices)+4)
	vLabels := make([]string, 0, len(plan.Clips))
	aLabels := make([]string, 0, len(plan.Clips))
	for i, c := range plan.Clips {
		filterParts = append(filterParts, fmt.Sprintf(
			"[%d:v]scale=%d:%d:force_original_aspect_ratio=decrease:out_range=tv,pad=%d:%d:(ow-iw)/2:(oh-ih)/2:color=black,setsar=1,fps=%d,format=yuv420p,setparams=range=limited,setpts=PTS-STARTPTS[v%d]",
			i, plan.Width, plan.Height, plan.Width, plan.Height, plan.FPS, i,
		))
		if c.HasAudio {
			vol := "1"
			if plan.MuteClips {
				vol = "0"
			}
			filterParts = append(filterParts, fmt.Sprintf(
				"[%d:a]aresample=48000,aformat=sample_fmts=fltp:channel_layouts=stereo,apad,atrim=end=%.6f,asetpts=PTS-STARTPTS,volume=%s[a%d]",
				i, c.Duration, vol, i,
			))
		} else {
			filterParts = append(filterParts, fmt.Sprintf(
				"anullsrc=r=48000:cl=stereo,atrim=end=%.6f,asetpts=PTS-STARTPTS[a%d]",
				c.Duration, i,
			))
		}
		vLabels = append(vLabels, fmt.Sprintf("[v%d]", i))
		aLabels = append(aLabels, fmt.Sprintf("[a%d]", i))
	}
	n := len(plan.Clips)
	filterParts = append(filterParts,
		fmt.Sprintf("%sconcat=n=%d:v=1:a=0[vcat]", strings.Join(vLabels, ""), n),
		fmt.Sprintf("%sconcat=n=%d:v=0:a=1[abase]", strings.Join(aLabels, ""), n),
	)

	mixLabels := []string{"[abase]"}
	for j, v := range plan.Voices {
		inputIdx := n + j
		delayMs := int(math.Round(v.Start * 1000))
		if delayMs < 0 {
			delayMs = 0
		}
		gain := math.Pow(10, v.GainDb/20)
		filterParts = append(filterParts, fmt.Sprintf(
			"[%d:a]aresample=48000,aformat=sample_fmts=fltp:channel_layouts=stereo,volume=%.6f,adelay=%d|%d[vo%d]",
			inputIdx, gain, delayMs, delayMs, j,
		))
		mixLabels = append(mixLabels, fmt.Sprintf("[vo%d]", j))
	}
	if plan.BGM.Present {
		inputIdx := n + len(plan.Voices)
		fadeStart := plan.Total - plan.BGM.FadeOut
		if fadeStart < 0 {
			fadeStart = 0
		}
		filterParts = append(filterParts, fmt.Sprintf(
			"[%d:a]aresample=48000,aformat=sample_fmts=fltp:channel_layouts=stereo,atrim=0:%.6f,asetpts=PTS-STARTPTS,volume=%.4f,afade=t=in:st=0:d=%.3f,afade=t=out:st=%.6f:d=%.3f[bgm]",
			inputIdx, plan.Total, plan.BGM.Volume, plan.BGM.FadeIn, fadeStart, plan.BGM.FadeOut,
		))
		mixLabels = append(mixLabels, "[bgm]")
	}
	if len(mixLabels) == 1 {
		filterParts = append(filterParts, "[abase]anull[acat]")
	} else {
		filterParts = append(filterParts, fmt.Sprintf(
			"%samix=inputs=%d:duration=first:dropout_transition=0:normalize=0[acat]",
			strings.Join(mixLabels, ""), len(mixLabels),
		))
	}
	args = append(args,
		"-filter_complex", strings.Join(filterParts, ";"),
		"-map", "[vcat]", "-map", "[acat]",
		"-c:v", "libx264", "-preset", "medium", "-crf", "16", "-pix_fmt", "yuv420p",
		"-r", strconv.Itoa(plan.FPS),
		"-c:a", "aac", "-b:a", "192k", "-ar", "48000", "-ac", "2",
		"-t", fmt.Sprintf("%.6f", plan.Total),
		"-movflags", "+faststart",
		plan.Output,
	)
	return args
}
