package main

// run.go：节点执行端点。所有模型调用都经 Lunar_Harness 的模型 HTTP API，
// 请求方案（端点、模型标识、默认参数、能力）全部来自外部 models.json。

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func (a *App) resolveScheme(modelID, wantKind string) (ModelScheme, error) {
	id := strings.TrimSpace(modelID)
	if id == "" {
		return ModelScheme{}, fmt.Errorf("缺少模型方案：请先连接并运行「模型加载器」节点")
	}
	scheme, ok := a.Models.Find(id)
	if !ok {
		return ModelScheme{}, fmt.Errorf("模型方案「%s」已不在外部配置中，请在模型加载器节点重新选择", id)
	}
	if wantKind != "" && scheme.Kind != wantKind {
		return ModelScheme{}, fmt.Errorf("模型「%s」类型为 %s，当前节点需要 %s 类型模型", scheme.Name, scheme.Kind, wantKind)
	}
	return scheme, nil
}

func (a *App) ensureUpstreamForRun(ctx context.Context) error {
	return a.Upstream.Ensure(ctx)
}

// sniffImage 识别模型返回图像的 MIME/扩展名，并尽量从文件头解析真实宽高。
func sniffImage(raw []byte, fallbackW, fallbackH int) (mimeType, ext string, width, height int) {
	mimeType, ext = "image/png", ".png"
	if len(raw) >= 3 && raw[0] == 0xFF && raw[1] == 0xD8 && raw[2] == 0xFF {
		mimeType, ext = "image/jpeg", ".jpg"
	} else if len(raw) >= 12 && string(raw[0:4]) == "RIFF" && string(raw[8:12]) == "WEBP" {
		mimeType, ext = "image/webp", ".webp"
	}
	width, height = fallbackW, fallbackH
	if cfg, _, err := image.DecodeConfig(bytes.NewReader(raw)); err == nil && cfg.Width > 0 && cfg.Height > 0 {
		width, height = cfg.Width, cfg.Height
	}
	return mimeType, ext, width, height
}

func extensionForMime(mimeType string) string {
	switch strings.ToLower(strings.TrimSpace(mimeType)) {
	case "image/jpeg", "image/jpg":
		return ".jpg"
	case "image/webp":
		return ".webp"
	default:
		return ".png"
	}
}

func escapeLibraryPath(rel string) string {
	parts := strings.Split(strings.Trim(rel, "/"), "/")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p == "" {
			continue
		}
		out = append(out, url.PathEscape(p))
	}
	return strings.Join(out, "/")
}

// normalizeFileRef 把上游返回的 /file/read/... 或绝对 URL 归一为
// local_data 相对路径与本应用资源库读取地址。
func normalizeFileRef(raw string) (rel string, fileURL string) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return "", ""
	}
	if idx := strings.Index(value, "/file/read/"); idx >= 0 {
		value = value[idx+len("/file/read/"):]
	}
	value = strings.SplitN(value, "?", 2)[0]
	value = strings.ReplaceAll(value, "\\", "/")
	if unescaped, err := url.PathUnescape(value); err == nil {
		value = unescaped
	}
	value = strings.TrimLeft(value, "/")
	if value == "" {
		return "", ""
	}
	return value, "/api/library/file/" + escapeLibraryPath(value)
}

func rawBase64(data string) string {
	text := strings.TrimSpace(data)
	if strings.HasPrefix(text, "data:") {
		rest := text[5:]
		if idx := strings.Index(strings.ToLower(rest), ";base64,"); idx >= 0 {
			text = rest[idx+len(";base64,"):]
		} else if idx := strings.Index(rest, ","); idx >= 0 {
			text = rest[idx+1:]
		}
	}
	text = strings.NewReplacer("\n", "", "\r", "", " ", "").Replace(text)
	return text
}

func (a *App) failJob(w http.ResponseWriter, taskID string, status int, message string) {
	if taskID != "" {
		a.Jobs.Fail(taskID, message)
	}
	writeJSONError(w, status, message)
}

// ==== 图像生成：文生图 / 图生图 / 图像编辑（同一通用采样节点） ====

func (a *App) handleRunImage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "只支持 POST")
		return
	}
	var body struct {
		TaskID         string  `json:"taskId"`
		ModelID        string  `json:"modelId"`
		Prompt         string  `json:"prompt"`
		NegativePrompt string  `json:"negativePrompt"`
		Width          int     `json:"width"`
		Height         int     `json:"height"`
		Steps          int     `json:"steps"`
		Seed           int64   `json:"seed"`
		Strength       float64 `json:"strength"`
		InitImage      string  `json:"initImage"`
		Label          string  `json:"label"`
		// Ephemeral 为 true 时不把生成图写入资源库 generated/images，而是以 data URL 返回：
		// 供「MV 分镜画面」把渲染结果直接交给音乐 MV 生成节点，最终只在统一作品目录落盘一次 shot-XX。
		Ephemeral bool `json:"ephemeral"`
	}
	if err := decodeJSONBody(r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	scheme, err := a.resolveScheme(body.ModelID, "image")
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if strings.TrimSpace(body.Prompt) == "" {
		writeJSONError(w, http.StatusBadRequest, "画面描述不能为空")
		return
	}
	taskID := strings.TrimSpace(body.TaskID)
	if taskID == "" {
		taskID = newTaskID("image")
	}
	label := strings.TrimSpace(body.Label)
	if label == "" {
		label = "图像生成"
	}
	width := body.Width
	if !scheme.CapabilityOr("widthHeight", true) || width <= 0 {
		width = scheme.ParamInt("defaultWidth", 1024)
	}
	height := body.Height
	if !scheme.CapabilityOr("widthHeight", true) || height <= 0 {
		height = scheme.ParamInt("defaultHeight", 1024)
	}
	steps := body.Steps
	if !scheme.CapabilityOr("steps", true) || steps <= 0 {
		steps = scheme.ParamInt("defaultSteps", 0)
	}
	seed := body.Seed
	if !scheme.CapabilityOr("seed", true) || seed == 0 {
		seed = -1
	}
	negativePrompt := strings.TrimSpace(body.NegativePrompt)
	if !scheme.CapabilityOr("negativePrompt", true) {
		negativePrompt = ""
	}

	responseFormat := "url"
	if body.Ephemeral {
		responseFormat = "b64_json"
	}
	payload := map[string]any{
		"model":           scheme.RuntimeID(),
		"prompt":          strings.TrimSpace(body.Prompt),
		"negative_prompt": negativePrompt,
		"width":           width,
		"height":          height,
		"steps":           steps,
		"seed":            seed,
		"response_format": responseFormat,
		"task_id":         taskID,
	}
	initB64 := rawBase64(body.InitImage)
	if initB64 != "" {
		payload["init_image"] = initB64
		// 只有外部方案显式声明 capabilities.strength=true 才发送重绘强度；
		// 指令编辑方案（Qwen Image 家族）与纯文生图请求都不发送该字段。
		if scheme.CapabilityOr("strength", false) {
			strength := body.Strength
			if strength <= 0 {
				strength = 0.55
			}
			payload["strength"] = strength
		}
	}

	a.Jobs.Begin(taskID, label)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	a.StartPoller(ctx, taskID, 45*time.Second, "模型正在生成图像…")
	if err := a.ensureUpstreamForRun(ctx); err != nil {
		a.failJob(w, taskID, http.StatusBadGateway, err.Error())
		return
	}
	started := time.Now()
	respBody, status, err := a.Upstream.PostJSON(ctx, scheme.Endpoint, payload)
	if err != nil {
		a.failJob(w, taskID, http.StatusBadGateway, err.Error())
		return
	}
	if status >= 400 {
		a.failJob(w, taskID, status, extractAPIError(respBody, fmt.Sprintf("图像生成失败（HTTP %d）", status)))
		return
	}
	var data struct {
		Data []struct {
			URL     string `json:"url"`
			B64JSON string `json:"b64_json"`
		} `json:"data"`
	}
	if err := json.Unmarshal(respBody, &data); err != nil || len(data.Data) == 0 {
		a.failJob(w, taskID, http.StatusBadGateway, "图像生成完成，但模型接口没有返回图片")
		return
	}
	if body.Ephemeral {
		b64 := strings.TrimSpace(data.Data[0].B64JSON)
		if b64 == "" {
			a.failJob(w, taskID, http.StatusBadGateway, "图像生成完成，但模型接口没有返回 base64 图像")
			return
		}
		raw, decErr := base64.StdEncoding.DecodeString(b64)
		if decErr != nil || len(raw) == 0 {
			a.failJob(w, taskID, http.StatusBadGateway, "模型返回的 base64 图像无法解码")
			return
		}
		mimeType, _, actualW, actualH := sniffImage(raw, width, height)
		dataURL := "data:" + mimeType + ";base64," + base64.StdEncoding.EncodeToString(raw)
		a.Jobs.Update(taskID, "整理临时分镜画面…", 99, "engine")
		a.Jobs.Finish(taskID)
		writeJSON(w, http.StatusOK, map[string]any{
			"ok": true,
			"image": map[string]any{
				"url":    dataURL,
				"path":   "",
				"name":   "shot-" + taskID + extensionForMime(mimeType),
				"width":  actualW,
				"height": actualH,
				"mtime":  time.Now().UnixMilli(),
			},
			"meta": map[string]any{
				"modelId":   scheme.ID,
				"modelName": scheme.Name,
				"endpoint":  scheme.Endpoint,
				"elapsedMs": time.Since(started).Milliseconds(),
				"taskId":    taskID,
				"hasInit":   initB64 != "",
				"ephemeral": true,
			},
		})
		return
	}
	if strings.TrimSpace(data.Data[0].URL) == "" {
		a.failJob(w, taskID, http.StatusBadGateway, "图像生成完成，但模型接口没有返回图片地址")
		return
	}
	rel, fileURL := normalizeFileRef(data.Data[0].URL)
	if fileURL == "" {
		a.failJob(w, taskID, http.StatusBadGateway, "图像地址无法归一为资源库文件")
		return
	}
	info, _ := os.Stat(filepath.Join(a.DataRoot, filepath.FromSlash(rel)))
	actualW, actualH := width, height
	actualMtime := time.Now().UnixMilli()
	if info != nil {
		actualMtime = info.ModTime().UnixMilli()
	}
	a.Jobs.Update(taskID, "写入资源库并整理结果…", 99, "engine")
	a.Jobs.Finish(taskID)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true,
		"image": map[string]any{
			"url":    fileURL,
			"path":   rel,
			"name":   filepath.Base(rel),
			"width":  actualW,
			"height": actualH,
			"mtime":  actualMtime,
		},
		"meta": map[string]any{
			"modelId":   scheme.ID,
			"modelName": scheme.Name,
			"endpoint":  scheme.Endpoint,
			"elapsedMs": time.Since(started).Milliseconds(),
			"taskId":    taskID,
			"hasInit":   initB64 != "",
		},
	})
}

// ==== 图像超分放大（ESRGAN，由 Lunar_Harness 的 /agent/images/upscales 执行） ====

func (a *App) handleRunUpscale(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "只支持 POST")
		return
	}
	var body struct {
		TaskID    string `json:"taskId"`
		ModelID   string `json:"modelId"`
		InitImage string `json:"initImage"`
		Label     string `json:"label"`
	}
	if err := decodeJSONBody(r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	scheme, err := a.resolveScheme(body.ModelID, "image")
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !scheme.CapabilityOr("upscale", false) {
		writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("模型方案「%s」未声明超分放大能力（capabilities.upscale）", scheme.Name))
		return
	}
	if scheme.UpscaleEndpoint() == "" {
		writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("模型方案「%s」未在外部配置声明 upscaleEndpoint", scheme.Name))
		return
	}
	initB64 := rawBase64(body.InitImage)
	if initB64 == "" {
		writeJSONError(w, http.StatusBadRequest, "缺少需要放大的图像数据")
		return
	}
	taskID := strings.TrimSpace(body.TaskID)
	if taskID == "" {
		taskID = newTaskID("upscale")
	}
	label := strings.TrimSpace(body.Label)
	if label == "" {
		label = "超分放大"
	}
	payload := map[string]any{
		"model":     scheme.RuntimeID(),
		"image":     initB64,
		"task_id":   taskID,
		"tile_size": 128,
	}
	a.Jobs.Begin(taskID, label)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	a.StartPoller(ctx, taskID, 40*time.Second, "超分放大中…")
	if err := a.ensureUpstreamForRun(ctx); err != nil {
		a.failJob(w, taskID, http.StatusBadGateway, err.Error())
		return
	}
	started := time.Now()
	respBody, status, err := a.Upstream.PostJSON(ctx, scheme.UpscaleEndpoint(), payload)
	if err != nil {
		a.failJob(w, taskID, http.StatusBadGateway, err.Error())
		return
	}
	if status >= 400 {
		a.failJob(w, taskID, status, extractAPIError(respBody, fmt.Sprintf("超分放大失败（HTTP %d）", status)))
		return
	}
	var data struct {
		Data []struct {
			URL string `json:"url"`
		} `json:"data"`
		Width       int   `json:"width"`
		Height      int   `json:"height"`
		ElapsedMS   int64 `json:"elapsed_ms"`
		CPUFallback bool  `json:"cpu_fallback"`
	}
	if err := json.Unmarshal(respBody, &data); err != nil || len(data.Data) == 0 || strings.TrimSpace(data.Data[0].URL) == "" {
		a.failJob(w, taskID, http.StatusBadGateway, "超分放大完成，但模型接口没有返回图片地址")
		return
	}
	rel, fileURL := normalizeFileRef(data.Data[0].URL)
	if fileURL == "" {
		a.failJob(w, taskID, http.StatusBadGateway, "超分结果地址无法归一为资源库文件")
		return
	}
	info, _ := os.Stat(filepath.Join(a.DataRoot, filepath.FromSlash(rel)))
	actualMtime := time.Now().UnixMilli()
	if info != nil {
		actualMtime = info.ModTime().UnixMilli()
	}
	a.Jobs.Update(taskID, "写入资源库并整理结果…", 99, "engine")
	a.Jobs.Finish(taskID)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true,
		"image": map[string]any{
			"url":    fileURL,
			"path":   rel,
			"name":   filepath.Base(rel),
			"width":  data.Width,
			"height": data.Height,
			"mtime":  actualMtime,
		},
		"meta": map[string]any{
			"modelId":     scheme.ID,
			"modelName":   scheme.Name,
			"endpoint":    scheme.UpscaleEndpoint(),
			"elapsedMs":   time.Since(started).Milliseconds(),
			"engineMs":    data.ElapsedMS,
			"taskId":      taskID,
			"cpuFallback": data.CPUFallback,
			"scale":       scheme.ParamInt("upscaleFactor", 4),
		},
	})
}

// ==== 歌曲生成 ====

func (a *App) handleRunMusic(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "只支持 POST")
		return
	}
	var body struct {
		TaskID   string  `json:"taskId"`
		ModelID  string  `json:"modelId"`
		Lyrics   string  `json:"lyrics"`
		Style    string  `json:"style"`
		Duration float64 `json:"duration"`
		Steps    int     `json:"steps"`
		Seed     *int64  `json:"seed"`
		Name     string  `json:"name"`
		Label    string  `json:"label"`
	}
	if err := decodeJSONBody(r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	scheme, err := a.resolveScheme(body.ModelID, "music")
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	lyrics := strings.TrimSpace(body.Lyrics)
	if lyrics == "" {
		writeJSONError(w, http.StatusBadRequest, "歌词文本不能为空（请连接歌词文本或填写已有歌词）")
		return
	}
	caption := strings.TrimSpace(body.Style)
	if caption == "" {
		caption = scheme.ParamString("defaultCaption", "")
	}
	if caption == "" {
		writeJSONError(w, http.StatusBadRequest, "风格氛围不能为空（请连接风格氛围输出或填写风格描述）")
		return
	}
	duration := body.Duration
	if duration <= 0 {
		duration = scheme.ParamFloat("defaultDuration", 45)
	}
	steps := body.Steps
	if steps <= 0 {
		steps = scheme.ParamInt("defaultSteps", 20)
	}
	seed := int64(-1)
	if body.Seed != nil {
		seed = *body.Seed
	}
	taskID := strings.TrimSpace(body.TaskID)
	if taskID == "" {
		taskID = newTaskID("music")
	}
	label := strings.TrimSpace(body.Label)
	if label == "" {
		label = "歌曲生成"
	}
	name := strings.TrimSpace(body.Name)
	if name == "" {
		name = "歌曲-" + time.Now().Format("20060102-150405")
	}
	payload := map[string]any{
		"model":    scheme.RuntimeID(),
		"caption":  caption,
		"lyrics":   lyrics,
		"duration": duration,
		"steps":    steps,
		"seed":     seed,
		"name":     name,
		"task_id":  taskID,
	}
	a.Jobs.Begin(taskID, label)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	a.StartPoller(ctx, taskID, 75*time.Second, "模型正在生成歌曲…")
	if err := a.ensureUpstreamForRun(ctx); err != nil {
		a.failJob(w, taskID, http.StatusBadGateway, err.Error())
		return
	}
	started := time.Now()
	respBody, status, err := a.Upstream.PostJSON(ctx, scheme.Endpoint, payload)
	if err != nil {
		a.failJob(w, taskID, http.StatusBadGateway, err.Error())
		return
	}
	if status >= 400 {
		a.failJob(w, taskID, status, extractAPIError(respBody, fmt.Sprintf("歌曲生成失败（HTTP %d）", status)))
		return
	}
	var data struct {
		URL             string  `json:"url"`
		Path            string  `json:"path"`
		Name            string  `json:"name"`
		DurationSeconds float64 `json:"duration_seconds"`
		Seed            int64   `json:"seed"`
	}
	if err := json.Unmarshal(respBody, &data); err != nil {
		a.failJob(w, taskID, http.StatusBadGateway, "解析歌曲生成结果失败")
		return
	}
	rawRef := data.Path
	if strings.TrimSpace(rawRef) == "" {
		rawRef = data.URL
	}
	rel, fileURL := normalizeFileRef(rawRef)
	if fileURL == "" {
		a.failJob(w, taskID, http.StatusBadGateway, "歌曲生成完成，但模型接口没有返回音频文件")
		return
	}
	baseName := strings.TrimSpace(data.Name)
	if baseName == "" {
		baseName = strings.TrimSuffix(filepath.Base(rel), filepath.Ext(rel))
	}
	audioName := filepath.Base(rel)
	if audioName == "" {
		audioName = baseName + ".wav"
	}
	a.Jobs.Update(taskID, "写入资源库并整理结果…", 99, "engine")
	a.Jobs.Finish(taskID)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true,
		"audio": map[string]any{
			"url":      fileURL,
			"path":     rel,
			"name":     audioName,
			"baseName": baseName,
			"duration": data.DurationSeconds,
			"seed":     data.Seed,
		},
		"meta": map[string]any{
			"modelId":   scheme.ID,
			"modelName": scheme.Name,
			"endpoint":  scheme.Endpoint,
			"elapsedMs": time.Since(started).Milliseconds(),
			"taskId":    taskID,
			"caption":   caption,
			"duration":  duration,
			"steps":     steps,
		},
	})
}

// ==== 歌词强制对齐 ====

func (a *App) handleRunAlign(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "只支持 POST")
		return
	}
	var body struct {
		TaskID   string `json:"taskId"`
		ModelID  string `json:"modelId"`
		AudioB64 string `json:"audioB64"`
		Lyrics   string `json:"lyrics"`
		Label    string `json:"label"`
	}
	if err := decodeJSONBody(r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	scheme, err := a.resolveScheme(body.ModelID, "align")
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	lyrics := strings.TrimSpace(body.Lyrics)
	if lyrics == "" {
		writeJSONError(w, http.StatusBadRequest, "歌词文本不能为空")
		return
	}
	audioB64 := rawBase64(body.AudioB64)
	if audioB64 == "" {
		writeJSONError(w, http.StatusBadRequest, "缺少 WAV 音频数据")
		return
	}
	head, err := base64.StdEncoding.DecodeString(audioB64)
	if err != nil || len(head) < 12 || string(head[:4]) != "RIFF" || string(head[8:12]) != "WAVE" {
		writeJSONError(w, http.StatusBadRequest, "歌词对齐仅支持 WAV 音频（RIFF/WAVE）")
		return
	}
	taskID := strings.TrimSpace(body.TaskID)
	if taskID == "" {
		taskID = newTaskID("align")
	}
	label := strings.TrimSpace(body.Label)
	if label == "" {
		label = "歌词对齐"
	}
	payload := map[string]any{
		"audio_b64": audioB64,
		"format":    "wav",
		"text":      lyrics,
		"task_id":   taskID,
	}
	a.Jobs.Begin(taskID, label)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	a.StartPoller(ctx, taskID, 18*time.Second, "模型正在强制对齐歌词…")
	if err := a.ensureUpstreamForRun(ctx); err != nil {
		a.failJob(w, taskID, http.StatusBadGateway, err.Error())
		return
	}
	started := time.Now()
	respBody, status, err := a.Upstream.PostJSON(ctx, scheme.Endpoint, payload)
	if err != nil {
		a.failJob(w, taskID, http.StatusBadGateway, err.Error())
		return
	}
	if status >= 400 {
		a.failJob(w, taskID, status, extractAPIError(respBody, fmt.Sprintf("歌词对齐失败（HTTP %d）", status)))
		return
	}
	var data struct {
		Lines    []map[string]any `json:"lines"`
		Words    []map[string]any `json:"words"`
		TotalMS  float64          `json:"total_ms"`
		Duration float64          `json:"duration"`
	}
	if err := json.Unmarshal(respBody, &data); err != nil {
		a.failJob(w, taskID, http.StatusBadGateway, "解析歌词对齐结果失败")
		return
	}
	if len(data.Lines) == 0 {
		a.failJob(w, taskID, http.StatusUnprocessableEntity, "对齐接口没有返回有效歌词时间轴")
		return
	}
	a.Jobs.Update(taskID, "整理时间轴…", 99, "engine")
	a.Jobs.Finish(taskID)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"lines":    data.Lines,
		"totalMs":  data.TotalMS,
		"duration": data.Duration,
		"meta": map[string]any{
			"modelId":   scheme.ID,
			"modelName": scheme.Name,
			"endpoint":  scheme.Endpoint,
			"elapsedMs": time.Since(started).Milliseconds(),
			"taskId":    taskID,
			"words":     len(data.Words),
		},
	})
}

// ==== 通用文本 / 对话模型（AI 作词等文本节点） ====

func (a *App) handleRunChat(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "只支持 POST")
		return
	}
	var body struct {
		TaskID      string  `json:"taskId"`
		ModelID     string  `json:"modelId"`
		System      string  `json:"system"`
		Prompt      string  `json:"prompt"`
		Temperature float64 `json:"temperature"`
		MaxTokens   int     `json:"maxTokens"`
		Label       string  `json:"label"`
	}
	if err := decodeJSONBody(r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	scheme, err := a.resolveScheme(body.ModelID, "chat")
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	prompt := strings.TrimSpace(body.Prompt)
	if prompt == "" {
		writeJSONError(w, http.StatusBadRequest, "提示词不能为空")
		return
	}
	temp := body.Temperature
	if temp <= 0 {
		temp = scheme.ParamFloat("defaultTemperature", 0.8)
	}
	maxTokens := body.MaxTokens
	if maxTokens <= 0 {
		maxTokens = scheme.ParamInt("defaultMaxTokens", 700)
	}
	taskID := strings.TrimSpace(body.TaskID)
	if taskID == "" {
		taskID = newTaskID("chat")
	}
	label := strings.TrimSpace(body.Label)
	if label == "" {
		label = "AI 文本生成"
	}
	messages := make([]map[string]string, 0, 2)
	if strings.TrimSpace(body.System) != "" {
		messages = append(messages, map[string]string{"role": "system", "content": strings.TrimSpace(body.System)})
	}
	messages = append(messages, map[string]string{"role": "user", "content": prompt})
	payload := map[string]any{
		"model":       scheme.RuntimeID(),
		"messages":    messages,
		"thinking":    false,
		"temperature": temp,
		"max_tokens":  maxTokens,
		"stream":      true,
	}

	a.Jobs.Begin(taskID, label)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	a.StartPollerNever(ctx, taskID)
	if err := a.ensureUpstreamForRun(ctx); err != nil {
		a.failJob(w, taskID, http.StatusBadGateway, err.Error())
		return
	}
	raw, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.Upstream.BaseURL()+scheme.Endpoint, strings.NewReader(string(raw)))
	if err != nil {
		a.failJob(w, taskID, http.StatusBadGateway, err.Error())
		return
	}
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{}
	resp, err := client.Do(req)
	if err != nil {
		a.failJob(w, taskID, http.StatusBadGateway, fmt.Sprintf("调用文本模型失败：%v", err))
		return
	}
	defer resp.Body.Close()
	started := time.Now()
	if resp.StatusCode >= 400 {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		a.failJob(w, taskID, resp.StatusCode, extractAPIError(errBody, fmt.Sprintf("文本模型调用失败（HTTP %d）", resp.StatusCode)))
		return
	}
	contentType := strings.ToLower(resp.Header.Get("Content-Type"))
	a.Jobs.Update(taskID, "准备作词模型…", 6, "engine")

	// 非流式 JSON 响应
	if strings.Contains(contentType, "application/json") {
		rawBody, rerr := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		if rerr != nil {
			a.failJob(w, taskID, http.StatusBadGateway, "读取文本模型响应失败")
			return
		}
		var data struct {
			Choices []struct {
				Message struct {
					Content string `json:"content"`
				} `json:"message"`
			} `json:"choices"`
		}
		if err := json.Unmarshal(rawBody, &data); err != nil || len(data.Choices) == 0 {
			a.failJob(w, taskID, http.StatusBadGateway, extractAPIError(rawBody, "文本模型返回无法解析的响应"))
			return
		}
		text := data.Choices[0].Message.Content
		if strings.TrimSpace(text) == "" {
			a.failJob(w, taskID, http.StatusBadGateway, "模型没有返回文本内容，请稍后重试")
			return
		}
		a.Jobs.Update(taskID, "整理文本结果…", 96, "engine")
		a.Jobs.Finish(taskID)
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":      true,
			"content": text,
			"chars":   len([]rune(text)),
			"meta": map[string]any{
				"modelId":   scheme.ID,
				"modelName": scheme.Name,
				"endpoint":  scheme.Endpoint,
				"elapsedMs": time.Since(started).Milliseconds(),
				"taskId":    taskID,
			},
		})
		return
	}

	// SSE 流式响应
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 64<<10), 4<<20)
	var content strings.Builder
	var streamErr string
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, ":") || !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" || data == "[DONE]" {
			continue
		}
		var frame struct {
			Error   any `json:"error"`
			Choices []struct {
				Delta struct {
					Content string `json:"content"`
				} `json:"delta"`
				Message struct {
					Content string `json:"content"`
				} `json:"message"`
			} `json:"choices"`
		}
		if json.Unmarshal([]byte(data), &frame) != nil {
			continue
		}
		if frame.Error != nil {
			switch v := frame.Error.(type) {
			case string:
				streamErr = v
			case map[string]any:
				streamErr = stringField(v, "message")
			}
			if streamErr == "" {
				streamErr = "文本模型返回错误"
			}
			break
		}
		if len(frame.Choices) == 0 {
			continue
		}
		delta := frame.Choices[0].Delta.Content
		if delta == "" {
			delta = frame.Choices[0].Message.Content
		}
		if delta != "" {
			content.WriteString(delta)
			chars := len([]rune(content.String()))
			pct := 12 + chars*84/600
			if pct > 95 {
				pct = 95
			}
			a.Jobs.Update(taskID, fmt.Sprintf("模型正在生成文本…（已生成 %d 字）", chars), pct, "engine")
		}
	}
	if err := scanner.Err(); err != nil && streamErr == "" {
		streamErr = "读取流式文本响应失败：" + err.Error()
	}
	if streamErr != "" {
		a.failJob(w, taskID, http.StatusBadGateway, streamErr)
		return
	}
	text := content.String()
	if strings.TrimSpace(text) == "" {
		a.failJob(w, taskID, http.StatusBadGateway, "模型没有返回文本内容，请稍后重试")
		return
	}
	a.Jobs.Update(taskID, "整理文本结果…", 97, "engine")
	a.Jobs.Finish(taskID)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"content": text,
		"chars":   len([]rune(text)),
		"meta": map[string]any{
			"modelId":   scheme.ID,
			"modelName": scheme.Name,
			"endpoint":  scheme.Endpoint,
			"elapsedMs": time.Since(started).Milliseconds(),
			"taskId":    taskID,
		},
	})
}

// StartPollerNever 保留任务进度表为本地阶段（聊天流式增量由本进程直接更新）。
func (a *App) StartPollerNever(ctx context.Context, taskID string) {
	go func() {
		ticker := time.NewTicker(800 * time.Millisecond)
		defer ticker.Stop()
		ticks := 0
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				ticks++
				// 仅在等待首 token 时缓慢推进；流式增量会以更高百分比覆盖（单调不回退）。
				if ticks <= 12 {
					a.Jobs.Update(taskID, "准备作词模型…", 6+ticks, "local")
				}
			}
		}
	}()
}
