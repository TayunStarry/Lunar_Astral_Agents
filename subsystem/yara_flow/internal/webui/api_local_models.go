package webui

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"YaraFlow/internal/llm"
	"YaraFlow/internal/logger"
)

// handleLocalModels 本地模型服务状态与配置。
// GET 返回配置、服务状态、扫描到的 gguf 文件与已注册模型。
func (s *Server) handleLocalModels(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" {
		jsonError(w, 405, "Method not allowed")
		return
	}
	jsonResponse(w, localModelsSnapshot())
}

// localModelsSnapshot 组装本地模型页面所需的完整状态。
func localModelsSnapshot() map[string]any {
	cfg := llm.LocalServerConfig()
	running := llm.LocalServerRunning()

	var routerModels []llm.LocalRouterModel
	if running {
		if models, err := llm.LocalServerModels(); err == nil {
			routerModels = models
		}
	}
	if routerModels == nil {
		routerModels = []llm.LocalRouterModel{}
	}

	files := llm.ListLocalModelFiles()
	if files == nil {
		files = []llm.LocalModelFile{}
	}

	return map[string]any{
		"success": true,
		"config":  cfg,
		"engine": map[string]any{
			"path":        cfg.EnginePath,
			"version":     llm.LocalEngineVersion(),
			"devices":     llm.ListLocalDevices(),
			"auto_device": llm.PreferredLocalDevice(),
		},
		"server": map[string]any{
			"running":       running,
			"base_url":      llm.LocalServerBaseURL(),
			"port":          cfg.Port,
			"last_error":    llm.LocalServerLastError(),
			"vram_free_mib": llm.FreeVRAMMiB(),
		},
		"models":       routerModels,
		"files":        files,
		"registered":   llm.LocalModelsRegistered(),
		"draft_models": llm.LocalModelsWithDraft(),
	}
}

// handleLocalModelsAction 处理 /api/local-models/{action}
func (s *Server) handleLocalModelsAction(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" && r.Method != "PUT" {
		jsonError(w, 405, "Method not allowed")
		return
	}

	switch r.URL.Path {
	case "/api/local-models/config":
		s.saveLocalModelsConfig(w, r)
	case "/api/local-models/start":
		if err := llm.EnsureLocalServer(); err != nil {
			jsonError(w, 500, err.Error())
			return
		}
		jsonResponse(w, localModelsSnapshot())
	case "/api/local-models/stop":
		llm.StopLocalServer()
		jsonResponse(w, localModelsSnapshot())
	case "/api/local-models/unload":
		s.unloadLocalModel(w, r)
	case "/api/local-models/load":
		s.loadLocalModel(w, r)
	case "/api/local-models/engine/upload":
		s.uploadLocalEngine(w, r)
	case "/api/local-models/register":
		s.registerLocalModel(w, r)
	case "/api/local-models/remove":
		s.removeLocalModel(w, r)
	default:
		jsonError(w, 404, "Not found")
	}
}

func (s *Server) saveLocalModelsConfig(w http.ResponseWriter, r *http.Request) {
	var cfg llm.LocalModelsConfig
	if err := readJSON(r, &cfg); err != nil {
		jsonError(w, 400, fmt.Sprintf("JSON 解析失败: %v", err))
		return
	}

	llm.GlobalLLMConfig.YaraFlow.LocalModels = cfg
	if err := llm.SaveRegisteredModels(); err != nil {
		jsonError(w, 500, fmt.Sprintf("保存配置失败: %v", err))
		return
	}
	// 重新加载并递增配置代数，让缓存的 Provider 使用新的端口/超时
	if err := llm.ReloadConfig(); err != nil {
		jsonError(w, 500, fmt.Sprintf("重新加载配置失败: %v", err))
		return
	}
	// 端口、预设路径、上下文等变化后，旧进程和旧预设都不再对应当前配置：
	// 立即重建预设并停掉服务，下次使用时按新配置启动。
	llm.RefreshLocalPreset()
	logger.Sugar.Infow("[本地模型] 配置已保存", "port", cfg.Port, "enabled", cfg.Enabled)
	jsonResponse(w, localModelsSnapshot())
}

func (s *Server) unloadLocalModel(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Model string `json:"model"`
	}
	_ = readJSON(r, &req)

	if req.Model == "" {
		unloaded, err := llm.UnloadAllLocalModels()
		if err != nil {
			jsonError(w, 500, err.Error())
			return
		}
		jsonResponse(w, map[string]any{
			"success":  true,
			"unloaded": unloaded,
			"snapshot": localModelsSnapshot(),
		})
		return
	}

	ok, err := llm.UnloadLocalModel(req.Model)
	if err != nil {
		jsonError(w, 500, err.Error())
		return
	}
	jsonResponse(w, map[string]any{
		"success":  true,
		"unloaded": ok,
		"model":    req.Model,
		"snapshot": localModelsSnapshot(),
	})
}

func (s *Server) loadLocalModel(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Model string `json:"model"`
	}
	if err := readJSON(r, &req); err != nil || req.Model == "" {
		jsonError(w, 400, "请求体需提供 model 字段")
		return
	}
	if err := llm.LoadLocalModel(req.Model); err != nil {
		jsonError(w, 500, err.Error())
		return
	}
	jsonResponse(w, map[string]any{
		"success":  true,
		"model":    req.Model,
		"snapshot": localModelsSnapshot(),
	})
}

func (s *Server) uploadLocalEngine(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		jsonError(w, 405, "Method not allowed")
		return
	}
	// 引擎发布包体积较大，先落盘再校验
	r.Body = http.MaxBytesReader(w, r.Body, 2<<30)
	file, header, err := r.FormFile("file")
	if err != nil {
		jsonError(w, 400, fmt.Sprintf("读取上传文件失败: %v", err))
		return
	}
	defer file.Close()

	if ext := strings.ToLower(filepath.Ext(header.Filename)); ext != ".zip" {
		jsonError(w, 400, "仅支持 zip 格式的引擎发布包")
		return
	}

	tmp, err := os.CreateTemp("", "llama-engine-*.zip")
	if err != nil {
		jsonError(w, 500, fmt.Sprintf("创建临时文件失败: %v", err))
		return
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)

	if _, err := io.Copy(tmp, file); err != nil {
		tmp.Close()
		jsonError(w, 500, fmt.Sprintf("保存上传文件失败: %v", err))
		return
	}
	tmp.Close()

	if err := llm.InstallEngineZip(tmpPath); err != nil {
		jsonError(w, 500, err.Error())
		return
	}
	logger.Sugar.Infow("[本地模型] 引擎更新完成", "file", header.Filename)
	jsonResponse(w, map[string]any{
		"success":  true,
		"message":  "引擎已更新，下次调用时自动使用新版本",
		"snapshot": localModelsSnapshot(),
	})
}

func (s *Server) registerLocalModel(w http.ResponseWriter, r *http.Request) {
	var req struct {
		File string `json:"file"`
	}
	if err := readJSON(r, &req); err != nil || req.File == "" {
		jsonError(w, 400, "请求体需提供 file 字段")
		return
	}

	name, err := llm.RegisterLocalModel(req.File)
	if err != nil {
		jsonError(w, 500, err.Error())
		return
	}
	jsonResponse(w, map[string]any{
		"success":  true,
		"name":     name,
		"message":  "模型已注册到模型池，可在模型配置页加入任务池",
		"snapshot": localModelsSnapshot(),
	})
}

func (s *Server) removeLocalModel(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if err := readJSON(r, &req); err != nil || req.Name == "" {
		jsonError(w, 400, "请求体需提供 name 字段")
		return
	}

	if err := llm.UnregisterLocalModel(req.Name); err != nil {
		jsonError(w, 500, err.Error())
		return
	}
	jsonResponse(w, map[string]any{
		"success":  true,
		"message":  "模型已从模型池移除",
		"snapshot": localModelsSnapshot(),
	})
}
