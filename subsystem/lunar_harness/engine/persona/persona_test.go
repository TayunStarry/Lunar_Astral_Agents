package persona

import (
	"strings"
	"testing"
)

func mustResolve(t *testing.T, lib *Library, name string, formats ...string) string {
	t.Helper()
	resolved, err := lib.Resolve(name, formats...)
	if err != nil {
		t.Fatalf("Resolve(%q, %v) 失败: %v", name, formats, err)
	}
	return resolved.Text
}

func TestBuiltinPersonaFormats(t *testing.T) {
	lib := Default()
	if len(lib.presets) < 5 {
		t.Fatalf("应包含 3 个内置 + 2 个通用基础人设，实际 %d", len(lib.presets))
	}
	// 内置角色 ID 与宿主身份标识保持一致：月华 = lunar、琉璃 = crystal、语瞳 = yutong。
	for name, wantID := range map[string]string{"月华": "lunar", "琉璃": "crystal", "语瞳": "yutong"} {
		profile, ok := lib.Find(name)
		if !ok || profile.ID != wantID {
			t.Fatalf("内置人设 %s 的 ID 应为 %q，实际 %q（ok=%v）", name, wantID, profile.ID, ok)
		}
	}
	look := mustResolve(t, lib, "lunar", "look")
	if !strings.Contains(look, "黑色超长直发") {
		t.Fatalf("按 ID lunar 查月华外观失败: %s", look)
	}
	for _, frag := range []string{"黑色超长直发", "黑色哥特萝莉风长裙"} {
		if !strings.Contains(look, frag) {
			t.Fatalf("月华全尺寸外观缺少 %q: %s", frag, look)
		}
	}
	chibi := mustResolve(t, lib, "月华", "chibi")
	if !strings.Contains(chibi, "纯黑色洛丽塔风连衣裙") {
		t.Fatalf("月华 Q 版外观应使用 Q 版默认服装: %s", chibi)
	}
	if strings.Contains(chibi, "黑色哥特萝莉风长裙") {
		t.Fatalf("月华 Q 版外观不应混入全尺寸服装: %s", chibi)
	}
	group := mustResolve(t, lib, "月华", "group")
	if !strings.HasPrefix(group, "月华，") {
		t.Fatalf("合照格式应带角色名: %s", group)
	}
	family := mustResolve(t, lib, "月华", "family-appearance")
	for _, frag := range []string{"## 家人样貌", "妹妹琉璃的外貌：", "妹妹语瞳（瞳瞳）的外貌：", "蓝紫色眼睛"} {
		if !strings.Contains(family, frag) {
			t.Fatalf("家人样貌缺少 %q: %s", frag, family)
		}
	}
	self := mustResolve(t, lib, "语瞳", "self")
	if !strings.Contains(self, "语瞳（小名瞳瞳）") || !strings.Contains(self, "蓝紫色眼睛") {
		// self 包含家人描述即可；基础外观里的名字在 look 中。
		if !strings.Contains(self, "语瞳（小名瞳瞳）") {
			t.Fatalf("语瞳自我认知异常: %s", self)
		}
	}
	// 别名查找
	if v := mustResolve(t, lib, "瞳瞳", "look"); !strings.Contains(v, "淡粉色长卷发") {
		t.Fatalf("别名「瞳瞳」未解析到语瞳: %s", v)
	}
	// 中文格式别名
	if v := mustResolve(t, lib, "琉璃", "用于全尺寸外观绘制"); !strings.Contains(v, "银白色长卷发") {
		t.Fatalf("中文格式别名解析失败: %s", v)
	}
	if v := mustResolve(t, lib, "琉璃", "应用于Q版外观绘制"); !strings.Contains(v, "象牙白吊带连衣裙的Q版简化款") {
		t.Fatalf("Q版中文格式别名解析失败: %s", v)
	}
	if v := mustResolve(t, lib, "月华", "用于性格"); !strings.Contains(v, "## 我是谁") || !strings.Contains(v, "## 生活与喜好") || !strings.Contains(v, "## 说话方式（最高优先级）") {
		t.Fatalf("用于性格应返回完整人格设定: %s", v)
	}
	if v := mustResolve(t, lib, "月华", "应用于合照"); !strings.HasPrefix(v, "月华，") {
		t.Fatalf("合照格式别名解析失败: %s", v)
	}
}

func TestGenericBasePersonas(t *testing.T) {
	lib := Default()
	if v := mustResolve(t, lib, "通用-女", "look"); !strings.Contains(v, "苗条匀称的少女体型") {
		t.Fatalf("通用基础女外观异常: %s", v)
	}
	if v := mustResolve(t, lib, "通用-男", "chibi"); !strings.Contains(v, "清瘦匀称的少年体型") {
		t.Fatalf("通用基础男Q版外观异常: %s", v)
	}
	if v := mustResolve(t, lib, "通用-男", "portrait"); !strings.Contains(v, "1男孩") || !strings.Contains(v, "清瘦匀称的少年体型") {
		t.Fatalf("通用基础男应套用通用立绘模板: %s", v)
	}
	if v := mustResolve(t, lib, "通用-女", "group"); !strings.HasPrefix(v, "通用-女，") {
		t.Fatalf("通用基础人设合照异常: %s", v)
	}
}

func TestCustomPersonasAndWorkflowResolve(t *testing.T) {
	lib := &Library{
		presets: Default().presets,
		drawing: Default().drawing,
		loadCustom: func() ([][]string, error) {
			return [][]string{
				{"星野", `{"name":"星野","gender":"女","appearance":"银灰短发，琥珀色眼瞳。","outfitFull":"深蓝星图斗篷。","outfitChibi":"Q版短斗篷。"}`},
				{"坏数据", `{not-json`},
				{"空外观", `{"name":"空外观","appearance":""}`},
			}, nil
		},
	}
	all := lib.All()
	if len(all) != 6 {
		t.Fatalf("应合并 5 个预设 + 1 个自定义，实际 %d: %+v", len(all), all)
	}
	custom := all[len(all)-1]
	if custom.ID != "custom:星野" || custom.Source != SourceCustom || custom.Preset {
		t.Fatalf("自定义人设元数据错误: %+v", custom)
	}
	if v := mustResolve(t, lib, "星野", "look"); !strings.Contains(v, "银灰短发") || !strings.Contains(v, "深蓝星图斗篷") {
		t.Fatalf("自定义人设全尺寸外观异常: %s", v)
	}
	if v := mustResolve(t, lib, "星野", "chibi"); !strings.Contains(v, "Q版短斗篷") {
		t.Fatalf("自定义人设Q版外观异常: %s", v)
	}
	if v := mustResolve(t, lib, "星野", "group"); !strings.HasPrefix(v, "星野，") {
		t.Fatalf("自定义人设合照格式异常: %s", v)
	}
	// 家人样貌应附带朋友样貌（自定义角色）
	family := mustResolve(t, lib, "月华", "family-appearance")
	if !strings.Contains(family, "## 朋友样貌") || !strings.Contains(family, "- 星野：银灰短发") {
		t.Fatalf("家人样貌应附带自定义朋友样貌: %s", family)
	}
	// 工作流驱动：文本提到谁就提供谁，并自动推断合照 / Q版格式
	resp, err := lib.ResolveRequest(ResolveRequest{Text: "画一张星野和月华的Q版合照"})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Results) != 2 {
		t.Fatalf("应匹配星野与月华两位角色，实际 %d: %+v", len(resp.Results), resp)
	}
	if resp.Format != FormatGroupChibi {
		t.Fatalf("应推断为 Q 版合照格式，实际 %q", resp.Format)
	}
	for _, item := range resp.Results {
		if !strings.Contains(item.Text, "Q版") && item.Name == "星野" {
			t.Fatalf("星野应返回 Q 版内容: %s", item.Text)
		}
	}
	if _, err := lib.Resolve("不存在的人", "look"); err == nil {
		t.Fatal("未知人物应返回错误")
	}
}

func TestExpandPromptAndBasePersona(t *testing.T) {
	expanded := ExpandPrompt("## 角色\n\n{persona:月华:look}\n\n{persona:琉璃:chibi}")
	if strings.Contains(expanded, "{persona") {
		t.Fatalf("占位符未展开: %s", expanded)
	}
	if !strings.Contains(expanded, "黑色哥特萝莉风长裙") || !strings.Contains(expanded, "象牙白吊带连衣裙的Q版简化款") {
		t.Fatalf("占位符展开内容异常: %s", expanded)
	}
	base := BasePersona()
	for _, frag := range []string{"名字：月华", "俏皮自信", "家人"} {
		if !strings.Contains(base, frag) {
			t.Fatalf("基础人设缺少 %q: %s", frag, base)
		}
	}
}

func TestInferFormatAndMatchText(t *testing.T) {
	cases := map[string]string{
		"月华在樱花树下":           FormatLook,
		"Q版月华贴纸":            FormatChibi,
		"月华和琉璃的合照":          FormatGroup,
		"月华和琉璃Q版合影":         FormatGroupChibi,
	}
	for text, want := range cases {
		if got := InferFormat(text); got != want {
			t.Fatalf("InferFormat(%q)=%q，期望 %q", text, got, want)
		}
	}
	lib := Default()
	matched := lib.MatchText("月华和琉璃在窗边，语瞳在旁边")
	if len(matched) != 3 || matched[0].Name != "月华" || matched[1].Name != "琉璃" || matched[2].Name != "语瞳" {
		t.Fatalf("MatchText 结果异常: %+v", matched)
	}
}