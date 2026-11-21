package plugin

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/dop251/goja"
	"gopkg.in/yaml.v3"

	"YaraFlow/internal/logger"
)

// ─── ConfigFileInjector ───

type ConfigFileInjector struct {
	ctx       *InjectorContext
	rawConfig map[string]any
	// loadErr 配置文件【存在】但读取/解析失败时的错误。此时绝不能向插件表现成"无配置"，
	// 否则插件 ensureConfigFile 会误判生成为默认并覆盖用户配置文件。
	loadErr error
}

func NewConfigFileInjector(ctx *InjectorContext) *ConfigFileInjector {
	return &ConfigFileInjector{ctx: ctx}
}

func (cfi *ConfigFileInjector) APIName() string { return "configFile" }

func (cfi *ConfigFileInjector) Inject() error {
	cfi.loadErr = nil
	rawConfig, err := cfi.loadRawConfigFile()
	if err != nil {
		// 文件不存在（首次运行）属正常，交由插件生成默认；存在但读取/解析失败则是真问题。
		// 后者不向插件表现成"无配置"，避免 ensureConfigFile 误判覆盖用户配置。
		if os.IsNotExist(err) {
			logger.Sugar.Infow("[Plugin] config file not found, using defaults", "id", cfi.ctx.pluginID, "error", err)
		} else {
			cfi.loadErr = err
			logger.Sugar.Errorw("[Plugin] config file exists but failed to load (won't overwrite it)",
				"id", cfi.ctx.pluginID, "error", err)
		}
	}
	cfi.rawConfig = rawConfig

	// 注册 yara.config.getFile / setFile：自建 config 命名空间，不再依赖 DB 版配置注入器
	cfi.ctx.mergeIntoYara("config", map[string]any{
		"getFile": cfi.createGetFile(),
		"setFile": cfi.createSetFile(),
	})

	return nil
}

func (cfi *ConfigFileInjector) createGetFile() func(goja.FunctionCall) goja.Value {
	return func(call goja.FunctionCall) goja.Value {
		vm := cfi.ctx.sandbox.Runtime()
		// 配置存在但加载失败：抛错，让插件感知"有配置但读不出"，避免静默覆盖
		if cfi.loadErr != nil {
			panic(vm.NewGoError(fmt.Errorf("config file exists but cannot be read/parsed: %w", cfi.loadErr)))
		}
		if cfi.rawConfig != nil {
			return vm.ToValue(cfi.rawConfig)
		}
		return goja.Undefined()
	}
}

func (cfi *ConfigFileInjector) createSetFile() func(goja.FunctionCall) goja.Value {
	return func(call goja.FunctionCall) goja.Value {
		vm := cfi.ctx.sandbox.Runtime()
		if len(call.Arguments) < 1 {
			panic(vm.NewTypeError("config.setFile(obj) requires 1 argument"))
		}
		data, ok := call.Argument(0).Export().(map[string]any)
		if !ok {
			panic(vm.NewTypeError("config.setFile(obj) requires a plain object"))
		}
		if err := cfi.writeConfigFile(data); err != nil {
			panic(vm.NewGoError(err))
		}
		cfi.rawConfig = data
		return goja.Undefined()
	}
}

func (cfi *ConfigFileInjector) loadRawConfigFile() (map[string]any, error) {
	if cfi.ctx.manifest.Config == nil || cfi.ctx.manifest.Config.ConfigFile == "" {
		return nil, fmt.Errorf("no config file specified in manifest")
	}

	configPath := filepath.Join(cfi.ctx.pluginDir, cfi.ctx.manifest.Config.ConfigFile)
	cleaned := filepath.Clean(configPath)
	pluginDirClean := filepath.Clean(cfi.ctx.pluginDir)
	// 用 filepath.Rel 检查路径是否在插件目录内（防止路径遍历攻击）
	rel, err := filepath.Rel(pluginDirClean, cleaned)
	if err != nil || strings.HasPrefix(rel, "..") {
		return nil, fmt.Errorf("config file path traversal detected: %s", cfi.ctx.manifest.Config.ConfigFile)
	}
	data, err := os.ReadFile(cleaned)
	if err != nil {
		return nil, fmt.Errorf("failed to read config file: %w", err)
	}

	// 插件配置文件统一使用 YAML（manifest 校验已限制 config.type 只能为 yaml）
	var result map[string]any
	if err := parseYAML(data, &result); err != nil {
		return nil, fmt.Errorf("failed to parse YAML config: %w", err)
	}

	result = mergeDefaults(result, cfi.ctx.manifest.Config.Default)
	return result, nil
}

// writeConfigFile 将配置序列化为插件声明的格式并写回配置文件（含路径遍历保护）。
func (cfi *ConfigFileInjector) writeConfigFile(data map[string]any) error {
	if cfi.ctx.manifest.Config == nil || cfi.ctx.manifest.Config.ConfigFile == "" {
		return fmt.Errorf("no config file specified in manifest")
	}
	configPath := filepath.Join(cfi.ctx.pluginDir, cfi.ctx.manifest.Config.ConfigFile)
	cleaned := filepath.Clean(configPath)
	pluginDirClean := filepath.Clean(cfi.ctx.pluginDir)
	rel, err := filepath.Rel(pluginDirClean, cleaned)
	if err != nil || strings.HasPrefix(rel, "..") {
		return fmt.Errorf("config file path traversal detected: %s", cfi.ctx.manifest.Config.ConfigFile)
	}
	content, err := serializeConfig(cfi.ctx.manifest.Config.Type, data)
	if err != nil {
		return err
	}
	if err := os.WriteFile(cleaned, content, 0o644); err != nil {
		return fmt.Errorf("failed to write config file: %w", err)
	}
	return nil
}

func serializeConfig(_ string, data map[string]any) ([]byte, error) {
	// 插件配置文件统一使用 YAML
	return yaml.Marshal(data)
}

// writeTOMLMap 输出 TOML：先标量字段后子表，子表用 [a.b] 形式。
func writeTOMLMap(buf *strings.Builder, prefix string, data map[string]any) {
	keys := make([]string, 0, len(data))
	for k := range data {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if _, sub := data[k].(map[string]any); !sub {
			fmt.Fprintf(buf, "%s = %s\n", k, tomlLiteral(data[k]))
		}
	}
	for _, k := range keys {
		if sub, ok := data[k].(map[string]any); ok {
			subPath := k
			if prefix != "" {
				subPath = prefix + "." + k
			}
			fmt.Fprintf(buf, "\n[%s]\n", subPath)
			writeTOMLMap(buf, subPath, sub)
		}
	}
}

func tomlLiteral(v any) string {
	switch v := v.(type) {
	case string:
		return strconv.Quote(v)
	case bool, int, int64, int32, float32, float64:
		return fmt.Sprint(v)
	default:
		// 数组等复杂类型降级为 JSON 表示
		if b, err := json.Marshal(v); err == nil {
			return string(b)
		}
		return fmt.Sprint(v)
	}
}

// ─── 配置解析辅助函数 ───

func mergeDefaults(loaded map[string]any, defaults map[string]any) map[string]any {
	if defaults == nil {
		return loaded
	}
	if loaded == nil {
		loaded = make(map[string]any)
	}
	for key, defaultVal := range defaults {
		if _, exists := loaded[key]; !exists {
			loaded[key] = defaultVal
		}
	}
	return loaded
}

func parseTOML(data []byte, result *map[string]any) error {
	lines := strings.Split(string(data), "\n")
	*result = make(map[string]any)
	currentSection := *result
	var currentHeader string

	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			header := line[1 : len(line)-1]
			currentHeader = header
			section := make(map[string]any)
			if !strings.Contains(header, ".") {
				(*result)[header] = section
				currentSection = section
			} else {
				parts := strings.Split(header, ".")
				parent := *result
				for i := 0; i < len(parts)-1; i++ {
					if _, ok := parent[parts[i]]; !ok {
						parent[parts[i]] = make(map[string]any)
					}
					parent = parent[parts[i]].(map[string]any)
				}
				parent[parts[len(parts)-1]] = section
				currentSection = section
			}
			_ = currentHeader
			continue
		}
		parts := strings.SplitN(line, "=", 2)
		if len(parts) != 2 {
			continue
		}
		key := strings.TrimSpace(parts[0])
		value := strings.TrimSpace(parts[1])
		value = strings.Trim(value, "\"'")
		currentSection[key] = parseTOMLValue(value)
	}

	return nil
}

func parseTOMLValue(value string) any {
	if value == "true" {
		return true
	}
	if value == "false" {
		return false
	}
	if strings.Contains(value, ".") {
		if v, err := strconv.ParseFloat(value, 64); err == nil {
			return v
		}
	}
	if i, err := strconv.ParseInt(value, 10, 64); err == nil {
		return i
	}
	if strings.HasPrefix(value, "[") && strings.HasSuffix(value, "]") {
		inner := strings.Trim(value, "[]")
		items := strings.Split(inner, ",")
		var arr []any
		for _, item := range items {
			arr = append(arr, parseTOMLValue(strings.TrimSpace(item)))
		}
		return arr
	}
	return value
}

// parseYAML 解析 YAML 配置。
// 使用标准 yaml.v3 解析（与 serializeConfig 的序列化保持一致），
// 手写解析器无法正确处理带引号字符串、任意缩进、块标量与列表项，已废弃。
func parseYAML(data []byte, result *map[string]any) error {
	if err := yaml.Unmarshal(data, result); err != nil {
		return fmt.Errorf("invalid YAML: %w", err)
	}
	return nil
}
