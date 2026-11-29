package httpapi

// engine.go 统一推理引擎的模型管理、状态、图像生成与语音转写端点。
//
// 这些端点只做参数整形与结果包装，真正的推理全部落到 protocol/agentbase
// 与 engine/selenode/runtime，不依赖任何外部模型服务。

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"LunarSubsystem/LunarHarness/engine/console/logger"
	"LunarSubsystem/LunarHarness/engine/selenode/runtime"
	"LunarSubsystem/LunarHarness/protocol/agentbase"
)

// ModelsHandler 统一引擎模型清单与槽位状态。
func ModelsHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	models := runtime.Models()
	out := make([]map[string]any, 0, len(models))
	for id, m := range models {
		out = append(out, map[string]any{
			"id":      id,
			"kind":    m.Kind,
			"slot":    m.Slot,
			"backend": m.Backend,
			"model":   m.Model,
		})
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"enabled": runtime.Enabled(),
		"models":  out,
		"slots":   slotStatus(),
	})
}

// ModelActionHandler 显式加载/卸载模型（body: {"model": "id"}）。
func ModelActionHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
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
		_, release, err := s.Acquire(id)
		if err != nil {
			writeError(w, http.StatusBadGateway, err.Error())
			return
		}
		release()
		_ = json.NewEncoder(w).Encode(map[string]any{"model": id, "loaded": true})
	case "unload":
		unloaded, err := s.Unload(id)
		if err != nil {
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
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	// 后端探测结果（启动时按 CUDA → Vulkan → CPU 选定），原生库过旧时为空。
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
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !agentbase.NativeImageEnabled() {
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
	raw, err := agentbase.GenerateImage(r.Context(), string(reqJSON), nil)
	if err != nil {
		logger.Warn(module, "图像生成失败: %v", err)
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
func TranscriptionsHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		AudioB64 string `json:"audio_b64"`
		Format   string `json:"format"`
		Input    struct {
			Data   string `json:"data"`
			Format string `json:"format"`
		} `json:"input_audio"`
		Model string `json:"model"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "请求体不是有效 JSON")
		return
	}
	audio := strings.TrimSpace(body.AudioB64)
	format := strings.TrimSpace(body.Format)
	if audio == "" && body.Input.Data != "" {
		audio = strings.TrimSpace(body.Input.Data)
		format = strings.TrimSpace(body.Input.Format)
	}
	if audio == "" {
		writeError(w, http.StatusBadRequest, "audio_b64 不能为空")
		return
	}
	if format == "" {
		format = "wav"
	}
	text, err := agentbase.Transcribe(r.Context(), audio, format)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"text": text})
}

func slotStatus() []any {
	slots := []any{}
	if s := runtime.Scheduler(); s != nil {
		for _, st := range s.Status() {
			slots = append(slots, st)
		}
	}
	return slots
}
