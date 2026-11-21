package psyche

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"YaraFlow/internal/config"
)

func TestNoticeToEventReply(t *testing.T) {
	st := newTestStore(t, true)
	w := &Watcher{store: st, client: NewBiliClient(1)}
	item := json.RawMessage(`{
		"type":"reply","business_id":1,"title":"一个视频",
		"root_id":444,"source_id":555,"target_id":333,
		"source_content":"对方的回复","target_reply_content":"我原来的评论"
	}`)
	n := biliMsgfeedNotice{ID: 101, Item: item}
	n.User.Mid = 7
	n.User.Uname = "小明"
	n.ReplyTime = 1700000000

	ev, ok := w.noticeToEvent("reply", &n)
	if !ok {
		t.Fatal("应解析出回复事件")
	}
	if ev.Kind != "reply" || ev.SourceID != 101 || ev.ActorName != "小明" {
		t.Fatalf("基础字段不对: %+v", ev)
	}
	if ev.Content != "对方的回复" {
		t.Fatalf("回复内容不对: %+v", ev)
	}
	if ev.MyComment != "我原来的评论" {
		t.Fatalf("我的原评论不对: %+v", ev)
	}
	if ev.Rpid != 555 || ev.RootRpid != 444 {
		t.Fatalf("评论 id 不对: %+v", ev)
	}
	if ev.VideoTitle != "一个视频" {
		t.Fatalf("标题不对: %+v", ev)
	}
}

func TestNoticeToEventAtFromJSONString(t *testing.T) {
	st := newTestStore(t, true)
	w := &Watcher{store: st, client: NewBiliClient(1)}
	inner := `{\"business_id\":0,\"title\":\"标题\",\"source_content\":\"@你 快看这个\"}`
	n := biliMsgfeedNotice{ID: 202, Item: json.RawMessage(`"` + inner + `"`)}
	n.User.Uname = "小红"
	n.AtTime = 1700000100

	ev, ok := w.noticeToEvent("at", &n)
	if !ok {
		t.Fatal("应解析出 @ 事件")
	}
	if ev.Kind != "at" || ev.Content != "@你 快看这个" || ev.VideoTitle != "标题" {
		t.Fatalf("解析结果不对: %+v", ev)
	}
}

func TestBiliEventStoreDedup(t *testing.T) {
	st := newTestStore(t, true)
	ev := BiliEvent{Kind: "at", SourceID: 303, ActorName: "某人", Content: "hi", EventTime: time.Now().Unix()}
	added, err := st.AddBiliEvent(ev)
	if err != nil || !added {
		t.Fatalf("首次入队应成功: %v %v", added, err)
	}
	added, err = st.AddBiliEvent(ev)
	if err != nil || added {
		t.Fatalf("同一条通知不该重复入队: %v %v", added, err)
	}
	list, _ := st.RecentBiliEvents(5)
	if len(list) != 1 || list[0].Status != "new" {
		t.Fatalf("列表不对: %+v", list)
	}
	if err := st.SetBiliEventStatus(list[0].ID, "seen"); err != nil {
		t.Fatal(err)
	}
	if list, _ := st.RecentBiliEvents(5); len(list) != 1 || list[0].Status != "seen" {
		t.Fatalf("seen 之后仍在列表里: %+v", list)
	}
}

func TestBiliPollIntervalStaysInRange(t *testing.T) {
	w := &Watcher{biliPollMinSec: 600, biliPollMaxSec: 3600}
	seen := map[int]bool{}
	for i := 0; i < 200; i++ {
		n := w.biliPollInterval()
		if n < 600 || n > 3600 {
			t.Fatalf("随机轮询超出范围: %d", n)
		}
		seen[n] = true
	}
	if len(seen) < 10 {
		t.Fatalf("轮询间隔应随机变化，got %d 种", len(seen))
	}
}

func TestWatchSummaryFromAct(t *testing.T) {
	act := &Act{Result: `{"video":{"title":"T"},"summary":{"summary":"讲的是猫学会开门","key_points":["先跳上把手","再压下去"],"feeling":"好笑"}}`}
	got := watchSummaryFromAct(act)
	for _, want := range []string{"猫学会开门", "先跳上把手", "好笑"} {
		if !strings.Contains(got, want) {
			t.Fatalf("观看摘要应包含 %q，got %q", want, got)
		}
	}
}

func TestResolveBiliMentionsAmbiguousRelation(t *testing.T) {
	w := &Watcher{biliMentionWhitelist: []config.PsycheBiliMentionTarget{
		{Mid: "1", Name: "月华", Relation: "姐姐"},
		{Mid: "2", Name: "星月", Relation: "姐姐"},
	}}
	if _, err := w.resolveBiliMentions([]string{"姐姐"}); err == nil {
		t.Fatal("关系重名时应要求写名字")
	}
	if got, err := w.resolveBiliMentions([]string{"月华"}); err != nil || len(got) != 1 {
		t.Fatalf("写名字应能唯一匹配: %+v %v", got, err)
	}
}

func TestResolveBiliMentionsIgnoresDecorations(t *testing.T) {
	w := &Watcher{biliMentionWhitelist: []config.PsycheBiliMentionTarget{
		{Mid: "1001", Name: "-月白清风-", Relation: "哥哥"},
		{Mid: "1002", Name: "钛宇-星光阁", Relation: "月华的哥哥"},
	}}
	got, err := w.resolveBiliMentions([]string{"月白清风", "@钛宇星光阁"})
	if err != nil || len(got) != 2 {
		t.Fatalf("模型省略昵称里的装饰符号也应能解析: %+v %v", got, err)
	}
	if got[0].Mid != "1001" || got[1].Mid != "1002" {
		t.Fatalf("解析出的 uid 不对: %+v", got)
	}
}

func TestPrepareBiliMessagePreservesPositionAndMapsUids(t *testing.T) {
	mentions := []config.PsycheBiliMentionTarget{
		{Mid: "1001", Name: "-月白清风-", Relation: "哥哥"},
		{Mid: "1002", Name: "钛宇-星光阁", Relation: "月华的哥哥"},
	}
	text, at := prepareBiliMessage("开头 @月白清风 中间 @哥哥 结尾 @钛宇星光阁", mentions)
	if !strings.HasPrefix(text, "开头 ") {
		t.Fatalf("@ 不应被挪到开头: %q", text)
	}
	if !strings.Contains(text, "@-月白清风-") || !strings.Contains(text, "@钛宇-星光阁") {
		t.Fatalf("正文里的 @ 应换成白名单正式昵称: %q", text)
	}
	if at["-月白清风-"] != 1001 || at["钛宇-星光阁"] != 1002 {
		t.Fatalf("at_name_to_mid 映射不对: %+v", at)
	}
	if len(at) != 2 {
		t.Fatalf("只应包含正文里真正 @ 的人: %+v", at)
	}

	// 模型只给了 at、正文没写 @ 时，补在末尾，但不会挪到开头。
	text2, at2 := prepareBiliMessage("只说感受", mentions[:1])
	if !strings.HasPrefix(text2, "只说感受") || !strings.HasSuffix(strings.TrimSpace(text2), "@-月白清风-") {
		t.Fatalf("缺失的 @ 应补在末尾: %q", text2)
	}
	if at2["-月白清风-"] != 1001 {
		t.Fatalf("补上的 @ 也要带 uid: %+v", at2)
	}
}

func TestFormatBiliThreadChronological(t *testing.T) {
	mk := func(rpid, ctime, mid int64, name, text string) biliReplyNode {
		var n biliReplyNode
		n.Rpid, n.CTime = rpid, ctime
		n.Member.Mid, n.Member.Uname = mid, name
		n.Content.Message = text
		return n
	}
	nodes := []biliReplyNode{
		mk(3, 300, 7, "我", "第三句"),
		mk(1, 100, 7, "我", "第一句"),
		mk(2, 200, 9, "小明", "第二句"),
	}
	got := formatBiliThread(nodes, 7)
	lines := strings.Split(got, "\n")
	if len(lines) != 3 {
		t.Fatalf("应有 3 行，got %q", got)
	}
	if !strings.Contains(lines[0], "第一句") || !strings.Contains(lines[2], "第三句") {
		t.Fatalf("必须按时间正序: %q", got)
	}
	if !strings.Contains(lines[0], "（我）") {
		t.Fatalf("自己发的应标记（我）: %q", got)
	}
	if !strings.Contains(lines[1], "小明") || strings.Contains(lines[1], "（我）") {
		t.Fatalf("别人不应标（我）: %q", got)
	}
}

func TestResolveBiliMentions(t *testing.T) {
	w := &Watcher{biliMentionWhitelist: []config.PsycheBiliMentionTarget{
		{Mid: "1001", Name: "月白清风", Relation: "哥哥"},
		{Mid: "1002", Name: "月华", Relation: "姐姐"},
	}}
	got, err := w.resolveBiliMentions([]string{"月华", "哥哥"})
	if err != nil || len(got) != 2 {
		t.Fatalf("昵称/关系都应能解析: %+v %v", got, err)
	}
	if got[0].Mid != "1002" || got[1].Mid != "1001" {
		t.Fatalf("解析出的 uid 不对: %+v", got)
	}
	if _, err := w.resolveBiliMentions([]string{"陌生人"}); err == nil {
		t.Fatal("名单外的人应该拒绝")
	}
}

func TestBiliResponderSeesPersonaThreadAndMentions(t *testing.T) {
	old := config.AppConfig.Personality.BaseIdentity
	config.AppConfig.Personality.BaseIdentity = "你是语瞳，喜欢草莓蛋糕。"
	defer func() { config.AppConfig.Personality.BaseIdentity = old }()

	f := &thinkLLM{reply: `{"reply":"原来你们是这么聊的，我也想看看","at":["小明"]}`}
	r := NewBiliResponder(f)
	ev := BiliEvent{
		ID: 5, Kind: "reply", ActorMid: 1001, ActorName: "小红",
		BVID: "BV1xx411c7mD", VideoTitle: "视频", Content: "我也这么觉得",
		MyComment:  "这个有意思",
		ThreadText: "小明：这个视频讲得不错\n小红：我也这么觉得",
		EventTime:  time.Now().Unix(),
	}
	reply, at, _, err := r.Reply(context.Background(), ev, "视频简介",
		SelfCard{Tastes: []string{"草莓蛋糕"}},
		[]config.PsycheBiliMentionTarget{{Mid: "1001", Name: "小红", Relation: "朋友"}, {Mid: "1002", Name: "小明", Relation: "朋友"}})
	if err != nil {
		t.Fatal(err)
	}
	if reply == "" || len(at) != 1 || at[0] != "小明" {
		t.Fatalf("回复/at 解析不对: %q %+v", reply, at)
	}
	if len(f.last) == 0 {
		t.Fatal("应调用模型")
	}
	sys := f.last[0].Content
	for _, want := range []string{"草莓蛋糕", "小明：这个视频讲得不错", "小红：我也这么觉得", "小红（朋友）", "小明（朋友）", "视频简介", "你原来写的是"} {
		if !strings.Contains(sys, want) {
			t.Fatalf("回复提示词缺 %q：\n%s", want, sys)
		}
	}
}

func TestHandleNewBiliEventsMarksSeenWhenNoReply(t *testing.T) {
	st := newTestStore(t, true)
	f := &thinkLLM{reply: `{"reply":""}`}
	client := NewBiliClient(1)
	client.SetAccount(config.PsycheBilibiliAccountConfig{SESSData: "test"})
	w := &Watcher{
		store: st, client: client,
		biliResponder:     NewBiliResponder(f),
		biliSocialEnabled: true,
	}
	ev := BiliEvent{Kind: "at", SourceID: 1, AID: 100, ActorName: "小明",
		VideoTitle: "视频", Content: "@你 看看这个", EventTime: time.Now().Unix()}
	if _, err := st.AddBiliEvent(ev); err != nil {
		t.Fatal(err)
	}
	w.handleNewBiliEvents()
	list, _ := st.BiliEvents("new", 5)
	if len(list) != 0 {
		t.Fatalf("不想回时事件应标成 seen: %+v", list)
	}
}

func TestCommentAfterWatchCombinesSummaryAndComment(t *testing.T) {
	st := newTestStore(t, true)
	w := &Watcher{
		store: st, client: NewBiliClient(1),
		biliRequireApproval: true,
	}
	info := VideoInfo{AID: 100, BVID: "BV1xx411c7mD", Title: "一个视频"}
	sum := Summary{Summary: "讲的是本地部署", Feeling: "门槛比想象中低",
		Comment: "这句话说到我心里了，也想试试"}
	w.commentAfterWatch(info, sum, sum.Feeling)

	thoughts, _ := st.Thoughts(10)
	if len(thoughts) == 0 || !strings.Contains(thoughts[0].Content, "《一个视频》看完了") {
		t.Fatalf("总结应包含看完了和感受: %+v", thoughts)
	}
	if !strings.Contains(thoughts[0].Content, "等你点头") || !strings.Contains(thoughts[0].Content, "这句话说到我心里了") {
		t.Fatalf("总结应带上评论草稿: %+v", thoughts)
	}
	if strings.Contains(thoughts[0].Content, "。；") {
		t.Fatalf("感受以句号收尾时不该再出现。；: %q", thoughts[0].Content)
	}
	ops, _ := st.PendingOps("pending", 10)
	if len(ops) != 1 || ops[0].Op != "bilibili_comment" {
		t.Fatalf("评论应进入待确认: %+v", ops)
	}
}

func TestShouldLearnFromBiliEvent(t *testing.T) {
	whitelist := []config.PsycheBiliMentionTarget{
		{Mid: "670984985", Name: "-月白清风-", Relation: "哥哥"},
	}
	w := &Watcher{
		learnNotes:           true,
		biliMentionWhitelist: whitelist,
	}
	cases := []struct {
		name  string
		ev    BiliEvent
		want  bool
		learn bool
	}{
		{"白名单成员明确要求学习", BiliEvent{BVID: "BV1xx", ActorMid: 670984985, Content: "帮我学习一下这期"}, true, true},
		{"白名单成员只闲聊", BiliEvent{BVID: "BV1xx", ActorMid: 670984985, Content: "哈哈这个好看"}, false, true},
		{"陌生人的学习要求", BiliEvent{BVID: "BV1xx", ActorMid: 123456, Content: "总结一下这个视频"}, false, true},
		{"按昵称匹配整理笔记", BiliEvent{BVID: "BV1xx", ActorMid: 0, ActorName: "月白清风", Content: "整理成笔记"}, true, true},
		{"没有视频", BiliEvent{ActorMid: 670984985, Content: "学习一下"}, false, true},
		{"总开关关着", BiliEvent{BVID: "BV1xx", ActorMid: 670984985, Content: "学习一下"}, false, false},
	}
	for _, c := range cases {
		w.learnNotes = c.learn
		if got := w.shouldLearnFromBiliEvent(&c.ev); got != c.want {
			t.Fatalf("%s: shouldLearnFromBiliEvent = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestBiliLearnRequestRejectsEmptyWhitelist(t *testing.T) {
	w := &Watcher{learnNotes: true}
	if w.shouldLearnFromBiliEvent(&BiliEvent{BVID: "BV1xx", ActorMid: 670984985, Content: "学习一下"}) {
		t.Fatal("白名单没配时不能被评论区触发深度看片")
	}
}

func TestBiliLearnRequestSkipsWhenNoteAlreadyExists(t *testing.T) {
	st := newTestStore(t, true)
	if _, err := st.InsertAct(Act{
		Activity: "bilibili", Target: "BV1xx", Title: "已经学过",
		OK:     true,
		Result: `{"video":{"title":"已经学过"},"summary":{"summary":"学过"},"note_path":"life/notes/视频笔记/已经学过.md"}`,
	}); err != nil {
		t.Fatal(err)
	}
	w := &Watcher{
		store:                st,
		learnNotes:           true,
		biliMentionWhitelist: []config.PsycheBiliMentionTarget{{Mid: "670984985", Name: "月白清风"}},
	}
	if w.shouldLearnFromBiliEvent(&BiliEvent{BVID: "BV1xx", ActorMid: 670984985, Content: "再学习一下"}) {
		t.Fatal("已经有学习笔记时不该重复深度看片/重写文件")
	}
}

func TestJoinThought(t *testing.T) {
	if got := joinThought("看完了，挺喜欢。", "并发了个评论。"); got != "看完了，挺喜欢。并发了个评论。" {
		t.Fatalf("句号收尾应直接接上，got %q", got)
	}
	if got := joinThought("看完了，挺喜欢", "并发了个评论。"); got != "看完了，挺喜欢；并发了个评论。" {
		t.Fatalf("没有标点时应补分号，got %q", got)
	}
	if got := joinThought("看完了…", "这次没评论。"); got != "看完了…这次没评论。" {
		t.Fatalf("省略号收尾应直接接上，got %q", got)
	}
}

func TestVideoSummaryPromptIncludesPersonaAndWhitelist(t *testing.T) {
	old := config.AppConfig.Personality.BaseIdentity
	config.AppConfig.Personality.BaseIdentity = "你是语瞳，喜欢草莓蛋糕。"
	defer func() { config.AppConfig.Personality.BaseIdentity = old }()

	f := &thinkLLM{reply: `{"summary":"讲的是本地部署","feeling":"门槛比想象中低","comment":"这个我也想去试试","at":["小明"]}`}
	s := NewSummarizer(f)
	sum, _, err := s.Summarize(context.Background(),
		&VideoInfo{Title: "一个视频"}, nil, nil, "",
		SelfCard{Tastes: []string{"草莓蛋糕"}},
		[]config.PsycheBiliMentionTarget{{Mid: "123", Name: "小明", Relation: "朋友"}},
		true)
	if err != nil {
		t.Fatal(err)
	}
	if sum.Comment != "这个我也想去试试" || len(sum.At) != 1 || sum.At[0] != "小明" {
		t.Fatalf("看片模型应同时给出评论和 @: %+v", sum)
	}
	if len(f.last) == 0 {
		t.Fatal("应调用模型")
	}
	sys := f.last[0].Content
	if !strings.Contains(sys, "草莓蛋糕") {
		t.Fatalf("看片提示词应带上人设: %q", sys)
	}
	if !strings.Contains(sys, "小明（朋友）") {
		t.Fatalf("看片提示词应列出可 @ 的白名单: %q", sys)
	}
}

func TestCommentAfterWatchRandomMentionFallback(t *testing.T) {
	st := newTestStore(t, true)
	w := &Watcher{
		store: st, client: NewBiliClient(1),
		biliRequireApproval: true,
		biliMentionWhitelist: []config.PsycheBiliMentionTarget{
			{Mid: "670984985", Name: "-月白清风-", Relation: "哥哥"},
		},
	}
	w.commentAfterWatch(VideoInfo{AID: 100, Title: "视频"},
		Summary{Comment: "只说感受，没写 @", Feeling: "还行"}, "还行")

	ops, _ := st.PendingOps("pending", 10)
	if len(ops) != 1 {
		t.Fatalf("评论应进入待确认: %+v", ops)
	}
	var p biliCommentApproval
	if err := json.Unmarshal([]byte(ops[0].Payload), &p); err != nil {
		t.Fatal(err)
	}
	if len(p.Mentions) != 1 || p.Mentions[0] != "670984985" {
		t.Fatalf("没写 @ 时应随机补白名单里的人: %+v", p)
	}
	if !strings.Contains(p.Content, "@-月白清风-") {
		t.Fatalf("补上的 @ 应写进正文: %q", p.Content)
	}
	if p.AtNameToMid["-月白清风-"] != 670984985 {
		t.Fatalf("应带上 @ 通知参数: %+v", p.AtNameToMid)
	}
}

func TestCommentMentionsRandomFallback(t *testing.T) {
	w := &Watcher{biliMentionWhitelist: []config.PsycheBiliMentionTarget{
		{Mid: "1", Name: "甲"},
		{Mid: "2", Name: "乙"},
	}}
	for i := 0; i < 20; i++ {
		got := w.commentMentions(Summary{}, "这条评论没有写 @")
		if len(got) != 1 || (got[0].Mid != "1" && got[0].Mid != "2") {
			t.Fatalf("没选人时应随机补一个白名单成员，got %+v", got)
		}
	}
}

func TestCommentAfterWatchSkipsWhenNoComment(t *testing.T) {
	st := newTestStore(t, true)
	w := &Watcher{store: st, client: NewBiliClient(1)}
	w.commentAfterWatch(VideoInfo{AID: 100, Title: "视频"}, Summary{Summary: "一般"}, "还行")
	thoughts, _ := st.Thoughts(10)
	if len(thoughts) != 1 || !strings.Contains(thoughts[0].Content, "这次没评论") {
		t.Fatalf("不想评论时只写总结: %+v", thoughts)
	}
}
