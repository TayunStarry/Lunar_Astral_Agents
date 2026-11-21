package console

// view_agent_test.go 推理实况屏 c 键：人工中断当前模型推理并触发重试。

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func TestAgentKeyCInterruptsModelInference(t *testing.T) {
	called := false
	SetModelInterruptHook(func() []string {
		called = true
		return []string{"测试智能体"}
	})
	t.Cleanup(func() { SetModelInterruptHook(nil) })

	m := newAppModel()
	m.screen = screenAgent
	model, _ := m.updateAgent(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'c'}})
	updated, ok := model.(appModel)
	if !ok {
		t.Fatalf("updateAgent 返回类型不符: %T", model)
	}
	if !called {
		t.Fatal("c 键未触发模型中断钩子")
	}
	if !strings.Contains(updated.notice, "已中断") || !strings.Contains(updated.notice, "测试智能体") {
		t.Fatalf("中断回执不符: %q", updated.notice)
	}
}

func TestAgentKeyCWithoutActiveInference(t *testing.T) {
	SetModelInterruptHook(func() []string { return nil })
	t.Cleanup(func() { SetModelInterruptHook(nil) })

	m := newAppModel()
	m.screen = screenAgent
	model, _ := m.updateAgent(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'c'}})
	updated, ok := model.(appModel)
	if !ok {
		t.Fatalf("updateAgent 返回类型不符: %T", model)
	}
	if !strings.Contains(updated.notice, "没有进行中的模型推理") {
		t.Fatalf("空闲提示不符: %q", updated.notice)
	}
	if !updated.noticeErr {
		t.Fatal("空闲时应以错误态提示")
	}
}
