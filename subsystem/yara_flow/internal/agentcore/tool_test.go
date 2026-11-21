package agentcore

import (
	"strings"
	"testing"

	"YaraFlow/internal/config"
)

func validDef() config.ToolDefData {
	return config.ToolDefData{
		Name:        "query_memory",
		Description: "查本地记忆。",
		Parameters: []config.ToolParamData{
			{Name: "query", Type: "string", Description: "要查什么", Required: true},
		},
		Visibility: "visible",
	}
}

func TestValidateSpecAcceptsGoodSpec(t *testing.T) {
	if err := ValidateSpec(ToolSpec{Definition: validDef(), Origin: OriginBuiltin}); err != nil {
		t.Fatalf("合法定义不该被拒: %v", err)
	}
}

func TestValidateSpecRejectsBadSpecs(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*config.ToolDefData)
		want   string
	}{
		{"空名字", func(d *config.ToolDefData) { d.Name = "" }, "name 为空"},
		{"非法名字", func(d *config.ToolDefData) { d.Name = "9 bad name" }, "name 只能"},
		{"名字带点号", func(d *config.ToolDefData) { d.Name = "query.memory" }, "name 只能"},
		{"空描述", func(d *config.ToolDefData) { d.Description = "  " }, "description 为空"},
		{"坏可见性", func(d *config.ToolDefData) { d.Visibility = "visable" }, "visibility"},
		{"参数缺类型", func(d *config.ToolDefData) { d.Parameters[0].Type = "" }, "type"},
		{"参数缺描述", func(d *config.ToolDefData) { d.Parameters[0].Description = "" }, "description"},
		{"参数重名", func(d *config.ToolDefData) {
			d.Parameters = append(d.Parameters, config.ToolParamData{Name: "query", Type: "string", Description: "重复"})
		}, "重复"},
		{"枚举空值", func(d *config.ToolDefData) { d.Parameters[0].Enum = []string{"a", " "} }, "enum"},
		{"枚举挂在非字符串上", func(d *config.ToolDefData) {
			d.Parameters[0].Type = "integer"
			d.Parameters[0].Enum = []string{"1", "2"}
		}, "enum 只支持 string"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := validDef()
			tc.mutate(&d)
			err := ValidateSpec(ToolSpec{Definition: d, Origin: OriginBuiltin})
			if err == nil {
				t.Fatalf("坏定义应被拒: %+v", d)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("错误信息应包含 %q，实际: %v", tc.want, err)
			}
		})
	}
}

func TestValidateSpecsReportsDuplicates(t *testing.T) {
	specs := []ToolSpec{
		{Definition: validDef(), Origin: OriginBuiltin},
		{Definition: validDef(), Origin: OriginMCP},
	}
	errs := ValidateSpecs(specs)
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "重复注册") {
		t.Fatalf("重名应报一条错，实际: %v", errs)
	}
}

// 三个入口以前各有一份转换器，空参数类型的处理不一致。
// 这里锁住唯一转换器的行为：空类型补 string、必填项保序、类型固定 object。
func TestToLLMToolNormalizesSchema(t *testing.T) {
	def := validDef()
	def.Parameters = append(def.Parameters,
		config.ToolParamData{Name: "no_type", Description: "没写类型", Required: false},
		config.ToolParamData{Name: "limit", Type: "integer", Description: "条数"},
	)
	got := ToLLMTool(def)

	if got.Type != "function" || got.Function.Name != def.Name {
		t.Fatalf("外层结构不对: %+v", got)
	}
	if got.Function.Parameters.Type != "object" {
		t.Fatalf("参数类型应为 object: %+v", got.Function.Parameters)
	}
	if typ := got.Function.Parameters.Properties["no_type"].Type; typ != "string" {
		t.Fatalf("空参数类型应补成 string，实际 %q", typ)
	}
	if len(got.Function.Parameters.Required) != 1 || got.Function.Parameters.Required[0] != "query" {
		t.Fatalf("必填项应保持声明顺序: %+v", got.Function.Parameters.Required)
	}

	// 同一份定义转换两次，结果必须逐字段相同（提示词缓存与回放都靠这个）。
	again := ToLLMTool(def)
	if got.Function.Description != again.Function.Description ||
		len(again.Function.Parameters.Properties) != len(got.Function.Parameters.Properties) {
		t.Fatalf("同一份定义转换不稳定: %+v vs %+v", got, again)
	}
}

func TestFromLLMToolRoundTrip(t *testing.T) {
	def := config.ToolDefData{
		Name:        "example",
		Description: "示例",
		Parameters: []config.ToolParamData{
			{Name: "query", Type: "string", Description: "查询", Required: true},
			{Name: "limit", Type: "integer", Description: "数量"},
			{Name: "mode", Type: "string", Description: "模式", Enum: []string{"a", "b"}},
		},
	}
	back := FromLLMTool(ToLLMTool(def))
	if back.Name != def.Name || back.Description != def.Description {
		t.Fatalf("名称/描述丢失: %+v", back)
	}
	if len(back.Parameters) != len(def.Parameters) {
		t.Fatalf("参数数量不一致: %+v", back.Parameters)
	}
	byName := map[string]config.ToolParamData{}
	for _, p := range back.Parameters {
		byName[p.Name] = p
	}
	if p := byName["query"]; p.Type != "string" || !p.Required || p.Description != "查询" {
		t.Fatalf("必填参数还原不对: %+v", p)
	}
	if p := byName["mode"]; len(p.Enum) != 2 || p.Enum[0] != "a" {
		t.Fatalf("枚举还原不对: %+v", p)
	}
}

func TestVisibilityOf(t *testing.T) {
	cases := map[string]string{
		"":         VisibilityResident,
		"visible":  VisibilityResident,
		"deferred": VisibilityOnDemand,
		"hidden":   VisibilityHidden,
		"visable":  "visable",
	}
	for raw, want := range cases {
		if got := VisibilityOf(config.ToolDefData{Visibility: raw}); got != want {
			t.Fatalf("VisibilityOf(%q)=%q，want %q", raw, got, want)
		}
	}
}

func TestProject(t *testing.T) {
	defs := []config.ToolDefData{
		{Name: "resident", Visibility: "visible"},
		{Name: "deferred", Visibility: "deferred"},
		{Name: "hidden", Visibility: "hidden"},
		{Name: "legacy", Visibility: ""},
	}

	names := func(list []config.ToolDefData) string {
		out := make([]string, 0, len(list))
		for _, d := range list {
			out = append(out, d.Name)
		}
		return strings.Join(out, ",")
	}

	if got := names(Project(defs, Surface{Name: "planner"})); got != "resident,legacy" {
		t.Fatalf("常驻面应只有 resident/legacy，实际 %s", got)
	}
	if got := names(Project(defs, Surface{Name: "discover", Deferred: true})); got != "resident,deferred,legacy" {
		t.Fatalf("按需面应含 deferred，实际 %s", got)
	}
	if got := names(Project(defs, Surface{Name: "core", Allow: []string{"deferred"}})); got != "" {
		t.Fatalf("白名单只允许 deferred，但这一面不含按需工具，实际 %s", got)
	}
	if got := names(Project(defs, Surface{Name: "core", Allow: []string{"deferred"}, Deferred: true})); got != "deferred" {
		t.Fatalf("白名单 + 按需面应只剩 deferred，实际 %s", got)
	}
	if got := names(Project(defs, Surface{Name: "deny", Deny: []string{"resident"}})); got != "legacy" {
		t.Fatalf("Deny 应去掉 resident，实际 %s", got)
	}
	if got := names(Project(defs, Surface{Name: "all", Deferred: true})); strings.Contains(got, "hidden") {
		t.Fatalf("隐藏工具任何面都不该出现，实际 %s", got)
	}
}
