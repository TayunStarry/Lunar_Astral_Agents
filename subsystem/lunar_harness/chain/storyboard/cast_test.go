package storyboard

// cast_test.go 全片人物设定：逐镜绘制上下文与重启恢复都必须保留人设。

import (
	"strings"
	"testing"
)

// TestPreviousShotContext 第一镜没有上一帧；后续镜头承接上一镜的场景与画面规划。
func TestPreviousShotContext(t *testing.T) {
	plan := storyboardPlan{Shots: []plannedShot{
		{Index: 1, Act: "第一幕", Scene: "1-1", Prompt: "女孩站在月下"},
		{Index: 2, Act: "第一幕", Scene: "1-2", Prompt: "女孩走进星海"},
	}}
	if got := previousShotContext(plan, 0); got != "" {
		t.Fatalf("第一镜不应有上一帧：%q", got)
	}
	got := previousShotContext(plan, 1)
	for _, want := range []string{"第一幕", "1-1", "女孩站在月下"} {
		if !strings.Contains(got, want) {
			t.Fatalf("上一帧上下文缺少 %q：%q", want, got)
		}
	}
}

// TestPlanCastSurvivesSnapshot 人设必须随任务现场落盘并原样恢复。
func TestPlanCastSurvivesSnapshot(t *testing.T) {
	original := storyboardPlan{
		Title: "月背来信",
		Cast: []CastMember{
			{Name: "望舒", Role: "写信的女孩", Look: "黑色长卷发，浅金色瞳"},
			{Name: "月华", Role: "内置角色", Look: ""},
		},
		Shots: []plannedShot{{Index: 1, Scene: "1-1", Prompt: "月下写信"}},
	}
	restored := restorePlan(snapshotPlan(original))
	if len(restored.Cast) != 2 {
		t.Fatalf("恢复后应有 2 位角色，实际 %d", len(restored.Cast))
	}
	if restored.Cast[0].Name != "望舒" || restored.Cast[0].Look != "黑色长卷发，浅金色瞳" {
		t.Fatalf("恢复后角色设定不一致：%+v", restored.Cast[0])
	}
	if restored.Cast[1].Name != "月华" || restored.Cast[1].Look != "" {
		t.Fatalf("内置角色应保留空外观：%+v", restored.Cast[1])
	}
}
