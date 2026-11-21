package tool

import (
	"context"
	"strings"
	"testing"
)

// workTaskCapture 只截获 StartWorkTask 的参数，其余接口方法不参与测试。
type workTaskCapture struct {
	PsycheStatusProvider
	goal        string
	attachments []string
	calls       int
	dormant     bool
}

func (c *workTaskCapture) StartWorkTask(_, goal, _, _ string, attachments []string) (int64, error) {
	c.calls++
	c.goal = goal
	c.attachments = attachments
	return 7, nil
}

// StatusJSON 用来判断今日额度是否用完；这里当作还没用完。
func (c *workTaskCapture) StatusJSON() map[string]any {
	return map[string]any{"budget": map[string]any{"dormant": c.dormant}}
}

// 额度用完时不能再回"正在做"：任务只会排队，群里会白等一晚上（#99）。
func TestWorkTaskTellsTruthWhenBudgetDormant(t *testing.T) {
	r := NewBuiltinToolRegistry()
	cap := &workTaskCapture{dormant: true}
	r.SetPsycheProvider(cap)
	out, err := r.Execute("work_task", map[string]any{"goal": "把链接整理成笔记"}, &BuiltinToolContext{
		Ctx: context.Background(), SenderName: "群友",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "额度") || strings.Contains(out, "已经在做了") {
		t.Fatalf("额度用完时应如实说要等重置，got %q", out)
	}
}

func TestWorkTaskPassesChatImages(t *testing.T) {
	r := NewBuiltinToolRegistry()
	cap := &workTaskCapture{}
	r.SetPsycheProvider(cap)
	bctx := &BuiltinToolContext{
		Ctx:        context.Background(),
		SenderName: "群友",
		ImageURLs:  []string{"https://example.com/1.png", "https://example.com/2.png"},
	}
	if _, err := r.Execute("work_task", map[string]any{
		"goal":          "把这两张图整理成说明文档",
		"image_indices": "2",
	}, bctx); err != nil {
		t.Fatal(err)
	}
	if cap.calls != 1 || len(cap.attachments) != 1 || cap.attachments[0] != "https://example.com/2.png" {
		t.Fatalf("第二张图应被作为附件传给办公，got %+v", cap.attachments)
	}
	// 编号越界：直接说清楚，不要派一个注定缺素材的任务。
	out, err := r.Execute("work_task", map[string]any{
		"goal":          "看看图片",
		"image_indices": "9",
	}, bctx)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "超出范围") || cap.calls != 1 {
		t.Fatalf("越界编号不该派单，got %q (calls=%d)", out, cap.calls)
	}
}

func TestPsycheToolsRegistration(t *testing.T) {
	r := NewBuiltinToolRegistry()
	for _, name := range psycheToolNames {
		if !r.HasTool(name) {
			t.Fatalf("psyche tool %s should be registered by default", name)
		}
	}

	r.UnregisterPsycheTools()
	for _, name := range psycheToolNames {
		if r.HasTool(name) {
			t.Fatalf("psyche tool %s should be removed when disabled", name)
		}
	}

	r.RegisterPsycheTools()
	for _, name := range psycheToolNames {
		if !r.HasTool(name) {
			t.Fatalf("psyche tool %s should be registered again when enabled", name)
		}
	}
}

// 办公池为空时关闭办公：两个办公入口都要从工具表里消失，心灵重新启用也不能带回来。
func TestOfficeToolsFollowOfficeSwitch(t *testing.T) {
	r := NewBuiltinToolRegistry()
	r.SetOfficeEnabled(false)
	for _, name := range []string{"work_task", "resume_work_task"} {
		if r.HasTool(name) {
			t.Fatalf("办公关闭后 %s 不该还注册着", name)
		}
	}
	r.RegisterPsycheTools()
	for _, name := range []string{"work_task", "resume_work_task"} {
		if r.HasTool(name) {
			t.Fatalf("心灵重新启用也不该把 %s 带回来", name)
		}
	}

	r.SetOfficeEnabled(true)
	for _, name := range []string{"work_task", "resume_work_task"} {
		if !r.HasTool(name) {
			t.Fatalf("办公打开后 %s 应恢复注册", name)
		}
	}

	r.SetOfficeEnabled(false)
	for _, name := range []string{"work_task", "resume_work_task"} {
		if r.HasTool(name) {
			t.Fatalf("再次关闭办公后 %s 应被移除", name)
		}
	}
}
