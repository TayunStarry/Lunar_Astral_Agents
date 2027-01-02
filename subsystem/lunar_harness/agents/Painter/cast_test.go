package Painter

// cast_test.go 分镜人设对接角色库：库中已有的名字优先使用库中档案。

import (
	"strings"
	"testing"

	"LunarSubsystem/LunarHarness/engine/persona"
)

// TestResolveCastPrefersBuiltin 内置角色（含小名）必须使用内置形象，
// 而不是分镜模型临时写的外观；库中没有的角色才使用分镜外观。
func TestResolveCastPrefersBuiltin(t *testing.T) {
	got := ResolveCast([]CastMember{
		{Name: "语瞳", Role: "月华的妹妹"},
		{Name: "瞳瞳", Role: "语瞳的小名"},
		{Name: "望舒", Role: "原创角色", Look: "黑色长卷发，浅金色瞳，月白色长裙"},
	})
	for _, want := range []string{
		"使用内置角色「语瞳」的形象",
		"淡粉色长卷发",
		"蓝紫色眼睛",
		"望舒",
		"黑色长卷发",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("人设上下文缺少 %q：%q", want, got)
		}
	}
}

// TestYutongTemplatesShareBase Q版与全尺寸必须共用同一份基础外观，
// 只调整头身比与服装简化程度。
func TestYutongTemplatesShareBase(t *testing.T) {
	library := persona.Default()
	profile, ok := library.Find("语瞳")
	if !ok || strings.TrimSpace(profile.Appearance) == "" || strings.TrimSpace(profile.OutfitFull) == "" || strings.TrimSpace(profile.OutfitChibi) == "" {
		t.Fatalf("语瞳内置外观缺失：%+v", profile)
	}
	full, err := library.Resolve("语瞳", persona.FormatPortrait)
	if err != nil {
		t.Fatalf("解析全尺寸立绘失败: %v", err)
	}
	chibi, err := library.Resolve("语瞳", persona.FormatPortraitChibi)
	if err != nil {
		t.Fatalf("解析Q版立绘失败: %v", err)
	}
	for name, text := range map[string]string{"全尺寸": full.Text, "Q版": chibi.Text} {
		if !strings.Contains(text, profile.Appearance) {
			t.Fatalf("语瞳%s立绘没有复用基础外观：%q", name, text)
		}
	}
	if !strings.Contains(full.Text, "全身立绘") || !strings.Contains(full.Text, profile.OutfitFull) {
		t.Fatalf("全尺寸立绘未使用全尺寸模板/服装：%q", full.Text)
	}
	if !strings.Contains(chibi.Text, "Q版二头身") || !strings.Contains(chibi.Text, profile.OutfitChibi) {
		t.Fatalf("Q版立绘未使用Q版模板/服装：%q", chibi.Text)
	}
}
