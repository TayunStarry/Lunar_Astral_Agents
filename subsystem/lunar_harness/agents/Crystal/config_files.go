package Crystal

// config_files.go 配置文件调控的读写与校验。
//
// 只调控 local_data/config 下的现行配置文件：写回前按当前结构校验，
// 校验通过才落盘，并先写一份可回退副本；version.json 是版本信标，
// version.json 是版本信标，version_manager.yaml / version_manager_ui.json 属独立版本管理器（前者含令牌），
// 均不在本工具的调控范围内。

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/userconfig"
)

// configWriteMu 串行化「读 → 改 → 校验 → 备份 → 写回」，避免并发更新互相覆盖。
var configWriteMu sync.Mutex

// configFiles 可调控配置文件的声明（按 list 展示顺序）。
var configFiles = []configFileSpec{
	{Name: "general.yaml", Description: "系统与智能体运行参数：system / agent / tts / web_search / document_reader", Validate: config.ValidateGeneral},
	{Name: "layout.yaml", Description: "控制台界面布局"},
	{Name: "labels.yaml", Description: "会话标签"},
	{Name: "bilibili.yaml", Description: "哔哩观影参数"},
	{Name: "forum.yaml", Description: "互助论坛参数"},
	{Name: "napcat.yaml", Description: "QQ 通讯桥接参数"},
	{Name: "user.yaml", Description: "用户信息 / 用户名到头像映射 / 桌面悬浮窗参数（profile / avatars / desktoppet 三节）", Validate: userconfig.Validate},
}

// configRootOverride 测试用配置目录覆盖。
var configRootOverride string

// lookupConfigFile 按文件名查找可调控声明。
func lookupConfigFile(name string) (configFileSpec, bool) {
	name = strings.TrimSpace(name)
	for _, spec := range configFiles {
		if spec.Name == name {
			return spec, true
		}
	}
	return configFileSpec{}, false
}

// configFileNames 返回可调控文件名清单。
func configFileNames() []string {
	names := make([]string, 0, len(configFiles))
	for _, spec := range configFiles {
		names = append(names, spec.Name)
	}
	return names
}

// configRoot 解析配置文件目录（可执行文件同级的 local_data/config）。
func configRoot() (string, error) {
	if configRootOverride != "" {
		return configRootOverride, nil
	}
	exePath, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("获取可执行文件路径失败: %w", err)
	}
	return filepath.Join(filepath.Dir(exePath), config.LocalDir, configDirName), nil
}

// configFilePath 解析单个配置文件路径。
func configFilePath(name string) (string, error) {
	root, err := configRoot()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, name), nil
}

// configVersion 读取版本信标中的版本号；读取失败返回空串。
func configVersion() string {
	path, err := configFilePath(configVersionFile)
	if err != nil {
		return ""
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var beacon struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(raw, &beacon); err != nil {
		return ""
	}
	return strings.TrimSpace(beacon.Version)
}

// readConfigDocument 读取配置文件并返回脱敏后的 JSON 文本。
func readConfigDocument(name string) (string, error) {
	spec, ok := lookupConfigFile(name)
	if !ok {
		return "", fmt.Errorf("不支持调控配置 %q；可调控：%s", name, strings.Join(configFileNames(), "、"))
	}
	path, err := configFilePath(spec.Name)
	if err != nil {
		return "", err
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("读取 %s 失败: %w", spec.Name, err)
	}
	jsonData, err := config.YAMLToJSON(raw)
	if err != nil {
		return "", fmt.Errorf("解析 %s 失败: %w", spec.Name, err)
	}
	if err := validateConfigDocument(spec, jsonData); err != nil {
		return "", err
	}
	doc, err := decodeJSONDocument(jsonData)
	if err != nil {
		return "", fmt.Errorf("解析 %s 失败: %w", spec.Name, err)
	}
	masked, err := json.MarshalIndent(maskSecrets(doc), "", "  ")
	if err != nil {
		return "", fmt.Errorf("序列化 %s 失败: %w", spec.Name, err)
	}
	return string(masked), nil
}

// updateConfigDocument 按路径修改配置，校验通过后备份并原子写回。
func updateConfigDocument(name string, changes []configChange) (string, error) {
	spec, ok := lookupConfigFile(name)
	if !ok {
		return "", fmt.Errorf("不支持调控配置 %q；可调控：%s", name, strings.Join(configFileNames(), "、"))
	}
	if len(changes) == 0 {
		return "", fmt.Errorf("没有要修改的配置项")
	}
	configWriteMu.Lock()
	defer configWriteMu.Unlock()
	path, err := configFilePath(spec.Name)
	if err != nil {
		return "", err
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("读取 %s 失败: %w", spec.Name, err)
	}
	jsonData, err := config.YAMLToJSON(raw)
	if err != nil {
		return "", fmt.Errorf("解析 %s 失败: %w", spec.Name, err)
	}
	doc, err := decodeJSONDocument(jsonData)
	if err != nil {
		return "", fmt.Errorf("解析 %s 失败: %w", spec.Name, err)
	}
	for _, change := range changes {
		if err := applyConfigChange(doc, change); err != nil {
			return "", fmt.Errorf("%s 的 %q 修改失败: %w", spec.Name, change.Path, err)
		}
	}
	updated, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return "", fmt.Errorf("序列化 %s 失败: %w", spec.Name, err)
	}
	updated = append(updated, '\n')
	if err := validateConfigDocument(spec, updated); err != nil {
		return "", err
	}
	backup, err := writeConfigBackup(spec.Name, raw)
	if err != nil {
		return "", err
	}
	root, err := configRoot()
	if err != nil {
		return "", err
	}
	if err := config.WriteConfigJSON(root, spec.Name, updated); err != nil {
		return "", fmt.Errorf("写回 %s 失败: %w", spec.Name, err)
	}
	return backup, nil
}

// decodeJSONDocument 解析配置为通用结构；数字保留为 json.Number，
// 避免大整数（如外部账号 ID）经 float64 往返后丢精度。
func decodeJSONDocument(raw []byte) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var doc any
	if err := decoder.Decode(&doc); err != nil {
		return nil, err
	}
	return doc, nil
}

// validateConfigDocument 调用结构校验；未声明校验器的文件只校验 JSON 合法性。
func validateConfigDocument(spec configFileSpec, raw []byte) error {
	if spec.Validate != nil {
		if err := spec.Validate(raw); err != nil {
			return fmt.Errorf("%s 校验未通过: %w", spec.Name, err)
		}
		return nil
	}
	if !json.Valid(raw) {
		return fmt.Errorf("%s 不是合法 JSON", spec.Name)
	}
	return nil
}

// applyConfigChange 按点分路径写入对象；数组不参与路径定位。
func applyConfigChange(doc any, change configChange) error {
	segments := strings.Split(strings.TrimSpace(change.Path), ".")
	if len(segments) == 0 {
		return fmt.Errorf("路径为空")
	}
	current, ok := doc.(map[string]any)
	if !ok {
		return fmt.Errorf("配置文件根节点不是对象")
	}
	for i, segment := range segments {
		segment = strings.TrimSpace(segment)
		if segment == "" {
			return fmt.Errorf("路径含空字段")
		}
		if i == len(segments)-1 {
			current[segment] = change.Value
			return nil
		}
		next, exists := current[segment]
		if !exists || next == nil {
			child := map[string]any{}
			current[segment] = child
			current = child
			continue
		}
		child, ok := next.(map[string]any)
		if !ok {
			return fmt.Errorf("路径 %q 不是对象，无法继续下钻", strings.Join(segments[:i+1], "."))
		}
		current = child
	}
	return fmt.Errorf("路径无效")
}

// writeConfigBackup 在配置目录的 backup/ 下写一份可回退副本，返回相对路径。
func writeConfigBackup(name string, raw []byte) (string, error) {
	root, err := configRoot()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(root, configBackupDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("创建备份目录失败: %w", err)
	}
	stamp := time.Now().Format("20060102-150405.000")
	backupName := name + "." + stamp + configBackupSuffix
	if err := os.WriteFile(filepath.Join(dir, backupName), raw, 0o644); err != nil {
		return "", fmt.Errorf("写入备份失败: %w", err)
	}
	return filepath.ToSlash(filepath.Join(config.LocalDir, configDirName, configBackupDir, backupName)), nil
}

// maskSecrets 深拷贝并脱敏敏感字段，避免令牌进入模型上下文。
func maskSecrets(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(typed))
		for key, item := range typed {
			if sensitiveConfigKeys[strings.ToLower(key)] {
				out[key] = "***"
				continue
			}
			out[key] = maskSecrets(item)
		}
		return out
	case []any:
		out := make([]any, len(typed))
		for i, item := range typed {
			out[i] = maskSecrets(item)
		}
		return out
	default:
		return value
	}
}

// ConfigOverviewText 生成可调控配置的清单文本：先列文件，再列出每份文件的全部配置项。
func ConfigOverviewText() string {
	lines := make([]string, 0, len(configFiles)*8)
	version := configVersion()
	if version != "" {
		lines = append(lines, "当前配置版本："+version)
	}
	lines = append(lines, "可调控配置（update 的 path 用点分路径）：")
	for _, spec := range configFiles {
		lines = append(lines, "- "+spec.Name+"："+spec.Description)
		items, ok := configItems(spec.Name)
		if !ok {
			continue
		}
		listed := 0
		for _, item := range items {
			// 只列有说明的项：动态键（如用户头像映射条目）与纯数组没有逐项说明，read 可看全文
			if item.Comment == "" {
				continue
			}
			lines = append(lines, "  - "+item.Path+"："+item.Comment)
			listed++
		}
		if listed == 0 {
			lines = append(lines, "  - （无逐项说明，用 read 查看现行内容）")
		}
	}
	lines = append(lines, "version.json 为只读版本信标，version_manager.yaml / version_manager_ui.json 属独立版本管理器（前者含令牌），"+
		"models.yaml 为引擎模型清单、remote.yaml 为设备桥接凭据，均不可调控。")
	return strings.Join(lines, "\n")
}

// configItems 读取某份可调控配置的全部配置项；文件缺失或解析失败返回 false。
func configItems(name string) ([]config.ConfigItem, bool) {
	path, err := configFilePath(name)
	if err != nil {
		return nil, false
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	items, err := config.DescribeConfigItems(raw)
	if err != nil {
		return nil, false
	}
	return items, true
}
