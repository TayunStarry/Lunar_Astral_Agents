package ltp9

// ==== 模型池配置读取（可选 {LocalDir}/ltp9_models.json，engine.llm 扩充用） ====
// 惰性加载 + 运行时重载；文件缺失视为「未配置池」，engine.llm 回退单模型直读路径。

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"YaraFlow/internal/logger"
)

// defaultPoolConfigPath 根据可执行目录 + LocalDir 求 ltp9_models.json 路径。
func defaultPoolConfigPath() string {
	execPath, err := os.Executable()
	if err != nil {
		return filepath.Join(LocalDir, "ltp9_models.json")
	}
	execDir := filepath.Dir(execPath)
	return filepath.Join(execDir, LocalDir, "ltp9_models.json")
}

// ensurePoolConfigPath 惰性确定池配置路径（并发安全）。
func ensurePoolConfigPath() string {
	poolMu.RLock()
	p := poolConfigPath
	poolMu.RUnlock()
	if p != "" {
		return p
	}
	poolMu.Lock()
	defer poolMu.Unlock()
	if poolConfigPath == "" {
		poolConfigPath = defaultPoolConfigPath()
	}
	return poolConfigPath
}

// SetModelPoolConfigPath 由宿主在运行期重设池配置路径（延迟注入），之后 ReloadModelPool 重新读取。
func SetModelPoolConfigPath(path string) {
	if strings.TrimSpace(path) == "" {
		return
	}
	poolMu.Lock()
	poolConfigPath = path
	poolMu.Unlock()
	_ = ReloadModelPool()
}

// ReloadModelPool 重新从磁盘读取池配置（运行期重载，延迟注入用）。文件缺失时清空池，回退默认路径。
func ReloadModelPool() error {
	path := ensurePoolConfigPath()
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			poolMu.Lock()
			pooledConfig = nil
			poolMu.Unlock()
			logger.Sugar.Infow("ltp9_models.json 不存在，engine.llm 使用默认单模型路径", "service", ServiceName)
			return nil
		}
		return err
	}
	var cfg ltmpPoolConfig
	if uerr := json.Unmarshal(data, &cfg); uerr != nil {
		return uerr
	}
	normalizePoolConfig(&cfg)
	poolMu.Lock()
	pooledConfig = &cfg
	poolMu.Unlock()
	logger.Sugar.Infow("模型池配置已加载", "service", ServiceName, "providers", len(cfg.APIProviders), "models", len(cfg.Models))
	return nil
}

// ensurePoolConfig 惰性确保池配置已加载（并发安全，幂等）；返回当前池配置（可能为 nil）。
func ensurePoolConfig() *ltmpPoolConfig {
	poolMu.RLock()
	if pooledConfig != nil {
		c := pooledConfig
		poolMu.RUnlock()
		return c
	}
	poolMu.RUnlock()
	_ = ReloadModelPool()
	poolMu.RLock()
	c := pooledConfig
	poolMu.RUnlock()
	return c
}

// GetPoolConfigSnapshot 返回当前池配置快照（供 engine.llm.getConfig/getAllConfigs 查询）。
func GetPoolConfigSnapshot() map[string]any {
	cfg := ensurePoolConfig()
	if cfg == nil {
		return map[string]any{}
	}
	providers := make([]any, 0, len(cfg.APIProviders))
	for _, p := range cfg.APIProviders {
		providers = append(providers, map[string]any{
			"name":        p.Name,
			"base_url":    p.BaseURL,
			"client_type": p.ClientType,
			"max_retry":   p.MaxRetry,
			"timeout":     p.Timeout,
		})
	}
	return map[string]any{
		"api_providers": providers,
		"models":        cfg.Models,
	}
}

// normalizePoolConfig 为未填任务字段补默认值（与 YaraFlow 默认一致）。
func normalizePoolConfig(cfg *ltmpPoolConfig) {
	if cfg.TaskConfig.Replyer.SelectionStrategy == "" {
		cfg.TaskConfig.Replyer.SelectionStrategy = "random"
	}
	if cfg.TaskConfig.Replyer.Temperature == 0 {
		cfg.TaskConfig.Replyer.Temperature = 0.7
	}
	if cfg.TaskConfig.Planner.SelectionStrategy == "" {
		cfg.TaskConfig.Planner.SelectionStrategy = "random"
	}
	if cfg.TaskConfig.Planner.Temperature == 0 {
		cfg.TaskConfig.Planner.Temperature = 0.3
	}
	if cfg.TaskConfig.ToolUse.SelectionStrategy == "" {
		cfg.TaskConfig.ToolUse.SelectionStrategy = "random"
	}
	if cfg.TaskConfig.ToolUse.Temperature == 0 {
		cfg.TaskConfig.ToolUse.Temperature = 0.2
	}
	if cfg.TaskConfig.VLM.SelectionStrategy == "" {
		cfg.TaskConfig.VLM.SelectionStrategy = "random"
	}
	if cfg.TaskConfig.Voice.SelectionStrategy == "" {
		cfg.TaskConfig.Voice.SelectionStrategy = "random"
	}
	if cfg.TaskConfig.Embedding.SelectionStrategy == "" {
		cfg.TaskConfig.Embedding.SelectionStrategy = "first"
	}
}

// poolTaskConfig 按任务类型取对应任务配置（未识别的任务回退 replyer）。
func poolTaskConfig(cfg *ltmpPoolConfig, taskType string) *ltmpTaskConfig {
	switch taskType {
	case "planner":
		return &cfg.TaskConfig.Planner
	case "tool_use":
		return &cfg.TaskConfig.ToolUse
	case "vlm":
		return &cfg.TaskConfig.VLM
	case "voice":
		return &cfg.TaskConfig.Voice
	case "embedding":
		return &cfg.TaskConfig.Embedding
	default:
		return &cfg.TaskConfig.Replyer
	}
}
