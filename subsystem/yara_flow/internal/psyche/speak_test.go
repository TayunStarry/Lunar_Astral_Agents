package psyche

import (
	"context"
	"strings"
	"testing"
	"time"

	"YaraFlow/internal/config"
	"YaraFlow/internal/expression"
	"YaraFlow/internal/llm"
	"YaraFlow/internal/platform"
)

func TestCleanSpeakText(t *testing.T) {
	got := cleanSpeakText("“@月白清风 你看这个挺好玩的”", 60)
	if strings.Contains(got, "@") || strings.Contains(got, "“") {
		t.Fatalf("cleanSpeakText should strip @ and quotes: %q", got)
	}
	long := cleanSpeakText(strings.Repeat("啊", 200), 60)
	if len([]rune(long)) > 61 {
		t.Fatalf("speak text should be capped, got %d runes", len([]rune(long)))
	}

	secret := cleanSpeakText("在 C:\\Users\\me\\secret.txt 看到 sk-abcdefgh12345", 60)
	if strings.Contains(secret, "Users") || strings.Contains(secret, "sk-") {
		t.Fatalf("secret/path should be removed: %q", secret)
	}
}

func TestPickSpeakGroupSkipsPrivateAndStale(t *testing.T) {
	w := &Watcher{recentByGroup: make(map[string]*groupChat)}
	now := time.Now()
	w.recentByGroup["g1"] = &groupChat{
		Name:   "测试群",
		LastAt: now.Unix(),
		Msgs:   []platform.Message{{Content: "在聊什么"}},
	}
	w.recentByGroup["private_123"] = &groupChat{
		Name:   "私聊",
		LastAt: now.Unix(),
		Msgs:   []platform.Message{{Content: "私聊内容"}},
	}
	w.recentByGroup["g2"] = &groupChat{
		Name:   "很久没说话的群",
		LastAt: now.Add(-2 * time.Hour).Unix(),
		Msgs:   []platform.Message{{Content: "旧消息"}},
	}

	got := w.pickSpeakGroup(now)
	if got == nil || got.ID != "g1" {
		t.Fatalf("should pick the recent group, got %+v", got)
	}
}

func TestSpeakSkipsAfterOwnRecentMessage(t *testing.T) {
	st := newTestStore(t, true)
	now := time.Now()
	var sent []string
	w := &Watcher{
		store:                st,
		speaker:              NewSpeaker(&thinkLLM{reply: "我刚说过的话"}),
		speakFn:              func(groupID, text string) error { sent = append(sent, text); return nil },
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
				LastAt: now.Unix(),
				Msgs: []platform.Message{
					{SenderID: "bot", SenderName: "语瞳", Content: "我刚说过的话", Timestamp: now.UnixMilli(), FromBot: true},
					{SenderID: "u1", SenderName: "群友", Content: "嗯嗯", Timestamp: now.UnixMilli()},
				},
			},
		},
	}

	res, err := w.SpeakNow(context.Background(), "g1", false)
	if err != nil {
		t.Fatal(err)
	}
	if res != nil || len(sent) != 0 {
		t.Fatalf("刚说过话不应再主动说，res=%+v sent=%v", res, sent)
	}
}

func TestObserveSelfMessageKeepsRecentButNoStimulus(t *testing.T) {
	st := newTestStore(t, true)
	w := &Watcher{store: st, recentByGroup: make(map[string]*groupChat)}
	w.ObserveGroupMessage(platform.Message{
		ID: "self_1", SenderID: "bot", SenderName: "语瞳",
		GroupID: "g1", Content: "我刚说过的话", FromBot: true,
	})
	g := w.recentByGroup["g1"]
	if g == nil || len(g.Msgs) != 1 || !g.Msgs[0].FromBot {
		t.Fatalf("self message should be kept in recent chat, got %+v", g)
	}
	if len(w.observeCh) != 0 {
		t.Fatalf("self message should not enter stimulus queue")
	}
}

func TestSpeakNowSendsAndRecords(t *testing.T) {
	st := newTestStore(t, true)
	w := &Watcher{
		store:         st,
		recentByGroup: make(map[string]*groupChat),
		speaker:       NewSpeaker(&thinkLLM{reply: "我也觉得这个挺有意思的"}),
	}
	var sentGroup, sentText string
	w.speakFn = func(groupID, text string) error {
		sentGroup, sentText = groupID, text
		return nil
	}
	w.recordRecent(platform.Message{
		GroupID:    "g1",
		GroupName:  "测试群",
		SenderID:   "u1",
		SenderName: "月白清风",
		Content:    "在看原神PV",
	})

	res, err := w.SpeakNow(context.Background(), "", true)
	if err != nil {
		t.Fatal(err)
	}
	if res == nil || sentGroup != "g1" || sentText == "" {
		t.Fatalf("speak not sent: res=%+v group=%q text=%q", res, sentGroup, sentText)
	}

	n, err := st.CountActs("speak", "g1", startOfDay(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("speak act should be recorded, got %d", n)
	}

	cur := st.Current()
	if cur.Expression >= 1.0 {
		t.Fatalf("expression should not stay maxed: %f", cur.Expression)
	}
}

func TestSpeakSkipsWithoutHumanOrRightAfterSelf(t *testing.T) {
	oldQQ := config.AppConfig.Bot.QQ
	config.AppConfig.Bot.QQ = "10001"
	t.Cleanup(func() { config.AppConfig.Bot.QQ = oldQQ })

	now := time.Now().Unix()
	newWatcher := func() (*Watcher, *Store) {
		st := newTestStore(t, true)
		w := &Watcher{
			store:                st,
			recentByGroup:        make(map[string]*groupChat),
			speaker:              NewSpeaker(&thinkLLM{reply: "嗯嗯"}),
			speakEnabled:         true,
			speakGlobalDaily:     8,
			speakPerGroupDaily:   2,
			speakMinIntervalSec:  1800,
			speakExpressionLimit: 0.75,
		}
		w.speakFn = func(string, string) error { return nil }
		return w, st
	}

	// 只有自己的消息：不应自言自语。
	w, _ := newWatcher()
	w.recordRecent(platform.Message{GroupID: "g1", SenderID: "10001", SenderName: "语瞳", Content: "我刚说了句", Timestamp: (now - 600) * 1000})
	if res, err := w.SpeakNow(context.Background(), "", false); err != nil || res != nil {
		t.Fatalf("没有别人说话时不应主动发言: %+v %v", res, err)
	}

	// 有别人，但自己 2 分钟前刚说过：也不应马上再开口。
	w, _ = newWatcher()
	w.recordRecent(platform.Message{GroupID: "g1", SenderID: "u1", SenderName: "小明", Content: "奶蛙上线了", Timestamp: (now - 180) * 1000})
	w.recordRecent(platform.Message{GroupID: "g1", SenderID: "10001", SenderName: "语瞳", Content: "我去看看", Timestamp: (now - 120) * 1000})
	if res, err := w.SpeakNow(context.Background(), "", false); err != nil || res != nil {
		t.Fatalf("刚说过话 5 分钟内不应再主动发言: %+v %v", res, err)
	}

	// 自己 10 分钟前说过，别人最近还在聊：可以正常发言。
	w, _ = newWatcher()
	w.recordRecent(platform.Message{GroupID: "g1", SenderID: "10001", SenderName: "语瞳", Content: "我先看看", Timestamp: (now - 600) * 1000})
	w.recordRecent(platform.Message{GroupID: "g1", SenderID: "u1", SenderName: "小明", Content: "奶蛙上线了", Timestamp: (now - 60) * 1000})
	res, err := w.SpeakNow(context.Background(), "", false)
	if err != nil || res == nil {
		t.Fatalf("条件满足时应能主动发言: %+v %v", res, err)
	}
}

func TestSpeakQuotaBlocksWhenExhausted(t *testing.T) {
	st := newTestStore(t, true)
	w := &Watcher{
		store:                st,
		recentByGroup:        make(map[string]*groupChat),
		speaker:              NewSpeaker(&thinkLLM{reply: "嗯"}),
		speakEnabled:         true,
		speakGlobalDaily:     1,
		speakPerGroupDaily:   1,
		speakMinIntervalSec:  1800,
		speakExpressionLimit: 0.75,
	}
	w.speakFn = func(string, string) error { return nil }
	w.recordRecent(platform.Message{GroupID: "g1", GroupName: "测试群", Content: "hi"})

	if _, err := st.InsertAct(Act{Activity: "speak", Target: "g1", OK: true}); err != nil {
		t.Fatal(err)
	}
	res, err := w.SpeakNow(context.Background(), "", false)
	if err != nil {
		t.Fatal(err)
	}
	if res != nil {
		t.Fatalf("quota exhausted should skip, got %+v", res)
	}
}

// scriptLLM 按顺序返回预设回复，用来验证"第一次复读→重写一次"。
type scriptLLM struct {
	replies []string
	calls   int
	last    []llm.ChatMessage
}

func (f *scriptLLM) Chat(_ []llm.ChatMessage) (string, error) {
	if len(f.replies) == 0 {
		return "", nil
	}
	return f.replies[0], nil
}

func (f *scriptLLM) ChatEx(msgs []llm.ChatMessage) (*llm.ChatResponse, error) {
	f.last = msgs
	reply := ""
	if f.calls < len(f.replies) {
		reply = f.replies[f.calls]
	} else if len(f.replies) > 0 {
		reply = f.replies[len(f.replies)-1]
	}
	f.calls++
	return &llm.ChatResponse{Content: reply, PromptTokens: 10, CompletionTokens: 5}, nil
}

func speakTestOptions(recent []string) SpeakOptions {
	return SpeakOptions{
		MaxLen:          60,
		MaxEmoji:        1,
		RepeatWindow:    5,
		RepeatThreshold: 0.25,
		RecentSelf:      recent,
	}
}

func TestSpeakGuideUsesSharedReplyerConstraints(t *testing.T) {
	spk := NewSpeaker(&thinkLLM{reply: "嗯，我在看。"})
	_, _, err := spk.Generate(context.Background(), State{Boredom: 0.5}, nil, "测试群", []string{"小明：在聊原神"}, SelfCard{}, time.Now(), "", speakTestOptions(nil))
	if err != nil {
		t.Fatal(err)
	}
	user := spk.llm.(*thinkLLM).last[1].Content
	for _, want := range []string{
		"少用 emoji，大多数消息不带，语气靠文字本身表达",
		"最多别超过60字",
		"不要带名字、时间",
	} {
		if !strings.Contains(user, want) {
			t.Fatalf("主动发言应复用回复器约束 %q，实际：\n%s", want, user)
		}
	}
}

func TestSpeakRewritesRepeatedMeme(t *testing.T) {
	recent := []string{"表情包雨下得也太密了吧，全靠眼神交流"}
	f := &scriptLLM{replies: []string{
		"表情包雨下得我差点找不到字了，用眼神开完会",
		"群里刷新得挺快，我刚翻到你们说的那张图",
	}}
	spk := NewSpeaker(f)
	text, _, err := spk.Generate(context.Background(), State{Boredom: 0.6}, nil, "测试群", []string{"小明：群里全是表情包"}, SelfCard{}, time.Now(), "", speakTestOptions(recent))
	if err != nil {
		t.Fatal(err)
	}
	if f.calls < 2 {
		t.Fatalf("复读时应重写一次，实际调用 %d 次", f.calls)
	}
	if strings.Contains(text, "表情包雨") || strings.Contains(text, "眼神") {
		t.Fatalf("重写后仍复读同一个梗: %q", text)
	}
	if expression.OverlapWithRecent(text, recent).Ratio >= 0.25 {
		t.Fatalf("重写后仍与最近发言重合: %q", text)
	}
}

func TestSpeakFallsBackWhenRewriteStillRepeats(t *testing.T) {
	recent := []string{"表情包雨下得也太密了吧，全靠眼神交流"}
	f := &scriptLLM{replies: []string{
		"表情包雨下得我差点找不到字了，用眼神开完会",
		"表情包雨下得我差点找不到字了，用眼神开完会",
	}}
	spk := NewSpeaker(f)
	text, _, err := spk.Generate(context.Background(), State{Boredom: 0.6}, nil, "测试群", []string{"小明：群里全是表情包"}, SelfCard{}, time.Now(), "", speakTestOptions(recent))
	if err != nil {
		t.Fatal(err)
	}
	if expression.OverlapWithRecent(text, recent).Ratio >= 0.25 {
		t.Fatalf("两次都复读时应退成平淡短句，实际: %q", text)
	}
	if strings.Contains(text, "表情包雨") {
		t.Fatalf("兜底句不应带复读的梗: %q", text)
	}
}

func TestSpeakCapsEmojiAndAvoidsRecentEmoji(t *testing.T) {
	recent := []string{"刚看完视频😄"}
	f := &scriptLLM{replies: []string{"这个还挺好玩的😄🤣🎉"}}
	spk := NewSpeaker(f)
	text, _, err := spk.Generate(context.Background(), State{Boredom: 0.5}, nil, "测试群", []string{"小明：在聊视频"}, SelfCard{}, time.Now(), "", speakTestOptions(recent))
	if err != nil {
		t.Fatal(err)
	}
	if expression.CountEmoji(text) > 1 {
		t.Fatalf("emoji 应收敛到最多 1 个: %q", text)
	}
	if strings.Contains(text, "😄") {
		t.Fatalf("最近 3 条用过的 emoji 不应再用: %q", text)
	}
}

// 活跃度最高的群今天说满了，要顺着候选表换下一个能说的群，而不是直接放弃。
func TestSpeakFallsBackToNextEligibleGroup(t *testing.T) {
	st := newTestStore(t, true)
	now := time.Now()
	var sentGroup string
	w := &Watcher{
		store:                st,
		speaker:              NewSpeaker(&thinkLLM{reply: "换到这个群说一句"}),
		speakFn:              func(groupID, text string) error { sentGroup = groupID; return nil },
		speakEnabled:         true,
		speakPerGroupDaily:   2,
		speakGlobalDaily:     8,
		speakMinIntervalSec:  1800,
		speakMaxLen:          60,
		speakMaxEmoji:        1,
		speakRepeatWindow:    5,
		speakRepeatThreshold: 0.25,
		recentByGroup: map[string]*groupChat{
			"g1": {
				Name:   "满额群",
				LastAt: now.Unix(),
				Msgs: []platform.Message{
					{SenderID: "u1", SenderName: "群友", Content: "在聊什么呢", Timestamp: now.UnixMilli()},
					{SenderID: "u2", SenderName: "群友2", Content: "随便聊聊", Timestamp: now.UnixMilli()},
				},
			},
			"g2": {
				Name:   "备选群",
				LastAt: now.Add(-time.Minute).Unix(),
				Msgs: []platform.Message{
					{SenderID: "u3", SenderName: "第三个人", Content: "我也在", Timestamp: now.Add(-time.Minute).UnixMilli()},
				},
			},
		},
	}
	for i := 0; i < 2; i++ {
		if _, err := st.InsertAct(Act{Activity: "speak", Target: "g1", OK: true}); err != nil {
			t.Fatal(err)
		}
	}

	res, err := w.SpeakNow(context.Background(), "", false)
	if err != nil {
		t.Fatal(err)
	}
	if res == nil || sentGroup != "g2" {
		t.Fatalf("应当回落到备选群，got res=%+v group=%q", res, sentGroup)
	}
}

// 看完群里的视频回来源群接一句时，来源群满了也要回落到别的活跃群。
func TestSpeakAboutFallsBackWhenSourceGroupCapped(t *testing.T) {
	st := newTestStore(t, true)
	now := time.Now()
	var sentGroup string
	w := &Watcher{
		store:                st,
		speaker:              NewSpeaker(&thinkLLM{reply: "刚看完那个视频，挺有意思"}),
		speakFn:              func(groupID, text string) error { sentGroup = groupID; return nil },
		speakEnabled:         true,
		speakPerGroupDaily:   2,
		speakGlobalDaily:     8,
		speakMinIntervalSec:  1800,
		speakMaxLen:          60,
		speakMaxEmoji:        1,
		speakRepeatWindow:    5,
		speakRepeatThreshold: 0.25,
		recentByGroup: map[string]*groupChat{
			"g1": {
				Name:   "来源群",
				LastAt: now.Unix(),
				Msgs: []platform.Message{
					{SenderID: "u1", SenderName: "群友", Content: "看这个视频", Timestamp: now.UnixMilli()},
				},
			},
			"g2": {
				Name:   "备选群",
				LastAt: now.Add(-time.Minute).Unix(),
				Msgs: []platform.Message{
					{SenderID: "u2", SenderName: "另一个人", Content: "晚上好", Timestamp: now.Add(-time.Minute).UnixMilli()},
				},
			},
		},
	}
	for i := 0; i < 2; i++ {
		if _, err := st.InsertAct(Act{Activity: "speak", Target: "g1", OK: true}); err != nil {
			t.Fatal(err)
		}
	}

	res, err := w.SpeakAbout(context.Background(), "g1", "刚看了《测试视频》", false)
	if err != nil {
		t.Fatal(err)
	}
	if res == nil || sentGroup != "g2" {
		t.Fatalf("来源群满额时应回落到备选群，got res=%+v group=%q", res, sentGroup)
	}
}
