package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// defaultConfigPath 返回可执行文件同目录下的默认配置路径
func defaultConfigPath() string {
	exe, err := os.Executable()
	if err != nil {
		return DefaultConfigName
	}
	return filepath.Join(filepath.Dir(exe), DefaultConfigName)
}

// loadConfig 读取并解析配置文件；等待区间缺省时回落到默认值
func loadConfig(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取配置失败: %w", err)
	}
	// 兼容 Windows 记事本 / PowerShell 5.1 写出的 UTF-8 BOM，否则 JSON 解析会因首字节报错
	data = bytes.TrimPrefix(data, utf8BOM)

	cfg := &Config{}
	dec := json.NewDecoder(bytes.NewReader(data))
	// 拼错字段名时直接报错，避免配置静默失效
	dec.DisallowUnknownFields()
	if err := dec.Decode(cfg); err != nil {
		return nil, fmt.Errorf("解析配置失败: %w", err)
	}

	if cfg.MinDelaySeconds == 0 {
		cfg.MinDelaySeconds = DefaultMinDelaySeconds
	}
	if cfg.MaxDelaySeconds == 0 {
		cfg.MaxDelaySeconds = DefaultMaxDelaySeconds
	}
	if cfg.MinDelaySeconds < 0 || cfg.MaxDelaySeconds < 0 {
		return nil, fmt.Errorf("等待时间不能为负数: min=%d max=%d", cfg.MinDelaySeconds, cfg.MaxDelaySeconds)
	}
	if cfg.MinDelaySeconds > cfg.MaxDelaySeconds {
		return nil, fmt.Errorf("等待下限不能大于上限: min=%d max=%d", cfg.MinDelaySeconds, cfg.MaxDelaySeconds)
	}
	return cfg, nil
}

// loadSequence 读取配置并校验全部启动项；任一项不合法即返回错误，避免启动到一半才失败
func loadSequence(configPath string) (*Config, []string, error) {
	cfg, err := loadConfig(configPath)
	if err != nil {
		return nil, nil, err
	}
	items, err := resolveItems(cfg.Items, filepath.Dir(configPath))
	if err != nil {
		return nil, nil, err
	}
	return cfg, items, nil
}

// resolveItems 校验并规范化启动项：展开环境变量、补全相对路径、检查扩展名与文件是否存在
func resolveItems(items []string, configDir string) ([]string, error) {
	if len(items) == 0 {
		return nil, fmt.Errorf("配置中 items 为空，至少需要一个 exe / bat / cmd / ps1 路径")
	}

	resolved := make([]string, 0, len(items))
	seen := make(map[string]bool, len(items))
	for i, raw := range items {
		item := strings.TrimSpace(os.ExpandEnv(raw))
		if item == "" {
			return nil, fmt.Errorf("items[%d] 为空", i)
		}
		if !filepath.IsAbs(item) {
			item = filepath.Join(configDir, item)
		}
		item = filepath.Clean(item)

		ext := strings.ToLower(filepath.Ext(item))
		if !SupportedExts[ext] {
			return nil, fmt.Errorf("items[%d] 类型不支持 %q（仅支持 exe / bat / cmd / ps1）: %s", i, ext, item)
		}

		info, err := os.Stat(item)
		if err != nil {
			return nil, fmt.Errorf("items[%d] 文件不存在或无法访问: %s", i, item)
		}
		if info.IsDir() {
			return nil, fmt.Errorf("items[%d] 是目录而不是文件: %s", i, item)
		}

		key := strings.ToLower(item)
		if seen[key] {
			return nil, fmt.Errorf("items[%d] 与前面的启动项重复: %s", i, item)
		}
		seen[key] = true
		resolved = append(resolved, item)
	}
	return resolved, nil
}
