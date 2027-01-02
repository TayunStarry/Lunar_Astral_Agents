package httpapi

// engine.go 统一推理引擎的模型管理、状态、图像生成与语音转写端点。
//
// 这些端点只做参数整形与结果包装，真正的推理全部落到 runtime 包，
// 不依赖任何外部模型服务。

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"LunarSubsystem/SelenodeRuntime/host"
	"LunarSubsystem/SelenodeRuntime/runtime"
)

// controlWait 加载 / 卸载这类控制指令等待槽位空闲的上限。
//
// 槽位正被一次生成占用时（可能几分钟），控制指令必须立刻回执而不是把 HTTP 连接
// 挂在推理上：接口面是否可用，不能由推理时长决定。超过这个上限即返回 409，
// 由调用方决定「稍后重试」还是「先中断当前生成」。
const controlWait = 2 * time.Second

// modelsCreated 模型清单里的 created 字段（OpenAI 标准字段，进程内固定一个时间）。
var modelsCreated = time.Now().Unix()

// ModelsHandler 模型清单。
//
// 输出是 OpenAI v1 的 list 形状（object:"list" + data[{id,object,created,owned_by}]），
// 每条再附加引擎自己的 kind / slot / backend / model 字段，顶层再带 enabled / slots：
// 标准客户端只读 data，控制面读扩展字段，两边看到的是同一份清单。
func ModelsHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		methodNotAllowed(w)
		return
	}
	models := runtime.Models()
	out := make([]map[string]any, 0, len(models))
	for id, m := range models {
		out = append(out, modelItem(id, m))
	}
	sort.Slice(out, func(i, j int) bool { return out[i]["id"].(string) < out[j]["id"].(string) })
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"object":  "list",
		"data":    out,
		"enabled": runtime.Enabled(),
		"slots":   slotStatus(),
	})
}

// ModelActionHandler 显式加载/卸载模型（body: {"model": "id"}）。
func ModelActionHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	var body struct {
		Model string `json:"model"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "请求体不是有效 JSON")
		return
	}
	id := strings.TrimSpace(body.Model)
	if id == "" {
		writeError(w, http.StatusBadRequest, "model 不能为空")
		return
	}
	s := runtime.Scheduler()
	if s == nil {
		writeError(w, http.StatusServiceUnavailable, "统一推理引擎未启用")
		return
	}
	action := strings.TrimPrefix(r.URL.Path, "/agent/models/")
	switch action {
	case "load":
		// 限时装载：目标槽位正被一次生成占用时立刻回 409，不把控制面挂在推理上。
		// 不管目标模型在哪个槽位，其它槽位的推理都不会影响这次装载（槽位之间无共享锁）。
		if err := runtime.TryLoad(id, controlWait); err != nil {
			if errors.Is(err, runtime.ErrSlotBusy) {
				writeError(w, http.StatusConflict,
					err.Error()+"；已装载的模型可继续使用，请稍后重试或先中断当前生成")
				return
			}
			writeError(w, http.StatusBadGateway, err.Error())
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"model": id, "loaded": true})
	case "unload":
		unloaded, err := runtime.TryUnload(id, controlWait)
		if err != nil {
			if errors.Is(err, runtime.ErrSlotBusy) {
				writeError(w, http.StatusConflict,
					err.Error()+"；请稍后重试或先中断当前生成")
				return
			}
			writeError(w, http.StatusBadGateway, err.Error())
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"model": id, "unloaded": unloaded})
	default:
		http.NotFound(w, r)
	}
}

// StatusHandler 引擎运行状态。
func StatusHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w)
		return
	}
	// 后端与设备的实时信息（选定后端进程内固定，空闲显存随时变化）；原生库过旧时为空。
	var backend json.RawMessage
	if info := runtime.BackendInfo(); info != "" {
		backend = json.RawMessage(info)
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"enabled":       runtime.Enabled(),
		"image_enabled": runtime.ImageEnabled(),
		"backend":       backend,
		"slots":         slotStatus(),
	})
}

// ImagesHandler 图像生成（OpenAI images 兼容 + 扩展参数）。
//
// model 可以是模型清单里的任一图像模型（角色 id 如 default_render，或备用档物理 id
// 如 z-image-turbo）；留空时走引擎默认渲染模型。init_image 传原始 base64（不含 data: 前缀）
// 的 PNG / JPEG：Qwen Image 系列按参考图指令编辑通道执行，其余模型按 strength 做图生图。
func ImagesHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	if !runtime.ImageEnabled() {
		writeError(w, http.StatusNotImplemented, "图像生成引擎未启用")
		return
	}
	var body struct {
		Model          string          `json:"model"`
		Prompt         string          `json:"prompt"`
		NegativePrompt string          `json:"negative_prompt"`
		Size           string          `json:"size"`
		Width          int             `json:"width"`
		Height         int             `json:"height"`
		N              int             `json:"n"`
		Steps          int             `json:"steps"`
		CFGScale       float64         `json:"cfg_scale"`
		Seed           int64           `json:"seed"`
		InitImage      string          `json:"init_image"`
		EndImage       string          `json:"end_image"`
		Frames         int             `json:"frames"`
		FPS            int             `json:"fps"`
		Strength       float64         `json:"strength"`
		Sampler        string          `json:"sampler"`
		Scheduler      string          `json:"scheduler"`
		Hires          json.RawMessage `json:"hires"`
		RefImages      []string        `json:"ref_images"`
		RefAudios      []string        `json:"ref_audios"`
		ResponseFormat string          `json:"response_format"`
		TaskID         string          `json:"task_id"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "请求体不是有效 JSON")
		return
	}
	if strings.TrimSpace(body.Prompt) == "" {
		writeError(w, http.StatusBadRequest, "prompt 不能为空")
		return
	}
	responseFormat := strings.ToLower(strings.TrimSpace(body.ResponseFormat))
	if responseFormat == "" {
		responseFormat = "b64_json"
	}
	if responseFormat != "b64_json" && responseFormat != "url" {
		writeAPIError(w, paramsFail("invalid_value", "response_format",
			"response_format 只支持 url 或 b64_json"))
		return
	}
	hasHires := len(body.Hires) > 0 && strings.TrimSpace(string(body.Hires)) != "null"
	// 视频请求（带 frames/fps/end_image/参考条件/hires）不套用图像的 1024 默认尺寸，由原生侧按视频模型默认值处理。
	videoRequest := body.Frames > 0 || body.FPS > 0 || strings.TrimSpace(body.EndImage) != "" ||
		len(body.RefImages) > 0 || len(body.RefAudios) > 0 || hasHires
	if body.Width == 0 || body.Height == 0 {
		switch body.Size {
		case "512x512":
			body.Width, body.Height = 512, 512
		case "768x768":
			body.Width, body.Height = 768, 768
		case "1024x1024", "":
			if !videoRequest {
				body.Width, body.Height = 1024, 1024
			}
		default:
			if _, err := fmt.Sscanf(body.Size, "%dx%d", &body.Width, &body.Height); err != nil {
				body.Width, body.Height = 1024, 1024
			}
		}
	}
	req := map[string]any{
		"prompt":          body.Prompt,
		"negative_prompt": body.NegativePrompt,
		"width":           body.Width,
		"height":          body.Height,
		"steps":           body.Steps,
		"cfg_scale":       body.CFGScale,
		"seed":            body.Seed,
		"batch":           body.N,
		"init_image":      body.InitImage,
		"end_image":       body.EndImage,
		"frames":          body.Frames,
		"fps":             body.FPS,
		"strength":        body.Strength,
		"sampler":         body.Sampler,
	}
	if strings.TrimSpace(body.Scheduler) != "" {
		req["scheduler"] = strings.TrimSpace(body.Scheduler)
	}
	if hasHires {
		req["hires"] = body.Hires
	}
	if len(body.RefImages) > 0 {
		refs := make([]string, 0, len(body.RefImages))
		for _, item := range body.RefImages {
			refs = append(refs, stripBase64DataURL(item))
		}
		req["ref_images"] = refs
	}
	// ref_audios 走 base64 编码的 RIFF WAV：写入进程临时目录，把路径交给原生层读取，
	// 生成结束（或失败）后整目录清理，避免向 HTTP 暴露任意本地文件路径。
	if len(body.RefAudios) > 0 {
		tempDir, paths, refErr := writeRefAudioTemps(body.RefAudios)
		if refErr != nil {
			writeError(w, http.StatusBadRequest, refErr.Error())
			return
		}
		defer os.RemoveAll(tempDir)
		req["ref_audios"] = paths
	}
	reqJSON, err := json.Marshal(req)
	if err != nil {
		writeError(w, http.StatusBadRequest, "请求序列化失败")
		return
	}
	// 可选任务进度：前端带 task_id 时把扩散步进写入宿主 taskprogress，
	// 由 /art/api/tasks 按 key 回传给节点界面；未带 task_id 时保持无副作用。
	taskKey := artTaskKey(body.TaskID)
	taskLabel := "图像生成"
	if videoRequest {
		taskLabel = "视频生成"
	}
	if taskKey != "" {
		host.BeginTask(taskKey, taskLabel)
		host.ReportTask(taskKey, "准备模型与提示词", 2, 100)
	}
	raw, err := runtime.GenerateImage(strings.TrimSpace(body.Model), string(reqJSON), func(step, total int) {
		if taskKey == "" {
			return
		}
		if total <= 0 {
			total = 30
		}
		if step < 0 {
			step = 0
		}
		if step > total {
			step = total
		}
		percent := 5 + step*90/total
		if videoRequest {
			host.ReportTask(taskKey, fmt.Sprintf("音视频扩散 %d/%d 步", step, total), percent, 100)
		} else {
			host.ReportTask(taskKey, fmt.Sprintf("扩散生成 %d/%d 步", step, total), percent, 100)
		}
	})
	if err != nil {
		if taskKey != "" {
			host.FailTask(taskKey, err.Error())
		}
		if videoRequest {
			host.Warn(module, "视频生成失败: %v", err)
		} else {
			host.Warn(module, "图像生成失败: %v", err)
		}
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	var result struct {
		Data []struct {
			B64 string `json:"b64_json"`
		} `json:"data"`
		ImagesB64 []string `json:"images"`
		Width     int      `json:"width"`
		Height    int      `json:"height"`
		Seed      int64    `json:"seed"`
		VideoB64  string   `json:"video_b64"`
		Mime      string   `json:"mime"`
		Frames    int      `json:"frames"`
		FPS       int      `json:"fps"`
		HasAudio  bool     `json:"has_audio"`
		ElapsedMS int64    `json:"elapsed_ms"`
	}
	if err := json.Unmarshal([]byte(raw), &result); err != nil {
		if taskKey != "" {
			host.FailTask(taskKey, "解析图像结果失败")
		}
		writeError(w, http.StatusBadGateway, "解析图像结果失败")
		return
	}
	if result.VideoB64 != "" {
		var entry map[string]any
		if responseFormat == "url" {
			if taskKey != "" {
				host.ReportTask(taskKey, "保存视频到资源库", 98, 100)
			}
			url, saveErr := persistGeneratedImage(r, result.VideoB64)
			if saveErr != nil {
				if taskKey != "" {
					host.FailTask(taskKey, saveErr.Error())
				}
				host.Warn(module, "视频落盘失败: %v", saveErr)
				writeError(w, http.StatusInternalServerError, saveErr.Error())
				return
			}
			entry = map[string]any{"url": url}
		} else {
			entry = map[string]any{"b64_json": result.VideoB64}
		}
		if taskKey != "" {
			host.EndTask(taskKey)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"created": time.Now().Unix(),
			"model":   body.Model,
			"data":    []map[string]any{entry},
			"video": map[string]any{
				"mime":       result.Mime,
				"width":      result.Width,
				"height":     result.Height,
				"frames":     result.Frames,
				"fps":        result.FPS,
				"has_audio":  result.HasAudio,
				"elapsed_ms": result.ElapsedMS,
			},
		})
		return
	}
	images := result.ImagesB64
	if len(images) == 0 {
		for _, d := range result.Data {
			images = append(images, d.B64)
		}
	}
	data := make([]map[string]any, 0, len(images))
	for _, b64 := range images {
		if responseFormat == "url" {
			if taskKey != "" {
				host.ReportTask(taskKey, "保存图像到资源库", 98, 100)
			}
			url, saveErr := persistGeneratedImage(r, b64)
			if saveErr != nil {
				if taskKey != "" {
					host.FailTask(taskKey, saveErr.Error())
				}
				host.Warn(module, "图像落盘失败: %v", saveErr)
				writeError(w, http.StatusInternalServerError, saveErr.Error())
				return
			}
			data = append(data, map[string]any{"url": url})
			continue
		}
		data = append(data, map[string]any{"b64_json": b64})
	}
	if taskKey != "" {
		host.EndTask(taskKey)
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"created": time.Now().Unix(),
		"model":   body.Model,
		"data":    data,
	})
}

// stripBase64DataURL 允许调用方传 data:image/png;base64,... 或纯 base64；原生层只接受纯 base64。
func stripBase64DataURL(s string) string {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "data:") {
		if comma := strings.IndexByte(s, ','); comma > 0 {
			return strings.TrimSpace(s[comma+1:])
		}
	}
	return s
}

// writeRefAudioTemps 把 ref_audios 列表中的 base64 WAV 解码到临时目录，返回目录与绝对路径列表。
func writeRefAudioTemps(items []string) (string, []string, error) {
	if len(items) > 4 {
		return "", nil, fmt.Errorf("ref_audios 最多支持 4 条参考音频")
	}
	dir, err := os.MkdirTemp("", "lunar-ref-audio-*")
	if err != nil {
		return "", nil, fmt.Errorf("创建参考音频临时目录失败: %w", err)
	}
	paths := make([]string, 0, len(items))
	for i, item := range items {
		raw, decErr := base64.StdEncoding.DecodeString(stripBase64DataURL(item))
		if decErr != nil || len(raw) < 12 {
			os.RemoveAll(dir)
			return "", nil, fmt.Errorf("ref_audios[%d] 不是合法的 base64 WAV", i)
		}
		if string(raw[0:4]) != "RIFF" || string(raw[8:12]) != "WAVE" {
			os.RemoveAll(dir)
			return "", nil, fmt.Errorf("ref_audios[%d] 仅支持 RIFF WAV", i)
		}
		if len(raw) > 48<<20 {
			os.RemoveAll(dir)
			return "", nil, fmt.Errorf("ref_audios[%d] 超过 48MB 上限", i)
		}
		p := filepath.Join(dir, fmt.Sprintf("ref-%02d.wav", i))
		if writeErr := os.WriteFile(p, raw, 0o600); writeErr != nil {
			os.RemoveAll(dir)
			return "", nil, fmt.Errorf("写入参考音频失败: %w", writeErr)
		}
		paths = append(paths, p)
	}
	return dir, paths, nil
}

// persistGeneratedImage 把生成图的 base64 按内容哈希写入多媒体目录，返回可供客户端读取的绝对 URL。
func persistGeneratedImage(r *http.Request, b64 string) (string, error) {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(b64))
	if err != nil || len(raw) == 0 {
		return "", fmt.Errorf("图像数据不是合法 base64")
	}
	ext := ".png"
	sub := "multimedia/generated/images/"
	switch {
	case len(raw) >= 12 && string(raw[0:4]) == "RIFF" && string(raw[8:12]) == "AVI ":
		ext = ".avi"
		sub = "multimedia/generated/videos/"
	case len(raw) >= 3 && raw[0] == 0xFF && raw[1] == 0xD8 && raw[2] == 0xFF:
		ext = ".jpg"
	case len(raw) >= 12 && string(raw[0:4]) == "RIFF" && string(raw[8:12]) == "WEBP":
		ext = ".webp"
	}
	sum := sha256.Sum256(raw)
	rel := sub + hex.EncodeToString(sum[:16]) + ext
	if err := host.WriteFileAtomic(rel, raw); err != nil {
		return "", fmt.Errorf("图像落盘失败: %w", err)
	}
	base := strings.TrimRight(host.LocalBaseURL(), "/")
	if base == "" {
		scheme := "http"
		if r.TLS != nil {
			scheme = "https"
		}
		base = scheme + "://" + r.Host
	}
	return base + "/file/read/" + rel, nil
}

type transcriptionInput struct {
	Audio          string
	Format         string
	ResponseFormat string
	Model          string
	Language       string
	Prompt         string
	Temperature    *float64
}

// TranscriptionsHandler 语音转写。
//
// 两种请求体都接受：OpenAI v1 标准的 multipart/form-data（file + model +
// response_format + language + prompt + temperature）与本引擎原有的 JSON
// （audio_b64 / input_audio.data，字段同名）。响应按 response_format 给：
// text 直接回纯文本正文；json 回 {"text": "..."}；verbose_json 回带
// task/language/duration/text/segments 的对象。srt / vtt 需要逐句时间轴，
// 本引擎不伪造，明确 400。
func TranscriptionsHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	input, err := readTranscriptionInput(w, r)
	if err != nil {
		writeErrorParam(w, http.StatusBadRequest, "file", err.Error())
		return
	}
	audio, format, responseFormat, modelName := input.Audio, input.Format, input.ResponseFormat, input.Model
	if audio == "" {
		writeErrorParam(w, http.StatusBadRequest, "file", "audio 不能为空")
		return
	}
	if format == "" {
		format = "wav"
	}
	responseFormat = strings.ToLower(strings.TrimSpace(responseFormat))
	if responseFormat == "" {
		responseFormat = "json"
	}
	switch responseFormat {
	case "json", "text", "verbose_json":
	default:
		writeAPIError(w, paramsFail("invalid_value", "response_format",
			"response_format 只支持 json / text / verbose_json（本引擎不生成 srt/vtt 逐句时间轴）"))
		return
	}
	if input.Temperature != nil && (*input.Temperature < 0 || *input.Temperature > 1) {
		writeAPIError(w, paramsFail("invalid_value", "temperature", "temperature 必须在 [0,1] 区间"))
		return
	}
	modelID := ""
	if name := strings.TrimSpace(modelName); name != "" {
		m, found := modelKeyFn(name)
		if !found {
			writeErrorParam(w, http.StatusNotFound, "model", "模型不存在: "+name)
			return
		}
		if m.Kind != "" && m.Kind != "tool" && m.Kind != "asr" {
			writeErrorParam(w, http.StatusNotFound, "model",
				"模型 "+m.ID+" 的类型是 "+m.Kind+"，不提供语音转写")
			return
		}
		modelID = m.ID
	}
	text, err := runtime.TranscribeWithOptions(modelID, audio, format, runtime.TranscribeOptions{
		Language: strings.TrimSpace(input.Language),
		Prompt:   strings.TrimSpace(input.Prompt),
	})
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	switch responseFormat {
	case "text":
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte(text))
	case "verbose_json":
		duration := wavDurationSeconds(audio)
		language := strings.TrimSpace(input.Language)
		if language == "" {
			language = "unknown"
		}
		segments := []map[string]any{}
		if strings.TrimSpace(text) != "" {
			segments = append(segments, map[string]any{
				"id": 0, "start": 0.0, "end": duration, "text": text,
			})
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"task":     "transcribe",
			"language": language,
			"duration": duration,
			"text":     text,
			"segments": segments,
		})
	default:
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"text": text})
	}
}

// readTranscriptionInput 读取转写输入：multipart 走标准字段 file，否则按 JSON 取 base64。
func readTranscriptionInput(w http.ResponseWriter, r *http.Request) (transcriptionInput, error) {
	var input transcriptionInput
	if strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "multipart/form-data") {
		r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
		if parseErr := r.ParseMultipartForm(maxBodyBytes); parseErr != nil {
			return input, fmt.Errorf("multipart 解析失败: %w", parseErr)
		}
		file, header, fileErr := r.FormFile("file")
		if fileErr != nil {
			return input, fmt.Errorf("缺少 file 字段")
		}
		defer file.Close()
		data, readErr := io.ReadAll(io.LimitReader(file, maxBodyBytes))
		if readErr != nil {
			return input, fmt.Errorf("读取 file 失败: %w", readErr)
		}
		input.Audio = base64.StdEncoding.EncodeToString(data)
		input.Format = strings.TrimPrefix(strings.ToLower(filepath.Ext(header.Filename)), ".")
		input.ResponseFormat = r.FormValue("response_format")
		input.Model = r.FormValue("model")
		input.Language = r.FormValue("language")
		input.Prompt = r.FormValue("prompt")
		if raw := strings.TrimSpace(r.FormValue("temperature")); raw != "" {
			value, convErr := strconv.ParseFloat(raw, 64)
			if convErr != nil {
				return input, fmt.Errorf("temperature 必须是数字")
			}
			input.Temperature = &value
		}
		return input, nil
	}
	var body struct {
		AudioB64 string `json:"audio_b64"`
		Format   string `json:"format"`
		Input    struct {
			Data   string `json:"data"`
			Format string `json:"format"`
		} `json:"input_audio"`
		Model          string   `json:"model"`
		ResponseFormat string   `json:"response_format"`
		Language       string   `json:"language"`
		Prompt         string   `json:"prompt"`
		Temperature    *float64 `json:"temperature"`
	}
	if decodeErr := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes)).Decode(&body); decodeErr != nil {
		return input, fmt.Errorf("请求体不是有效 JSON")
	}
	input.Audio = strings.TrimSpace(body.AudioB64)
	input.Format = strings.TrimSpace(body.Format)
	if input.Audio == "" && body.Input.Data != "" {
		input.Audio = strings.TrimSpace(body.Input.Data)
		input.Format = strings.TrimSpace(body.Input.Format)
	}
	input.ResponseFormat = body.ResponseFormat
	input.Model = body.Model
	input.Language = body.Language
	input.Prompt = body.Prompt
	input.Temperature = body.Temperature
	return input, nil
}

// wavDurationSeconds 从 WAV 头的 fmt/data 块计算时长；非 WAV 或头部不完整时返回 0。
func wavDurationSeconds(audioB64 string) float64 {
	text := strings.TrimSpace(audioB64)
	if strings.HasPrefix(text, "data:") {
		if idx := strings.Index(text, ","); idx >= 0 {
			text = text[idx+1:]
		}
	}
	data, err := base64.StdEncoding.DecodeString(text)
	if err != nil || len(data) < 12 || string(data[0:4]) != "RIFF" || string(data[8:12]) != "WAVE" {
		return 0
	}
	var byteRate uint32
	for pos := 12; pos+8 <= len(data); {
		id := string(data[pos : pos+4])
		size := binary.LittleEndian.Uint32(data[pos+4 : pos+8])
		body := pos + 8
		if id == "fmt " && body+12 <= len(data) {
			byteRate = binary.LittleEndian.Uint32(data[body+8 : body+12])
		}
		if id == "data" && byteRate > 0 {
			end := body + int(size)
			if end > len(data) || end < body {
				end = len(data)
			}
			return float64(end-body) / float64(byteRate)
		}
		next := body + int(size) + int(size&1)
		if next <= pos || next > len(data) {
			return 0
		}
		pos = next
	}
	return 0
}

// slotStatus 槽位状态（读后台快照，永不等待推理）。
func slotStatus() []any {
	slots := []any{}
	for _, st := range runtime.SlotSnapshot() {
		slots = append(slots, st)
	}
	return slots
}
