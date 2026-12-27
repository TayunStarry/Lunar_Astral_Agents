package config

// pure_server.go general.yaml 中纯服务器模式开关的持久化。

import (
	"encoding/json"
	"fmt"
)

// PersistPureServerMode 把 system.pure_server_mode 写回 general.yaml，保留其余配置字段。
// 只更新该布尔字段，不触碰命令行覆盖中的 AIServerMode。
func PersistPureServerMode(enabled bool) error {
	if err := persistPureServerModeIn(ConfigDir(), enabled); err != nil {
		return err
	}
	PureServerMode = enabled
	return nil
}

func persistPureServerModeIn(dir string, enabled bool) error {
	raw, err := ReadConfigJSON(dir, "general")
	if err != nil {
		return fmt.Errorf("读取 general.yaml 失败: %w", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return fmt.Errorf("解析 general.yaml 失败: %w", err)
	}
	if doc == nil {
		doc = map[string]any{}
	}
	system, ok := doc["system"].(map[string]any)
	if !ok || system == nil {
		system = map[string]any{}
		doc["system"] = system
	}
	system["pure_server_mode"] = enabled
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return fmt.Errorf("编码 general.yaml 失败: %w", err)
	}
	if err := ValidateGeneral(out); err != nil {
		return fmt.Errorf("校验 general.yaml 失败: %w", err)
	}
	if err := WriteConfigJSON(dir, "general", out); err != nil {
		return fmt.Errorf("写入 general.yaml 失败: %w", err)
	}
	return nil
}
