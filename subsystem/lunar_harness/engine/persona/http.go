package persona

// http.go 宿主人设库 HTTP 接口：GET /personas 与 GET/POST /personas/resolve。

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
)

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

// ListHandler GET /personas：返回统一人设库（内置 + 通用基础 + 自定义，含各格式渲染结果）。
func ListHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "只支持 GET"})
		return
	}
	lib := Default()
	all, customSource, customErr := lib.AllWithStatus()
	views := lib.Views(all)
	payload := ListResponse{
		OK:           true,
		Source:       embeddedSource,
		CustomSource: customSource,
		Personas:     views,
	}
	for _, p := range all {
		switch p.Source {
		case SourceCustom:
			payload.CustomCount++
		case SourceGeneric:
			payload.GenericCount++
			payload.PresetCount++
		default:
			payload.BuiltinCount++
			payload.PresetCount++
		}
	}
	if customErr != nil {
		payload.CustomError = "自定义人设读取失败：" + customErr.Error()
	}
	writeJSON(w, http.StatusOK, payload)
}

// ResolveHandler GET/POST /personas/resolve：提供人物名称与所需格式（或工作流需求文本）返回人设内容。
func ResolveHandler(w http.ResponseWriter, r *http.Request) {
	lib := Default()
	var req ResolveRequest
	switch r.Method {
	case http.MethodGet:
		q := r.URL.Query()
		req.Name = q.Get("name")
		req.Format = q.Get("format")
		req.Text = q.Get("text")
		if names := q.Get("names"); names != "" {
			req.Names = append(req.Names, splitCommaList(names)...)
		}
		if formats := q.Get("formats"); formats != "" {
			req.Formats = append(req.Formats, splitCommaList(formats)...)
		}
		opts := map[string]string{}
		for _, key := range []string{"expression", "posture", "environment", "outfit", "appearance"} {
			if value := strings.TrimSpace(q.Get(key)); value != "" {
				opts[key] = value
			}
		}
		if len(opts) > 0 {
			req.Options = opts
		}
	case http.MethodPost:
		body, err := io.ReadAll(io.LimitReader(r.Body, 2<<20))
		if err != nil {
			writeJSON(w, http.StatusBadRequest, ResolveResponse{OK: false, Error: "读取请求体失败"})
			return
		}
		if len(strings.TrimSpace(string(body))) > 0 {
			if err := json.Unmarshal(body, &req); err != nil {
				writeJSON(w, http.StatusBadRequest, ResolveResponse{OK: false, Error: "请求体不是有效 JSON：" + err.Error()})
				return
			}
		}
	default:
		writeJSON(w, http.StatusMethodNotAllowed, ResolveResponse{OK: false, Error: "只支持 GET / POST"})
		return
	}
	resp, err := lib.ResolveRequest(req)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, ResolveResponse{OK: false, Error: err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func splitCommaList(raw string) []string {
	fields := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == '，' || r == '、' || r == '|'
	})
	out := make([]string, 0, len(fields))
	for _, field := range fields {
		if field = strings.TrimSpace(field); field != "" {
			out = append(out, field)
		}
	}
	return out
}