package agentcore

import (
	"testing"

	"YaraFlow/internal/config"
)

func testTool(name, visibility string) config.ToolDefData {
	return config.ToolDefData{
		Name:        name,
		Description: "测试工具 " + name,
		Visibility:  visibility,
		Parameters: []config.ToolParamData{
			{Name: "query", Type: "string", Description: "查询内容"},
		},
	}
}

func TestRegistryKeepsFirstRegistration(t *testing.T) {
	r := NewRegistry()
	shadowed, errs := r.Register(
		ToolSpec{Definition: testTool("search", "visible"), Origin: OriginPlugin},
		ToolSpec{Definition: testTool("search", "visible"), Origin: OriginBuiltin},
		ToolSpec{Definition: testTool("clock", "visible"), Origin: OriginMCP},
	)
	if len(errs) != 0 {
		t.Fatalf("合法定义不应报错: %v", errs)
	}
	if len(shadowed) != 1 || shadowed[0] != "search" {
		t.Fatalf("同名工具应回报被遮蔽: %v", shadowed)
	}
	spec, ok := r.Get("search")
	if !ok || spec.Origin != OriginPlugin {
		t.Fatalf("应保留先注册的来源: %+v", spec)
	}
	if r.Len() != 2 {
		t.Fatalf("注册数量应为 2，实际 %d", r.Len())
	}
}

func TestRegistryReportsInvalidButKeeps(t *testing.T) {
	r := NewRegistry()
	_, errs := r.Register(ToolSpec{Definition: config.ToolDefData{Name: "broken"}, Origin: OriginBuiltin})
	if len(errs) != 1 {
		t.Fatalf("缺描述应报 1 条错误，实际 %d", len(errs))
	}
	if _, ok := r.Get("broken"); !ok {
		t.Fatal("非法定义也应保留，避免工具静默下架")
	}
}

func TestRegistryDefinitionsHonorSurface(t *testing.T) {
	r := NewRegistry()
	r.Register(
		ToolSpec{Definition: testTool("resident", "visible"), Origin: OriginBuiltin},
		ToolSpec{Definition: testTool("on_demand", "deferred"), Origin: OriginBuiltin},
		ToolSpec{Definition: testTool("secret", "hidden"), Origin: OriginBuiltin},
	)

	resident := r.Definitions(Surface{Name: "group"})
	if len(resident) != 1 || resident[0].Name != "resident" {
		t.Fatalf("常驻面只应包含 visible: %+v", resident)
	}

	withDeferred := r.Definitions(Surface{Name: "group", Deferred: true})
	if len(withDeferred) != 2 {
		t.Fatalf("含按需面应包含 visible+deferred: %+v", withDeferred)
	}

	deny := r.Definitions(Surface{Name: "group", Deny: []string{"resident"}})
	if len(deny) != 0 {
		t.Fatalf("Deny 应剔掉 resident: %+v", deny)
	}
}

func TestRegistryAddDedupesWithoutValidation(t *testing.T) {
	r := NewRegistry()
	shadowed := r.Add(
		ToolSpec{Definition: testTool("web_search", "visible"), Origin: OriginPlugin},
		ToolSpec{Definition: testTool("life_status", "visible"), Origin: OriginBuiltin},
		ToolSpec{Definition: testTool("web_search", "visible"), Origin: OriginBuiltin},
		ToolSpec{Definition: testTool("web_search", "visible"), Origin: OriginMCP},
	)
	if len(shadowed) != 1 || shadowed[0] != "web_search" {
		t.Fatalf("被遮蔽的名字应只报一次: %v", shadowed)
	}
	if r.Len() != 2 {
		t.Fatalf("去重后应剩 2 个，实际 %d", r.Len())
	}

	all := r.AllDefinitions()
	if len(all) != 2 || all[0].Name != "web_search" || all[0].Description != "测试工具 web_search" {
		t.Fatalf("AllDefinitions 应保留先出现的定义: %+v", all)
	}
}

func TestRegistryReplaceResets(t *testing.T) {
	r := NewRegistry()
	r.Register(ToolSpec{Definition: testTool("old", "visible"), Origin: OriginBuiltin})
	r.Replace(ToolSpec{Definition: testTool("new", "visible"), Origin: OriginBuiltin})
	if _, ok := r.Get("old"); ok {
		t.Fatal("Replace 应清掉旧注册")
	}
	if _, ok := r.Get("new"); !ok {
		t.Fatal("Replace 后应只有新注册")
	}
}

func TestRegistryProjectionKeepsRegistrationOrder(t *testing.T) {
	r := NewRegistry()
	r.Register(
		ToolSpec{Definition: testTool("b", "visible"), Origin: OriginBuiltin},
		ToolSpec{Definition: testTool("a", "visible"), Origin: OriginBuiltin},
	)
	defs := r.Definitions(Surface{})
	if len(defs) != 2 || defs[0].Name != "b" || defs[1].Name != "a" {
		t.Fatalf("投影应保持注册顺序: %+v", defs)
	}
}
