package decision

import (
	"testing"

	"YaraFlow/internal/processor/types"
)

// 同一个工具 + 完全相同的参数：第 1 次执行，第 2 次提示，第 3 次硬停。
func TestToolLoopGuardEscalates(t *testing.T) {
	g := newToolLoopGuard()
	args := map[string]any{"query": "天气", "limit": 3}

	if v, n, _ := g.check("web_search", args); v != loopOK || n != 1 {
		t.Fatalf("首次调用应放行，got verdict=%v count=%d", v, n)
	}
	g.recordResult("web_search", args, "结果A")

	if v, n, cached := g.check("web_search", args); v != loopWarn || n != 2 || cached != "结果A" {
		t.Fatalf("第二次应告警并回放结果，got verdict=%v count=%d cached=%q", v, n, cached)
	}
	if v, n, _ := g.check("web_search", args); v != loopAbort || n != 3 {
		t.Fatalf("第三次应硬停，got verdict=%v count=%d", v, n)
	}
}

// 参数不同就是不同调用，不能误判成循环（模型换关键词探索是正常行为）。
func TestToolLoopGuardDifferentArgsNotLoop(t *testing.T) {
	g := newToolLoopGuard()
	g.check("web_search", map[string]any{"query": "a"})
	if v, _, _ := g.check("web_search", map[string]any{"query": "b"}); v != loopOK {
		t.Fatalf("参数不同应放行，got verdict=%v", v)
	}
	if v, _, _ := g.check("web_search", map[string]any{"query": "a"}); v != loopWarn {
		t.Fatalf("回到旧参数应告警，got verdict=%v", v)
	}
}

// 未知 kind 必须失败关闭（不回），而不是默认发一句。
func TestParseFinalActionUnknownActionIsNoReply(t *testing.T) {
	actions, _, _, _, replyNeeded, _ := parseFinalAction(`{"kind":"whatever","reason":"x"}`)
	if replyNeeded || len(actions) != 0 {
		t.Fatalf("未知 kind 应按 no_reply，got replyNeeded=%v actions=%v", replyNeeded, actions)
	}
}

// 强制收尾要尊重模型最后一次 no_reply；有待执行任务时才强制回复。
func TestFinishFCResultHonorsNoReply(t *testing.T) {
	dm := &DecisionMaker{}
	noReply := `{"kind":"no_reply","reason":"只是表情包"}`

	if got := dm.finishFCResult(noReply, "", false, false, nil, nil, "note"); got.Decision.ReplyNeeded {
		t.Fatalf("no_reply 应被尊重，got ReplyNeeded=true")
	}
	if got := dm.finishFCResult(noReply, "", true, false, nil, nil, "note"); !got.Decision.ReplyNeeded {
		t.Fatalf("有待执行任务时应强制回复，got ReplyNeeded=false")
	}
	// 循环耗尽且从未产出合法决策 → 失败关闭，不回。
	if got := dm.finishFCResult("", "随手写的一句话", false, false, nil, nil, "note"); got.Decision.ReplyNeeded {
		t.Fatalf("没有合法决策时应沉默，got ReplyNeeded=true")
	}
}

func TestReplyContextBufferDedupeAndCap(t *testing.T) {
	b := &types.ReplyContextBuffer{}
	entry := types.ReplyContextEntry{KeyPoints: "已经安排好"}

	if ok, _ := b.Append(entry); !ok {
		t.Fatal("首次注入应成功")
	}
	if ok, reason := b.Append(entry); ok || reason == "" {
		t.Fatal("重复内容应被拒绝并给出原因")
	}

	for i := 0; i < types.MaxReplyContextEntries*2; i++ {
		b.Append(types.ReplyContextEntry{KeyPoints: "第" + string(rune('A'+i)) + "条"})
	}
	if len(b.Entries) > types.MaxReplyContextEntries {
		t.Fatalf("条目数应不超过上限 %d，got %d", types.MaxReplyContextEntries, len(b.Entries))
	}
}
