package StoryboardPlanner

// agent_test.go 全片人物设定的清洗：去空、去重并保持模型给出的顺序。

import "testing"

func TestCleanCast(t *testing.T) {
	got := cleanCast([]CastMember{
		{Name: " 望舒 ", Role: " 写信的女孩 ", Look: " 黑色长卷发 "},
		{Name: "望舒", Role: "重复", Look: "另一套外观"},
		{Name: "  ", Role: "无名", Look: "x"},
		{Name: "月华", Role: "内置角色", Look: ""},
	})
	if len(got) != 2 {
		t.Fatalf("应保留 2 位角色，实际 %d：%+v", len(got), got)
	}
	if got[0].Name != "望舒" || got[0].Role != "写信的女孩" || got[0].Look != "黑色长卷发" {
		t.Fatalf("第一位角色未正确清洗：%+v", got[0])
	}
	if got[1].Name != "月华" || got[1].Look != "" {
		t.Fatalf("内置角色应保留空外观：%+v", got[1])
	}
}
