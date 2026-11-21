package chat

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"YaraFlow/internal/platform"
	"YaraFlow/internal/storage"
)

func TestBuildCompressionTurnsBindsSpeaker(t *testing.T) {
	base := time.Date(2026, 11, 2, 10, 51, 0, 0, time.Local).UnixMilli()
	mk := func(sender, text string, offset int64) *platform.ProcessedMessage {
		return &platform.ProcessedMessage{
			Content: text,
			OriginalMessage: platform.Message{
				SenderID:   sender,
				SenderName: sender,
				Timestamp:  base + offset,
			},
		}
	}
	s := NewChatSession("s1", "u1", "g1")
	s.SetBotIdentity("botqq", "助手甲")
	turns := s.buildCompressionTurns([]*platform.ProcessedMessage{
		mk("可乐", "你们下载一个3dmax", 0),
		mk("可乐", "都可以和我差不多", 5000),
		mk("月白清风", "我有啊", 26000),
		mk("botqq", "Live2D啦", 30000),
		mk("迁就", "我哭死", 40000),
	})
	if len(turns) != 4 {
		t.Fatalf("连续同人发言应合并成 4 轮，实际 %d", len(turns))
	}
	if turns[0].Speaker != "可乐" || turns[0].Start != "10:51" || len(turns[0].Lines) != 2 {
		t.Errorf("第一轮绑定错误: %+v", turns[0])
	}
	if turns[1].Speaker != "月白清风" || turns[3].Speaker != "迁就" {
		t.Errorf("后续轮次绑定错误: %+v %+v", turns[1], turns[3])
	}
	// bot 自己的发言要用会话里配置的昵称，而不是历史里可能过期的名字。
	if turns[2].Speaker != "助手甲" {
		t.Errorf("bot 轮次应使用配置昵称，实际 %+v", turns[2])
	}
}

func TestRenderCompressionRecordUsesTurnSpeaker(t *testing.T) {
	turns := []compressionTurn{
		{ID: "t1", Key: "a", Speaker: "可乐", Start: "10:51", End: "10:51"},
		{ID: "t2", Key: "b", Speaker: "月白清风", Start: "10:54", End: "10:54"},
	}
	parsed := parseCompressionRecord("话题：下载与分工\n" +
		"t1|建议下载3DMax，教程网上很多\n" +
		"t2|服饰配件分工（卡在可乐）\n" +
		"格式不对的行")
	got := renderCompressionRecord(parsed, turns)
	want := []string{
		"[10:51~10:54] 下载与分工",
		"- 可乐：建议下载3DMax，教程网上很多",
		"- 月白清风：服饰配件分工（卡在可乐）",
	}
	if len(got) != len(want) {
		t.Fatalf("渲染行数不对: %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("第 %d 行 = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestCompressionDoesNotTreatEveryFactAsPending(t *testing.T) {
	turns := []compressionTurn{{ID: "t1", Speaker: "可乐", Start: "16:26", End: "16:26"}}
	parsed := parseCompressionRecord("话题：Steam\n" +
		"t1|未定：回收橘子7可玩Steam游戏\n" +
		"t1|播放6410、点赞886、粉丝3937\n")
	got := renderCompressionRecord(parsed, turns)
	if len(got) != 2 {
		t.Fatalf("同一说话人的多条事实应合并成一行: %v", got)
	}
	if got[0] != "[16:26] Steam" {
		t.Errorf("话题标题错误: %v", got)
	}
	joined := strings.Join(got, "\n")
	if strings.Contains(joined, "未定：") {
		t.Errorf("话题区的事实不应被归成未定: %v", got)
	}
	if !strings.Contains(got[1], "回收橘子7可玩Steam游戏") || !strings.Contains(got[1], "播放6410") {
		t.Errorf("合并后的行应同时保留两条事实: %v", got[1])
	}
}

func TestSanitizeCompressionContentDropsVideoMetrics(t *testing.T) {
	in := "哔哩哔哩: 视频标题 https://b23.tv/abc [图片：封面截图，播放6410次，点赞886，UP主粉丝3937]"
	got := sanitizeCompressionContent(in)
	if strings.Contains(got, "6410") || strings.Contains(got, "886") || strings.Contains(got, "3937") {
		t.Errorf("播放/点赞/粉丝数字不应进入压缩输入: %q", got)
	}
	if strings.Contains(got, "https://") {
		t.Errorf("链接不应进入压缩输入: %q", got)
	}
	if !strings.Contains(got, "视频标题") || !strings.Contains(got, "[视频封面]") {
		t.Errorf("标题和视频封面标记应保留: %q", got)
	}
}

func TestCompressionDropsProtocolPlaceholder(t *testing.T) {
	turns := []compressionTurn{{ID: "t1", Speaker: "欧欧的鲸鲸", Start: "16:26", End: "16:26"}}
	parsed := parseCompressionRecord("话题：Steam\n" +
		"t1|未定：具体事项（卡在谁/等谁；不清楚写归属未确认）\n" +
		"t1|回收橘子7可玩Steam游戏（归属未确认）")
	got := renderCompressionRecord(parsed, turns)
	if len(got) == 0 {
		t.Fatal("不应把正常事实也丢掉")
	}
	joined := strings.Join(got, "\n")
	if strings.Contains(joined, "具体事项") || strings.Contains(joined, "归属未确认") {
		t.Errorf("协议说明文字不应进入摘要正文: %v", got)
	}
	if !strings.Contains(joined, "回收橘子7可玩Steam游戏") {
		t.Errorf("正常事实应保留: %v", got)
	}
}

func TestRenderCompressionRecordWithRoles(t *testing.T) {
	turns := []compressionTurn{
		{ID: "t1", Key: "a", Speaker: "甲", Start: "16:53", End: "16:53"},
		{ID: "t2", Key: "b", Speaker: "乙", Start: "16:54", End: "16:54"},
		{ID: "t3", Key: "c", Speaker: "丙", Start: "17:03", End: "17:03"},
	}
	parsed := parseCompressionRecord("话题：高空跳伞\n" +
		"t1|提：提出高空无伞跳伞「成功率100%」的说法\n" +
		"t2,t3|接：两人顺着调侃落地率100%，并补充这是唯一一例\n" +
		"t3|结：把它当成吹牛谈资\n")
	got := renderCompressionRecord(parsed, turns)
	want := []string{
		"[16:53~17:03] 高空跳伞",
		"- 提（甲）：提出高空无伞跳伞「成功率100%」的说法",
		"- 接（乙、丙）：两人顺着调侃落地率100%，并补充这是唯一一例",
		"- 结（丙）：把它当成吹牛谈资",
	}
	if len(got) != len(want) {
		t.Fatalf("渲染行数不对: %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("第 %d 行 = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestCompressionBudgetIsQuarterOfVisibleInput(t *testing.T) {
	turns := []compressionTurn{{ID: "t1", Key: "a", Speaker: "甲", Start: "16:00", End: "16:00", Lines: []string{strings.Repeat("话", 2000)}}}
	got := compressionBudgetForMessages(nil, turns)
	if got != compressionSummaryMaxRunes {
		t.Errorf("长输入的预算应封顶 %d，实际 %d", compressionSummaryMaxRunes, got)
	}
	short := []compressionTurn{{ID: "t1", Key: "a", Speaker: "甲", Start: "16:00", End: "16:00", Lines: []string{strings.Repeat("话", 100)}}}
	if b := compressionBudgetForMessages(nil, short); b >= 100 {
		t.Errorf("短输入的预算应明显小于输入，实际 %d", b)
	}
}

func TestCompressionKeepsTurnSpeakerForQuotedNames(t *testing.T) {
	turns := []compressionTurn{
		{ID: "t1", Key: "a", Speaker: "秋夜·将晓", Start: "20:00", End: "20:00"},
		{ID: "t2", Key: "b", Speaker: "语瞳", Start: "20:01", End: "20:01"},
		{ID: "t3", Key: "c", Speaker: "欧欧的鲸鲸", Start: "20:02", End: "20:02"},
	}
	parsed := parseCompressionRecord("话题：价格讨论\n" +
		"t1|提：语瞳提到促销价格诱人\n" +
		"t1|接：欧欧说豆包贵\n")
	got := renderCompressionRecord(parsed, turns)
	joined := strings.Join(got, "\n")
	// 这句是秋夜转述别人的话，说话人仍应是秋夜；不能因为正文出现语瞳/欧欧就改归属。
	if !strings.Contains(joined, "提（秋夜·将晓）") || !strings.Contains(joined, "接（秋夜·将晓）") {
		t.Errorf("引用别人名字不应改变 tN 绑定的说话人: %v", got)
	}
	if strings.Contains(joined, "提（语瞳）") || strings.Contains(joined, "接（欧欧的鲸鲸）") {
		t.Errorf("正文出现人名时不应被改归属: %v", got)
	}
}

func TestCompressionDoesNotConfuseSpeakerSubstring(t *testing.T) {
	turns := []compressionTurn{
		{ID: "t1", Key: "a", Speaker: "小鱼", Start: "20:00", End: "20:00"},
		{ID: "t2", Key: "b", Speaker: "小鱼干", Start: "20:01", End: "20:01"},
	}
	parsed := parseCompressionRecord("话题：昵称\n" + "t2|提：小鱼干说这个梗很好笑\n")
	got := renderCompressionRecord(parsed, turns)
	joined := strings.Join(got, "\n")
	if !strings.Contains(joined, "提（小鱼干）") {
		t.Errorf("正文出现“小鱼干”时不应错绑到“小鱼”: %v", got)
	}
}

func TestCompressionDropsMetaPending(t *testing.T) {
	turns := []compressionTurn{
		{ID: "t1", Key: "a", Speaker: "秋夜·将晓", Start: "20:00", End: "20:00"},
	}
	parsed := parseCompressionRecord("话题：价格讨论\n" +
		"t1|提：讨论促销价格\n" +
		"未定：\n" +
		"t1|促销价格是否被讨论确认\n")
	got := renderCompressionRecord(parsed, turns)
	joined := strings.Join(got, "\n")
	if strings.Contains(joined, "未定：") {
		t.Errorf("“是否被讨论确认”是伪未定，不应输出: %v", got)
	}
}

func TestCompressionIgnoresLegacyPending(t *testing.T) {
	turns := []compressionTurn{{ID: "t1", Key: "a", Speaker: "欧欧的鲸鲸", Start: "20:00", End: "20:00"}}
	parsed := parseCompressionRecord("话题：价格讨论\n" +
		"t1|提：讨论套餐\n" +
		"未定：\n" +
		"t1|锅底费用是否包含未确认\n" +
		"t1|是否要买这个套餐\n")
	got := renderCompressionRecord(parsed, turns)
	joined := strings.Join(got, "\n")
	if strings.Contains(joined, "未定：") {
		t.Errorf("「未定」不再是记忆分类，旧摘要里的未定段应被忽略: %v", got)
	}
	if !strings.Contains(joined, "讨论套餐") {
		t.Errorf("正常话题内容应保留: %v", got)
	}
}

func TestCompressionDropsFakePending(t *testing.T) {
	turns := []compressionTurn{{ID: "t1", Key: "a", Speaker: "欧欧的鲸鲸", Start: "20:32", End: "20:32"}}
	parsed := parseCompressionRecord("话题：吃饭\n" +
		"t1|提：欧欧询问那顿饭是否吃上\n" +
		"t1|接：无人回应\n" +
		"t1|接：没人回应这个梗\n")
	got := renderCompressionRecord(parsed, turns)
	joined := strings.Join(got, "\n")
	if strings.Contains(joined, "无人回应") {
		t.Errorf("只有“无人回应”的空行应丢掉: %v", got)
	}
	if !strings.Contains(joined, "没人回应这个梗") {
		t.Errorf("“没人回应这个梗”有信息量，应保留: %v", got)
	}
	if strings.Contains(joined, "欧欧询问") {
		t.Errorf("正文里重复的说话人前缀应被去掉: %v", got)
	}
}

func TestTrimCompressionRecordKeepsNewestBlock(t *testing.T) {
	lines := []string{
		"[10:50~10:52] 早期话题",
		"- A：很早的寒暄",
		"- B：很早的重复确认",
		"[10:55] 新话题",
		"- A：教程由谁负责",
	}
	got := trimCompressionRecord(lines, 40)
	if len(got) == 0 {
		t.Fatal("不应全部裁掉")
	}
	joined := strings.Join(got, "\n")
	if !strings.Contains(joined, "新话题") || !strings.Contains(joined, "教程由谁负责") {
		t.Errorf("预算不足时应优先保留最新的话题块: %v", got)
	}
	if strings.Contains(joined, "早期话题") {
		t.Errorf("陈旧话题应被裁掉: %v", got)
	}
}

func TestCompressionDropsVaguePending(t *testing.T) {
	turns := []compressionTurn{{ID: "t1", Key: "a", Speaker: "语瞳", Start: "22:42", End: "22:42"}}
	parsed := parseCompressionRecord("话题：吃饭\n" +
		"t1|提：问能不能去家里吃饭\n" +
		"未定：\n" +
		"t1|应该还在，但未确认位置\n")
	got := renderCompressionRecord(parsed, turns)
	joined := strings.Join(got, "\n")
	if strings.Contains(joined, "未确认位置") {
		t.Errorf("只有模糊状态、没法跟进的事项不应进入未定: %v", got)
	}
}

func TestCompressionNoMemoryReplyIsValid(t *testing.T) {
	for _, raw := range []string{"无", "无。", "话题：无", "没有值得记录的内容"} {
		if !isNoCompressionMemory(raw) {
			t.Errorf("%q 应被识别为“没有值得留下的记忆”", raw)
		}
	}
	if isNoCompressionMemory("话题：吃饭\n- 说好周末一起吃饭") {
		t.Error("正常记忆点不应被误判为“无”")
	}
}

func TestTrimCompressionPrefersNewestBlocks(t *testing.T) {
	lines := []string{
		"未定：",
		"- [10:00] A：旧的不确定事项",
		"[11:00] 新约定",
		"- 定（A）：说好周末一起去看电影",
	}
	got := trimCompressionRecord(lines, 35)
	joined := strings.Join(got, "\n")
	if strings.Contains(joined, "旧的不确定事项") {
		t.Errorf("预算不足时应先裁掉陈旧的未定块: %v", got)
	}
	if !strings.Contains(joined, "新约定") {
		t.Errorf("最新的记忆块应优先保留: %v", got)
	}
}

func TestJoinCompressionDropsStalePending(t *testing.T) {
	existing := "未定：\n- [10:00] A：应该还在，但未确认位置\n[09:00] 旧话题\n- A：旧内容"
	got := joinCompressionRecord(existing, []string{"[11:00] 新话题", "- A：新内容"}, 300)
	if strings.Contains(got, "未确认位置") {
		t.Errorf("新记忆进来时旧未定应被丢弃: %q", got)
	}
	if !strings.Contains(got, "旧话题") || !strings.Contains(got, "新话题") {
		t.Errorf("正常话题应保留: %q", got)
	}
}

func TestCompressionDropsUnansweredQuestionTopic(t *testing.T) {
	turns := []compressionTurn{{ID: "t1", Key: "a", Speaker: "语瞳", Start: "22:47", End: "22:47"}}
	parsed := parseCompressionRecord("话题：请求吃饭\n" +
		"t1|提：能否去你家吃饭，就一碗！\n")
	if got := renderCompressionRecord(parsed, turns); len(got) != 0 {
		t.Fatalf("只有一句悬空提问、没人接也没有结论，不应成为记忆点: %v", got)
	}
}

func TestCompressionKeepsAnsweredQuestionTopic(t *testing.T) {
	turns := []compressionTurn{
		{ID: "t1", Key: "a", Speaker: "语瞳", Start: "22:47", End: "22:47"},
		{ID: "t2", Key: "b", Speaker: "钛宇星光阁", Start: "22:48", End: "22:48"},
	}
	parsed := parseCompressionRecord("话题：周末吃饭\n" +
		"t1|提：问周末能不能去家里吃饭\n" +
		"t2|结：说好周六晚上过去\n")
	got := renderCompressionRecord(parsed, turns)
	joined := strings.Join(got, "\n")
	if !strings.Contains(joined, "说好周六晚上过去") {
		t.Fatalf("有明确结论的提问应保留: %v", got)
	}
}

func TestSanitizeCompressionSummaryCleansLegacySummary(t *testing.T) {
	in := "未定：\n" +
		"- [22:42] 语瞳：应该还在，但未确认位置\n" +
		"[22:47] 请求吃饭\n" +
		"- 提（语瞳）：能否去你家吃饭，就一碗！\n" +
		"[22:55] 周末安排\n" +
		"- 结（钛宇星光阁）：说好周六晚上过去\n" +
		"- 钛宇星光阁：记下来吧。；@钛宇-月华"
	got := sanitizeCompressionSummary(in)
	if strings.Contains(got, "未定") || strings.Contains(got, "未确认位置") {
		t.Errorf("旧未定碎片应被清掉: %q", got)
	}
	if strings.Contains(got, "能否去你家吃饭") {
		t.Errorf("只有悬空提问的话题块应被清掉: %q", got)
	}
	if strings.Contains(got, "记下来吧") {
		t.Errorf("纯附和/@ 行应被清掉: %q", got)
	}
	if !strings.Contains(got, "说好周六晚上过去") {
		t.Errorf("有效结论应保留: %q", got)
	}
}

func TestNewChatSession(t *testing.T) {
	s := NewChatSession("s1", "u1", "g1")
	if s.SessionID != "s1" {
		t.Errorf("SessionID = %s, want s1", s.SessionID)
	}
	if s.UserID != "u1" {
		t.Errorf("UserID = %s, want u1", s.UserID)
	}
	if s.GroupID != "g1" {
		t.Errorf("GroupID = %s, want g1", s.GroupID)
	}
	if s.Context.RecentMessages == nil {
		t.Error("RecentMessages should not be nil")
	}
	if s.AcceptFormats == nil {
		t.Error("AcceptFormats should not be nil")
	}
	if s.LastActiveTime.IsZero() {
		t.Error("LastActiveTime should not be zero")
	}
}

func TestChatSessionUpdateActiveTime(t *testing.T) {
	s := NewChatSession("s1", "u1", "g1")
	oldTime := s.LastActiveTime
	time.Sleep(10 * time.Millisecond)
	s.UpdateActiveTime()
	if !s.LastActiveTime.After(oldTime) {
		t.Error("LastActiveTime should be updated")
	}
}

func TestChatSessionCheckTypes(t *testing.T) {
	s := NewChatSession("s1", "u1", "g1")
	if !s.CheckTypes([]string{"text"}) {
		t.Error("should accept text")
	}
	if !s.CheckTypes([]string{"image"}) {
		t.Error("should accept image")
	}
	if s.CheckTypes([]string{"voice"}) {
		t.Error("should not accept voice by default")
	}
	if !s.CheckTypes([]string{"text", "voice"}) {
		t.Error("should accept text even if voice is also present")
	}
}

func TestChatSessionSetContext(t *testing.T) {
	s := NewChatSession("s1", "u1", "g1")
	msg := &platform.ProcessedMessage{
		Content: "hello",
		OriginalMessage: platform.Message{
			SenderID:   "u1",
			SenderName: "test",
			Timestamp:  time.Now().UnixMilli(),
		},
	}
	s.SetContext(msg)
	if len(s.Context.RecentMessages) != 1 {
		t.Fatalf("expected 1 message, got %d", len(s.Context.RecentMessages))
	}
	if s.Context.RecentMessages[0].Content != "hello" {
		t.Errorf("expected 'hello', got '%s'", s.Context.RecentMessages[0].Content)
	}
}

func TestChatSessionGetContextSummary(t *testing.T) {
	s := NewChatSession("s1", "u1", "g1")
	msg := &platform.ProcessedMessage{
		Content: "hello",
		OriginalMessage: platform.Message{
			SenderID:   "u1",
			SenderName: "test",
			Timestamp:  time.Now().UnixMilli(),
		},
	}
	s.SetContext(msg)
	summary := s.GetContextSummary("", "")
	if summary == "" {
		t.Error("context summary should not be empty")
	}
}

func TestChatSessionGetContextSummaryWithBot(t *testing.T) {
	s := NewChatSession("s1", "u1", "g1")
	msg := &platform.ProcessedMessage{
		Content: "hello",
		OriginalMessage: platform.Message{
			SenderID:   "bot123",
			SenderName: "bot",
			Timestamp:  time.Now().UnixMilli(),
		},
	}
	s.SetContext(msg)
	summary := s.GetContextSummary("bot123", "bot")
	if summary == "" {
		t.Error("context summary should not be empty")
	}
}

func TestChatManagerGetOrCreateSession(t *testing.T) {
	cm := &ChatManager{
		sessions:     make(map[string]*ChatSession),
		lastMessages: make(map[string]*platform.Message),
	}
	s := cm.GetOrCreateSession("s1", "u1", "g1")
	if s == nil {
		t.Fatal("session should not be nil")
	}
	if s.SessionID != "s1" {
		t.Errorf("SessionID = %s, want s1", s.SessionID)
	}
	s2 := cm.GetOrCreateSession("s1", "u1", "g1")
	if s != s2 {
		t.Error("should return the same session")
	}
}

func TestChatManagerGetSession(t *testing.T) {
	cm := &ChatManager{
		sessions:     make(map[string]*ChatSession),
		lastMessages: make(map[string]*platform.Message),
	}
	cm.GetOrCreateSession("s1", "u1", "g1")
	s, ok := cm.GetSession("s1")
	if !ok {
		t.Fatal("session should exist")
	}
	if s.SessionID != "s1" {
		t.Errorf("SessionID = %s, want s1", s.SessionID)
	}
	_, ok = cm.GetSession("nonexistent")
	if ok {
		t.Error("nonexistent session should not be found")
	}
}

func TestChatManagerRemoveSession(t *testing.T) {
	cm := &ChatManager{
		sessions:     make(map[string]*ChatSession),
		lastMessages: make(map[string]*platform.Message),
	}
	cm.GetOrCreateSession("s1", "u1", "g1")
	cm.RemoveSession("s1")
	_, ok := cm.GetSession("s1")
	if ok {
		t.Error("session should be removed")
	}
}

func TestChatManagerGetSessionCount(t *testing.T) {
	cm := &ChatManager{
		sessions:     make(map[string]*ChatSession),
		lastMessages: make(map[string]*platform.Message),
	}
	if cm.GetSessionCount() != 0 {
		t.Errorf("expected 0, got %d", cm.GetSessionCount())
	}
	cm.GetOrCreateSession("s1", "u1", "g1")
	cm.GetOrCreateSession("s2", "u2", "g2")
	if cm.GetSessionCount() != 2 {
		t.Errorf("expected 2, got %d", cm.GetSessionCount())
	}
}

func TestChatManagerLastMessage(t *testing.T) {
	cm := &ChatManager{
		sessions:     make(map[string]*ChatSession),
		lastMessages: make(map[string]*platform.Message),
	}
	msg := &platform.Message{
		ID:       "m1",
		SenderID: "u1",
		Content:  "hello",
	}
	cm.UpdateLastMessage("s1", msg)
	got, ok := cm.GetLastMessage("s1")
	if !ok {
		t.Fatal("last message should exist")
	}
	if got.Content != "hello" {
		t.Errorf("expected 'hello', got '%s'", got.Content)
	}
	_, ok = cm.GetLastMessage("nonexistent")
	if ok {
		t.Error("nonexistent last message should not be found")
	}
}

func TestChatManagerCleanupInactiveSessions(t *testing.T) {
	cm := &ChatManager{
		sessions:     make(map[string]*ChatSession),
		lastMessages: make(map[string]*platform.Message),
	}
	s := cm.GetOrCreateSession("s1", "u1", "g1")
	s.LastActiveTime = time.Now().Add(-2 * time.Hour)
	cm.cleanupInactiveSessions(1 * time.Hour)
	_, ok := cm.GetSession("s1")
	if ok {
		t.Error("inactive session should be cleaned up")
	}
}

func TestMessageFilterCheckBanWords(t *testing.T) {
	mf := &MessageFilter{
		banWords: []string{"bad", "evil"},
		banRegex: make([]*regexp.Regexp, 0),
	}
	result := mf.CheckBanWords("hello world")
	if !result.Allowed {
		t.Error("clean content should be allowed")
	}
	result = mf.CheckBanWords("this is bad content")
	if result.Allowed {
		t.Error("content with ban word should be blocked")
	}
	if result.FilteredBy != "ban_words" {
		t.Errorf("FilteredBy = %s, want ban_words", result.FilteredBy)
	}
}

func TestMessageFilterAddRemoveBanWord(t *testing.T) {
	mf := &MessageFilter{
		banWords: make([]string, 0),
		banRegex: make([]*regexp.Regexp, 0),
	}
	mf.AddBanWord("test")
	words := mf.GetBanWords()
	if len(words) != 1 || words[0] != "test" {
		t.Errorf("expected ['test'], got %v", words)
	}
	mf.AddBanWord("test")
	if len(mf.GetBanWords()) != 1 {
		t.Error("duplicate ban word should not be added")
	}
	mf.RemoveBanWord("test")
	if len(mf.GetBanWords()) != 0 {
		t.Error("ban word should be removed")
	}
}

func TestMessageFilterAddRemoveBanRegex(t *testing.T) {
	mf := &MessageFilter{
		banWords: make([]string, 0),
		banRegex: make([]*regexp.Regexp, 0),
	}
	err := mf.AddBanRegex(`\d{3}-\d{4}`)
	if err != nil {
		t.Fatalf("adding valid regex should not error: %v", err)
	}
	patterns := mf.GetBanRegexPatterns()
	if len(patterns) != 1 {
		t.Fatalf("expected 1 pattern, got %d", len(patterns))
	}
	err = mf.AddBanRegex(`\d{3}-\d{4}`)
	if err != nil {
		t.Fatalf("adding duplicate regex should not error: %v", err)
	}
	if len(mf.GetBanRegexPatterns()) != 1 {
		t.Error("duplicate regex pattern should not be added")
	}
	mf.RemoveBanRegex(`\d{3}-\d{4}`)
	if len(mf.GetBanRegexPatterns()) != 0 {
		t.Error("regex pattern should be removed")
	}
}

func TestMessageFilterInvalidRegex(t *testing.T) {
	mf := &MessageFilter{
		banWords: make([]string, 0),
		banRegex: make([]*regexp.Regexp, 0),
	}
	err := mf.AddBanRegex(`[invalid`)
	if err == nil {
		t.Error("invalid regex should return error")
	}
}

func TestMessageFilterCheckBanRegex(t *testing.T) {
	mf := &MessageFilter{
		banWords: make([]string, 0),
		banRegex: make([]*regexp.Regexp, 0),
	}
	_ = mf.AddBanRegex(`\d{3}-\d{4}`)
	result := mf.CheckBanRegex("hello")
	if !result.Allowed {
		t.Error("clean content should be allowed")
	}
	result = mf.CheckBanRegex("call 123-4567")
	if result.Allowed {
		t.Error("matching content should be blocked")
	}
}

func TestCalculateSessionIDDeterministic(t *testing.T) {
	msg1 := &platform.Message{
		SenderID: "u1",
		GroupID:  "g1",
	}
	msg2 := &platform.Message{
		SenderID: "u1",
		GroupID:  "g1",
	}
	id1 := CalculateSessionID(msg1)
	id2 := CalculateSessionID(msg2)
	if id1 != id2 {
		t.Errorf("same input should produce same ID: %s vs %s", id1, id2)
	}
}

func TestCalculateSessionIDDifferent(t *testing.T) {
	msg1 := &platform.Message{SenderID: "u1", GroupID: "g1"}
	msg2 := &platform.Message{SenderID: "u2", GroupID: "g1"}
	if CalculateSessionID(msg1) != CalculateSessionID(msg2) {
		t.Error("same group should produce same session ID regardless of user")
	}
	msg3 := &platform.Message{SenderID: "u1", GroupID: "g2"}
	if CalculateSessionID(msg1) == CalculateSessionID(msg3) {
		t.Error("different groups should produce different IDs")
	}
}

func TestSessionIDForMessageLocalUsesChatKey(t *testing.T) {
	local := &platform.Message{SenderID: "accept_user", Platform: "local"}
	if got := SessionIDForMessage(local); got != "local:accept_user" {
		t.Fatalf("本地私聊会话 id 应与 ChatManager 一致，实际 %s", got)
	}
	group := &platform.Message{SenderID: "u1", GroupID: "g1", Platform: "qq"}
	if got := SessionIDForMessage(group); got != CalculateSessionID(group) {
		t.Fatalf("群聊仍应使用哈希会话 id: %s", got)
	}
	if SessionIDForMessage(nil) != "" {
		t.Fatal("nil 消息应返回空会话 id")
	}
}

func TestCalculateSessionIDWithInfo(t *testing.T) {
	info1 := &SessionInfo{Platform: "qq", UserID: "u1", GroupID: "g1"}
	info2 := &SessionInfo{Platform: "qq", UserID: "u1", GroupID: "g1"}
	id1 := CalculateSessionIDWithInfo(info1)
	id2 := CalculateSessionIDWithInfo(info2)
	if id1 != id2 {
		t.Errorf("same info should produce same ID: %s vs %s", id1, id2)
	}
	if id1 == "" {
		t.Error("session ID should not be empty")
	}
}

func TestIsGroupChat(t *testing.T) {
	if !IsGroupChat("g1") {
		t.Error("non-empty groupID should be group chat")
	}
	if IsGroupChat("") {
		t.Error("empty groupID should be private chat")
	}
}

func TestGetUserIdentifier(t *testing.T) {
	id := GetUserIdentifier("u1", "g1")
	if id != "u1@g1" {
		t.Errorf("expected 'u1@g1', got '%s'", id)
	}
	id = GetUserIdentifier("u1", "")
	if id != "u1" {
		t.Errorf("expected 'u1', got '%s'", id)
	}
}

func TestGenerateMessageID(t *testing.T) {
	id1 := GenerateMessageID(1000, "u1")
	id2 := GenerateMessageID(1000, "u1")
	if id1 != id2 {
		t.Errorf("same input should produce same ID: %s vs %s", id1, id2)
	}
	if len(id1) != 16 {
		t.Errorf("message ID should be 16 hex chars, got %d", len(id1))
	}
	id3 := GenerateMessageID(1001, "u1")
	if id1 == id3 {
		t.Error("different timestamps should produce different IDs")
	}
}

// 被引用图片消息已滚出上下文时，仍应分配全局序号和描述，而不是只剩 [图片]。
func TestContextIncludesOutOfContextQuotedImage(t *testing.T) {
	if err := storage.Init(filepath.Join(t.TempDir(), "chat_test.db")); err != nil {
		t.Fatalf("初始化测试数据库失败: %v", err)
	}
	t.Cleanup(storage.Close)

	now := time.Now().UnixMilli()
	if err := storage.SaveMessage(storage.MessageRecord{
		MessageID:         "m-old",
		PlatformMessageID: "p-old",
		Platform:          "lunar",
		SenderID:          "u1",
		SenderName:        "月白清风",
		GroupID:           "g1",
		Content:           "[图片：一个银色长发的少女]",
		Direction:         "in",
		HasImage:          true,
		Timestamp:         now - 1000,
		ImageURLs:         []string{"https://example.com/a.png"},
	}); err != nil {
		t.Fatalf("保存被引用消息失败: %v", err)
	}

	if err := storage.SaveMessage(storage.MessageRecord{
		MessageID:         "m-old2",
		PlatformMessageID: "p-old2",
		Platform:          "lunar",
		SenderID:          "u1",
		SenderName:        "月白清风",
		GroupID:           "g1",
		Content:           "[图片：一张黑白猫的照片]",
		Direction:         "in",
		HasImage:          true,
		Timestamp:         now - 500,
		// 老数据没有 image_urls，验证描述兜底 + 仍能编号
	}); err != nil {
		t.Fatalf("保存老图片消息失败: %v", err)
	}

	s := NewChatSession("s1", "u1", "g1")
	s.Context.RecentMessages = []*platform.ProcessedMessage{
		{
			Content: "[回复 月白清风：[图片]，说：这是你吗",
			OriginalMessage: platform.Message{
				ID:                "m-new",
				PlatformMessageID: "p-new",
				Platform:          "lunar",
				SenderID:          "u2",
				SenderName:        "群友",
				GroupID:           "g1",
				ReplyMessageID:    "p-old",
				Timestamp:         now,
			},
		},
		{
			Content: "[回复 月白清风：[图片]，说：那这张呢",
			OriginalMessage: platform.Message{
				ID:                "m-new2",
				PlatformMessageID: "p-new2",
				Platform:          "lunar",
				SenderID:          "u2",
				SenderName:        "群友",
				GroupID:           "g1",
				ReplyMessageID:    "p-old2",
				Timestamp:         now + 1000,
			},
		},
	}

	summary := s.GetContextSummaryWithUnread("", "", 0)
	if !strings.Contains(summary, "[图片1：一个银色长发的少女]") {
		t.Fatalf("引用里应带上图片序号与描述，实际: %s", summary)
	}
	if !strings.Contains(summary, "[图片2：一张黑白猫的照片]") {
		t.Fatalf("老数据没有图片URL时也应编号并补上描述，实际: %s", summary)
	}

	urls := s.GetGlobalImageURLs()
	if len(urls) != 2 || urls[0] != "https://example.com/a.png" || urls[1] != "" {
		t.Fatalf("全局图片列表应与编号对齐（老数据用空URL占位），实际: %v", urls)
	}
}

// 引用已滚出上下文的旧消息时，旧消息的补号不能占用可见消息的序号：
// 文本摘要与结构化聊天记录的短ID必须一一对应，否则 Planner 引用回复会指错消息。
func TestShortIDMappingMatchesStructuredContext(t *testing.T) {
	if err := storage.Init(filepath.Join(t.TempDir(), "chat_idmap_test.db")); err != nil {
		t.Fatalf("初始化测试数据库失败: %v", err)
	}
	t.Cleanup(storage.Close)

	now := time.Now().UnixMilli()
	if err := storage.SaveMessage(storage.MessageRecord{
		MessageID:         "m-old",
		PlatformMessageID: "p-old",
		Platform:          "lunar",
		SenderID:          "u1",
		SenderName:        "月白清风",
		GroupID:           "g1",
		Content:           "没去搞罢了",
		Direction:         "in",
		Timestamp:         now - 5000,
	}); err != nil {
		t.Fatalf("保存被引用旧消息失败: %v", err)
	}

	s := NewChatSession("s1", "u1", "g1")
	s.Context.RecentMessages = []*platform.ProcessedMessage{
		{
			Content: "[回复 月白清风：没去搞罢了]，说：搞我也没用啊",
			OriginalMessage: platform.Message{
				ID:                "m-new",
				PlatformMessageID: "p-new",
				Platform:          "lunar",
				SenderID:          "u2",
				SenderName:        "千梦冰",
				GroupID:           "g1",
				ReplyMessageID:    "p-old",
				Timestamp:         now,
			},
		},
		{
			Content: "baka，又引用错了",
			OriginalMessage: platform.Message{
				ID:                "m-new2",
				PlatformMessageID: "p-new2",
				Platform:          "lunar",
				SenderID:          "u3",
				SenderName:        "秋夜·将晓",
				GroupID:           "g1",
				Timestamp:         now + 1000,
			},
		},
	}

	summary := s.GetContextSummaryWithUnread("", "", 0)
	// 可见消息先编号：第一条 m1；旧消息补号为 m3（两条可见消息之后）
	if !strings.Contains(summary, "[m1, 回复m3]") {
		t.Fatalf("可见消息应保持 m1 编号、旧消息补号在可见编号之后，实际: %s", summary)
	}

	msgs := s.GetContextMessages("")
	if len(msgs) != 2 || !strings.HasPrefix(msgs[0].Content, "[m1] ") || !strings.HasPrefix(msgs[1].Content, "[m2] ") {
		t.Fatalf("结构化聊天记录短ID应为 m1/m2，实际: %+v", msgs)
	}

	mapping := s.GetMessageIDMapping()
	if mapping["m1"] != "p-new" {
		t.Fatalf("m1 应指向触发消息 p-new，实际: %q", mapping["m1"])
	}
	if mapping["m2"] != "p-new2" {
		t.Fatalf("m2 应指向 p-new2，实际: %q", mapping["m2"])
	}
	if mapping["m3"] != "p-old" {
		t.Fatalf("旧消息应补号到 m3，实际: %q", mapping["m3"])
	}
}

// TestParseFactStyleCompression 验证事实型摘要（tN|记：事实）能解析并渲染成「人名：事实」。
func TestParseFactStyleCompression(t *testing.T) {
	turns := []compressionTurn{
		{ID: "t1", Start: "13:03", End: "13:03", Speaker: "甲", Lines: []string{"周六去茶馆吗"}},
		{ID: "t2", Start: "13:04", End: "13:04", Speaker: "乙", Lines: []string{"行，就周六晚上"}},
	}
	parsed := parseCompressionRecord("话题：周末聚会\nt1,t2|记：约好周六晚上去茶馆")
	if len(parsed.Topics) != 1 || len(parsed.Topics[0].Items) != 1 {
		t.Fatalf("应解析出 1 个话题 1 条事实，实际: %+v", parsed)
	}
	lines := renderCompressionRecord(parsed, turns)
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "约好周六晚上去茶馆") {
		t.Fatalf("事实正文丢失: %q", joined)
	}
	if strings.Contains(joined, "提（") || strings.Contains(joined, "记（") {
		t.Fatalf("事实型摘要不应渲染角色标记: %q", joined)
	}
	if !strings.Contains(joined, "甲、乙") {
		t.Fatalf("多人事实应带两位说话人: %q", joined)
	}
}

// TestJoinCompressionRecordDedupes 验证旧摘要角色前缀被剥离，重复事实只保留一条。
// TestRenderFlatCompressionLines 验证无话题标题时输出扁平行，每条带自己的时间。
func TestRenderFlatCompressionLines(t *testing.T) {
	turns := []compressionTurn{
		{ID: "t1", Start: "13:03", End: "13:03", Speaker: "甲", Lines: []string{"周六去茶馆吗"}},
		{ID: "t2", Start: "13:04", End: "13:04", Speaker: "乙", Lines: []string{"行，就周六晚上"}},
	}
	parsed := parseCompressionRecord("t1,t2|记：约好周六晚上去茶馆")
	lines := renderCompressionRecord(parsed, turns)
	if len(lines) != 1 {
		t.Fatalf("扁平行应只输出一条，实际: %#v", lines)
	}
	if !strings.HasPrefix(lines[0], "- [13:03] 甲、乙：") {
		t.Fatalf("扁平行应带时间和说话人前缀: %q", lines[0])
	}
	if strings.Contains(lines[0], "对话") {
		t.Fatalf("扁平行不应出现占位话题标题: %q", lines[0])
	}
}

func TestJoinCompressionRecordDedupes(t *testing.T) {
	existing := "[13:17] 绘画约定\n- 结（钛宇-月华）：答应发图"
	newLines := []string{"[13:17] 绘画约定", "- 钛宇-月华：答应发图"}
	got := joinCompressionRecord(existing, newLines, 400)
	if strings.Contains(got, "结（") {
		t.Fatalf("旧角色前缀应被剥离: %q", got)
	}
	if n := strings.Count(got, "答应发图"); n != 1 {
		t.Fatalf("重复事实应只保留一条，实际 %d 条: %q", n, got)
	}
}

func TestFilterLowValueCompressionLines(t *testing.T) {
	lines := []string{
		"话题：闲聊",
		"- 提（甲）：收到",
		"- 结（乙）：好的",
		"话题：周末聚会",
		"- 结（甲）：约好周六晚上去茶馆",
	}
	got := filterLowValueCompressionLines(lines)
	joined := strings.Join(got, "\n")
	if strings.Contains(joined, "收到") {
		t.Fatalf("纯附和块应被整块过滤，实际保留: %q", joined)
	}
	if !strings.Contains(joined, "茶馆") {
		t.Fatalf("正常约定话题应保留，实际: %q", joined)
	}
}

// TestSanitizeCompressionSummaryStripsRestoreHeaderAndTurnRefs 验证旧摘要里的回灌标题
// 和提示词轮次引用不会出现在注入内容里。
func TestSanitizeCompressionSummaryStripsRestoreHeaderAndTurnRefs(t *testing.T) {
	in := "（上次在这个群聊到 11-16 05:17，当时的印象）\n" +
		"（上次在这个群聊到 11-16 02:42，当时的印象）\n" +
		"- [00:12] 秋夜·将晓、千梦冰：闲鱼上有分期套现的K100手机。\n" +
		"- [00:14] 秋夜·将晓：使用天玑9300+芯片且拒绝更换手机；t6,t7|记：千梦冰建议保持现有手机，因平板散热条件更优"
	got := sanitizeCompressionSummary(in)
	if strings.Contains(got, "当时的印象") {
		t.Fatalf("回灌标题不应保留: %q", got)
	}
	if strings.Contains(got, "t6,t7|") || strings.Contains(got, "记：") {
		t.Fatalf("提示词轮次引用不应出现在正文: %q", got)
	}
	if !strings.Contains(got, "千梦冰建议保持现有手机") {
		t.Fatalf("轮次引用后的正文应保留: %q", got)
	}
	if !strings.Contains(got, "分期套现的K100手机") {
		t.Fatalf("正常事实行应保留: %q", got)
	}
}

// TestSanitizeCompressionSummaryCapsFlatLines 验证扁平摘要按条裁剪到预算内。
func TestSanitizeCompressionSummaryCapsFlatLines(t *testing.T) {
	var lines []string
	for i := 1; i <= 20; i++ {
		lines = append(lines, fmt.Sprintf("- [10:%02d] 甲：第 %d 条约定，周末一起去镇上吃饭", i, i))
	}
	got := sanitizeCompressionSummary(strings.Join(lines, "\n"))
	if n := len([]rune(got)); n > compressionSummaryMaxRunes {
		t.Fatalf("摘要超出预算: %d > %d", n, compressionSummaryMaxRunes)
	}
	if !strings.Contains(got, "第 20 条") {
		t.Fatalf("最新的记录应保留: %q", got)
	}
	if strings.Contains(got, "第 1 条") {
		t.Fatalf("最旧的记录应被裁掉: %q", got)
	}
}

// TestGetOrCreateSessionRestoresSummaryWithoutHeader 验证冷场回灌只存正文，
// 标题由注入时按 SummaryRestoredAt 渲染一次。
func TestGetOrCreateSessionRestoresSummaryWithoutHeader(t *testing.T) {
	cm := &ChatManager{
		sessions:     make(map[string]*ChatSession),
		lastMessages: make(map[string]*platform.Message),
		retained: map[string]retainedSummary{
			"g1": {
				Summary:    "（上次在这个群聊到 11-16 05:17，当时的印象）\n- [00:12] 甲：约定周六见",
				LastActive: time.Now(),
			},
		},
	}
	s := cm.GetOrCreateSession("g1", "", "g1")
	if strings.Contains(s.ContextSummary, "当时的印象") {
		t.Fatalf("摘要正文不应包含回灌标题: %q", s.ContextSummary)
	}
	if s.SummaryRestoredAt.IsZero() {
		t.Fatal("回灌后应记录上次聊天时间")
	}
	injected := s.GetContextSummary("", "")
	if strings.Count(injected, "当时的印象") != 1 {
		t.Fatalf("注入时应只渲染一次回灌标题: %q", injected)
	}

	// 再次冷场淘汰后再回来，标题不能叠加。
	cm.retainSummary("g1", s)
	s2 := cm.GetOrCreateSession("g1", "", "g1")
	injected2 := s2.GetContextSummary("", "")
	if strings.Count(injected2, "当时的印象") != 1 {
		t.Fatalf("二次回灌后标题不应嵌套: %q", injected2)
	}
}

// TestParseCompressionDropsInlineTurnRefs 验证模型把轮次引用抄进正文时会清掉。
func TestParseCompressionDropsInlineTurnRefs(t *testing.T) {
	turns := []compressionTurn{
		{ID: "t6", Start: "00:14", End: "00:14", Speaker: "秋夜·将晓", Lines: []string{"使用天玑9300+芯片"}},
		{ID: "t7", Start: "00:14", End: "00:14", Speaker: "千梦冰", Lines: []string{"建议保持现有手机"}},
	}
	parsed := parseCompressionRecord("t6|使用天玑9300+芯片且拒绝更换手机；t6,t7|记：千梦冰建议保持现有手机")
	lines := renderCompressionRecord(parsed, turns)
	joined := strings.Join(lines, "\n")
	if strings.Contains(joined, "t6,t7|") || strings.Contains(joined, "记：") {
		t.Fatalf("正文不应带轮次引用或记前缀: %q", joined)
	}
	if !strings.Contains(joined, "千梦冰建议保持现有手机") {
		t.Fatalf("轮次引用后的正文应保留: %q", joined)
	}
}
