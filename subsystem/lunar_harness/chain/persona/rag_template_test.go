package persona

// rag_template_test.go RAG 记忆段的标题与空态：近期记忆就是真实聊天记录，
// 模板里不再留没有内容的「## 近期记忆」空标题。

import (
	"strings"
	"testing"

	"LunarSubsystem/LunarHarness/engine/memory"
)

// TestRenderRagTemplateOnlyGlobal 只有远期记忆时只出 `## 远期记忆` 一段。
func TestRenderRagTemplateOnlyGlobal(t *testing.T) {
	text := renderRagTemplate(memory.CompletionResult{
		Global: []memory.Entry{{ID: "e1", Content: "去年冬天去过海边", Timestamp: 1700000000}},
	}, nil)
	if !strings.HasPrefix(text, "## 远期记忆") {
		t.Fatalf("应以远期记忆开头，实际: %q", text)
	}
	if strings.Contains(text, "近期记忆") {
		t.Fatalf("不应出现没有内容的近期记忆标题: %q", text)
	}
	if !strings.Contains(text, "去年冬天去过海边") {
		t.Fatalf("远期记忆正文缺失: %q", text)
	}
}

// TestRenderRagTemplateEmpty 没有任何可渲染内容时返回空串（整条消息不出现）。
func TestRenderRagTemplateEmpty(t *testing.T) {
	if got := renderRagTemplate(memory.CompletionResult{}, nil); got != "" {
		t.Fatalf("空结果应返回空串，实际: %q", got)
	}
}

// TestRenderRagTemplateNicknameBlock 聊天对象块带昵称与评价，且不再以空标题收尾。
func TestRenderRagTemplateNicknameBlock(t *testing.T) {
	text := renderRagTemplate(memory.CompletionResult{
		PerUser: []memory.UserMemories{{
			UserName: "钛宇",
			Entries:  []memory.Entry{{ID: "e2", Content: "喜欢在夜里写代码", Timestamp: 1700000001}},
		}},
	}, map[string]string{"钛宇": "信任"})
	if !strings.HasPrefix(text, "## 聊天对象") {
		t.Fatalf("应以聊天对象开头，实际: %q", text)
	}
	for _, want := range []string{"### 昵称: 钛宇", "月华的评价", "喜欢在夜里写代码"} {
		if !strings.Contains(text, want) {
			t.Fatalf("缺少 %q: %q", want, text)
		}
	}
	if strings.Contains(text, "近期记忆") {
		t.Fatalf("不应出现没有内容的近期记忆标题: %q", text)
	}
}
