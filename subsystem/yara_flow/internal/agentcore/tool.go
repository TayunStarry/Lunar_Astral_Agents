// Package agentcore 持有回合与工具的公共契约。
//
// 这个文件先落地工具层最小的一步（见 docs/specs/unified-architecture/TARGET.md §5）：
//   - ToolSpec：一条工具注册 = 定义 + 来源，三个入口登记同一份；
//   - ValidateSpecs：注册即校验，重名之外的坏定义（空描述、坏参数、错可见性）当场报出来；
//   - ToLLMTools：唯一的 ToolDefData → llm.ToolDefinition 转换。
//
// 目标不是多一层抽象，而是让"同一个工具在群聊、私聊、办公看到的 schema 一样"。
package agentcore

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"YaraFlow/internal/config"
	"YaraFlow/internal/llm"
)

// 工具来源。排障时能回答"这个工具是谁注册的"。
const (
	OriginBuiltin   = "builtin"
	OriginPlugin    = "plugin"
	OriginExtension = "extension"
	OriginMCP       = "mcp"
)

// ToolSpec 一条工具注册。
//
// Definition 是唯一事实：执行器、提示词、页面都从这里读，不再各自拼一份。
type ToolSpec struct {
	Definition config.ToolDefData
	Origin     string
}

// 注册期错误。
var (
	ErrInvalidTool = errors.New("agentcore: invalid tool spec")
)

// toolNamePattern 工具名只允许字母开头，后接字母数字与 _ -，最长 64。
// 点号与冒号会被部分上游拒绝；MCP 的 mcp__server__tool 双下划线命名合法。
var toolNamePattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{0,63}$`)

// jsonTypes 允许的参数类型。空类型在转换时会补成 string，但注册期要求写清楚。
var jsonTypes = map[string]bool{
	"string":  true,
	"integer": true,
	"number":  true,
	"boolean": true,
	"array":   true,
	"object":  true,
}

// 可见性。现状用 visible/deferred/hidden 三个字符串，这里加一层翻译，
// 免得"visable"这类拼写错误被静默当成常驻。
const (
	VisibilityResident = "resident"
	VisibilityOnDemand = "on_demand"
	VisibilityHidden   = "hidden"
)

// VisibilityOf 把工具定义上的 Visibility 字段翻成三档。
// 空值按常驻处理（历史默认）；认不出来的值原样返回，交给校验报错。
func VisibilityOf(d config.ToolDefData) string {
	switch strings.ToLower(strings.TrimSpace(d.Visibility)) {
	case "", "visible", VisibilityResident:
		return VisibilityResident
	case "deferred", VisibilityOnDemand:
		return VisibilityOnDemand
	case VisibilityHidden:
		return VisibilityHidden
	default:
		return strings.ToLower(strings.TrimSpace(d.Visibility))
	}
}

// ValidateSpec 校验一条工具注册；返回的错误会带上工具名与具体问题。
func ValidateSpec(spec ToolSpec) error {
	d := spec.Definition
	name := strings.TrimSpace(d.Name)
	label := name
	if label == "" {
		label = "<unnamed>"
	}

	var problems []string
	if name == "" {
		problems = append(problems, "name 为空")
	} else if !toolNamePattern.MatchString(name) {
		problems = append(problems, "name 只能由字母、数字和 _- 组成，且以字母开头")
	}
	if strings.TrimSpace(d.Description) == "" {
		problems = append(problems, "description 为空")
	}
	switch VisibilityOf(d) {
	case VisibilityResident, VisibilityOnDemand, VisibilityHidden:
	default:
		problems = append(problems, fmt.Sprintf("visibility %q 不认识（只能是 visible/deferred/hidden）", d.Visibility))
	}

	seen := make(map[string]bool, len(d.Parameters))
	for i, p := range d.Parameters {
		pname := strings.TrimSpace(p.Name)
		where := fmt.Sprintf("参数 #%d", i+1)
		if pname == "" {
			problems = append(problems, where+" 的 name 为空")
		} else {
			where = "参数 " + pname
			if seen[pname] {
				problems = append(problems, where+" 重复")
			}
			seen[pname] = true
		}
		if !jsonTypes[strings.ToLower(strings.TrimSpace(p.Type))] {
			problems = append(problems, fmt.Sprintf("%s 的 type %q 不合法", where, p.Type))
		}
		if strings.TrimSpace(p.Description) == "" {
			problems = append(problems, where+" 缺 description（模型靠它决定怎么填）")
		}
		// Enum 在我们的定义里是 []string；schema 只允许 enum 出现在标量节点上。
		// 挂在 integer/boolean 上会生成类型不符的 schema。
		if len(p.Enum) > 0 {
			if strings.ToLower(strings.TrimSpace(p.Type)) != "string" {
				problems = append(problems, where+" 的 enum 只支持 string 参数")
			}
			for _, e := range p.Enum {
				if strings.TrimSpace(e) == "" {
					problems = append(problems, where+" 的 enum 里有空值")
					break
				}
			}
		}
	}

	if len(problems) > 0 {
		return fmt.Errorf("%w: %s（%s）: %s", ErrInvalidTool, label, originLabel(spec.Origin), strings.Join(problems, "；"))
	}
	return nil
}

func originLabel(origin string) string {
	if strings.TrimSpace(origin) == "" {
		return "unknown"
	}
	return origin
}

// ValidateSpecs 校验一批注册，返回全部问题；没有问题时返回 nil。
func ValidateSpecs(specs []ToolSpec) []error {
	var errs []error
	seen := make(map[string]bool, len(specs))
	for _, spec := range specs {
		if err := ValidateSpec(spec); err != nil {
			errs = append(errs, err)
			continue
		}
		name := spec.Definition.Name
		if seen[name] {
			errs = append(errs, fmt.Errorf("%w: %s 重复注册（%s）", ErrInvalidTool, name, originLabel(spec.Origin)))
			continue
		}
		seen[name] = true
	}
	return errs
}

// ToLLMTools 是 ToolDefData → llm.ToolDefinition 的唯一转换。
// 三个入口以前各写了一份，差异是"空参数类型补不补 string"——同一份定义
// 在群聊是非法 schema、在私聊却是合法的。现在只保留这一份。
func ToLLMTools(defs []config.ToolDefData) []llm.ToolDefinition {
	out := make([]llm.ToolDefinition, 0, len(defs))
	for _, d := range defs {
		out = append(out, ToLLMTool(d))
	}
	return out
}

// ToLLMTool 转换一条定义。
func ToLLMTool(d config.ToolDefData) llm.ToolDefinition {
	props := make(map[string]llm.ToolParamProp, len(d.Parameters))
	var required []string
	for _, p := range d.Parameters {
		name := strings.TrimSpace(p.Name)
		if name == "" {
			continue
		}
		typ := strings.TrimSpace(p.Type)
		if typ == "" {
			typ = "string"
		}
		props[name] = llm.ToolParamProp{
			Type:        typ,
			Description: p.Description,
			Enum:        p.Enum,
		}
		if p.Required {
			required = append(required, name)
		}
	}
	return llm.ToolDefinition{
		Type: "function",
		Function: llm.ToolFunctionSchema{
			Name:        d.Name,
			Description: d.Description,
			Parameters: llm.ToolParameters{
				Type:       "object",
				Properties: props,
				Required:   required,
			},
		},
	}
}

// FromLLMTool 把协议层定义还原成配置层定义。
// 用于只以 llm.ToolDefinition 声明工具的入口（如办公）接入统一注册表：
// 定义仍只有一份，schema 的最终产出仍由 ToLLMTool 统一负责。
func FromLLMTool(t llm.ToolDefinition) config.ToolDefData {
	fn := t.Function
	names := make([]string, 0, len(fn.Parameters.Properties))
	for name := range fn.Parameters.Properties {
		names = append(names, name)
	}
	sort.Strings(names)
	required := make(map[string]bool, len(fn.Parameters.Required))
	for _, name := range fn.Parameters.Required {
		required[name] = true
	}
	params := make([]config.ToolParamData, 0, len(names))
	for _, name := range names {
		prop := fn.Parameters.Properties[name]
		params = append(params, config.ToolParamData{
			Name:        name,
			Type:        prop.Type,
			Description: prop.Description,
			Required:    required[name],
			Enum:        prop.Enum,
		})
	}
	return config.ToolDefData{
		Name:        fn.Name,
		Description: fn.Description,
		Parameters:  params,
	}
}

// Surface 是一个入口的工具面规则。
//
// 三个入口以前各用一套隐式规则（谁能看见、谁藏起来、谁按需发现），
// 规则散在各自的 if 里，改一处不知道另一处。现在把规则显式写成一个值：
//   - Allow 非空 = 只留这些名字（白名单）；
//   - Deny = 去掉这些名字；
//   - Deferred = 是否包含按需发现（on_demand）的工具；隐藏工具永远不投放。
//
// Name 只用于排查与日志，不参与过滤。
type Surface struct {
	Name     string
	Allow    []string
	Deny     []string
	Deferred bool
}

// Project 按入口规则投影工具定义，保持输入顺序。
func Project(defs []config.ToolDefData, s Surface) []config.ToolDefData {
	allow := make(map[string]bool, len(s.Allow))
	for _, n := range s.Allow {
		allow[n] = true
	}
	deny := make(map[string]bool, len(s.Deny))
	for _, n := range s.Deny {
		deny[n] = true
	}

	out := make([]config.ToolDefData, 0, len(defs))
	for _, d := range defs {
		if len(allow) > 0 && !allow[d.Name] {
			continue
		}
		if deny[d.Name] {
			continue
		}
		switch VisibilityOf(d) {
		case VisibilityHidden:
			continue
		case VisibilityOnDemand:
			if !s.Deferred {
				continue
			}
		}
		out = append(out, d)
	}
	return out
}
