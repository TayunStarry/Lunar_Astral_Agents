package httpapi

// upscale.go 图像超分放大端点：调用模型方案内置的 ESRGAN 放大链（如 4x-AnimeSharp），
// 把输入图像 base64 直接交给 runtime.UpscaleImage，结果按内容哈希落盘到生成物目录。

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"LunarSubsystem/SelenodeRuntime/host"
	"LunarSubsystem/SelenodeRuntime/runtime"
)

// ImageUpscalesHandler 图像超分放大。
//
// 请求 JSON：{"model":"z-image-turbo","image":"<base64 PNG/JPEG>","task_id":"可选"}；
// 也接受同义字段 init_image 与 data URL 前缀。返回：
// {"created":...,"model":...,"data":[{"url":"..."}],"width":W,"height":H,"elapsed_ms":...,"cpu_fallback":false}
func ImageUpscalesHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	if !runtime.ImageEnabled() {
		writeError(w, http.StatusNotImplemented, "图像生成引擎未启用")
		return
	}
	var body struct {
		Model        string `json:"model"`
		Image        string `json:"image"`
		InitImage    string `json:"init_image"`
		OutputFormat string `json:"output_format"`
		TileSize     int    `json:"tile_size"`
		TaskID       string `json:"task_id"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "请求体不是有效 JSON")
		return
	}
	rawImage := strings.TrimSpace(body.Image)
	if rawImage == "" {
		rawImage = strings.TrimSpace(body.InitImage)
	}
	if idx := strings.Index(rawImage, ","); strings.HasPrefix(rawImage, "data:") && idx >= 0 {
		rawImage = rawImage[idx+1:]
	}
	rawImage = strings.NewReplacer("\n", "", "\r", "", " ", "").Replace(rawImage)
	if rawImage == "" {
		writeErrorParam(w, http.StatusBadRequest, "image", "image 不能为空")
		return
	}
	if _, err := base64.StdEncoding.DecodeString(rawImage); err != nil {
		writeErrorParam(w, http.StatusBadRequest, "image", "image 不是合法的 base64")
		return
	}
	outputFormat := strings.ToLower(strings.TrimSpace(body.OutputFormat))
	if outputFormat == "" {
		outputFormat = "png"
	}
	if outputFormat != "png" && outputFormat != "jpeg" && outputFormat != "jpg" && outputFormat != "webp" {
		writeErrorParam(w, http.StatusBadRequest, "output_format", "output_format 只支持 png / jpeg / webp")
		return
	}

	taskKey := artTaskKey(body.TaskID)
	if taskKey != "" {
		host.BeginTask(taskKey, "超分放大")
		host.ReportTask(taskKey, "准备超分模型与图像", 8, 100)
	}
	req := map[string]any{
		"image":         rawImage,
		"output_format": outputFormat,
	}
	if body.TileSize > 0 {
		req["tile_size"] = body.TileSize
	}
	reqJSON, err := json.Marshal(req)
	if err != nil {
		if taskKey != "" {
			host.FailTask(taskKey, "请求序列化失败")
		}
		writeError(w, http.StatusBadRequest, "请求序列化失败")
		return
	}
	if taskKey != "" {
		host.ReportTask(taskKey, "超分放大中（分块 ESRGAN）", 25, 100)
	}
	raw, err := runtime.UpscaleImage(strings.TrimSpace(body.Model), string(reqJSON))
	if err != nil {
		if taskKey != "" {
			host.FailTask(taskKey, err.Error())
		}
		host.Warn(module, "图像超分放大失败: %v", err)
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	var result struct {
		Images      []string `json:"images"`
		Width       int      `json:"width"`
		Height      int      `json:"height"`
		ElapsedMS   int64    `json:"elapsed_ms"`
		CPUFallback bool     `json:"cpu_fallback"`
	}
	if err := json.Unmarshal([]byte(raw), &result); err != nil {
		if taskKey != "" {
			host.FailTask(taskKey, "解析超分结果失败")
		}
		writeError(w, http.StatusBadGateway, "解析超分结果失败")
		return
	}
	if len(result.Images) == 0 || strings.TrimSpace(result.Images[0]) == "" {
		if taskKey != "" {
			host.FailTask(taskKey, "超分结果为空")
		}
		writeError(w, http.StatusBadGateway, "超分结果为空")
		return
	}
	if taskKey != "" {
		host.ReportTask(taskKey, "保存超分结果到资源库", 95, 100)
	}
	url, saveErr := persistGeneratedImage(r, result.Images[0])
	if saveErr != nil {
		if taskKey != "" {
			host.FailTask(taskKey, saveErr.Error())
		}
		host.Warn(module, "超分结果落盘失败: %v", saveErr)
		writeError(w, http.StatusInternalServerError, saveErr.Error())
		return
	}
	if taskKey != "" {
		host.EndTask(taskKey)
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"created":      time.Now().Unix(),
		"model":        body.Model,
		"data":         []map[string]any{{"url": url}},
		"width":        result.Width,
		"height":       result.Height,
		"elapsed_ms":   result.ElapsedMS,
		"cpu_fallback": result.CPUFallback,
	})
}
