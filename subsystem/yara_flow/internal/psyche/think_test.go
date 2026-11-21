package psyche

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"YaraFlow/internal/config"
	"YaraFlow/internal/llm"
)

func TestThinkPromptHasNoBiliSocialActions(t *testing.T) {
	config.AppConfig.Bot.Nickname = "语瞳"
	f := &thinkLLM{reply: `{"thoughts":["刚看完这个"],"intent":""}`}
	th := NewThinker(f)
	st := State{
		RecentKind: "bilibili", RecentTitle: "TTS 部署",
		RecentTarget: "BV1xx411c7mD", RecentAt: time.Now().Unix(),
	}
	if _, err := th.Think(context.Background(), st, nil, nil, SelfCard{}, nil,
		ThinkCaps{Bilibili: true}, "", time.Now(), "", nil); err != nil {
		t.Fatal(err)
	}
	all := f.last[0].Content + f.last[1].Content
	for _, bad := range []string{"bili_reply", "bili_comment", "你可以 @ 的人"} {
		if strings.Contains(all, bad) {
			t.Fatalf("自主思考不该出现 %q：回复/@ 由独立轮询处理", bad)
		}
	}
}

func TestParseThinkIgnoresBiliSocialAction(t *testing.T) {
	raw := `{"thoughts":["想回一句"],"action":{"type":"bili_comment","target":"BV1xx411c7mD","query":"你好"}}`
	got, ok := parseThinkJSON(raw)
	if !ok {
		t.Fatal("thoughts 应该保留")
	}
	if got.Action != nil {
		t.Fatalf("bili_comment 不该再成为自主思考的动作: %+v", got.Action)
	}
}

func TestFilterThinkResultDropsDisabledCaps(t *testing.T) {
	w := &Watcher{}
	res := &ThinkResult{Thoughts: []string{"想听歌"}, Action: &ThinkAction{Type: "music"}}
	if got := w.filterThinkResult(res, ThinkCaps{Music: false}); got.Action != nil {
		t.Fatalf("音乐关掉时动作应被丢弃: %+v", got.Action)
	}
	res = &ThinkResult{Thoughts: []string{"想听歌"}, Action: &ThinkAction{Type: "music"}}
	if got := w.filterThinkResult(res, ThinkCaps{Music: true}); got.Action == nil {
		t.Fatal("音乐开着时动作应保留")
	}
}

func TestStimulusAnchorKeepsUsableURL(t *testing.T) {
	b23 := Stimulus{Kind: "bilibili_link", RefID: "url:abc", URL: "https://b23.tv/MHtKMxW"}
	if got := stimulusAnchor(b23); got != "https://b23.tv/MHtKMxW" {
		t.Fatalf("b23 短链应原样给模型，got %q", got)
	}
	bv := Stimulus{Kind: "bilibili_link", RefID: "BV1Qpa86DErX", URL: "https://b23.tv/xxx"}
	if got := stimulusAnchor(bv); got != "BV1Qpa86DErX" {
		t.Fatalf("有 BV 时应优先给 BV，got %q", got)
	}
	web := Stimulus{Kind: "web_link", URL: "https://example.com/a/b?x=1"}
	if got := stimulusAnchor(web); got != "https://example.com/a/b?x=1" {
		t.Fatalf("网页应给完整链接，got %q", got)
	}
}

func TestParseThinkJSON(t *testing.T) {
	raw := "```json\n{\"thoughts\":[\"刚那个视频有点意思\",\"群里那个链接还欠着\",\"有点饿了\"],\"intent\":\"想把群里那个看了\"}\n```"
	got, ok := parseThinkJSON(raw)
	if !ok {
		t.Fatal("parseThinkJSON returned false")
	}
	if len(got.Thoughts) != 3 || got.Intent == "" {
		t.Fatalf("unexpected result: %+v", got)
	}

	// 超过 3 条要截断
	many := `{"thoughts":["一","二","三","四"],"intent":""}`
	got, ok = parseThinkJSON(many)
	if !ok || len(got.Thoughts) != 3 {
		t.Fatalf("thoughts should be capped at 3, got %+v ok=%v", got, ok)
	}

	// 空内容视为失败，不写念头
	if _, ok := parseThinkJSON(`{"thoughts":[],"intent":""}`); ok {
		t.Fatal("empty thoughts should fail")
	}
	if _, ok := parseThinkJSON("完全不是 JSON"); ok {
		t.Fatal("invalid JSON should fail")
	}
}

// 模型常把编号写成字符串（"id":"12"）；解析要接受，不能因此整份思考作废。
func TestParseThinkJSONAcceptsStringIDs(t *testing.T) {
	raw := `{"thoughts":["换个做法"],"intent":"先读测试再改","wish":{"action":"direction","id":"12","direction":"先读测试文件定位失败行"}}`
	got, ok := parseThinkJSON(raw)
	if !ok {
		t.Fatal("字符串 id 不该导致解析失败")
	}
	if got.Wish == nil || got.Wish.ID != 12 {
		t.Fatalf("wish.id 应解析成 12: %+v", got.Wish)
	}
	if got.Wish.Direction != "先读测试文件定位失败行" {
		t.Fatalf("方向应保留: %+v", got.Wish)
	}
}

// 弱模型偶尔在完整 JSON 后多补一个 '}'；只取第一个配对完整的对象，尾巴不再带进解析。
func TestParseThinkJSONIgnoresTrailingBrace(t *testing.T) {
	raw := `{"thoughts":["想听点轻松的歌放松一下"],"intent":"先放松一下","action":{"type":"music","mode":"random","reason":"放松"},"wish":{"action":"create","title":"音频素材分析","detail":"整理成初步分析文档","progress":""}}}}`
	got, ok := parseThinkJSON(raw)
	if !ok {
		t.Fatal("完整对象后的多余 '}' 不该导致解析失败")
	}
	if len(got.Thoughts) != 1 || got.Action == nil {
		t.Fatalf("unexpected result: %+v", got)
	}
}

func TestParseThinkJSONDropsBareIntentAndRepeatedThoughts(t *testing.T) {
	// 动作名/驱力名不是"接下来想做什么"，不能挂到"想做"后面。
	for _, intent := range []string{"web_read", "rest", "好奇", "music"} {
		raw := `{"thoughts":["有点无聊"],"intent":"` + intent + `"}`
		got, ok := parseThinkJSON(raw)
		if !ok {
			t.Fatalf("parse failed: %s", raw)
		}
		if got.Intent != "" {
			t.Fatalf("%q 不该当成下一步念头: %+v", intent, got)
		}
	}

	// 同一个意思换个说法的两条只留一条；intent 和念头同句时也不再单写一行。
	raw := `{"thoughts":[` +
		`"这个PCL压缩包里到底藏了啥好东西啊，代码里肯定有新玩法，得扒开看看。",` +
		`"这个PCL压缩包里到底藏了啥好东西啊，感觉代码里一定有啥新玩法。",` +
		`"下午得把情感分析的逻辑再敲一遍，不能光在脑子里转，得跑起来才算数。"],` +
		`"intent":"下午得把情感分析的逻辑再敲一遍"}`
	got, ok := parseThinkJSON(raw)
	if !ok {
		t.Fatal("parse failed")
	}
	if len(got.Thoughts) != 2 {
		t.Fatalf("重复念头应只留一条，got %d: %+v", len(got.Thoughts), got.Thoughts)
	}
	if got.Intent != "" {
		t.Fatalf("intent 和念头同句时不该重复写: %q", got.Intent)
	}

	// 主题不同、只是都提到了同一类工具的两条，不能误判成重复。
	raw = `{"thoughts":["下午得把关键词提取的逻辑再捋一遍。","下午得把情感分析的逻辑再敲一遍。"],"intent":""}`
	if got, _ := parseThinkJSON(raw); len(got.Thoughts) != 2 {
		t.Fatalf("不同主题不该去重: %+v", got.Thoughts)
	}
}

func TestParseThinkAction(t *testing.T) {
	raw := `{"thoughts":["有点无聊"],"intent":"","action":{"type":"bilibili","mode":"search","query":"原神","reason":"想看看新版本"}}`
	got, ok := parseThinkJSON(raw)
	if !ok || got.Action == nil {
		t.Fatalf("action should parse: %+v ok=%v", got, ok)
	}
	if got.Action.Type != "bilibili" || got.Action.Mode != "search" || got.Action.Query != "原神" {
		t.Fatalf("unexpected action: %+v", got.Action)
	}

	none, ok := parseThinkJSON(`{"thoughts":["发呆"],"action":{"type":"none"}}`)
	if !ok || none.Action != nil {
		t.Fatalf("type=none should drop action: %+v", none)
	}

	invalid, ok := parseThinkJSON(`{"thoughts":["发呆"],"action":{"type":"hack"}}`)
	if !ok || invalid.Action != nil {
		t.Fatalf("unknown action type should drop action: %+v", invalid)
	}
}

type thinkLLM struct {
	last  []llm.ChatMessage
	reply string
}

func (f *thinkLLM) Chat(_ []llm.ChatMessage) (string, error) {
	return f.reply, nil
}

func (f *thinkLLM) ChatEx(msgs []llm.ChatMessage) (*llm.ChatResponse, error) {
	f.last = msgs
	return &llm.ChatResponse{Content: f.reply, PromptTokens: 10, CompletionTokens: 5}, nil
}

// 思考里的 task 是一次性小事：同一轮就算立了愿望，任务也不挂过去，
// 愿望的推进只由推进器开轮，避免绕过轮次限速。
func TestThinkTaskStaysOneOff(t *testing.T) {
	st := newTestStore(t, true)
	f := &thinkLLM{reply: `{"thoughts":["想动手"],"intent":"先做个小脚本","action":{"type":"task","mode":"write","query":"写一个小脚本"},"wish":{"action":"create","title":"写一套小工具","detail":"先写一个脚本"}}`}
	w := &Watcher{
		store:        st,
		thinker:      NewThinker(f),
		filesEnabled: true,
		workRunner:   &WorkRunner{},
		taskCh:       make(chan int64, 1),
	}
	if _, err := w.ThinkForLocal(context.Background(), "local:test"); err != nil {
		t.Fatal(err)
	}
	tasks, _ := st.Tasks("", 10)
	if len(tasks) != 1 {
		t.Fatalf("一次性任务应入队: %+v", tasks)
	}
	if tasks[0].WishID != 0 {
		t.Fatalf("思考任务不该挂到愿望上，got wish_id=%d", tasks[0].WishID)
	}
	wishes, _ := st.Wishes("", 10)
	if len(wishes) != 1 {
		t.Fatalf("愿望应照常建立: %+v", wishes)
	}
}

func TestThinkForLocalNoBlockedLineWhenTaskEnqueued(t *testing.T) {
	st := newTestStore(t, true)
	f := &thinkLLM{reply: `{"thoughts":["想读个东西"],"intent":"派个只读任务","action":{"type":"task","mode":"read","query":"读测试文件","done_when":["读完后给出结论"]}}`}
	w := &Watcher{
		store:        st,
		thinker:      NewThinker(f),
		filesEnabled: true,
		workRunner:   &WorkRunner{},
		taskCh:       make(chan int64, 1),
	}
	got, err := w.ThinkForLocal(context.Background(), "local:test")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got, "这次没派任务") {
		t.Fatalf("任务已入队时不该出现拦截行，got %q", got)
	}
	if list, _ := st.Tasks("", 10); len(list) != 1 {
		t.Fatalf("应正常创建任务，got %+v", list)
	}
}

func TestThinkPendingListCompacted(t *testing.T) {
	config.AppConfig.Bot.Nickname = "语瞳"
	f := &thinkLLM{reply: `{"thoughts":["有点想看"],"intent":""}`}
	th := NewThinker(f)
	now := time.Now()
	pending := []Stimulus{
		{Kind: "bilibili_link", RefID: "BV1xx411c7mD", URL: "https://www.bilibili.com/video/BV1xx411c7mD", Context: "月华：这个变人鱼视频", SenderName: "月华", Interest: 0.9, CreatedAt: now.Add(-2 * time.Hour).Unix()},
		{Kind: "web_link", URL: "https://example.com/a?utm=1", Context: "一个很长很长的网页链接", SenderName: "小 A", Interest: 0.6, CreatedAt: now.Add(-30 * time.Minute).Unix()},
		{Kind: "file_link", URL: "https://gzc-download.ftn.qq.com/x", Context: "mod包.zip", Interest: 0.5, CreatedAt: now.Add(-3 * time.Hour).Unix()},
		{Kind: "music", RefID: "ne:123", URL: "https://music.163.com/song?id=123", Context: "有人发了首歌", Interest: 0.4, CreatedAt: now.Add(-5 * time.Hour).Unix()},
		{Kind: "topic", Context: "第五个不该出现", Interest: 0.3, CreatedAt: now.Unix()},
		{Kind: "topic", Context: "第六个不该出现", Interest: 0.2, CreatedAt: now.Unix()},
	}
	if _, err := th.Think(context.Background(), State{Boredom: 0.5, Curiosity: 0.3}, nil, pending, SelfCard{}, nil, ThinkCaps{Bilibili: true}, "", now, "", nil); err != nil {
		t.Fatal(err)
	}
	if len(f.last) < 2 {
		t.Fatal("expected prompt")
	}
	user := f.last[1].Content
	if n := strings.Count(user, "· ["); n != 3 {
		t.Fatalf("待看应只塞 3 条，got %d:\n%s", n, user)
	}
	if !strings.Contains(user, "2 小时前") || !strings.Contains(user, "BV1xx411c7mD") {
		t.Fatalf("应带时间与可用的 BV 号:\n%s", user)
	}
	if !strings.Contains(user, "https://example.com/a?utm=1") {
		t.Fatalf("网页待看应带完整链接，否则读网页时没有目标:\n%s", user)
	}
	if strings.Contains(user, "gzc-download.ftn.qq.com") {
		t.Fatalf("群文件直链会过期，不该塞进 prompt:\n%s", user)
	}
	if strings.Contains(user, "第五个不该出现") || strings.Contains(user, "第六个不该出现") {
		t.Fatalf("低兴趣条目不该出现:\n%s", user)
	}
}

func TestThinkWishShowsDetailAndDoneCondition(t *testing.T) {
	config.AppConfig.Bot.Nickname = "语瞳"
	f := &thinkLLM{reply: `{"thoughts":["该补 F3 了"],"intent":"下午把 F3 补完"}`}
	th := NewThinker(f)
	wishes := []Wish{{
		ID: 6, Title: "情感分析Bot项目",
		Detail:        "文件操作指南 + 权重原型 + F3 情绪分类",
		Progress:      "写到 F3 设计",
		DoneCondition: "F3 的测试全过",
	}}
	if _, err := th.Think(context.Background(), State{}, nil, nil, SelfCard{}, wishes, ThinkCaps{}, "", time.Now(), "", nil); err != nil {
		t.Fatal(err)
	}
	user := f.last[1].Content
	// 只有标题和进度的话，下一次思考不知道"这件事到底要做到什么程度"。
	for _, want := range []string{"F3 情绪分类", "算做完：F3 的测试全过"} {
		if !strings.Contains(user, want) {
			t.Fatalf("愿望的目标/完成标准应带进 prompt（缺 %q）:\n%s", want, user)
		}
	}
}

func TestThinkPromptMentionsBackoffAndLastError(t *testing.T) {
	f := &thinkLLM{reply: `{"thoughts":["先看看到底哪一行没过"],"intent":"下午做一次只读定位"}`}
	th := NewThinker(f)
	blocked := map[string]time.Duration{"file": 10 * time.Minute}
	if _, err := th.Think(context.Background(), State{LastError: "这些交付物没通过验收：test_x.js"}, nil, nil, SelfCard{}, nil,
		ThinkCaps{Files: true}, "", time.Now(), "", blocked); err != nil {
		t.Fatal(err)
	}
	user := f.last[1].Content
	for _, want := range []string{"上次动手失败", "写文件/办公任务还在失败冷却里", "这次别选它"} {
		if !strings.Contains(user, want) {
			t.Fatalf("思考 prompt 应带失败/冷却信息（缺 %q）:\n%s", want, user)
		}
	}
}

func TestActionBlockedKindLetsReadTaskThroughFileBackoff(t *testing.T) {
	if got := actionBlockedKind(&ThinkAction{Type: "task", Mode: "read"}); got != "" {
		t.Fatalf("只读 task 不应命中写文件冷却，got %q", got)
	}
	if got := actionBlockedKind(&ThinkAction{Type: "task", Mode: "write"}); got != "file" {
		t.Fatalf("write task 应命中 file 冷却，got %q", got)
	}
}

func TestMindThoughtsKeepsFailureNotBlocked(t *testing.T) {
	list := []Thought{
		{Kind: "activity_fail", Content: "想弄明白，没弄成：交付物没通过验收"},
		{Kind: "activity_blocked", Content: "写文件还在失败冷却"},
		{Kind: "activity_done", Content: "弄完了"},
	}
	got := mindThoughts(list, 5)
	if len(got) != 1 {
		t.Fatalf("只有真实失败要进近期上下文，被拦回执和成功活动都不进，got %+v", got)
	}
	if got[0].Kind != "activity_fail" {
		t.Fatalf("应保留 activity_fail，got %+v", got[0])
	}
}

func TestManualThinkSkipsWhenFileCooling(t *testing.T) {
	st := newTestStore(t, true)
	now := time.Now().Unix()
	for i := 0; i < defaultConsecutiveFailures; i++ {
		if _, err := st.InsertAct(Act{TS: now, Activity: "file", OK: false, Error: "交付物没通过验收"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.FailActivity("交付物没通过验收"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddWish(Wish{Title: "把测试修好"}); err != nil {
		t.Fatal(err)
	}
	f := &thinkLLM{reply: `{"thoughts":["再试一次"]}`}
	w := &Watcher{store: st, thinker: NewThinker(f)}

	_, err := w.ThinkNow(context.Background(), ThinkTrigger{Manual: true, RelaxThrottle: true})
	var cooling *ErrThinkCooling
	if !errors.As(err, &cooling) || cooling.Left <= 0 {
		t.Fatalf("手动思考命中写文件冷却时应直接返回 *ErrThinkCooling，got %T: %v", err, err)
	}
	if len(f.last) != 0 {
		t.Fatalf("命中冷却时不应调用模型，实际调用 %d 次", len(f.last))
	}
}

func TestThinkPromptHasPersonaAndNoInternalTerms(t *testing.T) {
	config.AppConfig.Bot.Nickname = "语瞳"
	config.AppConfig.Personality.BaseIdentity = "你是语瞳，喜欢草莓蛋糕。"
	f := &thinkLLM{reply: `{"thoughts":["想吃草莓蛋糕"],"intent":"晚点找点吃的"}`}
	th := NewThinker(f)
	_, err := th.Think(context.Background(), State{Boredom: 0.8, Curiosity: 0.2}, nil, nil, SelfCard{}, nil, ThinkCaps{Bilibili: true, Web: true}, "", time.Now(), "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.last) < 2 {
		t.Fatalf("expected system+user messages, got %d", len(f.last))
	}
	sys := f.last[0].Content
	if !strings.Contains(sys, "草莓蛋糕") {
		t.Fatalf("system prompt should contain persona: %s", sys)
	}
	for _, bad := range []string{"系统", "任务", "工具"} {
		if !strings.Contains(sys, bad) {
			t.Fatalf("system prompt should forbid %q: %s", bad, sys)
		}
	}
}

func TestThinkNowWritesThoughtsAndTimestamp(t *testing.T) {
	st := newTestStore(t, true)
	f := &thinkLLM{reply: `{"thoughts":["有点无聊","想找点东西看"],"intent":"待会刷个视频"}`}
	w := &Watcher{store: st, thinker: NewThinker(f)}

	res, err := w.ThinkNow(context.Background(), ThinkTrigger{Manual: true, RelaxThrottle: true})
	if err != nil {
		t.Fatal(err)
	}
	if res == nil || len(res.Thoughts) != 2 || res.Tokens != 15 {
		t.Fatalf("unexpected think result: %+v", res)
	}

	list, err := st.Thoughts(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 3 {
		t.Fatalf("expected 2 thoughts + 1 intent, got %d: %+v", len(list), list)
	}
	if list[0].Source != "think" {
		t.Fatalf("thought source should be think, got %s", list[0].Source)
	}
	if st.Current().LastThinkAt <= 0 {
		t.Fatal("last_think_at should be set")
	}
}

type rawThinkLLM struct{ raw string }

func (r rawThinkLLM) Chat([]llm.ChatMessage) (string, error) { return r.raw, nil }
func (r rawThinkLLM) ChatEx([]llm.ChatMessage) (*llm.ChatResponse, error) {
	return &llm.ChatResponse{Content: r.raw}, nil
}

func TestThinkReportedRawViaThink(t *testing.T) {
	raw := `{"thoughts":["测试那边连翻四次车了，今晚绝对不碰它，再碰我要气到变成爆瞳了","囤了好几天的钛宇视频和儿歌视频，现在精神满满不看更待何时～","周末最后一个晚上，看完视频再循环两首《季候风》就完美了"],"intent":"周末夜刷掉囤的钛宇新视频，Bot测试明天再说","action":{"type":"bilibili","mode":"search","target":"","query":"钛宇 星光阁 最新视频","why":"连败冷却中不想碰代码，囤的视频正好消耗无聊和好奇心"},"wish":{"action":"pause","id":6,"progress":"暂不推进：测试连败四次，先歇一晚再换更小的步骤"}}`
	th := NewThinker(rawThinkLLM{raw: raw})
	res, err := th.Think(context.Background(), State{}, nil, nil, SelfCard{}, nil, ThinkCaps{Bilibili: true}, "", time.Now(), "", nil)
	if err != nil {
		t.Fatalf("Think failed: %v", err)
	}
	if res.Action == nil || res.Wish == nil {
		t.Fatalf("lost fields: %+v", res)
	}
}

func TestThinkParseFailureWritesBackAndRecordsTime(t *testing.T) {
	st := newTestStore(t, true)
	w := &Watcher{store: st, thinker: NewThinker(rawThinkLLM{raw: `{"thoughts":[`})}
	if _, err := w.ThinkNow(context.Background(), ThinkTrigger{Manual: true, RelaxThrottle: true}); err == nil {
		t.Fatal("坏 JSON 应该失败")
	}
	list, _ := st.Thoughts(10)
	found := false
	for _, th := range list {
		if th.Kind == "activity_fail" && strings.Contains(th.Content, "没读懂") {
			found = true
		}
	}
	if !found {
		t.Fatalf("思考解析失败应写回 activity_fail 念头，got %+v", list)
	}
	if st.Current().LastThinkAt == 0 {
		t.Fatal("思考失败也应记 last_think_at，避免 heartbeat 立刻重试")
	}
}

func TestParseThinkDetailedSeparatesKinds(t *testing.T) {
	if _, err := parseThinkJSONDetailed(`{"thoughts":["hi"],"intent":"x"}`); err != nil {
		t.Fatalf("合法 JSON 不该报错: %v", err)
	}
	if _, err := parseThinkJSONDetailed(`{"thoughts":["hi"],"action":{"type":"bilibili",}}`); err == nil || err.Kind != "syntax" || err.Offset <= 0 {
		t.Fatalf("非法 JSON 应报 syntax 且带 offset，got %+v", err)
	}
	if _, err := parseThinkJSONDetailed(`{"thoughts":["hi"],"action":{"type":"bilibili","mode":123}}`); err == nil || err.Kind != "type" || err.Field == "" {
		t.Fatalf("字段类型错误应报 type+field，got %+v", err)
	}
	if _, err := parseThinkJSONDetailed(`{"thoughts":[],"intent":""}`); err == nil || err.Kind != "empty" {
		t.Fatalf("解析成功但结果为空应报 empty，got %+v", err)
	}
}

func TestParseReportedRaw(t *testing.T) {
	raw := `{"thoughts":["测试那边连翻四次车了，今晚绝对不碰它，再碰我要气到变成爆瞳了","囤了好几天的钛宇视频和儿歌视频，现在精神满满不看更待何时～","周末最后一个晚上，看完视频再循环两首《季候风》就完美了"],"intent":"周末夜刷掉囤的钛宇新视频，Bot测试明天再说","action":{"type":"bilibili","mode":"search","target":"","query":"钛宇 星光阁 最新视频","why":"连败冷却中不想碰代码，囤的视频正好消耗无聊和好奇心"},"wish":{"action":"pause","id":6,"progress":"暂不推进：测试连败四次，先歇一晚再换更小的步骤"}}`
	got, ok := parseThinkJSON(raw)
	if !ok {
		t.Fatalf("报告的 raw 应能解析")
	}
	if got.Action == nil || got.Action.Type != "bilibili" || got.Wish == nil || got.Wish.Action != "pause" {
		t.Fatalf("字段没保留: %+v", got)
	}
}
