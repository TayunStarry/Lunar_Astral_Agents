package selenodebridge

import (
	"strings"
	"testing"

	runtimechat "LunarSubsystem/SelenodeRuntime/chat"
)

// TestSplitThink 校验解析器失效时按标记把思考拆回正文。
func TestSplitThink(t *testing.T) {
	cases := []struct {
		name    string
		text    string
		think   string
		content string
	}{
		{
			name:    "模板回显加收尾标记",
			text:    "assistant\n先想一想这个问题\n再给出结论</think>正文在这里",
			think:   "先想一想这个问题\n再给出结论",
			content: "正文在这里",
		},
		{
			name:    "思考起始标记",
			text:    "thinking\n先分析一下问题\n然后作答<｜end▁of▁thinking｜>答案",
			think:   "先分析一下问题\n然后作答",
			content: "答案",
		},
		{
			name:    "思考块与全文收尾标记",
			text:    "thinking\n推理过程<｜end▁of▁thinking｜> 结论",
			think:   "推理过程",
			content: " 结论",
		},
		{
			name:    "正文里提到收尾标记不会被误判",
			text:    "模板里的 </think> 用来结束思考通道",
			content: "模板里的 </think> 用来结束思考通道",
		},
		{
			name:    "普通正文完全不动",
			text:    "月亮本身不发光，它是反射太阳光。",
			content: "月亮本身不发光，它是反射太阳光。",
		},
		{
			name:    "以英文单词开头的正文不被误判",
			text:    "assistant 这个词指的是助手",
			content: "assistant 这个词指的是助手",
		},
		{
			name:  "只有思考没有收尾",
			text:  "assistant\n一直在想却被打断",
			think: "一直在想却被打断",
		},
		{
			name:    "只有开头前缀时按正文处理",
			text:    "assistant",
			content: "assistant",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			think, content := splitThink(c.text)
			if think != c.think {
				t.Fatalf("think = %q, want %q", think, c.think)
			}
			if content != c.content {
				t.Fatalf("content = %q, want %q", content, c.content)
			}
		})
	}
}

// TestThinkStreamIncremental 校验增量到达（含标记被切断）时仍能正确分流。
func TestThinkStreamIncremental(t *testing.T) {
	var kinds []string
	var think, content strings.Builder
	s := runtimechat.NewThinkSplitter(func(kind, text string) {
		kinds = append(kinds, kind)
		if kind == "think" {
			think.WriteString(text)
		} else {
			content.WriteString(text)
		}
	})
	for _, piece := range []string{"assis", "tant\n先", "读一下上下文", "</thi", "nk>然后回答：", "好的"} {
		s.Write("content", piece)
	}
	s.Finish()
	if think.String() != "先读一下上下文" {
		t.Fatalf("think = %q", think.String())
	}
	if content.String() != "然后回答：好的" {
		t.Fatalf("content = %q", content.String())
	}
	for _, k := range kinds {
		if k != "think" && k != "content" {
			t.Fatalf("非法通道 %q", k)
		}
	}
}

// TestThinkStreamNativeThink 校验原生解析器已分流时不再干预。
func TestThinkStreamNativeThink(t *testing.T) {
	var think, content strings.Builder
	s := runtimechat.NewThinkSplitter(func(kind, text string) {
		if kind == "think" {
			think.WriteString(text)
			return
		}
		content.WriteString(text)
	})
	s.Write("think", "思考中")
	s.Write("content", "正文")
	s.Finish()
	if think.String() != "思考中" {
		t.Fatalf("think = %q", think.String())
	}
	if content.String() != "正文" {
		t.Fatalf("content = %q", content.String())
	}
}

// TestParseResultThinkFallback 校验响应体正文里的思考会被拆到 Reasoning。
func TestParseResultThinkFallback(t *testing.T) {
	raw := `{"text":"assistant\n想一想再答</think>收到","tokens":5}`
	reply, err := parseResult(raw, "", "")
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if reply.Reasoning != "想一想再答" {
		t.Fatalf("Reasoning = %q", reply.Reasoning)
	}
	if reply.Text != "收到" {
		t.Fatalf("Text = %q", reply.Text)
	}
	for _, marker := range []string{"</think>", "assistant"} {
		if strings.Contains(reply.Text, marker) {
			t.Fatalf("正文残留 %q: %q", marker, reply.Text)
		}
	}
}
