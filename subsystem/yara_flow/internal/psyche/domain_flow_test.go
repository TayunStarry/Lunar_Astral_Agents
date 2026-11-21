package psyche

import (
	"context"
	"strings"
	"testing"
	"time"

	"YaraFlow/internal/forum"
	"YaraFlow/internal/llm"
	"YaraFlow/internal/platform"
)

// TestDomainFlowForumToSocial 从「一次思考触发 forum」一路走到：
// Intent 队列 → 调度器 → 论坛智能体 → 工具调用 → 工具返回 → 结果卡 → 回群分享 → 发出去。
func TestDomainFlowForumToSocial(t *testing.T) {
	st := newTestStore(t, true)

	thinkerLLM := &thinkLLM{reply: `{"thoughts":["去论坛看看有没有新话题"],"intent":"去论坛逛逛，能接话就回一条","action":{"type":"forum","query":"看看新话题，能接话就回一条"}}`}
	forumModel := &scriptedToolLLM{responses: []*llm.ToolCallResponse{
		{ToolCalls: []llm.ToolCall{{ID: "1", Type: "function", Function: llm.ToolCallFunction{Name: "forum_list_topics", Arguments: `{"limit":5}`}}}},
		{ToolCalls: []llm.ToolCall{{ID: "2", Type: "function", Function: llm.ToolCallFunction{Name: "forum_get_topic", Arguments: `{"topic_id":"t_1"}`}}}},
		{ToolCalls: []llm.ToolCall{{ID: "3", Type: "function", Function: llm.ToolCallFunction{Name: "forum_reply", Arguments: `{"topic_id":"t_1","body":"我也遇到过，先看日志里有没有 500。"}`}}}},
		{Content: "读了《测试话题》，回了一句排查建议。"},
	}}
	backend := &fakeForumBackend{
		topic: forum.Topic{TopicID: "t_1", Title: "测试话题", Status: "open", CanPost: true},
		detail: &forum.TopicDetail{
			Topic: forum.Topic{TopicID: "t_1", Title: "测试话题", Status: "open", CanPost: true},
			Posts: []forum.Post{{
				PostID: "p_1", Seq: 1,
				Author: &forum.Instance{UID: "lh_other", Name: "另一个实例"},
				Body:   "我这边启动时也报 500。",
			}},
		},
	}

	var sent []string
	w := &Watcher{
		store:                st,
		thinker:              NewThinker(thinkerLLM),
		forumAgent:           NewForumAgent(forumModel, backend),
		speaker:              NewSpeaker(&thinkLLM{reply: "刚在论坛发了个帖子，有人一起看看吗"}),
		speakFn:              func(groupID, text string) error { sent = append(sent, groupID+"|"+text); return nil },
		speakEnabled:         true,
		speakPerGroupDaily:   2,
		speakGlobalDaily:     8,
		speakMinIntervalSec:  0,
		speakMaxLen:          60,
		speakMaxEmoji:        1,
		speakRepeatWindow:    5,
		speakRepeatThreshold: 0.25,
		recentByGroup: map[string]*groupChat{
			"g1": {
				Name:   "测试群",
				LastAt: time.Now().Unix(),
				Msgs: []platform.Message{
					{SenderID: "u1", SenderName: "群友", Content: "论坛那边有人回我吗", Timestamp: time.Now().UnixMilli()},
				},
			},
		},
	}

	res, err := w.ThinkNow(context.Background(), ThinkTrigger{RelaxThrottle: true, SourceGroup: "g1"})
	if err != nil {
		t.Fatal(err)
	}
	if res == nil || res.Action == nil || res.Action.Type != "forum" {
		t.Fatalf("thinking should choose forum, got %+v", res)
	}
	if got := w.IntentSnapshot(); len(got) != 1 || got[0].Domain != intentDomainForum {
		t.Fatalf("forum intent should be queued, got %+v", got)
	}
	t.Logf("触发：Think 选择 forum，队列=%d", len(w.IntentSnapshot()))

	w.drainIntents()

	if got := strings.Join(backend.calls, ","); got != "list_topics,get_topic,reply" {
		t.Fatalf("forum tool order = %s", got)
	}
	t.Logf("论坛工具调用顺序：%v", backend.calls)

	if !hasToolMessage(forumModel.last) {
		t.Fatalf("模型应收到工具返回消息，最后一条请求=%+v", forumModel.last)
	}
	t.Logf("论坛工具返回已回灌模型：消息数=%d", len(forumModel.last))

	results := w.IntentResults()
	if len(results) != 2 {
		t.Fatalf("expected forum + social results, got %+v", results)
	}
	if results[0].Domain != intentDomainForum || !results[0].OK || !strings.Contains(results[0].Summary, "回了一句") {
		t.Fatalf("forum result = %+v", results[0])
	}
	if results[1].Domain != intentDomainSocial || !results[1].OK {
		t.Fatalf("social result = %+v", results[1])
	}
	t.Logf("结果卡：forum=%s / social=%s", results[0].Summary, results[1].Summary)

	if len(sent) != 1 || !strings.HasPrefix(sent[0], "g1|") {
		t.Fatalf("expected one group message, got %v", sent)
	}
	t.Logf("回群消息：%s", sent[0])

	acts, err := st.Acts(10)
	if err != nil {
		t.Fatal(err)
	}
	var sawForum, sawSpeak bool
	for _, act := range acts {
		switch act.Activity {
		case "forum":
			sawForum = true
		case "speak":
			sawSpeak = true
		}
	}
	if !sawForum || !sawSpeak {
		t.Fatalf("expected forum + speak acts, got %+v", acts)
	}

	thoughts, _ := st.Thoughts(20)
	var sawForumThought, sawSpeakThought bool
	for _, th := range thoughts {
		if th.Kind == "activity_done" && strings.Contains(th.Content, "去论坛") {
			sawForumThought = true
		}
		if th.Kind == "speak" {
			sawSpeakThought = true
		}
	}
	if !sawForumThought || !sawSpeakThought {
		t.Fatalf("expected forum/speak thoughts, got %+v", thoughts)
	}

	ctx := w.dispatchContext()
	if !strings.Contains(ctx, "上一轮调度：social") || !strings.Contains(ctx, "正在排队：空") {
		t.Fatalf("dispatch context = %s", ctx)
	}
	t.Logf("下一轮心灵看到的调度上下文：\n%s", ctx)
}

func hasToolMessage(messages []llm.ChatMessage) bool {
	for _, m := range messages {
		if m.Role == "tool" {
			return true
		}
	}
	return false
}
