package httpapi

// engine.go 统一推理引擎的模型管理、状态、图像生成与语音转写端点。
//
// 这些端点只做参数整形与结果包装，真正的推理全部落到 runtime 包，
// 不依赖任何外部模型服务。

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"sort"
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
		Model          string  `json:"model"`
		Prompt         string  `json:"prompt"`
		NegativePrompt string  `json:"negative_prompt"`
		Size           string  `json:"size"`
		Width          int     `json:"width"`
		Height         int     `json:"height"`
		N              int     `json:"n"`
		Steps          int     `json:"steps"`
		CFGScale       float64 `json:"cfg_scale"`
		Seed           int64   `json:"seed"`
		InitImage      string  `json:"init_image"`
		Strength       float64 `json:"strength"`
		Sampler        string  `json:"sampler"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "请求体不是有效 JSON")
		return
	}
	if strings.TrimSpace(body.Prompt) == "" {
		writeError(w, http.StatusBadRequest, "prompt 不能为空")
		return
	}
	if body.Width == 0 || body.Height == 0 {
		switch body.Size {
		case "512x512":
			body.Width, body.Height = 512, 512
		case "768x768":
			body.Width, body.Height = 768, 768
		case "1024x1024", "":
			body.Width, body.Height = 1024, 1024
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
		"strength":        body.Strength,
		"sampler":         body.Sampler,
	}
	reqJSON, err := json.Marshal(req)
	if err != nil {
		writeError(w, http.StatusBadRequest, "请求序列化失败")
		return
	}
	raw, err := runtime.GenerateImage("", string(reqJSON), nil)
	if err != nil {
		host.Warn(module, "图像生成失败: %v", err)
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
	}
	if err := json.Unmarshal([]byte(raw), &result); err != nil {
		writeError(w, http.StatusBadGateway, "解析图像结果失败")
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
		data = append(data, map[string]any{"b64_json": b64})
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"created": time.Now().Unix(),
		"model":   body.Model,
		"data":    data,
	})
}

// TranscriptionsHandler 语音转写（JSON：{"audio_b64","format"}）。
// TranscriptionsHandler 语音转写。
//
// 两种请求体都接受：OpenAI v1 标准的 multipart/form-data（file + model + response_format）
// 与本引擎原有的 JSON（audio_b64 / input_audio.data）。响应按 response_format 给：
// text 直接回纯文本正文，其余回 {"text": "..."}。
func TranscriptionsHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	audio, format, responseFormat, modelName, err := readTranscriptionInput(w, r)
	if err != nil {
		writeErrorParam(w, http.StatusBadRequest, "file", err.Error())
		return
	}
	if audio == "" {
		writeErrorParam(w, http.StatusBadRequest, "file", "audio 不能为空")
		return
	}
	if format == "" {
		format = "wav"
	}
	modelID := ""
	if name := strings.TrimSpace(modelName); name != "" {
		m, found := runtime.ModelKey(name)
		if !found {
			writeErrorParam(w, http.StatusNotFound, "model", "模型不存在: "+name)
			return
		}
		if m.Kind != "" && m.Kind != "asr" {
			writeErrorParam(w, http.StatusNotFound, "model",
				"模型 "+m.ID+" 的类型是 "+m.Kind+"，不提供语音转写")
			return
		}
		modelID = m.ID
	}
	text, err := runtime.Transcribe(modelID, audio, format)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	if strings.EqualFold(responseFormat, "text") {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte(text))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"text": text})
}

// readTranscriptionInput 读取转写输入：multipart 走标准字段 file，否则按 JSON 取 base64。
func readTranscriptionInput(w http.ResponseWriter, r *http.Request) (audio, format, responseFormat, model string, err error) {
	if strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "multipart/form-data") {
		r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
		if parseErr := r.ParseMultipartForm(maxBodyBytes); parseErr != nil {
			return "", "", "", "", fmt.Errorf("multipart 解析失败: %w", parseErr)
		}
		file, header, fileErr := r.FormFile("file")
		if fileErr != nil {
			return "", "", "", "", fmt.Errorf("缺少 file 字段")
		}
		defer file.Close()
		data, readErr := io.ReadAll(io.LimitReader(file, maxBodyBytes))
		if readErr != nil {
			return "", "", "", "", fmt.Errorf("读取 file 失败: %w", readErr)
		}
		format = strings.TrimPrefix(strings.ToLower(filepath.Ext(header.Filename)), ".")
		return base64.StdEncoding.EncodeToString(data), format,
			r.FormValue("response_format"), r.FormValue("model"), nil
	}
	var body struct {
		AudioB64 string `json:"audio_b64"`
		Format   string `json:"format"`
		Input    struct {
			Data   string `json:"data"`
			Format string `json:"format"`
		} `json:"input_audio"`
		Model          string `json:"model"`
		ResponseFormat string `json:"response_format"`
	}
	if decodeErr := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes)).Decode(&body); decodeErr != nil {
		return "", "", "", "", fmt.Errorf("请求体不是有效 JSON")
	}
	audio = strings.TrimSpace(body.AudioB64)
	format = strings.TrimSpace(body.Format)
	if audio == "" && body.Input.Data != "" {
		audio = strings.TrimSpace(body.Input.Data)
		format = strings.TrimSpace(body.Input.Format)
	}
	return audio, format, body.ResponseFormat, body.Model, nil
}

// slotStatus 槽位状态（读后台快照，永不等待推理）。
func slotStatus() []any {
	slots := []any{}
	for _, st := range runtime.SlotSnapshot() {
		slots = append(slots, st)
	}
	return slots
}
