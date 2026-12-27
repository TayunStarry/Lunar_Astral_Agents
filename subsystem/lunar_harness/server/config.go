package server

// config.go 配置文件读写端点。
//
// 磁盘格式统一为 YAML（支持注释、人类可读、可用 null），但前端不引入 YAML 解析器：
// 这里把 YAML 转成 JSON 交给前端，写回时再把 JSON 转回 YAML。
// 端点只暴露 config.EditableConfigNames 白名单内的文件，避免变成任意文件读写入口。

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"LunarSubsystem/LunarHarness/engine/config"
)

// configNameFromPath 从端点路径中取出配置名并校验白名单。
func configNameFromPath(path, prefix string) (string, bool) {
	name := strings.TrimPrefix(path, prefix)
	name = strings.Trim(name, "/")
	if name == "" || strings.ContainsAny(name, `/\`) {
		return "", false
	}
	if !config.IsEditableConfig(name) {
		return "", false
	}
	return strings.TrimSuffix(strings.TrimSuffix(name, ".yaml"), ".yml"), true
}

// ConfigReadHandler 读取配置文件并返回 JSON（GET /config/read/<name>）。
func ConfigReadHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w)
		return
	}
	name, ok := configNameFromPath(r.URL.Path, "/config/read/")
	if !ok {
		http.Error(w, "不支持的配置文件名", http.StatusNotFound)
		return
	}
	data, err := config.ReadConfigJSON(config.ConfigDir(), name)
	if err != nil {
		http.Error(w, "读取配置失败: "+err.Error(), http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(data)
}

// ConfigWriteHandler 用 JSON 文档覆盖写入配置文件（POST /config/write/<name>）。
func ConfigWriteHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost && r.Method != http.MethodPut {
		methodNotAllowed(w)
		return
	}
	name, ok := configNameFromPath(r.URL.Path, "/config/write/")
	if !ok {
		http.Error(w, "不支持的配置文件名", http.StatusNotFound)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
	if err != nil {
		http.Error(w, "读取请求体失败", http.StatusBadRequest)
		return
	}
	if err := validateConfigWrite(name, body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := config.WriteConfigJSON(config.ConfigDir(), name, body); err != nil {
		http.Error(w, "写入配置失败: "+err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}

// validateConfigWrite 写回前校验结构：结构类配置沿用正式校验器，其余只要求合法 JSON。
func validateConfigWrite(name string, body []byte) error {
	var value any
	if err := json.Unmarshal(body, &value); err != nil {
		return err
	}
	switch name {
	case "general":
		if err := config.ValidateGeneral(body); err != nil {
			return err
		}
	case "layout":
		if _, ok := value.([]any); !ok {
			return fmt.Errorf("layout 必须是数组")
		}
	case "appearance":
		obj, ok := value.(map[string]any)
		if !ok {
			return fmt.Errorf("appearance 必须是对象")
		}
		if bg, exists := obj["background"]; exists {
			if _, isString := bg.(string); !isString {
				return fmt.Errorf("appearance.background 必须是字符串")
			}
		}
	}
	return nil
}
