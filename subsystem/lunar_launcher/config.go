package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// defaultConfigPath 返回统一配置目录下的 launcher.yaml。
// 可执行文件可能位于仓库任意层级（源码目录或仓库根目录），这里从可执行文件
// 所在目录逐级向上查找，直到找到包含 local_data/config/launcher.yaml 的仓库根。
func defaultConfigPath() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("定位可执行文件失败: %w", err)
	}
	start := filepath.Dir(exe)

	dir := start
	for {
		candidate := filepath.Join(dir, filepath.FromSlash(ConfigRelDir), ConfigFileName)
		if info, statErr := os.Stat(candidate); statErr == nil && !info.IsDir() {
			return candidate, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return "", fmt.Errorf("未找到统一配置 %s（从 %s 逐级向上查找 %s）", ConfigFileName, start, ConfigRelDir)
}

// configBaseDir 返回启动项相对路径的基准目录。
// 统一配置目录 local_data/config 的上一级即仓库根目录；自定义 -config 路径
// 位于别处时，以配置文件所在目录为基准。
func configBaseDir(configPath string) string {
	dir := filepath.Dir(configPath)
	if filepath.Base(dir) == "config" && filepath.Base(filepath.Dir(dir)) == "local_data" {
		return filepath.Dir(filepath.Dir(dir))
	}
	return dir
}

// loadConfig 读取并解析 YAML 配置；等待区间缺省时回落到默认值
func loadConfig(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取配置失败: %w", err)
	}
	// 兼容 Windows 记事本 / PowerShell 5.1 写出的 UTF-8 BOM
	data = bytes.TrimPrefix(data, utf8BOM)

	cfg := &Config{}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	// 拼错字段名时直接报错，避免配置静默失效
	dec.KnownFields(true)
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
	items, err := resolveItems(cfg.Items, configBaseDir(configPath))
	if err != nil {
		return nil, nil, err
	}
	return cfg, items, nil
}

// resolveItems 校验并规范化启动项：展开环境变量、补全相对路径、检查扩展名与文件是否存在
func resolveItems(items []string, baseDir string) ([]string, error) {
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
			item = filepath.Join(baseDir, item)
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
