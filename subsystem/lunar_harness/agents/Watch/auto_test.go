package Watch

// auto_test.go 观影工具选片的纯逻辑用例：选片结果校验与随机窗口边界。
// 不涉及网络与模型。

import (
	"strings"
	"testing"

	"LunarSubsystem/LunarHarness/engine/bilibili"
	"LunarSubsystem/LunarHarness/engine/multimodal"
	"LunarSubsystem/LunarHarness/protocol/agentbase"
)

// TestWatchSearchKeyword 观影条件要能提炼出检索词：取第一分句并去掉指令性前缀。
func TestWatchSearchKeyword(t *testing.T) {
	cases := map[string]string{
		"找一段深海纪录片，看看深海生物或者海底景观的片段，想和爸爸一起看": "深海纪录片",
		"看看城市夜景": "城市夜景",
		"帮我找一个治愈的纪录片，随便看看": "治愈的纪录片",
		"随便看看": "",
		"":     "",
	}
	for instruction, want := range cases {
		if got := watchSearchKeyword(instruction); got != want {
			t.Fatalf("watchSearchKeyword(%q) = %q, want %q", instruction, got, want)
		}
	}
}

// selectionReply 构造一条只带选片工具调用的模型回复。
func selectionReply(name, args string) agentbase.Reply {
	return agentbase.Reply{
		ToolCalls: []agentbase.ToolCall{{
			ID:       "1",
			Type:     "function",
			Function: agentbase.ToolFunction{Name: name, Arguments: args},
		}},
	}
}

func testCandidates() []bilibili.VideoBrief {
	return []bilibili.VideoBrief{
		{Bvid: "BV1xx411c7mD", Title: "深海记录", Owner: "水下频道", Duration: 605, Desc: "一次深潜"},
		{Bvid: "BV1yy411c7mE", Title: "城市夜骑", Owner: "骑行日记", Duration: 240},
	}
}

// 选中的 BV 号必须落在候选里，理由不能为空。
func TestParseSelectionValidatesCandidate(t *testing.T) {
	cases := []struct {
		name    string
		reply   agentbase.Reply
		wantBv  string
		wantErr string
	}{
		{
			name:   "选中候选并给出理由",
			reply:  selectionReply(selectToolName, `{"bvid":"BV1yy411c7mE","reason":"今晚想跟着看看城市夜景"}`),
			wantBv: "BV1yy411c7mE",
		},
		{
			name:    "候选之外的 BV 号",
			reply:   selectionReply(selectToolName, `{"bvid":"BV1zz411c7mF","reason":"想看"}`),
			wantErr: "候选之外",
		},
		{
			name:    "没有 BV 号",
			reply:   selectionReply(selectToolName, `{"bvid":"","reason":"想看"}`),
			wantErr: "没有给出 BV 号",
		},
		{
			name:    "没有理由",
			reply:   selectionReply(selectToolName, `{"bvid":"BV1yy411c7mE","reason":"  "}`),
			wantErr: "没有给出理由",
		},
		{
			name:    "参数不是合法 JSON",
			reply:   selectionReply(selectToolName, `{bvid:}`),
			wantErr: "不是合法 JSON",
		},
		{
			name:    "模型没调用工具",
			reply:   agentbase.Reply{Text: "我想看那个深海的"},
			wantErr: "没有调用选片工具",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			chosen, reason, err := parseSelection(tc.reply, testCandidates())
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("应报错包含 %q，实际 err=%v", tc.wantErr, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("不应报错: %v", err)
			}
			if chosen.Bvid != tc.wantBv {
				t.Fatalf("选中视频应为 %s，实际 %s", tc.wantBv, chosen.Bvid)
			}
			if strings.TrimSpace(reason) == "" {
				t.Fatal("理由应原样返回")
			}
		})
	}
}

// 随机观看区间的边界用例见 agents/Vision 的 TestRandomWatchSegmentBounds：
// 切片规则属于视觉理解的观看管线，不由观影任务自行维护。

// 工具结果里的链接要带观看起点，句柄用的规范地址不能带参数。
func TestWatchedLinkCarriesStartTime(t *testing.T) {
	result := Result{
		Title:      "深海记录",
		Bvid:       "BV1xx411c7mD",
		Link:       videoLink("BV1xx411c7mD"),
		Segment:    multimodal.MediaSegment{Start: 72, End: 132},
		Impression: "水下很静",
	}
	if got, want := result.WatchedLink(), "https://www.bilibili.com/video/BV1xx411c7mD?t=72"; got != want {
		t.Fatalf("观看链接应为 %q，实际 %q", want, got)
	}
	text := result.Text()
	if !strings.Contains(text, "?t=72") {
		t.Fatalf("工具结果应带观看起点: %s", text)
	}
	if !strings.Contains(text, "BV1xx411c7mD") {
		t.Fatalf("工具结果应带 BV 号: %s", text)
	}

	// 起点为 0 时退回规范地址，避免 ?t=0 被播放器当成片段起点
	head := Result{Link: videoLink("BV1xx411c7mD"), Segment: multimodal.MediaSegment{Start: 0, End: 60}}
	if got, want := head.WatchedLink(), "https://www.bilibili.com/video/BV1xx411c7mD"; got != want {
		t.Fatalf("起点为 0 时应为规范地址，实际 %q", got)
	}
}
