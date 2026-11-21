package memory

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"YaraFlow/internal/llm"
)

type fakeChat struct {
	reply            string
	replies          []string
	repairReply      string
	judgeReply       string
	consolidateReply string
	err              error
	calls            int
}

func (f *fakeChat) Chat(msgs []llm.ChatMessage) (string, error) {
	f.calls++
	if len(msgs) > 0 && strings.Contains(msgs[0].Content, "事实整理器") {
		return f.consolidateReply, f.err
	}
	if len(msgs) > 0 && strings.Contains(msgs[len(msgs)-1].Content, `"candidates"`) {
		if f.judgeReply != "" {
			return f.judgeReply, f.err
		}
		ids := candidateIDsFromPrompt(msgs[len(msgs)-1].Content)
		parts := make([]string, 0, len(ids))
		for _, id := range ids {
			parts = append(parts, fmt.Sprintf(`{"id":%q,"action":"keep"}`, id))
		}
		return `{"decisions":[` + strings.Join(parts, ",") + `]}`, f.err
	}
	if len(msgs) > 0 && strings.Contains(msgs[0].Content, "只修复 JSON") {
		return f.repairReply, f.err
	}
	if len(f.replies) > 0 {
		reply := f.replies[0]
		f.replies = f.replies[1:]
		return reply, f.err
	}
	return f.reply, f.err
}

func candidateIDsFromPrompt(s string) []string {
	var ids []string
	for i := 0; ; {
		j := strings.Index(s[i:], `"id":"f`)
		if j < 0 {
			break
		}
		j += i + len(`"id":"`)
		k := strings.Index(s[j:], `"`)
		if k < 0 {
			break
		}
		ids = append(ids, s[j:j+k])
		i = j + k
	}
	return ids
}

func seedMessages(t *testing.T, m *Memory) {
	t.Helper()
	mustExec(t, m, `INSERT INTO messages(id, group_id, sender_id, sender_name, content, direction, timestamp) VALUES
		(1,'100','p1','阿红','大家好，我叫阿红，今年 25 岁。','in',1000),
		(2,'100','p1','阿红','我特别喜欢吃火锅，周末常去。','in',2000)`)
}

func queueAll(t *testing.T, m *Memory, ids ...int64) {
	t.Helper()
	msgs := make([]Message, 0, len(ids))
	for _, id := range ids {
		msgs = append(msgs, Message{ID: id, Scope: ScopeFor("100", "p1")})
	}
	if err := m.Ingest(context.Background(), msgs); err != nil {
		t.Fatalf("Ingest 失败: %v", err)
	}
}

const goodExtraction = `{
  "facts": [
    {"msg_id":1,"person_id":"","person_name":"阿红","key":"姓名","value":"阿红","evidence":"我叫阿红","confidence":0.95},
    {"msg_id":1,"person_id":"p1","person_name":"阿红","key":"年龄","value":"25","evidence":"今年 25 岁","confidence":0.9},
    {"msg_id":2,"person_id":"p1","person_name":"阿红","key":"喜欢_食物","value":"火锅","evidence":"喜欢吃火锅","confidence":0.9}
  ],
  "episodes": [
    {"msg_ids":[2],"summary":"阿红说周末常去吃火锅","evidence":"周末常去","importance":0.6,"subject_role":"human","owner_person_id":"p1"}
  ]
}`

// 写入链路：入队 → 抽取 → 三道闸 → 落事实/情景 → 成员与画像投影。
func TestIngestPipelineWritesFactsEpisodesProfile(t *testing.T) {
	m := openTestMemory(t, nil)
	seedMessages(t, m)
	chat := &fakeChat{reply: goodExtraction}
	m.SetChatModel(chat)

	queueAll(t, m, 1, 2)
	m.processPending(context.Background())

	if chat.calls != 3 {
		t.Fatalf("事实、情景、审核应各调用一次，实际 %d 次", chat.calls)
	}

	var facts, episodes, pending int
	if err := m.db.QueryRow(`SELECT COUNT(*) FROM mem_facts WHERE valid_to IS NULL`).Scan(&facts); err != nil {
		t.Fatalf("统计事实失败: %v", err)
	}
	if facts != 3 {
		t.Fatalf("应落 3 条 live 事实，实际 %d", facts)
	}
	if err := m.db.QueryRow(`SELECT COUNT(*) FROM mem_episodes`).Scan(&episodes); err != nil {
		t.Fatalf("统计情景失败: %v", err)
	}
	if episodes != 1 {
		t.Fatalf("应落 1 条情景，实际 %d", episodes)
	}
	if err := m.db.QueryRow(`SELECT COUNT(*) FROM mem_ingest_pending`).Scan(&pending); err != nil {
		t.Fatalf("统计队列失败: %v", err)
	}
	if pending != 0 {
		t.Fatalf("成功批次应清空队列，实际剩 %d", pending)
	}

	profile, err := m.ProfileCard(context.Background(), "p1", 10)
	if err != nil {
		t.Fatalf("读取画像失败: %v", err)
	}
	for _, want := range []string{"姓名：阿红", "年龄：25", "喜欢_食物：火锅"} {
		if !strings.Contains(profile, want) {
			t.Fatalf("画像视图缺少 %q：%q", want, profile)
		}
	}

	var display, role string
	if err := m.db.QueryRow(`SELECT display_name, role FROM mem_members WHERE scope_id='group:100' AND person_id='p1'`).
		Scan(&display, &role); err != nil {
		t.Fatalf("成员表未填充: %v", err)
	}
	if display != "阿红" || role != "human" {
		t.Fatalf("成员投影不符: display=%q role=%q", display, role)
	}

	var quote string
	if err := m.db.QueryRow(`SELECT evidence_quote FROM mem_facts WHERE fact_key='喜欢_食物'`).Scan(&quote); err != nil {
		t.Fatalf("读取证据失败: %v", err)
	}
	if quote != "喜欢吃火锅" {
		t.Fatalf("证据锚点应为原文片段，实际 %q", quote)
	}
}

// 重跑：清空旧记忆 → 历史消息重新入队 → 抽取 → 画像。
func TestReplayAllRebuildsMemory(t *testing.T) {
	m := openTestMemory(t, nil)
	seedMessages(t, m)
	now := time.Now().UnixMilli()
	mustExec(t, m, `INSERT INTO mem_facts(person_id,scope_id,fact_key,value_text,confidence,valid_from)
		VALUES ('p1','group:100','昵称','旧记忆',0.9,?)`, now)
	m.SetChatModel(&fakeChat{reply: goodExtraction})

	report, err := m.ReplayAll(context.Background(), ReplayOptions{Clear: true, Limit: 2})
	if err != nil {
		t.Fatalf("ReplayAll 失败: %v", err)
	}
	if report.Enqueued != 2 || report.Remaining != 0 {
		t.Fatalf("重跑队列不符: %+v", report)
	}

	var oldCount, facts, episodes, profiles int
	if err := m.db.QueryRow(`SELECT COUNT(*) FROM mem_facts WHERE value_text='旧记忆'`).Scan(&oldCount); err != nil {
		t.Fatalf("统计旧记忆失败: %v", err)
	}
	if err := m.db.QueryRow(`SELECT COUNT(*) FROM mem_facts`).Scan(&facts); err != nil {
		t.Fatalf("统计事实失败: %v", err)
	}
	if err := m.db.QueryRow(`SELECT COUNT(*) FROM mem_episodes`).Scan(&episodes); err != nil {
		t.Fatalf("统计情景失败: %v", err)
	}
	if err := m.db.QueryRow(`SELECT COUNT(*) FROM mem_profiles`).Scan(&profiles); err != nil {
		t.Fatalf("统计画像失败: %v", err)
	}
	if oldCount != 0 {
		t.Fatalf("Clear 应清掉旧记忆")
	}
	if facts != 3 || episodes != 1 {
		t.Fatalf("重跑结果不符: facts=%d episodes=%d", facts, episodes)
	}
	if got := m.pendingActive(context.Background()); got != 0 {
		t.Fatalf("重跑后队列应为空，实际 %d", got)
	}
}

// 审核结果：drop、改写、栏目/稳定性、复用已有事实。
func TestJudgeDecisions(t *testing.T) {
	facts := []factCandidate{
		{PersonID: "p1", Key: "喜欢_食物", Value: "果茶", SubjectRole: "human"},
		{PersonID: "p1", Key: "约定", Value: "明天买蛋糕", SubjectRole: "human"},
		{PersonID: "bot", Key: "陈述", Value: "我是语瞳", SubjectRole: "bot"},
	}
	got, err := applyJudgeDecisions(facts, []judgeDecision{
		{ID: "f1", Action: "drop"},
		{ID: "f2", Action: "keep", Section: "近期互动", Stability: "recent", Text: "明天给瞳瞳买蛋糕"},
		{ID: "f3", Action: "keep", Section: "身份设定", Stability: "stable"},
	})
	if err != nil {
		t.Fatalf("applyJudgeDecisions 失败: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("应保留 2 条，实际 %d", len(got))
	}
	if got[0].Value != "明天给瞳瞳买蛋糕" || got[0].Section != "近期互动" || got[0].Stability != "recent" {
		t.Fatalf("改写/归类不符: %+v", got[0])
	}
	if got[1].PersonID != "bot" || got[1].Section != "身份设定" {
		t.Fatalf("机器人事实归类不符: %+v", got[1])
	}

	// 复用已有事实：保留 ReuseID，落库时只追加来源。
	reuse, err := applyJudgeDecisions(facts[:1], []judgeDecision{
		{ID: "f1", Action: "reuse", TargetID: "existing:9"},
	})
	if err != nil {
		t.Fatalf("reuse 失败: %v", err)
	}
	if len(reuse) != 1 || reuse[0].ReuseID != 9 {
		t.Fatalf("复用目标不符: %+v", reuse)
	}

	// 同批复用：合并来源，只保留前一条。
	merged, err := applyJudgeDecisions(facts[:2], []judgeDecision{
		{ID: "f1", Action: "keep"},
		{ID: "f2", Action: "reuse", TargetID: "input:f1"},
	})
	if err != nil {
		t.Fatalf("同批复用失败: %v", err)
	}
	if len(merged) != 1 {
		t.Fatalf("同批复用应合并成 1 条，实际 %d", len(merged))
	}

	// 模型漏掉一条：这条按 keep 处理，不能因为少一个 decision 丢掉整批。
	partial, err := applyJudgeDecisions(facts[:2], []judgeDecision{{ID: "f1", Action: "keep"}})
	if err != nil {
		t.Fatalf("缺少 decision 不应报错: %v", err)
	}
	if len(partial) != 2 {
		t.Fatalf("缺少 decision 时整批应保留，实际 %d 条", len(partial))
	}
}

// 命令消息不能作为事实来源。
func TestLooksLikeCommand(t *testing.T) {
	for _, s := range []string{"/kb_add 月白清风是你的哥哥", "#记忆 添加", "／help"} {
		if !looksLikeCommand(s) {
			t.Fatalf("%q 应识别为命令", s)
		}
	}
	if looksLikeCommand("今天天气不错") {
		t.Fatalf("普通消息不应识别为命令")
	}
}

// 引用块属于原作者，不能当成当前发送者的自述。
func TestStripQuotedContent(t *testing.T) {
	raw := "笨鸽 : [回复: 其实我一直都是那个又甜又刻薄的语瞳啦～] @语瞳 怎么感觉变傻了"
	got := stripQuotedContent(raw)
	if strings.Contains(got, "又甜又刻薄") {
		t.Fatalf("引用块应被剥离: %q", got)
	}
	if !strings.Contains(got, "怎么感觉变傻了") {
		t.Fatalf("自己的话应保留: %q", got)
	}
}

// 情景证据允许模型用空格拼接多句；owner 允许「名字(id)」写法。
func TestEpisodeEvidenceAndOwner(t *testing.T) {
	if !episodeEvidenceFound("好呀 周日吧 早上 9 点", "好呀\n周日吧\n早上 9 点") {
		t.Fatalf("空格拼接的多句证据应能回查")
	}
	senders := map[string]bool{"1628993759": true, "月白清风": true}
	if got := normalizeEpisodeOwner("月白清风(1628993759)", senders); got != "1628993759" {
		t.Fatalf("owner 应还原成 ID，实际 %q", got)
	}
}

// 画像按栏目分流：身份、相处偏好、近期互动各自归位。
func TestProfileSectionsRouteFacts(t *testing.T) {
	m := openTestMemory(t, nil)
	now := time.Now().UnixMilli()
	mustExec(t, m, `INSERT INTO mem_facts(person_id,scope_id,fact_key,value_text,confidence,valid_from) VALUES
		('p1','group:100','年龄','25',0.9,?),
		('p1','group:100','喜欢_食物','火锅',0.9,?),
		('p1','group:100','约定','周日一起去公园',0.9,?)`, now, now, now)

	text, err := m.ProfileCard(context.Background(), "p1", 60)
	if err != nil {
		t.Fatalf("读取画像失败: %v", err)
	}
	for _, want := range []string{"## 身份设定", "年龄：25", "## 相处偏好", "喜欢_食物：火锅", "## 近期互动", "约定：周日一起去公园"} {
		if !strings.Contains(text, want) {
			t.Fatalf("画像缺少 %q：\n%s", want, text)
		}
	}
}

// 机器人可以证明自己的事实，但机器人单方面的情景不记。
func TestIngestBotFactsButNotBotOnlyEpisodes(t *testing.T) {
	m := openTestMemory(t, nil)
	m.SetBotIdentity("bot")
	mustExec(t, m, `INSERT INTO messages(id, group_id, sender_id, sender_name, content, direction, timestamp) VALUES
		(1,'100','p1','阿红','我叫阿红，今年 25 岁。','in',1000),
		(2,'100','bot','语瞳','我是语瞳，今年 18 岁。','out',2000)`)
	m.SetChatModel(&fakeChat{reply: `{
	  "facts": [
	    {"msg_id":1,"person_id":"p1","key":"姓名","value":"阿红","evidence":"我叫阿红","confidence":0.9},
	    {"msg_id":2,"person_id":"bot","key":"年龄","value":"18","evidence":"今年 18 岁","confidence":0.9}
	  ],
	  "episodes": [
	    {"msg_ids":[2],"summary":"语瞳说自己 18 岁","evidence":"今年 18 岁","importance":0.5,"subject_role":"bot","owner_person_id":"bot"}
	  ]
	}`})

	queueAll(t, m, 1, 2)
	m.processPending(context.Background())

	var facts, episodes int
	if err := m.db.QueryRow(`SELECT COUNT(*) FROM mem_facts`).Scan(&facts); err != nil {
		t.Fatalf("统计事实失败: %v", err)
	}
	if err := m.db.QueryRow(`SELECT COUNT(*) FROM mem_episodes`).Scan(&episodes); err != nil {
		t.Fatalf("统计情景失败: %v", err)
	}
	if facts != 2 || episodes != 0 {
		t.Fatalf("机器人事实应保留、纯机器人情景应丢弃，实际 facts=%d episodes=%d", facts, episodes)
	}
	var role string
	if err := m.db.QueryRow(`SELECT subject_role FROM mem_facts WHERE person_id='bot'`).Scan(&role); err != nil {
		t.Fatalf("机器人事实未落库: %v", err)
	}
	if role != "bot" {
		t.Fatalf("机器人事实 subject_role 应为 bot，实际 %q", role)
	}
}

// 机器人对用户做出的明确约定：存成 bot 的近期互动事实，并形成情景。
func TestIngestBotAgreement(t *testing.T) {
	m := openTestMemory(t, nil)
	m.SetBotIdentity("bot")
	mustExec(t, m, `INSERT INTO messages(id, group_id, sender_id, sender_name, content, direction, timestamp) VALUES
		(1,'100','p1','阿红','明天能给我带草莓蛋糕吗？','in',1000),
		(2,'100','bot','语瞳','明天我给你买草莓蛋糕。','out',2000)`)
	m.SetChatModel(&fakeChat{
		reply:      `{"facts":[{"msg_id":2,"person_id":"bot","key":"约定","value":"明天买草莓蛋糕","evidence":"明天我给你买草莓蛋糕","confidence":0.9}],"episodes":[{"msg_ids":[1,2],"summary":"瞳瞳答应明天给阿红买草莓蛋糕","evidence":"明天能给我带草莓蛋糕吗？\n明天我给你买草莓蛋糕。","importance":0.8,"subject_role":"bot","owner_person_id":"bot"}]}`,
		judgeReply: `{"decisions":[{"id":"f1","action":"keep","text":"明天给阿红买草莓蛋糕","key":"约定","section":"近期互动","stability":"recent","counterparty":"p1"}]}`,
	})

	queueAll(t, m, 1, 2)
	m.processPending(context.Background())

	var person, role, note string
	if err := m.db.QueryRow(`SELECT person_id, subject_role, value_note FROM mem_facts WHERE fact_key='约定'`).
		Scan(&person, &role, &note); err != nil {
		t.Fatalf("约定事实未落库: %v", err)
	}
	if person != "bot" || role != "bot" {
		t.Fatalf("约定应归属机器人，实际 person=%q role=%q", person, role)
	}
	for _, want := range []string{"近期互动", "recent", "p1"} {
		if !strings.Contains(note, want) {
			t.Fatalf("约定元数据缺少 %q: %s", want, note)
		}
	}

	var episodes int
	if err := m.db.QueryRow(`SELECT COUNT(*) FROM mem_episodes`).Scan(&episodes); err != nil {
		t.Fatalf("统计情景失败: %v", err)
	}
	if episodes != 1 {
		t.Fatalf("机器人约定应形成 1 条情景，实际 %d", episodes)
	}

	profile, err := m.ProfileCard(context.Background(), "bot", 10)
	if err != nil {
		t.Fatalf("读取机器人画像失败: %v", err)
	}
	if !strings.Contains(profile, "## 近期互动") || !strings.Contains(profile, "明天给阿红买草莓蛋糕") {
		t.Fatalf("机器人画像缺少约定：\n%s", profile)
	}

	text, _ := m.renderInjection("p1", nil, []RecallItem{{
		Kind: KindFact, PersonID: "bot", Text: "约定：明天给阿红买草莓蛋糕", EventTS: time.Now().UnixMilli(),
	}}, 0)
	if !strings.Contains(text, "关于你自己") {
		t.Fatalf("机器人事实注入应标成关于你自己：%q", text)
	}
}

// 单值槽位：新值没有明确“取代”时进 conflicted，不覆盖旧值；明确取代才关旧。
func TestFactClaimSingleConflictAndSupersede(t *testing.T) {
	m := openTestMemory(t, nil)
	base := factCandidate{
		PersonID: "p1", ScopeID: "group:1", Key: "使用的_手机",
		SpeakerID: "p1", SourceIDs: []int64{1}, Confidence: 0.8,
		ValidFrom: 1, Evidence: "手机", SubjectRole: "human",
		Cardinality: CardinalitySingle, Authority: "direct_user",
	}

	tx, err := m.db.Begin()
	if err != nil {
		t.Fatalf("开启事务失败: %v", err)
	}
	first := base
	first.Value = "iPhone 13"
	id1, err := m.upsertFactTx(tx, first, 100)
	if err != nil {
		tx.Rollback()
		t.Fatalf("写入第一条失败: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("提交第一条失败: %v", err)
	}

	tx, _ = m.db.Begin()
	second := base
	second.Value = "iPhone 15"
	id2, err := m.upsertFactTx(tx, second, 200)
	if err != nil {
		tx.Rollback()
		t.Fatalf("写入第二条失败: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("提交第二条失败: %v", err)
	}

	var status1, status2 string
	_ = m.db.QueryRow(`SELECT status FROM mem_facts WHERE id=?`, id1).Scan(&status1)
	_ = m.db.QueryRow(`SELECT status FROM mem_facts WHERE id=?`, id2).Scan(&status2)
	if status1 != FactStatusActive || status2 != FactStatusConflicted {
		t.Fatalf("单值冲突应保留旧值 active、新值 conflicted，实际 %s / %s", status1, status2)
	}

	tx, _ = m.db.Begin()
	third := base
	third.Value = "iPhone 15"
	third.SupersedesID = id1
	id3, err := m.upsertFactTx(tx, third, 300)
	if err != nil {
		tx.Rollback()
		t.Fatalf("写入替换值失败: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("提交替换值失败: %v", err)
	}

	_ = m.db.QueryRow(`SELECT status FROM mem_facts WHERE id=?`, id1).Scan(&status1)
	var status3 string
	_ = m.db.QueryRow(`SELECT status FROM mem_facts WHERE id=?`, id3).Scan(&status3)
	if status1 != FactStatusSuperseded || status3 != FactStatusActive {
		t.Fatalf("明确取代应关旧开新，实际旧=%s 新=%s", status1, status3)
	}
	var transitions int
	_ = m.db.QueryRow(`SELECT COUNT(*) FROM mem_fact_transitions WHERE old_fact_id=? AND new_fact_id=?`,
		id1, id3).Scan(&transitions)
	if transitions != 1 {
		t.Fatalf("应记录一条取代流水，实际 %d", transitions)
	}
}

// 重复确认一个尚待确认的值，不会把它自动转正：旧值还活跃，就必须继续 conflicted。
func TestFactClaimConflictStaysConflicted(t *testing.T) {
	m := openTestMemory(t, nil)
	base := factCandidate{
		PersonID: "p1", ScopeID: "group:1", Key: "年龄",
		SpeakerID: "p1", SourceIDs: []int64{1}, Confidence: 0.8,
		ValidFrom: 1, Evidence: "岁", SubjectRole: "human",
		Cardinality: CardinalitySingle, Authority: "direct_user",
	}
	write := func(value string, ts int64) int64 {
		t.Helper()
		tx, err := m.db.Begin()
		if err != nil {
			t.Fatalf("开启事务失败: %v", err)
		}
		c := base
		c.Value = value
		id, err := m.upsertFactTx(tx, c, ts)
		if err != nil {
			tx.Rollback()
			t.Fatalf("写入 %q 失败: %v", value, err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatalf("提交 %q 失败: %v", value, err)
		}
		return id
	}

	oldID := write("25", 100)
	newID := write("26", 200)
	againID := write("26", 300)
	if againID != newID {
		t.Fatalf("同值应复用同一行: new=%d again=%d", newID, againID)
	}

	var oldStatus, newStatus string
	_ = m.db.QueryRow(`SELECT status FROM mem_facts WHERE id=?`, oldID).Scan(&oldStatus)
	_ = m.db.QueryRow(`SELECT status FROM mem_facts WHERE id=?`, newID).Scan(&newStatus)
	if oldStatus != FactStatusActive || newStatus != FactStatusConflicted {
		t.Fatalf("旧值仍活跃时新值不能转正，实际旧=%s 新=%s", oldStatus, newStatus)
	}
}

// 明确取代只能发生在同一冲突组内：传错 id 不能误关另一个槽位。
func TestFactClaimSupersedeScopedToConflictGroup(t *testing.T) {
	m := openTestMemory(t, nil)
	base := factCandidate{
		PersonID: "p1", ScopeID: "group:1",
		SpeakerID: "p1", SourceIDs: []int64{1}, Confidence: 0.8,
		ValidFrom: 1, Evidence: "证据", SubjectRole: "human",
		Cardinality: CardinalitySingle, Authority: "direct_user",
	}
	write := func(key, value string, ts int64, supersedes int64) int64 {
		t.Helper()
		tx, err := m.db.Begin()
		if err != nil {
			t.Fatalf("开启事务失败: %v", err)
		}
		c := base
		c.Key, c.Value, c.SupersedesID = key, value, supersedes
		id, err := m.upsertFactTx(tx, c, ts)
		if err != nil {
			tx.Rollback()
			t.Fatalf("写入 %s=%s 失败: %v", key, value, err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatalf("提交 %s=%s 失败: %v", key, value, err)
		}
		return id
	}

	ageID := write("年龄", "25", 100, 0)
	jobID := write("职业", "学生", 110, 0)
	write("年龄", "26", 200, jobID)

	var ageStatus, jobStatus string
	_ = m.db.QueryRow(`SELECT status FROM mem_facts WHERE id=?`, ageID).Scan(&ageStatus)
	_ = m.db.QueryRow(`SELECT status FROM mem_facts WHERE id=?`, jobID).Scan(&jobStatus)
	if jobStatus != FactStatusActive {
		t.Fatalf("跨冲突组的取代应被拒绝，职业实际=%s", jobStatus)
	}
	if ageStatus != FactStatusActive {
		t.Fatalf("年龄旧值未被取代，应保持 active，实际=%s", ageStatus)
	}
}

// 关系必须绑定对象；没有对象的旧式关系丢弃；未知键变成各自独立的 statement 槽位。
func TestGateFactRelationAndStatementKeys(t *testing.T) {
	m := openTestMemory(t, nil)
	mustExec(t, m, `INSERT INTO mem_members(scope_id,person_id,display_name,updated_at)
		VALUES ('group:100','p2','月华',1)`)
	byID := map[int64]pendingMessage{
		1: {ID: 1, SenderID: "p1", SenderName: "阿红", Scope: Scope{Kind: "group", ID: "100"},
			Content: "我是月华的爸爸", Timestamp: 1000},
	}

	rel, ok := m.gateFact(context.Background(), rawFact{
		MsgID: 1, PersonID: "p1", Key: "关系", Object: "月华",
		Value: "爸爸", Evidence: "月华的爸爸", Cardinality: "single",
	}, byID)
	if !ok {
		t.Fatal("有明确对象的关系应通过闸门")
	}
	if rel.Key != "关系:p2" || !strings.Contains(rel.Value, "月华") || rel.Cardinality != CardinalitySingle {
		t.Fatalf("关系应绑定对象并标单值，实际 key=%q value=%q card=%q", rel.Key, rel.Value, rel.Cardinality)
	}

	if _, ok := m.gateFact(context.Background(), rawFact{
		MsgID: 1, PersonID: "p1", Key: "关系", Value: "爸爸", Evidence: "月华的爸爸",
	}, byID); ok {
		t.Fatal("对象说不清的关系不应入库")
	}

	stmt, ok := m.gateFact(context.Background(), rawFact{
		MsgID: 1, PersonID: "p1", Key: "不认识的键", Value: "阿红今天很开心",
		Evidence: "月华的爸爸",
	}, byID)
	if !ok {
		t.Fatal("非空键应作为槽位保留")
	}
	if stmt.Key != "不认识的键" {
		t.Fatalf("非空键应原样作为槽位，实际 %q", stmt.Key)
	}

	empty, ok := m.gateFact(context.Background(), rawFact{
		MsgID: 1, PersonID: "p1", Key: "", Value: "阿红今天很开心",
		Evidence: "月华的爸爸",
	}, byID)
	if !ok {
		t.Fatal("空键应降级为独立陈述保留")
	}
	if !strings.HasPrefix(empty.Key, "statement:") {
		t.Fatalf("空键应生成 statement 槽位，实际 %q", empty.Key)
	}
}

// 闸门：证据不是原文、归属不是发送者 → 全部丢弃。
func TestIngestGateRejectsBadCandidates(t *testing.T) {
	m := openTestMemory(t, nil)
	seedMessages(t, m)
	m.SetChatModel(&fakeChat{reply: `{
	  "facts": [
	    {"msg_id":1,"person_id":"p1","key":"姓名","value":"张三","evidence":"我叫李四"},
	    {"msg_id":2,"person_id":"p2","key":"喜欢_食物","value":"面条","evidence":"喜欢吃火锅"}
	  ],
	  "episodes": []
	}`})

	queueAll(t, m, 1, 2)
	m.processPending(context.Background())

	var facts int
	if err := m.db.QueryRow(`SELECT COUNT(*) FROM mem_facts`).Scan(&facts); err != nil {
		t.Fatalf("统计事实失败: %v", err)
	}
	if facts != 0 {
		t.Fatalf("闸门应丢弃全部候选，实际落库 %d 条", facts)
	}
}

// 画像是事实的视图：写库不落投影；读取时按当前事实即时生成；人工画像优先。
func TestProfileProjectionIdempotentAndManualProtected(t *testing.T) {
	m := openTestMemory(t, nil)
	seedMessages(t, m)
	m.SetChatModel(&fakeChat{reply: goodExtraction})
	queueAll(t, m, 1, 2)
	m.processPending(context.Background())

	var count int
	if err := m.db.QueryRow(`SELECT COUNT(*) FROM mem_profiles WHERE person_id='p1'`).Scan(&count); err != nil {
		t.Fatalf("统计画像失败: %v", err)
	}
	if count != 0 {
		t.Fatalf("写库不应再落画像投影，实际 %d 行", count)
	}

	text, err := m.ProfileCard(context.Background(), "p1", 5)
	if err != nil {
		t.Fatalf("读取画像失败: %v", err)
	}
	for _, want := range []string{"阿红", "25", "火锅"} {
		if !strings.Contains(text, want) {
			t.Fatalf("画像视图缺少 %q：%q", want, text)
		}
	}

	// 新事实进来后，画像视图自然包含新内容，不需要“重建投影”。
	mustExec(t, m, `INSERT INTO messages(id, group_id, sender_id, sender_name, content, direction, timestamp)
		VALUES (4,'100','p1','阿红','我是程序员。','in',4000)`)
	m.SetChatModel(&fakeChat{reply: `{"facts":[
		{"msg_id":4,"person_id":"p1","key":"职业","value":"程序员","evidence":"我是程序员","confidence":0.9}
	],"episodes":[]}`})
	queueAll(t, m, 4)
	m.processPending(context.Background())

	text, err = m.ProfileCard(context.Background(), "p1", 5)
	if err != nil {
		t.Fatalf("读取画像失败: %v", err)
	}
	if !strings.Contains(text, "程序员") {
		t.Fatalf("画像视图应包含新事实：%q", text)
	}

	// 人工编辑过的画像仍然优先。
	mustExec(t, m, `INSERT INTO mem_profiles(person_id,text,manual_edited,updated_at) VALUES ('p1','人工画像',1,1)`)
	text, err = m.ProfileCard(context.Background(), "p1", 5)
	if err != nil {
		t.Fatalf("读取画像失败: %v", err)
	}
	if text != "人工画像" {
		t.Fatalf("人工画像应优先，实际 %q", text)
	}
}

// 抽取失败：保留积压重试，达到上限后放弃并留痕。
func TestIngestExtractFailureRetriesThenAbandons(t *testing.T) {
	m := openTestMemory(t, nil)
	seedMessages(t, m)
	m.SetChatModel(&fakeChat{err: context.DeadlineExceeded})
	queueAll(t, m, 1)

	for i := 0; i < ingestMaxAttempts; i++ {
		m.processPending(context.Background())
	}

	var (
		attempts int
		abandon  sql.NullInt64
	)
	if err := m.db.QueryRow(`SELECT attempts, abandoned_at FROM mem_ingest_pending WHERE msg_id=1`).
		Scan(&attempts, &abandon); err != nil {
		t.Fatalf("读取积压失败: %v", err)
	}
	if attempts != ingestMaxAttempts {
		t.Fatalf("应累计 %d 次尝试，实际 %d", ingestMaxAttempts, attempts)
	}
	if !abandon.Valid {
		t.Fatalf("达到上限后应标记放弃")
	}
}

// 回填：只补缺失向量，重复执行不再计算。
func TestBackfillEmbeddingsFillsMissingVectors(t *testing.T) {
	emb := &fakeEmbedder{dim: 4}
	m := openTestMemoryWith(t, func(c *Config) { c.Embedding.Dim = 4 }, emb)
	now := time.Now().UnixMilli()
	mustExec(t, m, `INSERT INTO mem_facts(person_id,scope_id,fact_key,value_text,valid_from,created_at)
		VALUES ('p1','group:100','喜欢_食物','火锅',?,?)`, now, now)
	mustExec(t, m, `INSERT INTO mem_episodes(scope_id,summary,event_ts,last_seen_ts,created_at)
		VALUES ('group:100','一起吃了火锅',?,?,?)`, now, now, now)

	res, err := m.BackfillEmbeddings(context.Background(), 32)
	if err != nil {
		t.Fatalf("回填失败: %v", err)
	}
	if res.Facts != 1 || res.Episodes != 1 {
		t.Fatalf("应回填 1 事实 1 情景，实际 %+v", res)
	}

	var missing int
	if err := m.db.QueryRow(`SELECT
		(SELECT COUNT(*) FROM mem_facts WHERE valid_to IS NULL AND embedding IS NULL) +
		(SELECT COUNT(*) FROM mem_episodes WHERE embedding IS NULL)`).Scan(&missing); err != nil {
		t.Fatalf("统计失败: %v", err)
	}
	if missing != 0 {
		t.Fatalf("回填后不应再有缺失向量，实际 %d", missing)
	}

	res, err = m.BackfillEmbeddings(context.Background(), 32)
	if err != nil {
		t.Fatalf("二次回填失败: %v", err)
	}
	if res.Facts != 0 || res.Episodes != 0 {
		t.Fatalf("重复回填应跳过已有向量，实际 %+v", res)
	}
}

func TestDeleteEpisodesByScope(t *testing.T) {
	m := openTestMemory(t, nil)
	now := time.Now().UnixMilli()
	mustExec(t, m, `INSERT INTO mem_episodes(scope_id,summary,event_ts,last_seen_ts,created_at) VALUES
		('private:p1','a',?,?,?),('group:100','b',?,?,?)`, now, now, now, now, now, now)

	n, err := m.DeleteEpisodesByScope(context.Background(), "private:p1")
	if err != nil {
		t.Fatalf("删除失败: %v", err)
	}
	if n != 1 {
		t.Fatalf("应删除 1 条，实际 %d", n)
	}
	var left int
	if err := m.db.QueryRow(`SELECT COUNT(*) FROM mem_episodes`).Scan(&left); err != nil {
		t.Fatalf("统计失败: %v", err)
	}
	if left != 1 {
		t.Fatalf("其他作用域不应被删除，实际剩 %d", left)
	}
}

// 系统侧情景写入（心灵日记/活动）：落到 private:local_self，重复写入合并而不是新增。
func TestSaveEpisodeSystemWrite(t *testing.T) {
	m := openTestMemory(t, nil)
	in := EpisodeInput{
		Scope:         Scope{Kind: "private", ID: "local_self"},
		Topic:         "整理",
		Summary:       "今天把桌面整理了一遍",
		Ref:           "psyche:act:1",
		Importance:    0.6,
		EventTS:       time.Unix(1_700_000_000, 0),
		SubjectRole:   "bot",
		OwnerPersonID: "local_self",
	}
	id, err := m.SaveEpisode(context.Background(), in)
	if err != nil {
		t.Fatalf("SaveEpisode 失败: %v", err)
	}
	if id <= 0 {
		t.Fatalf("应返回情景主键，实际 %d", id)
	}

	var kind, scope, titleSrc, role string
	if err := m.db.QueryRow(`SELECT kind, scope_id, title_src, subject_role FROM mem_episodes WHERE id=?`, id).
		Scan(&kind, &scope, &titleSrc, &role); err != nil {
		t.Fatalf("读取情景失败: %v", err)
	}
	if kind != "psyche" || scope != "private:local_self" || titleSrc != "psyche:act:1" || role != "bot" {
		t.Fatalf("情景字段不符：kind=%q scope=%q title_src=%q role=%q", kind, scope, titleSrc, role)
	}

	if _, err := m.SaveEpisode(context.Background(), in); err != nil {
		t.Fatalf("重复写入失败: %v", err)
	}
	var n int
	if err := m.db.QueryRow(`SELECT COUNT(*) FROM mem_episodes`).Scan(&n); err != nil {
		t.Fatalf("统计失败: %v", err)
	}
	if n != 1 {
		t.Fatalf("同内容重复写入应合并，实际 %d 行", n)
	}
}

// 队首是小 scope 时，不能让它把后面的完整批次一起堵死。
func TestSelectIngestBatchSkipsSmallHeadScope(t *testing.T) {
	pending := make([]pendingMessage, 0, 46)
	for i := int64(0); i < 6; i++ {
		pending = append(pending, pendingMessage{
			ID: i + 1, Scope: Scope{Kind: "group", ID: "small"},
		})
	}
	for i := int64(0); i < 40; i++ {
		pending = append(pending, pendingMessage{
			ID: 100 + i, Scope: Scope{Kind: "group", ID: "big"},
		})
	}

	got := selectIngestBatch(pending, 36, 0)
	if len(got) != 36 {
		t.Fatalf("应取 36 条完整批次，实际 %d", len(got))
	}
	if got[0].Scope.ID != "big" {
		t.Fatalf("应跳过队首小 scope，实际选中 %q", got[0].Scope.ID)
	}
}

// 没有完整批次：继续等新消息，不空转调用模型。
func TestSelectIngestBatchWaitsWhenNoFullBatch(t *testing.T) {
	pending := []pendingMessage{{
		ID: 1, Scope: Scope{Kind: "group", ID: "small"},
	}}
	if got := selectIngestBatch(pending, 36, 0); got != nil {
		t.Fatalf("不足整批应继续等待，实际 %+v", got)
	}
}

// 小群/私聊攒不满一批时，等过阈值的旧消息要按现有条数先结算。
func TestSelectIngestBatchFlushesStalePending(t *testing.T) {
	pending := []pendingMessage{
		{ID: 1, Scope: Scope{Kind: "group", ID: "small"}, Timestamp: 1000},
		{ID: 2, Scope: Scope{Kind: "group", ID: "small"}, Timestamp: 1200},
	}
	got := selectIngestBatch(pending, 36, 2000)
	if len(got) != 2 {
		t.Fatalf("旧消息应提前结算，实际 %d 条", len(got))
	}
}

// 模型返回坏 JSON 时，先让模型只修 JSON，再继续落库。
func TestExtractRepairsMalformedJSON(t *testing.T) {
	m := openTestMemory(t, nil)
	seedMessages(t, m)
	chat := &fakeChat{
		replies:     []string{`{"facts":[{"msg_id":1,}]}`, goodExtraction},
		repairReply: goodExtraction,
	}
	m.SetChatModel(chat)
	queueAll(t, m, 1, 2)
	m.processPending(context.Background())
	t.Logf("model calls=%d", chat.calls)

	var facts, episodes int
	if err := m.db.QueryRow(`SELECT COUNT(*) FROM mem_facts WHERE valid_to IS NULL`).Scan(&facts); err != nil {
		t.Fatalf("统计事实失败: %v", err)
	}
	if facts != 3 {
		t.Fatalf("修复后应落 3 条事实，实际 %d", facts)
	}
	if err := m.db.QueryRow(`SELECT COUNT(*) FROM mem_episodes`).Scan(&episodes); err != nil {
		t.Fatalf("统计情景失败: %v", err)
	}
	if episodes != 1 {
		t.Fatalf("修复后应落 1 条情景，实际 %d", episodes)
	}
}

// 模型把 msg_ids 写成字符串数组/逗号串时，情景仍应能解析。
func TestParseExtractionAcceptsStringMsgIDs(t *testing.T) {
	raw := `{"episodes":[
		{"msg_ids":["1","2"],"summary":"a","evidence":"x"},
		{"msg_ids":"3,4","summary":"b","evidence":"y"},
		{"msg_ids":[5,"6"],"summary":"c","evidence":"z"}
	]}`
	out, err := parseExtraction(raw)
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if len(out.Episodes) != 3 {
		t.Fatalf("应有 3 条情景，实际 %d", len(out.Episodes))
	}
	want := [][]int64{{1, 2}, {3, 4}, {5, 6}}
	for i, ids := range want {
		got := out.Episodes[i].MsgIDs
		if len(got) != len(ids) {
			t.Fatalf("第 %d 条 msg_ids 长度不符: %v", i, got)
		}
		for j := range ids {
			if got[j] != ids[j] {
				t.Fatalf("第 %d 条 msg_ids 不符: %v", i, got)
			}
		}
	}
}
