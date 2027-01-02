package main

// video.go：本地音视频生成节点（Selenode MiniMax-H3 FL2VA / Ref2VA）。
//
// 视频推理在 Lunar_Harness 的模型 HTTP API 上完成（/agent/videos/generations），
// 本文件负责参数整形、参考音频准备、超长任务跟踪，以及把 Selenode 返回的
// MJPEG AVI 转码为浏览器可预览的 H.264/AAC MP4（存入同一资源库目录）。

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

type videoRunRequest struct {
	TaskID         string   `json:"taskId"`
	ModelID        string   `json:"modelId"`
	Prompt         string   `json:"prompt"`
	NegativePrompt string   `json:"negativePrompt"`
	Width          int      `json:"width"`
	Height         int      `json:"height"`
	Frames         int      `json:"frames"`
	FPS            int      `json:"fps"`
	Steps          int      `json:"steps"`
	Seed           int64    `json:"seed"`
	InitImage      string   `json:"initImage"`
	EndImage       string   `json:"endImage"`
	RefImages      []string `json:"refImages"`
	RefAudios      []string `json:"refAudios"`
	Hires          bool     `json:"hires"`
	HiresWidth     int      `json:"hiresWidth"`
	HiresHeight    int      `json:"hiresHeight"`
	Label          string   `json:"label"`
}

func (a *App) handleRunVideo(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "只支持 POST")
		return
	}
	var body videoRunRequest
	if err := decodeJSONBody(r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	scheme, err := a.resolveScheme(body.ModelID, "video")
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	prompt := strings.TrimSpace(body.Prompt)
	if prompt == "" {
		writeJSONError(w, http.StatusBadRequest, "视频描述不能为空")
		return
	}
	width := body.Width
	if width <= 0 {
		width = scheme.ParamInt("defaultWidth", 1024)
	}
	height := body.Height
	if height <= 0 {
		height = scheme.ParamInt("defaultHeight", 576)
	}
	frames := body.Frames
	if frames <= 0 {
		frames = scheme.ParamInt("defaultFrames", 124)
	}
	if frames < 5 || (frames-5)%17 != 0 {
		writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("帧数需为 17k+5 网格（如 73、90、107、124、141），当前为 %d", frames))
		return
	}
	fps := body.FPS
	if fps <= 0 {
		fps = scheme.ParamInt("defaultFps", 24)
	}
	steps := body.Steps
	if steps <= 0 {
		steps = scheme.ParamInt("defaultSteps", 20)
	}
	seed := body.Seed
	if seed == 0 {
		seed = -1
	}
	negativePrompt := strings.TrimSpace(body.NegativePrompt)
	if !scheme.CapabilityOr("negativePrompt", true) {
		negativePrompt = ""
	}

	payload := map[string]any{
		"model":           scheme.RuntimeID(),
		"prompt":          prompt,
		"negative_prompt": negativePrompt,
		"width":           width,
		"height":          height,
		"frames":          frames,
		"fps":             fps,
		"steps":           steps,
		"seed":            seed,
		"response_format": "url",
	}
	initB64 := rawBase64(body.InitImage)
	if initB64 != "" {
		payload["init_image"] = initB64
	}
	endB64 := rawBase64(body.EndImage)
	if endB64 != "" {
		payload["end_image"] = endB64
	}

	hasRefImage := false
	if scheme.CapabilityOr("refImages", false) && len(body.RefImages) > 0 {
		refs := make([]string, 0, len(body.RefImages))
		for _, item := range body.RefImages {
			if b64 := rawBase64(item); b64 != "" {
				refs = append(refs, b64)
			}
		}
		if len(refs) > 0 {
			payload["ref_images"] = refs
			hasRefImage = true
		}
	}
	hasRefAudio := false
	if scheme.CapabilityOr("refAudios", false) && len(body.RefAudios) > 0 {
		ffmpeg := findFFmpeg(a.Root)
		refAudios, refErr := prepareRefAudios(a.DataRoot, ffmpeg, body.RefAudios)
		if refErr != nil {
			writeJSONError(w, http.StatusBadRequest, refErr.Error())
			return
		}
		if len(refAudios) > 0 {
			payload["ref_audios"] = refAudios
			hasRefAudio = true
		}
	}

	hiresEnabled := false
	if body.Hires && scheme.CapabilityOr("hires", false) {
		upscaler := scheme.ParamString("hiresUpscaler", "model")
		modelPath := strings.TrimSpace(scheme.ParamString("hiresModel", ""))
		if modelPath != "" && !filepath.IsAbs(modelPath) {
			modelPath = filepath.Clean(filepath.Join(a.Root, filepath.FromSlash(modelPath)))
		}
		if upscaler == "model" && modelPath == "" {
			writeJSONError(w, http.StatusBadRequest, "模型方案未声明 hires.model_path（models.yaml 的 video_upscaler），无法启用两段式精修")
			return
		}
		targetW := body.HiresWidth
		if targetW <= 0 {
			targetW = scheme.ParamInt("defaultHiresWidth", 1152)
		}
		targetH := body.HiresHeight
		if targetH <= 0 {
			targetH = scheme.ParamInt("defaultHiresHeight", 640)
		}
		hires := map[string]any{
			"enabled":            true,
			"upscaler":           upscaler,
			"scale":              scheme.ParamFloat("hiresScale", 1.25),
			"target_width":       targetW,
			"target_height":      targetH,
			"steps":              scheme.ParamInt("hiresSteps", 8),
			"denoising_strength": scheme.ParamFloat("hiresDenoise", 0.4),
		}
		if modelPath != "" {
			hires["model_path"] = modelPath
		}
		payload["hires"] = hires
		hiresEnabled = true
	}

	taskID := strings.TrimSpace(body.TaskID)
	if taskID == "" {
		taskID = newTaskID("video")
	}
	payload["task_id"] = taskID
	label := strings.TrimSpace(body.Label)
	if label == "" {
		label = "视频生成"
	}

	a.Jobs.Begin(taskID, label)
	// 本地 12GB 显卡上 1024×576 / 124 帧需要约 18–20 分钟；给足 2 小时并靠宿主任务进度回报阶段。
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Minute)
	defer cancel()
	a.StartPoller(ctx, taskID, 45*time.Second, "模型正在生成视频，本地推理约需 15–25 分钟…")
	if err := a.ensureUpstreamForRun(ctx); err != nil {
		a.failJob(w, taskID, http.StatusBadGateway, err.Error())
		return
	}
	started := time.Now()
	respBody, status, postErr := a.Upstream.PostJSON(ctx, scheme.Endpoint, payload)
	if postErr != nil {
		a.failJob(w, taskID, http.StatusBadGateway, postErr.Error())
		return
	}
	if status >= 400 {
		a.failJob(w, taskID, status, extractAPIError(respBody, fmt.Sprintf("视频生成失败（HTTP %d）", status)))
		return
	}
	var data struct {
		Data []struct {
			URL     string `json:"url"`
			B64JSON string `json:"b64_json"`
		} `json:"data"`
		Video struct {
			Mime      string `json:"mime"`
			Width     int    `json:"width"`
			Height    int    `json:"height"`
			Frames    int    `json:"frames"`
			FPS       int    `json:"fps"`
			HasAudio  bool   `json:"has_audio"`
			ElapsedMS int64  `json:"elapsed_ms"`
		} `json:"video"`
	}
	if err := json.Unmarshal(respBody, &data); err != nil || len(data.Data) == 0 {
		a.failJob(w, taskID, http.StatusBadGateway, "视频生成完成，但模型接口没有返回视频")
		return
	}
	rel := ""
	fileURL := ""
	if rawURL := strings.TrimSpace(data.Data[0].URL); rawURL != "" {
		rel, fileURL = normalizeFileRef(rawURL)
	} else if b64 := strings.TrimSpace(data.Data[0].B64JSON); b64 != "" {
		raw, decErr := base64.StdEncoding.DecodeString(b64)
		if decErr != nil || len(raw) == 0 {
			a.failJob(w, taskID, http.StatusBadGateway, "模型返回的视频 base64 无法解码")
			return
		}
		rel = fmt.Sprintf("multimedia/generated/videos/%s.avi", taskID)
		abs := filepath.Join(a.DataRoot, filepath.FromSlash(rel))
		if mkErr := os.MkdirAll(filepath.Dir(abs), 0o755); mkErr != nil {
			a.failJob(w, taskID, http.StatusInternalServerError, "创建视频目录失败："+mkErr.Error())
			return
		}
		if wrErr := os.WriteFile(abs, raw, 0o644); wrErr != nil {
			a.failJob(w, taskID, http.StatusInternalServerError, "写入视频文件失败："+wrErr.Error())
			return
		}
		fileURL = fileURLFor(rel)
	}
	if rel == "" || fileURL == "" {
		a.failJob(w, taskID, http.StatusBadGateway, "模型返回的视频地址无法归一为资源库文件")
		return
	}
	if data.Video.Width <= 0 {
		data.Video.Width = width
	}
	if data.Video.Height <= 0 {
		data.Video.Height = height
	}
	if data.Video.Frames <= 0 {
		data.Video.Frames = frames
	}
	if data.Video.FPS <= 0 {
		data.Video.FPS = fps
	}

	outRel := rel
	outURL := fileURL
	outName := filepath.Base(rel)
	outMime := strings.TrimSpace(data.Video.Mime)
	if outMime == "" {
		if strings.HasSuffix(strings.ToLower(rel), ".avi") {
			outMime = "video/x-msvideo"
		} else {
			outMime = "video/mp4"
		}
	}
	transcodeNote := ""
	warning := ""
	sourceRel := rel
	sourceURL := fileURL
	// 浏览器无法直接播放 Selenode 输出的 MJPEG/PCM AVI：转成 H.264 + AAC MP4 作为主交付，
	// AVI 原件保留在同一目录，转码失败也不丢生成结果。
	if strings.EqualFold(filepath.Ext(rel), ".avi") {
		a.Jobs.Update(taskID, "视频已生成，正在转码为 MP4…", 97, "engine")
		inAbs := filepath.Join(a.DataRoot, filepath.FromSlash(rel))
		mp4Rel := strings.TrimSuffix(rel, filepath.Ext(rel)) + ".mp4"
		mp4Abs := filepath.Join(a.DataRoot, filepath.FromSlash(mp4Rel))
		ffmpeg := findFFmpeg(a.Root)
		if ffmpeg == "" {
			warning = "未找到支持 H.264 的 ffmpeg，已保留 AVI 源文件；安装 ffmpeg 后可在资源库中重新转码或在本地播放器打开。"
		} else {
			tctx, tcancel := context.WithTimeout(context.Background(), 15*time.Minute)
			tcErr := transcodeToMP4(tctx, ffmpeg, inAbs, mp4Abs)
			tcancel()
			if tcErr != nil {
				warning = "MP4 转码失败，已保留 AVI 源文件：" + tcErr.Error()
			} else {
				outRel = mp4Rel
				outURL = fileURLFor(mp4Rel)
				outName = filepath.Base(mp4Rel)
				outMime = "video/mp4"
				transcodeNote = "transcoded"
			}
		}
	}
	info, _ := os.Stat(filepath.Join(a.DataRoot, filepath.FromSlash(outRel)))
	actualMtime := time.Now().UnixMilli()
	size := int64(0)
	if info != nil {
		actualMtime = info.ModTime().UnixMilli()
		size = info.Size()
	}
	a.Jobs.Update(taskID, "写入资源库并整理结果…", 99, "engine")
	a.Jobs.Finish(taskID)
	videoOut := map[string]any{
		"url":      outURL,
		"path":     outRel,
		"name":     outName,
		"width":    data.Video.Width,
		"height":   data.Video.Height,
		"frames":   data.Video.Frames,
		"fps":      data.Video.FPS,
		"duration": float64(data.Video.Frames) / float64(maxInt(data.Video.FPS, 1)),
		"hasAudio": data.Video.HasAudio,
		"mime":     outMime,
		"size":     size,
		"mtime":    actualMtime,
		"kind":     "video",
	}
	meta := map[string]any{
		"modelId":       scheme.ID,
		"modelName":     scheme.Name,
		"endpoint":      scheme.Endpoint,
		"elapsedMs":     time.Since(started).Milliseconds(),
		"engineMs":      data.Video.ElapsedMS,
		"taskId":        taskID,
		"hasInit":       initB64 != "",
		"hasEnd":        endB64 != "",
		"hasRefImage":   hasRefImage,
		"hasRefAudio":   hasRefAudio,
		"hires":         hiresEnabled,
		"transcode":     transcodeNote,
		"width":         data.Video.Width,
		"height":        data.Video.Height,
		"frames":        data.Video.Frames,
		"fps":           data.Video.FPS,
		"hasAudioTrack": data.Video.HasAudio,
	}
	if warning != "" {
		meta["warning"] = warning
	}
	resp := map[string]any{
		"ok":    true,
		"video": videoOut,
		"meta":  meta,
	}
	if sourceRel != outRel {
		resp["source"] = map[string]any{
			"url":  sourceURL,
			"path": sourceRel,
			"name": filepath.Base(sourceRel),
			"mime": "video/x-msvideo",
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

// ==== 参考音频准备（统一转为 32kHz 立体声 PCM16 WAV） ====

func prepareRefAudios(dataRoot, ffmpeg string, items []string) ([]string, error) {
	if len(items) > 4 {
		return nil, fmt.Errorf("参考音频最多 4 条")
	}
	tempDir, err := os.MkdirTemp("", "art-ref-audio-*")
	if err != nil {
		return nil, fmt.Errorf("创建参考音频临时目录失败：%w", err)
	}
	defer os.RemoveAll(tempDir)
	out := make([]string, 0, len(items))
	for i, item := range items {
		raw, ext, readErr := readRefAudioSource(dataRoot, item)
		if readErr != nil {
			return nil, fmt.Errorf("读取第 %d 条参考音频失败：%w", i+1, readErr)
		}
		if len(raw) == 0 {
			return nil, fmt.Errorf("第 %d 条参考音频为空", i+1)
		}
		if len(raw) > 64<<20 {
			return nil, fmt.Errorf("第 %d 条参考音频超过 64MB 上限", i+1)
		}
		if ext == "" {
			ext = ".wav"
		}
		srcPath := filepath.Join(tempDir, fmt.Sprintf("src-%02d%s", i, ext))
		if err := os.WriteFile(srcPath, raw, 0o600); err != nil {
			return nil, fmt.Errorf("写入参考音频临时文件失败：%w", err)
		}
		// 标准 WAV 且没有可用 ffmpeg 时可以直接交给原生层；其余格式/采样率需要转码。
		if ffmpeg == "" {
			if isRIFFWav(raw) {
				out = append(out, base64.StdEncoding.EncodeToString(raw))
				continue
			}
			return nil, fmt.Errorf("第 %d 条参考音频不是 WAV，且未找到可用 ffmpeg 转码", i+1)
		}
		dstPath := filepath.Join(tempDir, fmt.Sprintf("ref-%02d.wav", i))
		cctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		cmd := exec.CommandContext(cctx, ffmpeg, "-y", "-v", "error", "-i", srcPath, "-t", "8", "-ar", "32000", "-ac", "2", "-c:a", "pcm_s16le", "-f", "wav", dstPath)
		output, convErr := cmd.CombinedOutput()
		cancel()
		if convErr != nil {
			if isRIFFWav(raw) {
				out = append(out, base64.StdEncoding.EncodeToString(raw))
				continue
			}
			return nil, fmt.Errorf("第 %d 条参考音频转码失败：%v（%s）", i+1, convErr, strings.TrimSpace(string(output)))
		}
		wav, rerr := os.ReadFile(dstPath)
		if rerr != nil || len(wav) == 0 {
			return nil, fmt.Errorf("读取转码后的参考音频失败：%v", rerr)
		}
		out = append(out, base64.StdEncoding.EncodeToString(wav))
	}
	return out, nil
}

func isRIFFWav(raw []byte) bool {
	return len(raw) >= 12 && string(raw[0:4]) == "RIFF" && string(raw[8:12]) == "WAVE"
}

func readRefAudioSource(dataRoot, item string) ([]byte, string, error) {
	value := strings.TrimSpace(item)
	if value == "" {
		return nil, "", fmt.Errorf("参考音频路径为空")
	}
	lower := strings.ToLower(value)
	if strings.HasPrefix(lower, "data:audio/") || strings.HasPrefix(lower, "data:application/octet-stream") || (!strings.ContainsAny(value, "/\\") && len(value) > 256) {
		ext := ".wav"
		if strings.Contains(lower, "audio/mpeg") || strings.Contains(lower, ".mp3") {
			ext = ".mp3"
		} else if strings.Contains(lower, "ogg") {
			ext = ".ogg"
		}
		raw, err := base64.StdEncoding.DecodeString(rawBase64(value))
		if err != nil {
			return nil, "", fmt.Errorf("参考音频不是合法 base64 数据")
		}
		return raw, ext, nil
	}
	rel := value
	if idx := strings.Index(rel, "/api/library/file/"); idx >= 0 {
		rel = rel[idx+len("/api/library/file/"):]
	} else if idx := strings.Index(rel, "/file/read/"); idx >= 0 {
		rel = rel[idx+len("/file/read/"):]
	}
	rel = strings.SplitN(rel, "?", 2)[0]
	if unescaped, err := url.PathUnescape(rel); err == nil {
		rel = unescaped
	}
	rel = strings.TrimLeft(strings.ReplaceAll(rel, "\\", "/"), "/")
	if strings.HasPrefix(strings.ToLower(rel), "local_data/") {
		rel = rel[len("local_data/"):]
	}
	if rel == "" || strings.Contains(rel, "..") {
		return nil, "", fmt.Errorf("非法的资源库音频路径")
	}
	abs := filepath.Join(dataRoot, filepath.FromSlash(rel))
	raw, err := os.ReadFile(abs)
	if err != nil {
		return nil, "", fmt.Errorf("无法读取资源库音频 %s", rel)
	}
	ext := strings.ToLower(filepath.Ext(abs))
	if ext == "" {
		ext = ".wav"
	}
	return raw, ext, nil
}

// ==== AVI → MP4 转码 ====

func findFFmpeg(root string) string {
	candidates := []string{strings.TrimSpace(os.Getenv("LUNAR_FFMPEG"))}
	if p, err := exec.LookPath("ffmpeg"); err == nil {
		candidates = append(candidates, p)
	}
	if strings.TrimSpace(root) != "" {
		candidates = append(candidates,
			filepath.Join(filepath.Dir(root), "ffmpeg", "bin", "ffmpeg.exe"),
			filepath.Join(root, "local_data", "engine", "ffmpeg", "ffmpeg.exe"),
		)
	}
	seen := map[string]bool{}
	for _, c := range candidates {
		if c == "" || seen[c] {
			continue
		}
		seen[c] = true
		if info, err := os.Stat(c); err != nil || info.IsDir() {
			continue
		}
		out, err := exec.Command(c, "-hide_banner", "-encoders").CombinedOutput()
		if err == nil && strings.Contains(string(out), "libx264") {
			return c
		}
	}
	return ""
}

func transcodeToMP4(ctx context.Context, ffmpeg, input, output string) error {
	if info, err := os.Stat(output); err == nil && info.Size() > 0 {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(output), 0o755); err != nil {
		return fmt.Errorf("创建输出目录失败：%w", err)
	}
	tmp := output + ".tmp.mp4"
	_ = os.Remove(tmp)
	cmd := exec.CommandContext(ctx, ffmpeg,
		"-y", "-v", "error", "-i", input,
		"-c:v", "libx264", "-preset", "medium", "-crf", "16", "-pix_fmt", "yuv420p",
		"-c:a", "aac", "-b:a", "192k",
		"-movflags", "+faststart",
		tmp,
	)
	outputBytes, err := cmd.CombinedOutput()
	if err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("%v（%s）", err, strings.TrimSpace(string(outputBytes)))
	}
	if info, statErr := os.Stat(tmp); statErr != nil || info.Size() == 0 {
		_ = os.Remove(tmp)
		return fmt.Errorf("ffmpeg 未产出有效 MP4 文件")
	}
	_ = os.Remove(output)
	if err := os.Rename(tmp, output); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("保存 MP4 失败：%w", err)
	}
	return nil
}
