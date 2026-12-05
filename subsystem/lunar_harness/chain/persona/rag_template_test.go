package persona

// rag_template_test.go 新版 RAG 模板：发言者与全局两段；空态不出现空标题。

import (
	"strings"
	"testing"

	"LunarSubsystem/LunarHarness/engine/memory"
)

// TestRenderSpeakerRag 发言者段带昵称、评价与记忆条目。
func TestRenderSpeakerRag(t *testing.T) {
	text := renderSpeakerRag("钛宇", "信任", []memory.Entry{
		{ID: "e1", Content: "喜欢在夜里写代码", Timestamp: 1700000000},
	})
	for _, want := range []string{"## 发言者记忆", "### 昵称: 钛宇", "月华的评价", "喜欢在夜里写代码"} {
		if !strings.Contains(text, want) {
			t.Fatalf("缺少 %q: %q", want, text)
		}
	}
}

// TestRenderSpeakerRagEmpty 没有昵称、评价与条目时返回空串。
func TestRenderSpeakerRagEmpty(t *testing.T) {
	if got := renderSpeakerRag("", "", nil); got != "" {
		t.Fatalf("空结果应返回空串，实际: %q", got)
	}
}

// TestRenderGlobalRag 全局段带发言人前缀与时间。
func TestRenderGlobalRag(t *testing.T) {
	text := renderGlobalRag([]memory.Entry{
		{ID: "e2", Namespace: "钛宇", Content: "去年冬天去过海边", Timestamp: 1700000001},
	})
	if !strings.HasPrefix(text, "## 全局记忆") {
		t.Fatalf("应以全局记忆开头，实际: %q", text)
	}
	if !strings.Contains(text, "[钛宇]") || !strings.Contains(text, "去年冬天去过海边") {
		t.Fatalf("全局记忆缺少发言人前缀或正文: %q", text)
	}
}

// TestRenderGlobalRagEmpty 没有条目时连标题一起省略。
func TestRenderGlobalRagEmpty(t *testing.T) {
	if got := renderGlobalRag(nil); got != "" {
		t.Fatalf("空结果应返回空串，实际: %q", got)
	}
}

// TestLastSpeakerAndQueryTakesLastUser 多名发言者时只取最后一个真实用户；
// 月华 / 琉璃的前缀是人格自己的发言，不算用户发言者。
func TestLastSpeakerAndQueryTakesLastUser(t *testing.T) {
	speaker, query := lastSpeakerAndQuery([]string{
		"[用户: 钛宇]: 早",
		"[用户: 月华]: 愿望到期",
		"[用户: 琉璃]: 已经改好了",
		"[用户: 阿澈]: 晚上吃啥",
	})
	if speaker != "阿澈" {
		t.Fatalf("应取最后一个真实用户，实得 %q", speaker)
	}
	if query == "" || !strings.Contains(query, "晚上吃啥") {
		t.Fatalf("查询正文缺失: %q", query)
	}
}

// TestMemorySpeakerRolePersonaIsAssistant 人格以用户身份进入队列时，
// 记忆归属仍是该人格，角色锁定为助理。
func TestMemorySpeakerRolePersonaIsAssistant(t *testing.T) {
	speaker, role := memorySpeakerRole(PostMessage{Role: RoleUser}, "[用户: 琉璃]: 愿望到期")
	if speaker != "琉璃" || role != memory.RoleAssistant {
		t.Fatalf("人格消息应以 assistant 归属琉璃，实得 %q / %q", speaker, role)
	}
	speaker, role = memorySpeakerRole(PostMessage{Role: RoleUser}, "[用户: 阿澈]: 晚上吃啥")
	if speaker != "阿澈" || role != memory.RoleUser {
		t.Fatalf("用户消息应以 user 归属发言人，实得 %q / %q", speaker, role)
	}
}
