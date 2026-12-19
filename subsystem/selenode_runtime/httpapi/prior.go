package httpapi

// prior.go 先验路由工具的参数化 HTTP 入口。
//
// 调用方在能力路由执行前用 JSON 显式指定 task（vocal_separate / text_embed /
// vision_embed / asr_transcribe / vision_chat / engram_chat / search_route /
// search_digest），由同一个 CPU 槽位的工具模型完成推理。

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"LunarSubsystem/SelenodeRuntime/host"
	"LunarSubsystem/SelenodeRuntime/priorirouting"
	"LunarSubsystem/SelenodeRuntime/runtime"
)

// priorInvokeFn 供单测替换 runtime.PriorInvoke。
var priorInvokeFn = runtime.PriorInvoke

// PriorHandler 显式参数化调用先验路由工具（POST JSON）。
func PriorHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxBodyBytes))
	if err != nil {
		writeError(w, http.StatusBadRequest, "读取请求体失败: "+err.Error())
		return
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		writeErrorParam(w, http.StatusBadRequest, "task", "请求体必须是 JSON 对象")
		return
	}
	var probe struct {
		Task string `json:"task"`
	}
	if err := json.Unmarshal(trimmed, &probe); err != nil {
		writeError(w, http.StatusBadRequest, "请求体不是有效 JSON: "+err.Error())
		return
	}
	if probe.Task == "" {
		writeErrorParam(w, http.StatusBadRequest, "task", "task 不能为空")
		return
	}
	out, err := priorInvokeFn(r.Context(), string(trimmed))
	if err != nil {
		host.Warn(module, "先验路由调用失败: %v", err)
		if errors.Is(err, priorirouting.ErrInvalidRequest) {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if errors.Is(err, priorirouting.ErrUnsupportedTask) {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeError(w, http.StatusBadGateway, "先验路由执行失败: "+err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(out))
}