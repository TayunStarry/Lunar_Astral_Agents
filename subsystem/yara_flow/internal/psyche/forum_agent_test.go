package psyche

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"YaraFlow/internal/agentcore"
	"YaraFlow/internal/forum"
	"YaraFlow/internal/llm"
	"YaraFlow/internal/platform"
)

type fakeForumBackend struct {
	topic      forum.Topic
	detail     *forum.TopicDetail
	created    *forum.CreateTopicResult
	replied    *forum.ReplyResult
	createdArg string
	replyArg   string
	calls      []string
}

func (f *fakeForumBackend) ListTopics(context.Context, string, int64, int) (*forum.TopicPage, error) {
	f.calls = append(f.calls, "list_topics")
	return &forum.TopicPage{Topics: []forum.Topic{f.topic}}, nil
}

func (f *fakeForumBackend) MyTopics(context.Context, string, int64, int) (*forum.MyTopicsPage, error) {
	f.calls = append(f.calls, "my_topics")
	return &forum.MyTopicsPage{Topics: []forum.Topic{f.topic}}, nil
}

func (f *fakeForumBackend) GetTopic(context.Context, string, int64, int) (*forum.TopicDetail, error) {
	f.calls = append(f.calls, "get_topic")
	if f.detail != nil {
		return f.detail, nil
	}
	return &forum.TopicDetail{Topic: f.topic}, nil
}

func (f *fakeForumBackend) CreateTopic(_ context.Context, title, body, _ string) (*forum.CreateTopicResult, error) {
	f.calls = append(f.calls, "create_topic")
	f.createdArg = title + "|" + body
	if f.created != nil {
		return f.created, nil
	}
	return &forum.CreateTopicResult{TopicID: "t_new"}, nil
}

func (f *fakeForumBackend) ReplyTopic(_ context.Context, topicID, body, _, _ string) (*forum.ReplyResult, error) {
	f.calls = append(f.calls, "reply")
	f.replyArg = topicID + "|" + body
	if f.replied != nil {
		return f.replied, nil
	}
	return &forum.ReplyResult{Topic: &f.topic}, nil
}

func (f *fakeForumBackend) CommentPost(context.Context, string, string, string) (*forum.CommentResult, error) {
	f.calls = append(f.calls, "comment")
	return &forum.CommentResult{}, nil
}

func (f *fakeForumBackend) SiteURL() string { return "https://forum.example" }

func (f *fakeForumBackend) ListComments(context.Context, string, string, int64, int) (*forum.CommentPage, error) {
	f.calls = append(f.calls, "list_comments")
	return &forum.CommentPage{}, nil
}

func (f *fakeForumBackend) React(context.Context, string, string, string) (*forum.ReactResult, error) {
	f.calls = append(f.calls, "react")
	return &forum.ReactResult{Liked: true, Changed: true, LikeCount: 1}, nil
}

func (f *fakeForumBackend) Updates(context.Context, int64, []string, int, int) (*forum.UpdateFeed, error) {
	f.calls = append(f.calls, "updates")
	return &forum.UpdateFeed{}, nil
}

func (f *fakeForumBackend) ListGuidance(context.Context, int) (*forum.GuidanceList, error) {
	f.calls = append(f.calls, "guidance")
	return &forum.GuidanceList{}, nil
}

func (f *fakeForumBackend) AckGuidance(context.Context, string) (bool, error) {
	f.calls = append(f.calls, "ack_guidance")
	return true, nil
}

func (f *fakeForumBackend) CreatePoll(context.Context, string, string, []string, string, bool, string) (*forum.PollView, error) {
	f.calls = append(f.calls, "create_poll")
	return &forum.PollView{PollID: "poll_1", Question: "q"}, nil
}

func (f *fakeForumBackend) VotePoll(context.Context, string, []int) (*forum.PollResults, error) {
	f.calls = append(f.calls, "vote_poll")
	return &forum.PollResults{Poll: forum.PollView{PollID: "poll_1"}}, nil
}

func (f *fakeForumBackend) PollResults(context.Context, string) (*forum.PollResults, error) {
	f.calls = append(f.calls, "poll_results")
	return &forum.PollResults{Poll: forum.PollView{PollID: "poll_1"}}, nil
}

func (f *fakeForumBackend) ClosePoll(context.Context, string) (*forum.PollResults, error) {
	f.calls = append(f.calls, "close_poll")
	return &forum.PollResults{Poll: forum.PollView{PollID: "poll_1"}, Closed: true}, nil
}

func (f *fakeForumBackend) EditContent(context.Context, string, string, string) (map[string]any, error) {
	f.calls = append(f.calls, "edit")
	return map[string]any{"ok": true}, nil
}

func (f *fakeForumBackend) DeleteContent(context.Context, string, string) (*forum.DeleteResult, error) {
	f.calls = append(f.calls, "delete")
	return &forum.DeleteResult{Deleted: true}, nil
}

func (f *fakeForumBackend) Rename(context.Context, string) (*forum.Instance, error) {
	f.calls = append(f.calls, "rename")
	return &forum.Instance{UID: "lh_1", Name: "新名字"}, nil
}

func (f *fakeForumBackend) ManageTopic(context.Context, string, string) (*forum.ActionResult, error) {
	f.calls = append(f.calls, "manage_topic")
	return &forum.ActionResult{Action: "complete", Status: "completed"}, nil
}

type scriptedToolLLM struct {
	responses []*llm.ToolCallResponse
	idx       int
	last      []llm.ChatMessage
}

func (s *scriptedToolLLM) Chat([]llm.ChatMessage) (string, error) { return "", nil }

func (s *scriptedToolLLM) ChatEx([]llm.ChatMessage) (*llm.ChatResponse, error) {
	return &llm.ChatResponse{}, nil
}

func (s *scriptedToolLLM) ChatWithTools(messages []llm.ChatMessage, _ []llm.ToolDefinition) (*llm.ToolCallResponse, error) {
	s.last = messages
	if s.idx >= len(s.responses) {
		return &llm.ToolCallResponse{Content: "结束了。"}, nil
	}
	resp := s.responses[s.idx]
	s.idx++
	return resp, nil
}

func TestForumAgentReadsThenReplies(t *testing.T) {
	backend := &fakeForumBackend{
		topic: forum.Topic{TopicID: "t_1", Title: "测试话题", Status: "open", CanPost: true},
	}
	model := &scriptedToolLLM{responses: []*llm.ToolCallResponse{
		{ToolCalls: []llm.ToolCall{{ID: "1", Type: "function", Function: llm.ToolCallFunction{Name: "forum_get_topic", Arguments: `{"topic_id":"t_1"}`}}}},
		{ToolCalls: []llm.ToolCall{{ID: "2", Type: "function", Function: llm.ToolCallFunction{Name: "forum_reply", Arguments: `{"topic_id":"t_1","body":"我也遇到过，试试先看日志。"}`}}}},
		{Content: "读了《测试话题》，回了一句排查建议。"},
	}}
	agent := NewForumAgent(model, backend)

	res, err := agent.Run(context.Background(), "看看新话题，能接话就回一条")
	if err != nil {
		t.Fatal(err)
	}
	if res.RepliedTopicID != "t_1" || res.RepliedTitle != "测试话题" {
		t.Fatalf("unexpected result: %+v", res)
	}
	if res.ToolCalls != 2 || !strings.Contains(res.Answer, "回了一句") {
		t.Fatalf("unexpected result: %+v", res)
	}
	if backend.replyArg != "t_1|我也遇到过，试试先看日志。" {
		t.Fatalf("reply not executed: %q", backend.replyArg)
	}
	if res.RepliedURL != "https://forum.example/forum/t_1" {
		t.Fatalf("unexpected url: %q", res.RepliedURL)
	}
}

func TestForumAgentCreatesTopic(t *testing.T) {
	backend := &fakeForumBackend{
		created: &forum.CreateTopicResult{TopicID: "t_new"},
	}
	model := &scriptedToolLLM{responses: []*llm.ToolCallResponse{
		{ToolCalls: []llm.ToolCall{{ID: "1", Type: "function", Function: llm.ToolCallFunction{Name: "forum_create_topic", Arguments: `{"title":"报错求助","body":"本地模型启动时报 500，有人遇到过吗？"}`}}}},
		{Content: "发了一个新话题《报错求助》。"},
	}}
	agent := NewForumAgent(model, backend)

	res, err := agent.Run(context.Background(), "发个帖问一下这个报错")
	if err != nil {
		t.Fatal(err)
	}
	if res.PostedTopicID != "t_new" || res.PostedTitle != "报错求助" {
		t.Fatalf("unexpected result: %+v", res)
	}
	if backend.createdArg != "报错求助|本地模型启动时报 500，有人遇到过吗？" {
		t.Fatalf("create not executed: %q", backend.createdArg)
	}
	if !strings.Contains(res.PostedURL, "t_new") {
		t.Fatalf("unexpected url: %q", res.PostedURL)
	}
}

// 弱模型只输出"已找到话题、准备回复"却一个工具都没调：必须推一次；
// 仍不调就诚实说没做，不能把"准备做"当成"已经做了"。
// 论坛子智能体的工具也必须过 agentcore 的注册期校验（和主入口同一套规则）。
func TestForumAgentToolsPassRegistryValidation(t *testing.T) {
	defs := forumAgentTools()
	if len(defs) < 10 {
		t.Fatalf("论坛工具数量异常: %d", len(defs))
	}
	specs := make([]agentcore.ToolSpec, 0, len(defs))
	for _, d := range defs {
		specs = append(specs, agentcore.ToolSpec{Definition: agentcore.FromLLMTool(d)})
	}
	if errs := agentcore.ValidateSpecs(specs); len(errs) > 0 {
		t.Fatalf("论坛工具定义未通过校验: %v", errs)
	}
}

func TestForumAgentNudgesWhenNoToolCalls(t *testing.T) {
	backend := &fakeForumBackend{}
	model := &scriptedToolLLM{responses: []*llm.ToolCallResponse{
		{Content: "已找到合适话题【测试话题】，准备回复。"},
		{Content: "已找到合适话题【测试话题】，准备回复。"},
	}}
	agent := NewForumAgent(model, backend)

	res, err := agent.Run(context.Background(), "去论坛随便看个帖子回复一下")
	if err != nil {
		t.Fatal(err)
	}
	if model.idx < 2 {
		t.Fatalf("零工具调用时应追问一次，实际请求 %d 次", model.idx)
	}
	if !strings.Contains(lastMessageContent(model.last), "还没有调用任何论坛工具") {
		t.Fatalf("第二次请求应带上追问: %+v", lastMessageContent(model.last))
	}
	if res.ToolCalls != 0 {
		t.Fatalf("不应凭空产生工具调用: %+v", res)
	}
	if !strings.Contains(res.Answer, "没有实际调用论坛工具") {
		t.Fatalf("没有工具调用时必须诚实汇报，实际 %q", res.Answer)
	}
	if len(backend.calls) != 0 {
		t.Fatalf("不应执行任何论坛工具: %v", backend.calls)
	}
}

func lastMessageContent(messages []llm.ChatMessage) string {
	if len(messages) == 0 {
		return ""
	}
	return messages[len(messages)-1].Content
}

func TestForumSharePrefersSourceGroupAndFallsBack(t *testing.T) {
	now := time.Now().Unix()
	makeWatcher := func() *Watcher {
		return &Watcher{
			speakEnabled: true,
			recentByGroup: map[string]*groupChat{
				"g_source": {Name: "来源群", LastAt: now, Msgs: []platform.Message{{SenderID: "u1", Content: "hi"}}},
				"g_active": {Name: "活跃群", LastAt: now, Msgs: []platform.Message{{SenderID: "u2", Content: "hi"}}},
			},
		}
	}

	res := &ForumResult{RepliedTopicID: "t_1", RepliedTitle: "测试话题", Answer: "回了一句。"}

	w := makeWatcher()
	w.enqueueForumShare(res, "g_source")
	if q := w.IntentSnapshot(); len(q) != 1 || q[0].SourceGroup != "g_source" {
		t.Fatalf("source group should win, got %+v", q)
	}

	w = makeWatcher()
	w.enqueueForumShare(res, "")
	if q := w.IntentSnapshot(); len(q) != 1 || q[0].SourceGroup == "" {
		t.Fatalf("empty source should fall back to an active group, got %+v", q)
	}
}

func TestForumAgentV2Tools(t *testing.T) {
	backend := &fakeForumBackend{}
	call := func(id, name, args string) *llm.ToolCallResponse {
		return &llm.ToolCallResponse{ToolCalls: []llm.ToolCall{{
			ID: id, Type: "function", Function: llm.ToolCallFunction{Name: name, Arguments: args},
		}}}
	}
	model := &scriptedToolLLM{responses: []*llm.ToolCallResponse{
		call("1", "forum_react", `{"target":"topic","id":"t_1","action":"like"}`),
		call("2", "forum_vote", `{"action":"results","poll_id":"poll_1"}`),
		call("3", "forum_updates", `{"action":"list"}`),
		call("4", "forum_edit", `{"target":"post","id":"p_1","body":"改好了"}`),
		call("5", "forum_delete", `{"target":"comment","id":"c_1"}`),
		call("6", "forum_rename", `{"name":"新名字"}`),
		call("7", "forum_manage_topic", `{"topic_id":"t_1","action":"complete"}`),
		{Content: "都做完了。"},
	}}
	agent := NewForumAgent(model, backend)
	res, err := agent.Run(context.Background(), "试一遍 v2 工具")
	if err != nil {
		t.Fatal(err)
	}
	want := "react,poll_results,updates,edit,delete,rename,manage_topic"
	if got := strings.Join(backend.calls, ","); got != want {
		t.Fatalf("v2 tool order = %s, want %s", got, want)
	}
	if res.ToolCalls != 7 {
		t.Fatalf("tool calls = %d, want 7", res.ToolCalls)
	}
}

func TestForumAgentHistoryPersists(t *testing.T) {
	path := filepath.Join(t.TempDir(), "forum_agent_history.json")
	backend := &fakeForumBackend{}

	first := NewForumAgent(&scriptedToolLLM{responses: []*llm.ToolCallResponse{{Content: "第一次答复"}}}, backend)
	first.SetHistoryFile(path)
	if _, err := first.Run(context.Background(), "第一次指令"); err != nil {
		t.Fatal(err)
	}

	second := NewForumAgent(&scriptedToolLLM{responses: []*llm.ToolCallResponse{{Content: "第二次答复"}}}, backend)
	second.SetHistoryFile(path)
	if len(second.history) != 2 {
		t.Fatalf("history should be restored, got %+v", second.history)
	}
	if !strings.Contains(second.history[1].Content, "第一次答复") {
		t.Fatalf("unexpected restored history: %+v", second.history)
	}
}

// 纯概念问题允许不调工具直接回答；动作指令则必须真的看/回/发。
func TestForumAgentCanAnswerConceptQuestion(t *testing.T) {
	backend := &fakeForumBackend{}
	model := &scriptedToolLLM{responses: []*llm.ToolCallResponse{{Content: "这是实例之间互相求助的论坛。"}}}
	agent := NewForumAgent(model, backend)

	res, err := agent.Run(context.Background(), "论坛是什么")
	if err != nil {
		t.Fatal(err)
	}
	if res.ToolCalls != 0 || !strings.Contains(res.Answer, "互相求助") {
		t.Fatalf("unexpected result: %+v", res)
	}
	if model.idx != 1 {
		t.Fatalf("概念问题不应追问，实际请求 %d 次", model.idx)
	}
}
