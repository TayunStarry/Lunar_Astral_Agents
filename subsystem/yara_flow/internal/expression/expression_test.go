package expression

import (
	"strings"
	"testing"
)

// 论坛发帖/回帖与回复器共用同一份约束，只是开场不提"聊天记录"。
func TestGuidePostSceneSharesReplyCriterion(t *testing.T) {
	post := Guide(GuideOptions{Scene: ScenePost, Style: "语气自然", MaxLen: 500, MaxEmoji: -1})
	if !strings.Contains(post, "你要发布的是你自己写的一段内容") {
		t.Fatalf("发帖 guide 开场不对: %s", post)
	}
	for _, want := range []string{"少用 emoji，大多数消息不带，语气靠文字本身表达", "最多别超过500字"} {
		if !strings.Contains(post, want) {
			t.Fatalf("发帖 guide 缺少共享约束 %q: %s", want, post)
		}
	}
}

func TestGuideSharesReplyerCriterion(t *testing.T) {
	reply := Guide(GuideOptions{Scene: SceneReply, Style: "语气自然", MaxLen: 500, MaxEmoji: -1})
	speak := Guide(GuideOptions{Scene: SceneSpeak, Style: "语气自然", MaxLen: 60, MaxEmoji: 1})

	for _, want := range []string{"少用 emoji，大多数消息不带，语气靠文字本身表达", "最多别超过"} {
		if !strings.Contains(reply, want) {
			t.Fatalf("回复器 guide 缺少共享约束 %q: %s", want, reply)
		}
		if !strings.Contains(speak, want) {
			t.Fatalf("心灵 guide 缺少共享约束 %q: %s", want, speak)
		}
	}
	if !strings.Contains(speak, "最多 1 个") {
		t.Fatalf("心灵 guide 应写明 emoji 上限: %s", speak)
	}
	if !strings.Contains(reply, "读读上面的聊天记录") {
		t.Fatalf("回复器场景应保留接话开场: %s", reply)
	}
	if strings.Contains(speak, "读读上面的聊天记录") {
		t.Fatalf("主动发言不应生搬回复器的接话开场: %s", speak)
	}
}

// 私聊场景：语气更平淡简短，不接群梗、不分点、不 @，但共享长度/emoji 底线。
func TestGuidePrivateScene(t *testing.T) {
	guide := Guide(GuideOptions{Scene: ScenePrivate, Style: "语气自然", MaxLen: 300, MaxEmoji: -1})
	for _, want := range []string{"一对一私聊", "平淡一些", "不要像群里那样接梗或分点", "最多别超过300字"} {
		if !strings.Contains(guide, want) {
			t.Fatalf("私聊 guide 缺少 %q: %s", want, guide)
		}
	}
}

func TestCleanReusesReplyerPipeline(t *testing.T) {
	got, degenerate := Clean("语瞳：你好呀(smile)", CleanOptions{MaxLen: 60, MaxSentences: 2, Nickname: "语瞳"})
	if degenerate {
		t.Fatal("不应判为退化复读")
	}
	if strings.Contains(got, "语瞳：") {
		t.Fatalf("应去掉自己的名字前缀: %q", got)
	}
	if strings.Contains(got, "(smile)") {
		t.Fatalf("应去掉括号旁白: %q", got)
	}

	got, degenerate = Clean(strings.Repeat("啊", 200), CleanOptions{MaxLen: 60, MaxSentences: 2})
	if !degenerate || got != "" {
		t.Fatalf("整条复读应判退化: %q degenerate=%v", got, degenerate)
	}
}

func TestStripChatLinePrefix(t *testing.T) {
	cases := []struct{ in, want string }{
		{"[m16] 21:49:52, 语瞳(你): 讨喜是讨喜，不过我还是更喜欢那个版本。", "讨喜是讨喜，不过我还是更喜欢那个版本。"},
		{"21:49:52, 语瞳(你): 讨喜是讨喜", "讨喜是讨喜"},
		{"2026-11-10 21:49, 月华(你)：晚上好呀", "晚上好呀"},
		{"语瞳(你)：晚上好呀", "晚上好呀"},
		{"语瞳：晚上好呀", "晚上好呀"},
		{"月华（你）：晚上好呀", "晚上好呀"},
		{"[m3, 回复m2]18:09:00, 语瞳(你): 在呢", "在呢"},
		// 正常正文不能被误伤
		{"12:30, 我们出发吧", "12:30, 我们出发吧"},
		{"注意：明天要早起", "注意：明天要早起"},
	}
	for _, tc := range cases {
		if got := StripChatLinePrefix(tc.in, "语瞳"); got != tc.want {
			t.Fatalf("StripChatLinePrefix(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	// 整条只是聊天记录前缀：返回空串，交给上层按空回复重试。
	if got, degenerate := Clean("[m16] 21:49:52, 语瞳(你):", CleanOptions{MaxLen: 60, MaxSentences: 2, Nickname: "语瞳"}); degenerate || got != "" {
		t.Fatalf("只有前缀时应清空: %q degenerate=%v", got, degenerate)
	}
}

func TestCleanKeepsVoiceMarkerText(t *testing.T) {
	// 括号规则会整段删掉 […]，但语音占位的台词必须留下：
	// 线上日志出现过 raw_content_len=36、reply_len=0，最终被兜底台词顶替。
	cases := []struct{ in, want string }{
		{"[语音：好的呀，月华姐姐~]", "好的呀，月华姐姐~"},
		{"[语音：こんにちは]", "こんにちは"},
		{"[语音：（おはよう、月華。）]", "おはよう、月華。"}, // 旧记录格式
		{"想说：[语音：在呢]", "想说：在呢"},
	}
	for _, tc := range cases {
		got, degenerate := Clean(tc.in, CleanOptions{MaxLen: 60, MaxSentences: 2})
		if degenerate {
			t.Fatalf("语音占位不应判为退化复读: %q", tc.in)
		}
		if got != tc.want {
			t.Fatalf("Clean(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestLimitEmoji(t *testing.T) {
	if got := LimitEmoji("真的🤣太密了😄🎉", 1); CountEmoji(got) != 1 {
		t.Fatalf("应收敛到 1 个 emoji: %q", got)
	}
	if got := LimitEmoji("好用😄", 1, "😄"); strings.Contains(got, "😄") {
		t.Fatalf("deny 里的 emoji 应去掉: %q", got)
	}
	if got := LimitEmoji("👨‍👩‍👧‍👦 一家人", 1); CountEmoji(got) != 1 {
		t.Fatalf("ZWJ 组合应算一个 emoji: %q count=%d", got, CountEmoji(got))
	}
}

func TestOverlapDetectsRepeatedMeme(t *testing.T) {
	recent := []string{"这表情包雨下得也太密了吧……全靠眼神交流"}
	candidate := "表情包雨下得我差点找不到屏幕上哪儿还有字了哈哈哈……用眼神开完了一场会"
	ov := OverlapWithRecent(candidate, recent)
	if ov.Ratio < DefaultOverlapThreshold {
		t.Fatalf("同一个梗换词重说应被判复读，ratio=%.2f phrase=%q", ov.Ratio, ov.Phrase)
	}
	if !strings.Contains(ov.Phrase, "表情包雨") && !strings.Contains(ov.Phrase, "眼神") {
		t.Fatalf("应定位出重复短语，实际 %q", ov.Phrase)
	}
}

func TestOverlapAllowsFreshTopic(t *testing.T) {
	recent := []string{"这表情包雨下得也太密了吧……全靠眼神交流"}
	candidate := "刚刚翻到一张旧照片，想起小时候在老家院子里乘凉"
	ov := OverlapWithRecent(candidate, recent)
	if ov.Ratio >= DefaultOverlapThreshold {
		t.Fatalf("换了新话题不应判复读，ratio=%.2f phrase=%q", ov.Ratio, ov.Phrase)
	}
}

func TestFillerHits(t *testing.T) {
	hits := FillerHits("这波属于是笑死，真的是哈哈哈", DefaultBannedPhrases)
	if len(hits) < 3 {
		t.Fatalf("应命中多条套话，实际 %v", hits)
	}
	if len(FillerHits("刚翻到一张旧照片", DefaultBannedPhrases)) != 0 {
		t.Fatal("正常表达不应命中套话")
	}
}
