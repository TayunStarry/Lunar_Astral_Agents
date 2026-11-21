package memory

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"YaraFlow/internal/llm"
	"YaraFlow/internal/logger"
	"YaraFlow/internal/paths"
)

// ChatModel 写入流水线需要的抽取能力。刻意只依赖 Chat，
// 与 internal/llm.LLMProvider 解耦，测试可直接注入假实现。
type ChatModel interface {
	Chat(messages []llm.ChatMessage) (string, error)
}

const (
	// ingestBatchSize 单次抽取的消息条数上限，同时是攒批阈值。
	ingestBatchSize = 36
	// ingestScanLimit 单次扫描的队列窗口。要跨多个 scope 找完整批次，
	// 不能只看队首 36 条，否则小群会堵住后面所有群。
	ingestScanLimit = ingestBatchSize * 8
	// contextOverlap 每批额外带上的同 scope 上文条数，只帮助理解指代，不参与抽取落库。
	contextOverlap = 6
	// promptCharBudget 单批进入提示词的消息总字符预算，超长批只处理能放下的部分，剩余留在队列。
	promptCharBudget = 7000
	// episodeChunkCharBudget 情景单次抽取的字符预算。
	// 推理模型输入越长越容易 90 秒超时，拆成小块，一块失败不影响其他块。
	episodeChunkCharBudget = 1200
	// ingestInterval 没有新消息时的兜底轮询间隔（重启后清积压）。
	ingestInterval = 15 * time.Second
	// ingestMaxAttempts 单条消息抽取失败的最大尝试次数，超过后标记放弃但保留行。
	ingestMaxAttempts = 3
	// ingestMaxBatchesPerWake 一次唤醒最多处理多少批，避免长期占用后台协程。
	ingestMaxBatchesPerWake = 20
	// ingestFlushAfter 队列最老的消息等了这么久还没凑满一批，就按现有条数先结算；
	// 否则私聊、小群永远攒不到 36 条，记忆会一直停在旧时间。
	ingestFlushAfter = 10 * time.Minute
	// extractTimeout 单次 LLM 抽取超时。
	extractTimeout = 90 * time.Second
	// extractMaxFacts / extractMaxEpisodes 单批抽取条数上限。
	extractMaxFacts    = 12
	extractMaxEpisodes = 6
	// promptMessageRunes 单条消息进入提示词的最大字符数。
	promptMessageRunes = 400
)

// 事实键白名单：只接受长期稳定的键，避免模型把临时状态塞进事实表。
// 键只是槽位标签，基数由模型对每条事实判断。
var factKeyAliases = map[string]string{
	"居住情况": "所在地", "身体状况": "健康情况", "住址": "所在地",
	"工作": "职业", "岁数": "年龄", "出生日期": "生日",
}

// canonicalFactKey 做展示前缀和别名归一；空键才需要调用方降级成独立陈述。
func canonicalFactKey(key string) (string, bool) {
	k := strings.TrimSpace(key)
	if k == "" {
		return "", false
	}
	if isRelationKey(k) {
		return k, true
	}
	k = displayFactKey(k)
	if alias, ok := factKeyAliases[k]; ok {
		k = alias
	}
	return k, k != ""
}

// SetChatModel 注入抽取模型。允许在 Start 之后调用：
// 未配置时消息保留在 mem_ingest_pending，配置后下一次唤醒/轮询继续消费。
func (m *Memory) SetChatModel(p ChatModel) {
	m.mu.Lock()
	m.chat = p
	m.mu.Unlock()
	m.wakeIngest()
}

// SetBotIdentity 登记机器人自身账号，用于成员角色判定。
func (m *Memory) SetBotIdentity(id string) {
	m.mu.Lock()
	m.botID = strings.TrimSpace(id)
	m.mu.Unlock()
}

func (m *Memory) chatModel() ChatModel {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.chat
}

// Ingest 把已落库的消息交给写入流水线。
//
// 先持久化入队（mem_ingest_pending），再唤醒后台消费：
// 入队与消息落库同源，进程重启后可重投，不依赖内存队列是否还在。
func (m *Memory) Ingest(ctx context.Context, msgs []Message) error {
	if len(msgs) == 0 {
		return nil
	}
	m.mu.Lock()
	closed := m.closed
	m.mu.Unlock()
	if closed {
		return ErrClosed
	}

	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("memory: 开启写入事务失败: %w", err)
	}
	defer tx.Rollback()

	stmt, err := tx.PrepareContext(ctx,
		`INSERT OR IGNORE INTO mem_ingest_pending(msg_id, created_at, reason) VALUES(?,?,?)`)
	if err != nil {
		return fmt.Errorf("memory: 准备入队语句失败: %w", err)
	}
	defer stmt.Close()

	now := m.now().UnixMilli()
	for _, msg := range msgs {
		// 没有主键的消息读不回原文，无法做证据锚点校验，直接跳过（由调用方保证先落库）。
		if msg.ID <= 0 || msg.Scope.String() == "" {
			continue
		}
		if _, err := stmt.ExecContext(ctx, msg.ID, now, "ingest"); err != nil {
			return fmt.Errorf("memory: 消息 %d 入队失败: %w", msg.ID, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("memory: 提交写入事务失败: %w", err)
	}
	m.wakeIngest()
	return nil
}

func (m *Memory) wakeIngest() {
	select {
	case m.ingestCh <- struct{}{}:
	default:
	}
}

// ingestLoop 消费 mem_ingest_pending：有新消息立即处理，空闲时按 tick 兜底。
func (m *Memory) ingestLoop() {
	defer m.ingestWG.Done()
	ticker := time.NewTicker(ingestInterval)
	defer ticker.Stop()
	for {
		select {
		case <-m.ingestStop:
			return
		case <-m.ingestCh:
		case <-ticker.C:
		}
		m.processPending(context.Background())
	}
}

// processPending 连续消费积压，直到没有可处理批次或遇到抽取失败。
func (m *Memory) processPending(ctx context.Context) {
	if m.chatModel() == nil {
		// 未配置抽取模型：保留积压，配置后由 SetChatModel 唤醒。
		return
	}
	failures := 0
	for i := 0; i < ingestMaxBatchesPerWake; i++ {
		if err := ctx.Err(); err != nil {
			return
		}
		n, err := m.processOneBatch(ctx)
		if err != nil {
			failures++
			logWarnw("[记忆] 写入批次处理失败，保留积压重试", "error", err)
			if failures >= ingestMaxAttempts {
				return
			}
			// 模型持续返回坏 JSON 时不要立刻重打同一批，退避后再试，避免调用量暴涨。
			select {
			case <-ctx.Done():
				return
			case <-time.After(2 * time.Second):
			}
			continue
		}
		failures = 0
		if n == 0 {
			return
		}
	}
}

// pendingMessage 从 messages 表回读的一条待抽取消息。
type pendingMessage struct {
	ID         int64
	SenderID   string
	SenderName string
	Scope      Scope
	Content    string
	Timestamp  int64
	Skip       bool
}

// processOneBatch 处理一批。返回 0 表示当前没有积压。
func (m *Memory) processOneBatch(ctx context.Context) (int, error) {
	pending, err := m.loadPending(ctx, ingestScanLimit)
	if err != nil {
		return 0, err
	}
	if len(pending) == 0 {
		return 0, nil
	}

	var dropIDs []int64
	msgs := make([]pendingMessage, 0, len(pending))
	for _, pm := range pending {
		if pm.Skip {
			dropIDs = append(dropIDs, pm.ID)
			continue
		}
		msgs = append(msgs, pm)
	}
	if len(dropIDs) > 0 {
		m.deletePending(ctx, dropIDs)
	}
	if len(msgs) == 0 {
		return len(pending), nil
	}

	// 从扫描窗口里挑一个 scope 的完整批次：哪个群凑满 36 条就先做哪个群，
	// 凑不满的 scope 继续排队，不挡住后面的群。
	minBatch := m.minIngestBatch
	if minBatch <= 0 {
		minBatch = ingestBatchSize
	}
	msgs = selectIngestBatch(msgs, minBatch, m.now().Add(-ingestFlushAfter).UnixMilli())
	if len(msgs) == 0 {
		return 0, nil
	}
	msgs = limitByCharBudget(msgs, promptCharBudget)
	// 上文只让模型理解「他/她/这个」指代谁，落库时仍然只认本批消息的证据。
	contextMsgs := m.loadContextMessages(ctx, msgs[0].Scope, msgs[0].ID, contextOverlap)

	raw, err := m.extract(ctx, msgs, contextMsgs)
	if err != nil {
		m.bumpAttempts(ctx, msgs, err)
		return 0, err
	}

	written, err := m.applyExtraction(ctx, msgs, raw)
	if err != nil {
		m.bumpAttempts(ctx, msgs, err)
		return 0, err
	}
	m.deletePending(ctx, pendingIDs(msgs))

	logger.Sugar.Infow("[记忆] 写入批次完成",
		"scope", msgs[0].Scope.String(), "messages", len(msgs),
		"facts", len(written.factIDs), "episodes", len(written.episodeIDs))

	for _, id := range written.factIDs {
		m.indexAsync(KindFact, id, written.factTexts[id])
	}
	for _, id := range written.episodeIDs {
		m.indexAsync(KindEpisode, id, written.episodeTexts[id])
	}
	return len(msgs), nil
}

// selectIngestBatch 从扫描窗口里挑一个 scope 的批次：
// 优先挑数量达到 minBatch 的群；都不足整批时，最老的消息已经等过 flushBefore，
// 就按现有条数先结算。pending 已按 created_at、msg_id 升序。
func selectIngestBatch(pending []pendingMessage, minBatch int, flushBefore int64) []pendingMessage {
	if len(pending) == 0 {
		return nil
	}
	if minBatch <= 0 {
		minBatch = ingestBatchSize
	}

	type scopeGroup struct {
		scopeID string
		msgs    []pendingMessage
	}
	groups := make([]scopeGroup, 0, 8)
	index := make(map[string]int, 8)
	for _, pm := range pending {
		if pm.Skip {
			continue
		}
		scopeID := pm.Scope.String()
		if scopeID == "" {
			continue
		}
		if i, ok := index[scopeID]; ok {
			groups[i].msgs = append(groups[i].msgs, pm)
			continue
		}
		index[scopeID] = len(groups)
		groups = append(groups, scopeGroup{scopeID: scopeID, msgs: []pendingMessage{pm}})
	}
	if len(groups) == 0 {
		return nil
	}
	for _, group := range groups {
		if len(group.msgs) >= minBatch {
			return cutIngestBatch(group.msgs)
		}
	}
	// 没有完整批次：最老的 scope 已经等太久，就先处理它，别让小群/私聊永远卡在队列里。
	if oldest := groups[0].msgs[0].Timestamp; oldest > 0 && oldest <= flushBefore {
		return cutIngestBatch(groups[0].msgs)
	}
	return nil
}

// cutIngestBatch 截到单批上限，剩余留在队列下一轮继续。
func cutIngestBatch(msgs []pendingMessage) []pendingMessage {
	if len(msgs) > ingestBatchSize {
		return msgs[:ingestBatchSize]
	}
	return msgs
}

// loadPending 按入队时间取一批，LEFT JOIN messages 回读原文。
// 消息不存在 / 无发送者 / 无内容时标记 Skip，由调用方清账（无法做证据锚点校验）。
func (m *Memory) loadPending(ctx context.Context, limit int) ([]pendingMessage, error) {
	query := `
		SELECT p.msg_id,
		       COALESCE(m.sender_id,''), COALESCE(m.sender_name,''),
		       COALESCE(m.group_id,''), COALESCE(m.content,''), COALESCE(m.timestamp,0)
		FROM mem_ingest_pending p
		LEFT JOIN messages m ON m.id = p.msg_id
		WHERE p.abandoned_at IS NULL`
	m.mu.Lock()
	shardIndex, shardTotal := m.shardIndex, m.shardTotal
	m.mu.Unlock()
	if shardTotal > 1 {
		query += fmt.Sprintf(" AND (p.msg_id %% %d) = %d", shardTotal, shardIndex)
	}
	query += ` ORDER BY p.created_at, p.msg_id LIMIT ?`
	rows, err := m.db.QueryContext(ctx, query, limit)
	if err != nil {
		return nil, err
	}

	var out []pendingMessage
	for rows.Next() {
		var (
			pm       pendingMessage
			senderID string
			groupID  string
		)
		if err := rows.Scan(&pm.ID, &senderID, &pm.SenderName, &groupID, &pm.Content, &pm.Timestamp); err != nil {
			rows.Close()
			return nil, err
		}
		if strings.TrimSpace(senderID) == "" || strings.TrimSpace(pm.Content) == "" {
			pm.Skip = true
			out = append(out, pm)
			continue
		}
		pm.SenderID = senderID
		pm.Scope = ScopeFor(groupID, senderID)
		// 机器人自己的消息保留：机器人可以证明自己的身份、关系和约定，但不能替用户背书。
		if pm.Scope.String() == "" || m.roleFor(senderID, pm.SenderName) == "system" {
			pm.Skip = true
		}
		out = append(out, pm)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// 私聊里机器人出站消息的 scope 会按 bot 自己推导，和用户的私聊 scope 分开。
	// 这里按前后消息把它归回对话对方，机器人约定才能和用户上下文落在同一 scope。
	for i := range out {
		pm := &out[i]
		if pm.Skip || pm.Scope.Kind != "private" || m.roleFor(pm.SenderID, pm.SenderName) != "bot" {
			continue
		}
		var partner string
		err := m.db.QueryRowContext(ctx, `
			SELECT sender_id FROM messages
			WHERE (group_id='' OR group_id='0') AND direction<>'out' AND id<? AND sender_id<>?
			ORDER BY id DESC LIMIT 1`, pm.ID, pm.SenderID).Scan(&partner)
		if err == nil && strings.TrimSpace(partner) != "" {
			pm.Scope = Scope{Kind: "private", ID: partner}
		}
	}
	return out, nil
}

// limitByCharBudget 按字符预算截断批大小，避免长消息把提示词顶出模型上下文。
func limitByCharBudget(msgs []pendingMessage, budget int) []pendingMessage {
	if budget <= 0 {
		return msgs
	}
	total := 0
	for i, msg := range msgs {
		total += utf8.RuneCountInString(msg.Content)
		if i > 0 && total > budget {
			return msgs[:i]
		}
	}
	return msgs
}

// splitByCharBudget 把消息按字符预算切成连续小块；单条超预算时自己成一块。
func splitByCharBudget(msgs []pendingMessage, budget int) [][]pendingMessage {
	if budget <= 0 || len(msgs) == 0 {
		return [][]pendingMessage{msgs}
	}
	var out [][]pendingMessage
	start, total := 0, 0
	for i, msg := range msgs {
		n := utf8.RuneCountInString(msg.Content)
		if i > start && total+n > budget {
			out = append(out, msgs[start:i])
			start, total = i, 0
		}
		total += n
	}
	if start < len(msgs) {
		out = append(out, msgs[start:])
	}
	return out
}

// loadContextMessages 取本批之前同 scope 的最近几条消息，只作为理解指代的上下文。
func (m *Memory) loadContextMessages(ctx context.Context, scope Scope, beforeID int64, limit int) []pendingMessage {
	if beforeID <= 0 || limit <= 0 || scope.ID == "" {
		return nil
	}
	var (
		rows *sql.Rows
		err  error
	)
	if scope.Kind == "group" {
		rows, err = m.db.QueryContext(ctx, `
			SELECT id, COALESCE(sender_id,''), COALESCE(sender_name,''), COALESCE(content,''), COALESCE(timestamp,0)
			FROM messages
			WHERE group_id=? AND id<? AND COALESCE(content,'')<>''
			ORDER BY id DESC LIMIT ?`, scope.ID, beforeID, limit)
	} else {
		// 私聊只取对方历史发言，避免把其他人的私聊混进上下文。
		rows, err = m.db.QueryContext(ctx, `
			SELECT id, COALESCE(sender_id,''), COALESCE(sender_name,''), COALESCE(content,''), COALESCE(timestamp,0)
			FROM messages
			WHERE (group_id='' OR group_id='0') AND sender_id=? AND id<? AND COALESCE(content,'')<>''
			ORDER BY id DESC LIMIT ?`, scope.ID, beforeID, limit)
	}
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []pendingMessage
	for rows.Next() {
		var pm pendingMessage
		if err := rows.Scan(&pm.ID, &pm.SenderID, &pm.SenderName, &pm.Content, &pm.Timestamp); err != nil {
			return nil
		}
		pm.Scope = scope
		out = append(out, pm)
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out
}

func pendingIDs(msgs []pendingMessage) []int64 {
	ids := make([]int64, 0, len(msgs))
	for _, msg := range msgs {
		ids = append(ids, msg.ID)
	}
	return ids
}

func (m *Memory) deletePending(ctx context.Context, ids []int64) {
	if len(ids) == 0 {
		return
	}
	ph := placeholders(len(ids))
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	if _, err := m.db.ExecContext(ctx,
		`DELETE FROM mem_ingest_pending WHERE msg_id IN (`+ph+`)`, args...); err != nil {
		logWarnw("[记忆] 清理抽取队列失败", "count", len(ids), "error", err)
	}
}

// bumpAttempts 记录失败次数；达到上限的消息标记放弃但保留行，便于审计。
func (m *Memory) bumpAttempts(ctx context.Context, msgs []pendingMessage, cause error) {
	now := m.now().UnixMilli()
	for _, msg := range msgs {
		if _, err := m.db.ExecContext(ctx,
			`UPDATE mem_ingest_pending SET attempts = attempts + 1 WHERE msg_id = ?`, msg.ID); err != nil {
			continue
		}
		if _, err := m.db.ExecContext(ctx,
			`UPDATE mem_ingest_pending SET abandoned_at = ?, abandon_reason = ?
			 WHERE msg_id = ? AND abandoned_at IS NULL AND attempts >= ?`,
			now, truncateRunes(cause.Error(), 120), msg.ID, ingestMaxAttempts); err != nil {
			continue
		}
	}
}

// ── 抽取 ──

type rawFact struct {
	MsgID       int64   `json:"msg_id"`
	PersonID    string  `json:"person_id"`
	PersonName  string  `json:"person_name"`
	Key         string  `json:"key"`
	Value       string  `json:"value"`
	Evidence    string  `json:"evidence"`
	Confidence  float64 `json:"confidence"`
	Cardinality string  `json:"cardinality"`
	Object      string  `json:"object"`
}

type rawEpisode struct {
	MsgIDs        rawIDList `json:"msg_ids"`
	Summary       string    `json:"summary"`
	Evidence      string    `json:"evidence"`
	Importance    float64   `json:"importance"`
	SubjectRole   string    `json:"subject_role"`
	OwnerPersonID string    `json:"owner_person_id"`
}

// rawIDList 兼容模型把 msg_ids 写成数字数组、字符串数组或单个字符串/数字。
// 模型经常把消息 ID 当字符串返回，直接按 []int64 解析会让整条情景丢失。
type rawIDList []int64

func (ids *rawIDList) UnmarshalJSON(data []byte) error {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		return nil
	}
	var numbers []int64
	if err := json.Unmarshal(data, &numbers); err == nil {
		*ids = numbers
		return nil
	}
	var items []any
	if err := json.Unmarshal(data, &items); err == nil {
		for _, item := range items {
			switch v := item.(type) {
			case float64:
				if v > 0 {
					*ids = append(*ids, int64(v))
				}
			case string:
				if n, ok := parseIDToken(v); ok {
					*ids = append(*ids, n)
				}
			}
		}
		return nil
	}
	var single int64
	if err := json.Unmarshal(data, &single); err == nil {
		if single > 0 {
			*ids = []int64{single}
		}
		return nil
	}
	var text string
	if err := json.Unmarshal(data, &text); err == nil {
		for _, part := range strings.FieldsFunc(text, func(r rune) bool {
			return r == ',' || r == '，' || r == ' ' || r == '|' || r == ';' || r == '；'
		}) {
			if n, ok := parseIDToken(part); ok {
				*ids = append(*ids, n)
			}
		}
		return nil
	}
	return fmt.Errorf("msg_ids 应为数字/字符串数组: %s", truncateRunes(trimmed, 80))
}

func parseIDToken(s string) (int64, bool) {
	s = strings.TrimSpace(strings.Trim(s, "[]\"'"))
	if s == "" {
		return 0, false
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n <= 0 {
		return 0, false
	}
	return n, true
}

type rawExtraction struct {
	Facts    []rawFact    `json:"facts"`
	Episodes []rawEpisode `json:"episodes"`
}

// extract 先抽事实，再单独抽情景；情景失败只记日志，不影响本批事实落库。
// contextMsgs 只是本批之前的同 scope 上文，帮助模型理解指代，不作为抽取依据。
func (m *Memory) extract(ctx context.Context, msgs, contextMsgs []pendingMessage) (*rawExtraction, error) {
	if len(msgs) == 0 {
		return &rawExtraction{}, nil
	}
	known := m.knownMemoryContext(ctx, msgs[0].Scope.String())
	knownEpisodes := m.knownEpisodeContext(ctx, msgs[0].Scope.String())

	factText, err := m.callExtractModel(ctx, extractFactSystemPrompt, m.buildExtractPrompt(msgs, contextMsgs, known))
	if err != nil {
		return nil, err
	}
	facts, err := m.parseExtractionWithRepair(ctx, factText, "事实抽取")
	if err != nil {
		return nil, err
	}

	// 情景按更小的块分别抽取：推理模型单次输入越长越容易超时。
	// 一块失败只丢这一块，不影响其他块。
	var allEpisodes []rawEpisode
	for _, chunk := range splitByCharBudget(msgs, episodeChunkCharBudget) {
		episodeText, err := m.callExtractModel(ctx, extractEpisodeSystemPrompt,
			m.buildEpisodePrompt(chunk, contextMsgs, knownEpisodes))
		if err != nil {
			logWarnw("[记忆] 情景抽取失败，跳过该块", "error", err, "messages", len(chunk))
			continue
		}
		episodes, err := m.parseExtractionWithRepair(ctx, episodeText, "情景抽取")
		if err != nil {
			logWarnw("[记忆] 情景抽取结果无法解析，跳过该块", "error", err, "messages", len(chunk))
			continue
		}
		allEpisodes = append(allEpisodes, episodes.Episodes...)
	}
	facts.Episodes = allEpisodes
	return facts, nil
}

// parseExtractionWithRepair 解析抽取 JSON；语法不合法时让模型只修 JSON，再解析一次。
// 修复只在失败时发生，正常批次不会多一次模型调用（OutputFixingParser 同款思路）。
func (m *Memory) parseExtractionWithRepair(ctx context.Context, raw, stage string) (*rawExtraction, error) {
	out, err := parseExtraction(raw)
	if err == nil {
		return out, nil
	}
	logWarnw("[记忆] "+stage+" JSON 不合法，尝试修复一次", "error", err)
	fixed, repairErr := m.repairExtractionJSON(ctx, raw, err)
	if repairErr != nil {
		return nil, fmt.Errorf("%s修复失败: %w", stage, repairErr)
	}
	out, err = parseExtraction(fixed)
	if err != nil {
		return nil, fmt.Errorf("%s修复后仍无法解析: %w", stage, err)
	}
	return out, nil
}

// repairExtractionJSON 让模型只修 JSON 语法，不增删内容。
func (m *Memory) repairExtractionJSON(ctx context.Context, raw string, parseErr error) (string, error) {
	user := fmt.Sprintf("错误信息：%v\n原始内容：\n%s", parseErr, truncateRunes(raw, 8000))
	return m.callExtractModel(ctx, extractRepairSystemPrompt, user)
}

const extractRepairSystemPrompt = `你是 JSON 修复器。输入是一段本该是 JSON 的抽取结果，但语法不合法。
请只修复 JSON 语法（括号、逗号、引号、转义等），不要增删事实或情景，不要改字段名，不要输出解释、Markdown 或代码块。
只输出修复后的 JSON。`

// callExtractModel 调用抽取模型并施加单次超时。
func (m *Memory) callExtractModel(ctx context.Context, system, user string) (string, error) {
	chat := m.chatModel()
	if chat == nil {
		return "", errors.New("memory: 未配置抽取模型")
	}

	type result struct {
		text string
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		text, err := chat.Chat([]llm.ChatMessage{
			{Role: "system", Content: system},
			{Role: "user", Content: user},
		})
		ch <- result{text: text, err: err}
	}()

	timeout := extractTimeout
	if deadline, ok := ctx.Deadline(); ok {
		if remain := time.Until(deadline); remain < timeout {
			timeout = remain
		}
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case r := <-ch:
		if r.err != nil {
			return "", r.err
		}
		return r.text, nil
	case <-timer.C:
		return "", fmt.Errorf("memory: 抽取超时（%s）", timeout)
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// DebugExtraction 用真实抽取提示词分别跑事实和情景，只返回原始输出，不写库。
func (m *Memory) DebugExtraction(ctx context.Context, msgs []Message) (string, error) {
	pending := make([]pendingMessage, 0, len(msgs))
	for _, msg := range msgs {
		pending = append(pending, pendingMessage{
			ID:         msg.ID,
			SenderID:   msg.SenderID,
			SenderName: msg.SenderName,
			Scope:      msg.Scope,
			Content:    msg.Content,
			Timestamp:  msg.EventTS.UnixMilli(),
		})
	}
	if len(pending) == 0 {
		return "", nil
	}
	known := m.knownMemoryContext(ctx, pending[0].Scope.String())
	knownEpisodes := m.knownEpisodeContext(ctx, pending[0].Scope.String())
	factText, err := m.callExtractModel(ctx, extractFactSystemPrompt, m.buildExtractPrompt(pending, nil, known))
	if err != nil {
		return "", err
	}
	episodeText, err := m.callExtractModel(ctx, extractEpisodeSystemPrompt, m.buildEpisodePrompt(pending, nil, knownEpisodes))
	if err != nil {
		return "", err
	}
	return "【事实抽取】\n" + factText + "\n\n【情景抽取】\n" + episodeText, nil
}

const extractFactSystemPrompt = `你是事实抽取器。只从用户给出的聊天消息里抽取长期事实，输出严格 JSON，不要 Markdown 代码块，不要解释。
JSON 结构：
{"facts":[{"msg_id":0,"person_id":"","person_name":"","key":"","value":"","evidence":"","confidence":0.8,"cardinality":"set","object":""}]}
规则：
1. 只抽说话人本人在消息里明确说出的稳定信息；person_id 必须等于该消息的 sender_id。
2. value 必须是一句能独立看懂的话：谁、做了什么或是什么、结果或状态。不要写「但是操作不了」「前台退出」这种离开上下文就看不懂的碎片。
3. key 只是槽位标签，可以留空。拿不准就留空；系统会让这句话单独成条，不会跟别的事实冲突。
4. cardinality 表示这件事能不能同时有多个答案：当前手机、所在地、年龄、职业、对某个具体人的关系填 single；喜欢的食物、拥有的设备、习惯、朋友填 set。拿不准填 set。
5. 关系类：key 填「关系」，object 填这条消息里被提到的对象（昵称或 ID），value 只写关系本身（爸爸/哥哥/朋友），不要把「哥哥的爸爸」写成本人的关系，也不要推理多层关系。object 写不清就不抽。
6. evidence 必须逐字摘自对应消息原文，能支撑该条事实，不得改写或拼接。
7. 疑问句、假设、转述他人、玩笑、临时状态、一次性动作一律不抽。
8. 机器人自己的发言只作背景，不能证明用户事实；机器人明确说出的自己的身份、称呼、关系、喜好、状态和约定可以抽，person_id 填机器人自己的 ID。
9. 只抽本轮新出现或明确变更的信息；已记录内容里有的不要重复输出。
10. 工作/项目里的需求、功能、规则、方案不是个人事实，除非本人明确说自己长期这样做。
11. 明确约定具体时间、地点或事情时，用 key=约定；随口承诺不要抽。
12. 最多 12 条事实；没有可抽取内容时返回 {"facts":[]}。
13. 只有【待抽取消息】里的内容可以作为证据；【上文】只用来理解指代，不能写进结果。
14. 同一件事分散在多条消息里，只输出一条完整事实，不要一句话一条，也不要拆成多条。
15. 一次性排障过程（坏了、报错、重装、试了不行）、当天琐事、临时状态、纯吐槽不抽；只抽最终结论或长期状态。
16. 不要用「陈述/观点/信息」这类泛键；没有合适槽位就留空，系统会按独立陈述处理。`

const extractEpisodeSystemPrompt = `你是情景归纳器。只从聊天消息里归纳值得以后回忆的情景，输出严格 JSON，不要 Markdown 代码块，不要解释。
JSON 结构：
{"episodes":[{"msg_ids":[],"summary":"","evidence":"","importance":0.5,"subject_role":"human","owner_person_id":""}]}
规则：
1. 只归纳真实发生的共同经历：一起做的事、重要决定、约定、冲突、关系变化或明显情绪转折。
2. 用户单纯询问机器人、命令测试、查天气、发表情、工具调用、寒暄，不算情景。
3. 一段对话只归纳一件事；summary 一句话、最多 40 字，要写「发生了什么」，不要写「用户询问……」这种流水账。
4. msg_ids 只引用支撑这件事的消息；evidence 必须逐字摘自这些消息。
5. importance：0.2 普通闲聊，0.5 有信息量，0.8 重要经历或关系变化。
6. 没有值得记的情景就返回 {"episodes":[]}，不要硬凑。
7. 机器人单方面的动作、汇报、工具调用不单独成情景；情景必须有真人参与。
8. 只是讨论某个话题、交换信息，不算情景；要有具体决定、约定、行动或情绪变化。
9. 只能引用【待抽取消息】里的 msg_ids；【上文】只用来理解指代，不能作为情景依据。`

func (m *Memory) buildExtractPrompt(msgs, contextMsgs []pendingMessage, known string) string {
	var b strings.Builder
	b.WriteString("事实 key 是槽位标签，不是白名单，可以留空。常见示例：姓名、昵称、年龄、职业、所在地、身份、学历、喜欢_食物、喜欢_活动、讨厌_食物、习惯、约定、正在学习、拥有的_设备、使用的_手机。关系请用 key=关系，并在 object 里写对象。\n")
	if strings.TrimSpace(known) != "" {
		b.WriteString(known)
	}
	b.WriteString(renderContextBlock(m, contextMsgs))
	b.WriteString("\n【待抽取消息】\n")
	b.WriteString(renderPendingMessages(m, msgs))
	return b.String()
}

func (m *Memory) buildEpisodePrompt(msgs, contextMsgs []pendingMessage, known string) string {
	var b strings.Builder
	if strings.TrimSpace(known) != "" {
		b.WriteString(known)
		b.WriteString("\n")
	}
	b.WriteString(renderContextBlock(m, contextMsgs))
	b.WriteString("【待抽取消息】\n")
	b.WriteString(renderPendingMessages(m, msgs))
	return b.String()
}

// renderContextBlock 渲染上文块；没有上文时返回空串，不占提示词。
func renderContextBlock(m *Memory, msgs []pendingMessage) string {
	if len(msgs) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n【上文（只帮助理解指代，不要从这里抽取事实或情景）】\n")
	for _, msg := range msgs {
		fmt.Fprintf(&b, "[%d] %s: %s\n", msg.ID, msg.SenderName, truncateRunes(msg.Content, promptMessageRunes))
	}
	return b.String()
}

func renderPendingMessages(m *Memory, msgs []pendingMessage) string {
	var b strings.Builder
	for _, msg := range msgs {
		role := ""
		if m.roleFor(msg.SenderID, msg.SenderName) == "bot" {
			role = "（机器人自己）"
		}
		b.WriteString(fmt.Sprintf("[%d] %s(%s)%s: %s\n",
			msg.ID, msg.SenderName, msg.SenderID, role, truncateRunes(msg.Content, promptMessageRunes)))
	}
	return b.String()
}

// knownEpisodeContext 取当前 scope 最近 3 条情景，供抽取时去重。
func (m *Memory) knownEpisodeContext(ctx context.Context, scopeID string) string {
	if scopeID == "" {
		return ""
	}
	rows, err := m.db.QueryContext(ctx, `
		SELECT summary FROM mem_episodes
		WHERE scope_id=? AND strength>0
		ORDER BY last_seen_ts DESC, id DESC LIMIT 3`, scopeID)
	if err != nil {
		return ""
	}
	defer rows.Close()
	var lines []string
	for rows.Next() {
		var summary string
		if err := rows.Scan(&summary); err != nil {
			break
		}
		if text := strings.TrimSpace(summary); text != "" {
			lines = append(lines, "- "+truncateRunes(text, 80))
		}
	}
	if len(lines) == 0 {
		return ""
	}
	return "\n最近已记录的情景（只在重复时参考，不要照抄）：\n" + strings.Join(lines, "\n") + "\n"
}

func (m *Memory) knownMemoryContext(ctx context.Context, scopeID string) string {
	if scopeID == "" {
		return ""
	}
	var b strings.Builder

	rows, err := m.db.QueryContext(ctx,
		`SELECT fact_key, value_text FROM mem_facts
		 WHERE scope_id=? AND valid_to IS NULL
		 ORDER BY last_seen_ts DESC, id DESC LIMIT 40`, scopeID)
	if err == nil {
		var facts []string
		for rows.Next() {
			var key, value string
			if err := rows.Scan(&key, &value); err != nil {
				break
			}
			facts = append(facts, "- "+displayFactKey(key)+"："+value)
		}
		rows.Close()
		if len(facts) > 0 {
			b.WriteString("\n已记录事实（不要重复输出；只有明确变化才写新值）：\n")
			b.WriteString(strings.Join(facts, "\n"))
			b.WriteString("\n")
		}
	}

	rows, err = m.db.QueryContext(ctx,
		`SELECT summary FROM mem_episodes
		 WHERE scope_id=? AND strength>0
		 ORDER BY last_seen_ts DESC, id DESC LIMIT 15`, scopeID)
	if err == nil {
		var episodes []string
		for rows.Next() {
			var summary string
			if err := rows.Scan(&summary); err != nil {
				break
			}
			episodes = append(episodes, "- "+summary)
		}
		rows.Close()
		if len(episodes) > 0 {
			b.WriteString("\n已记录情景（不要重复输出）：\n")
			b.WriteString(strings.Join(episodes, "\n"))
			b.WriteString("\n")
		}
	}
	return b.String()
}

// parseExtraction 容忍模型把 JSON 包在代码块、思考块或前后加解释。
func parseExtraction(raw string) (*rawExtraction, error) {
	// 推理模型（glm-z1 等）会先输出 <think> 块，里面的花括号会把 JSON 范围带偏。
	s := strings.TrimSpace(llm.StripThinking(raw))
	if i := strings.Index(s, "```"); i >= 0 {
		s = s[i+3:]
		if j := strings.Index(s, "```"); j >= 0 {
			s = s[:j]
		}
		s = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(s), "json"))
	}
	start := strings.Index(s, "{")
	if start < 0 {
		return nil, fmt.Errorf("memory: 抽取结果不是 JSON: %q", truncateRunes(raw, 200))
	}
	// 模型偶尔会输出两个 JSON 对象。取第一个完整的 {...}，不要从第一个 { 拼到最后一个 }。
	obj := firstJSONObject(s[start:])
	if obj == "" {
		return nil, fmt.Errorf("memory: 抽取结果不是完整 JSON: %q", truncateRunes(raw, 200))
	}
	var out rawExtraction
	if err := json.Unmarshal([]byte(obj), &out); err != nil {
		return nil, fmt.Errorf("memory: 解析抽取 JSON 失败: %w", err)
	}
	return &out, nil
}

// firstJSONObject 返回字符串里第一个括号配平的 JSON 对象；括号内的字符串和转义会被跳过。
func firstJSONObject(s string) string {
	depth := 0
	inString := false
	escaped := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inString {
			if escaped {
				escaped = false
				continue
			}
			switch c {
			case '\\':
				escaped = true
			case '"':
				inString = false
			}
			continue
		}
		switch c {
		case '"':
			inString = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return s[:i+1]
			}
		}
	}
	return ""
}

// ── 规则闸与落库 ──

type factCandidate struct {
	PersonID       string
	PersonName     string
	ScopeID        string
	Key            string
	Value          string
	SpeakerID      string
	MsgID          int64
	SourceIDs      []int64
	Confidence     float64
	ValidFrom      int64
	Evidence       string
	QuoteStart     int
	QuoteEnd       int
	SubjectRole    string
	Section        string
	Stability      string
	Counterparty   string
	ReuseID        int64
	Cardinality    string
	ConflictGroup  string
	SupersedesID   int64
	ObjectPersonID string
	Authority      string
}

type episodeCandidate struct {
	ScopeID       string
	Topic         string
	Summary       string
	MsgIDs        []int64
	EventTS       int64
	StartTS       int64
	EndTS         int64
	Importance    float64
	SubjectRole   string
	OwnerPersonID string
	OwnerName     string
	Kind          string // 为空时按对话情景处理（chat）
	TitleSrc      string // 为空时按 llm 处理；系统情景可放来源引用
}

type writeResult struct {
	factIDs      []int64
	factTexts    map[int64]string
	episodeIDs   []int64
	episodeTexts map[int64]string
}

func (m *Memory) applyExtraction(ctx context.Context, msgs []pendingMessage, raw *rawExtraction) (*writeResult, error) {
	byID := make(map[int64]pendingMessage, len(msgs))
	for _, msg := range msgs {
		byID[msg.ID] = msg
	}

	facts := make([]factCandidate, 0, len(raw.Facts))
	for _, f := range raw.Facts {
		if c, ok := m.gateFact(ctx, f, byID); ok {
			facts = append(facts, c)
		}
	}
	episodes := make([]episodeCandidate, 0, len(raw.Episodes))
	for _, e := range raw.Episodes {
		if c, ok := m.gateEpisode(e, byID); ok {
			episodes = append(episodes, c)
		}
	}

	// 出处校验之后，语义是否值得记、属于哪个栏目，交给审核模型。
	// 审核调用失败按批次失败处理，保留积压重试；不要静默丢掉已经通过证据校验的事实。
	judged, err := m.judgeFacts(ctx, msgs, facts)
	if err != nil {
		return nil, fmt.Errorf("记忆审核失败: %w", err)
	}
	facts = judged
	if len(facts) > extractMaxFacts {
		facts = facts[:extractMaxFacts]
	}
	if len(episodes) > extractMaxEpisodes {
		episodes = episodes[:extractMaxEpisodes]
	}

	res := &writeResult{
		factTexts:    make(map[int64]string),
		episodeTexts: make(map[int64]string),
	}
	now := m.now().UnixMilli()

	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	for _, c := range facts {
		if c.ReuseID > 0 {
			if err := m.reuseFactTx(tx, c, now); err != nil {
				return nil, err
			}
			continue
		}
		id, err := m.upsertFactTx(tx, c, now)
		if err != nil {
			return nil, err
		}
		if id > 0 {
			res.factIDs = append(res.factIDs, id)
			res.factTexts[id] = factText(c.Key, c.Value)
			if err := capLiveFactsTx(tx, c.PersonID, c.ScopeID, c.Key, c.Cardinality, now); err != nil {
				return nil, err
			}
		}
	}
	for _, c := range episodes {
		id, err := m.upsertEpisodeTx(tx, c, now)
		if err != nil {
			return nil, err
		}
		if id > 0 {
			res.episodeIDs = append(res.episodeIDs, id)
			res.episodeTexts[id] = c.Summary
		}
	}

	// 成员表按本批消息补全；画像在读取时按活跃事实即时生成。
	for _, msg := range msgs {
		role := m.roleFor(msg.SenderID, msg.SenderName)
		if err := m.touchMemberTx(tx, msg.Scope.String(), msg.SenderID, msg.SenderName, role, now); err != nil {
			return nil, err
		}
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}
	logExtractedMemories(facts, episodes)
	return res, nil
}

// gateFact 只做出处校验：证据必须在发送者自己的消息里逐字出现，归属必须与发送者一致。
// 语义是否值得记、属于哪个栏目，交给后面的审核模型判断。
func (m *Memory) gateFact(ctx context.Context, f rawFact, byID map[int64]pendingMessage) (factCandidate, bool) {
	msg, ok := byID[f.MsgID]
	if !ok {
		return factCandidate{}, false
	}
	role := m.roleFor(msg.SenderID, msg.SenderName)
	if role != "human" && role != "bot" {
		return factCandidate{}, false
	}
	evidence := strings.TrimSpace(f.Evidence)
	own := stripQuotedContent(msg.Content)
	if looksLikeCommand(own) {
		return factCandidate{}, false
	}
	if evidence == "" || !strings.Contains(own, evidence) {
		return factCandidate{}, false
	}

	value := strings.TrimSpace(f.Value)
	if value == "" {
		return factCandidate{}, false
	}
	// 只保留长度上限，不切断完整句子。
	if utf8.RuneCountInString(value) > 60 {
		value = truncateRunes(value, 60)
	}

	person := strings.TrimSpace(f.PersonID)
	if person == "" {
		person = msg.SenderID
	}
	if role == "bot" {
		// 机器人只能证明机器人自己的事实，不能替用户背书。
		if person != msg.SenderID && person != msg.SenderName {
			return factCandidate{}, false
		}
		person = msg.SenderID
	} else if person != msg.SenderID && person != msg.SenderName {
		return factCandidate{}, false
	}

	cardinality := normalizeCardinality(f.Cardinality)
	key, knownKey := canonicalFactKey(f.Key)
	objectID := ""
	if isRelationFactKey(f.Key) || strings.TrimSpace(f.Object) != "" {
		var objectName string
		objectID, objectName, ok = m.resolveRelationObject(ctx, msg.Scope.String(), f.Object)
		if !ok {
			// 关系对象说不清就不写，避免把“哥哥的爸爸”记到本人头上。
			return factCandidate{}, false
		}
		key = relationKey(objectID)
		cardinality = CardinalitySingle
		// 值里带上对象名字，展示和召回时不用再查一次。
		value = objectName + "：" + value
	} else if !knownKey {
		// 没有明确键的陈述各自独立成一条。
		key = statementKey(msg.ID)
	}
	if strings.TrimSpace(key) == "" {
		return factCandidate{}, false
	}

	conf := f.Confidence
	if conf <= 0 {
		conf = 0.7
	}
	if conf > 1 {
		conf = 1
	}
	validFrom := msg.Timestamp
	if validFrom <= 0 {
		validFrom = m.now().UnixMilli()
	}
	start, end := quoteRange(own, evidence)
	if start < 0 {
		return factCandidate{}, false
	}
	return factCandidate{
		PersonID:       person,
		PersonName:     msg.SenderName,
		ScopeID:        msg.Scope.String(),
		Key:            key,
		Value:          value,
		SpeakerID:      msg.SenderID,
		MsgID:          msg.ID,
		SourceIDs:      []int64{msg.ID},
		Confidence:     conf,
		ValidFrom:      validFrom,
		Evidence:       evidence,
		QuoteStart:     start,
		QuoteEnd:       end,
		SubjectRole:    role,
		Cardinality:    cardinality,
		ObjectPersonID: objectID,
		Authority:      "direct_user",
	}, true
}

// resolveRelationObject 把关系对象（昵称或 ID）解析成同群成员。
// 解析不出来返回 false，由调用方丢弃该关系，而不是猜。
func (m *Memory) resolveRelationObject(ctx context.Context, scopeID, token string) (string, string, bool) {
	token = strings.TrimSpace(token)
	if token == "" {
		return "", "", false
	}
	var personID, displayName string
	err := m.db.QueryRowContext(ctx, `
		SELECT person_id, display_name FROM mem_members
		WHERE scope_id=? AND (person_id=? OR display_name=?)
		ORDER BY updated_at DESC LIMIT 1`, scopeID, token, token).Scan(&personID, &displayName)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		logWarnw("[记忆] 关系对象解析失败", "scope", scopeID, "object", token, "error", err)
	}
	if personID == "" && strings.HasPrefix(scopeID, "group:") {
		// 同批新成员还没写进 mem_members：回查本群最近消息的发送者。
		gid := strings.TrimPrefix(scopeID, "group:")
		err = m.db.QueryRowContext(ctx, `
			SELECT sender_id, sender_name FROM messages
			WHERE group_id=? AND (sender_id=? OR sender_name=?)
			ORDER BY id DESC LIMIT 1`, gid, token, token).Scan(&personID, &displayName)
		if err != nil {
			return "", "", false
		}
	}
	if personID == "" {
		return "", "", false
	}
	displayName = strings.TrimSpace(displayName)
	if displayName == "" {
		displayName = personID
	}
	return strings.TrimSpace(personID), displayName, true
}

// gateEpisode 情景来源必须全部在本批、同一 scope，证据逐字可回查，owner 必须是引用消息的发送者之一。
func (m *Memory) gateEpisode(e rawEpisode, byID map[int64]pendingMessage) (episodeCandidate, bool) {
	summary := strings.TrimSpace(e.Summary)
	if summary == "" {
		return episodeCandidate{}, false
	}
	summary = truncateRunes(summary, 60)
	if episodeIsJustDiscussion(summary) {
		return episodeCandidate{}, false
	}
	if len(e.MsgIDs) == 0 {
		return episodeCandidate{}, false
	}

	scope := ""
	var (
		ids      []int64
		senders  = make(map[string]bool)
		contents []string
		hasHuman bool
		eventTS  int64
		startTS  int64
	)
	for _, id := range e.MsgIDs {
		msg, ok := byID[id]
		if !ok {
			return episodeCandidate{}, false
		}
		if scope == "" {
			scope = msg.Scope.String()
		} else if scope != msg.Scope.String() {
			return episodeCandidate{}, false
		}
		ids = append(ids, id)
		contents = append(contents, stripQuotedContent(msg.Content))
		senders[msg.SenderID] = true
		senders[msg.SenderName] = true
		if m.roleFor(msg.SenderID, msg.SenderName) == "human" {
			hasHuman = true
		}
		if msg.Timestamp > eventTS {
			eventTS = msg.Timestamp
		}
		if startTS == 0 || msg.Timestamp < startTS {
			startTS = msg.Timestamp
		}
	}
	if scope == "" || !hasHuman {
		return episodeCandidate{}, false
	}
	evidence := strings.TrimSpace(e.Evidence)
	if evidence == "" || !episodeEvidenceFound(evidence, strings.Join(contents, "\n")) {
		return episodeCandidate{}, false
	}

	owner := normalizeEpisodeOwner(e.OwnerPersonID, senders)
	if owner != "" && !senders[owner] {
		return episodeCandidate{}, false
	}
	if owner == "" {
		for _, id := range ids {
			msg := byID[id]
			if m.roleFor(msg.SenderID, msg.SenderName) == "human" {
				owner = msg.SenderID
				break
			}
		}
	}
	role := strings.TrimSpace(e.SubjectRole)
	if role == "" {
		role = "human"
	}
	if role != "human" && role != "bot" && role != "system" {
		role = "human"
	}
	importance := e.Importance
	if importance <= 0 {
		importance = 0.5
	}
	if importance > 1 {
		importance = 1
	}
	importance = adjustEpisodeImportance(summary, importance)
	ownerName := ""
	for _, id := range ids {
		msg := byID[id]
		if msg.SenderID == owner || msg.SenderName == owner {
			ownerName = msg.SenderName
			break
		}
	}
	return episodeCandidate{
		ScopeID:       scope,
		Summary:       summary,
		MsgIDs:        ids,
		EventTS:       eventTS,
		StartTS:       startTS,
		EndTS:         eventTS,
		Importance:    importance,
		SubjectRole:   role,
		OwnerPersonID: owner,
		OwnerName:     ownerName,
	}, true
}

// episodeEvidenceFound 情景证据可能跨多条消息，合起来能对上即可。
func episodeEvidenceFound(evidence, combined string) bool {
	if strings.Contains(combined, evidence) {
		return true
	}
	flatCombined := normalizeWhitespace(combined)
	flatEvidence := normalizeWhitespace(evidence)
	if flatEvidence != "" && strings.Contains(flatCombined, flatEvidence) {
		return true
	}
	// 模型常把多句证据用空格拼在一起；按行/句/空格切开后逐段回查。
	segments := strings.FieldsFunc(evidence, func(r rune) bool {
		return r == '\n' || r == '；' || r == ';' || r == '。' || unicode.IsSpace(r)
	})
	matched := 0
	for _, segment := range segments {
		segment = strings.TrimSpace(segment)
		if utf8.RuneCountInString(segment) < 3 {
			continue
		}
		if !strings.Contains(flatCombined, normalizeWhitespace(segment)) {
			return false
		}
		matched++
	}
	return matched > 0
}

func normalizeWhitespace(s string) string {
	var b strings.Builder
	for _, r := range s {
		if unicode.IsSpace(r) {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// normalizeEpisodeOwner 把模型输出的「名字(id)」还原成可校验的发送者标识。
func normalizeEpisodeOwner(owner string, senders map[string]bool) string {
	owner = strings.TrimSpace(owner)
	if owner == "" || senders[owner] {
		return owner
	}
	for _, pair := range [][2]string{{"(", ")"}, {"（", "）"}} {
		if i := strings.LastIndex(owner, pair[0]); i > 0 && strings.HasSuffix(owner, pair[1]) {
			candidate := strings.TrimSpace(owner[i+len(pair[0]) : len(owner)-len(pair[1])])
			if senders[candidate] {
				return candidate
			}
		}
	}
	for key := range senders {
		if key == "" || !strings.Contains(owner, key) {
			continue
		}
		if isAllDigits(key) {
			return key
		}
	}
	for key := range senders {
		if key != "" && strings.Contains(owner, key) {
			return key
		}
	}
	return owner
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// episodeIsJustDiscussion 只讨论话题、交换信息，没有决定/约定/行动/情绪变化，不算情景。
func episodeIsJustDiscussion(summary string) bool {
	if !containsAny(summary, []string{"讨论", "聊", "提到"}) {
		return false
	}
	outcome := []string{"决定", "约定", "答应", "确定", "确认", "一起", "计划", "和好", "吵架", "表白", "生日", "见面", "出发", "去了", "做了", "完成", "买到", "到达", "周日", "周末", "明天", "今天", "约", "集合", "带", "公园", "吃", "玩", "坐船"}
	return !containsAny(summary, outcome)
}

// adjustEpisodeImportance 按内容给情景分档，避免全部 0.5。
func adjustEpisodeImportance(summary string, importance float64) float64 {
	if containsAny(summary, []string{"约定", "决定", "答应", "表白", "吵架", "和好", "生日", "纪念", "见面", "旅行", "一起去", "计划", "确认", "周日", "周末", "约"}) && importance < 0.7 {
		return 0.7
	}
	if containsAny(summary, []string{"讨论", "聊", "提到"}) && importance > 0.4 {
		return 0.4
	}
	return importance
}

func (m *Memory) upsertFactTx(tx *sql.Tx, c factCandidate, now int64) (int64, error) {
	if c.Cardinality == "" {
		c.Cardinality = CardinalitySet
	}
	if c.ConflictGroup == "" {
		c.ConflictGroup = factConflictGroup(c.ScopeID, c.Key, c.Cardinality, c.Value)
	}
	sourceIDs := marshalIDs(c.SourceIDs)
	note := encodeFactNote(c)

	// 1) 同值：只加强证据和出现时间。状态按冲突组重新计算：
	// 同组还有别的活跃值就保持 conflicted，没有才转正。
	var (
		existingID    int64
		existingSrc   string
		existingGroup string
	)
	err := tx.QueryRow(`SELECT id, source_msg_ids, conflict_group FROM mem_facts
		WHERE person_id=? AND scope_id=? AND fact_key=? AND value_text=?
		  AND status IN ('active','conflicted')`,
		c.PersonID, c.ScopeID, c.Key, c.Value).Scan(&existingID, &existingSrc, &existingGroup)
	if err == nil {
		if existingGroup != "" {
			c.ConflictGroup = existingGroup
		}
		if c.SupersedesID > 0 && c.SupersedesID != existingID {
			if _, err := supersedeFactTx(tx, c, existingID, now); err != nil {
				return 0, err
			}
		}
		status, err := factStatusForTx(tx, c, existingID)
		if err != nil {
			return 0, err
		}
		var validTo any
		closeReason := ""
		if status == FactStatusConflicted {
			validTo = now
			closeReason = FactStatusConflicted
		}
		if _, err = tx.Exec(`UPDATE mem_facts
			SET last_seen_ts=?, confidence=MAX(confidence,?), source_msg_ids=?,
			    value_note=COALESCE(NULLIF(?, ''), value_note),
			    evidence_quote=?, quote_start=?, quote_end=?, status=?,
			    valid_to=?, invalidated_at=NULL, close_reason=?
			WHERE id=?`,
			now, c.Confidence, mergeIDs(existingSrc, c.SourceIDs), note,
			c.Evidence, c.QuoteStart, c.QuoteEnd, status, validTo, closeReason, existingID); err != nil {
			return 0, err
		}
		return existingID, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}

	// 2) 模型明确取代：先关旧值。只允许取代同人、同群、同冲突组的 claim，
	// 防止目标 id 传错时误伤另一个槽位。
	superseded := false
	if c.SupersedesID > 0 {
		if superseded, err = supersedeFactTx(tx, c, 0, now); err != nil {
			return 0, err
		}
	}

	// 3) 冲突组里已经有别的活跃值、又没有明确取代时，新值只进 conflicted。
	status, err := factStatusForTx(tx, c, 0)
	if err != nil {
		return 0, err
	}
	var (
		validTo       any = nil
		invalidatedAt any = nil
		closeReason       = ""
	)
	if status == FactStatusConflicted {
		validTo = now
		closeReason = FactStatusConflicted
	}

	res, err := tx.Exec(`INSERT INTO mem_facts
		(person_id, scope_id, fact_key, value_text, value_note, speaker_id, source_msg_ids,
		 confidence, sensitivity, valid_from, valid_to, invalidated_at, close_reason,
		 first_seen_ts, last_seen_ts, created_at, evidence_quote, quote_start, quote_end, subject_role,
		 cardinality, conflict_group, status, authority, object_person_id)
		VALUES (?,?,?,?,?,?,?,?, '', ?, ?, ?, ?, ?,?,?,?,?,?,?,?,?,?,?,?)`,
		c.PersonID, c.ScopeID, c.Key, c.Value, note, c.SpeakerID, sourceIDs,
		c.Confidence, c.ValidFrom, validTo, invalidatedAt, closeReason,
		now, now, now, c.Evidence, c.QuoteStart, c.QuoteEnd, c.SubjectRole,
		c.Cardinality, c.ConflictGroup, status, c.Authority, c.ObjectPersonID)
	if err != nil {
		// 并发下唯一索引冲突：回读已存在行，避免重复向量化。
		if err := tx.QueryRow(`SELECT id FROM mem_facts
			WHERE person_id=? AND scope_id=? AND fact_key=? AND value_text=?
			  AND status IN ('active','conflicted')`,
			c.PersonID, c.ScopeID, c.Key, c.Value).Scan(&existingID); err == nil {
			return existingID, nil
		}
		return 0, err
	}
	id, _ := res.LastInsertId()
	if superseded && id > 0 {
		if _, err := tx.Exec(`UPDATE mem_facts SET superseded_by=? WHERE id=?`, id, c.SupersedesID); err != nil {
			return 0, err
		}
		if _, err := tx.Exec(`INSERT INTO mem_fact_transitions
			(old_fact_id, new_fact_id, transition_type, reason, created_at)
			VALUES (?,?,?,?,?)`, c.SupersedesID, id, "supersede", "model_replace", now); err != nil {
			return 0, err
		}
	}
	return id, nil
}

// factStatusForTx 计算冲突状态：同 scope、同冲突组里还有别的 active claim 时返回 conflicted。
func factStatusForTx(tx *sql.Tx, c factCandidate, selfID int64) (string, error) {
	var other int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM mem_facts
		WHERE person_id=? AND scope_id=? AND conflict_group=? AND status='active' AND id<>?`,
		c.PersonID, c.ScopeID, c.ConflictGroup, selfID).Scan(&other); err != nil {
		return "", err
	}
	if other > 0 {
		return FactStatusConflicted, nil
	}
	return FactStatusActive, nil
}

// supersedeFactTx 关闭被明确取代的 claim，并记录状态转换。
// newID 是接管的新事实 id；新值尚未插入时传 0，插入后再回填 superseded_by。
func supersedeFactTx(tx *sql.Tx, c factCandidate, newID, now int64) (bool, error) {
	var next any
	if newID > 0 {
		next = newID
	}
	res, err := tx.Exec(`UPDATE mem_facts
		SET status=?, valid_to=?, invalidated_at=?, close_reason='superseded', superseded_by=?
		WHERE id=? AND person_id=? AND scope_id=? AND conflict_group=?
		  AND status IN ('active','conflicted')`,
		FactStatusSuperseded, now, now, next, c.SupersedesID,
		c.PersonID, c.ScopeID, c.ConflictGroup)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil || n == 0 {
		return false, err
	}
	if _, err := tx.Exec(`INSERT INTO mem_fact_transitions
		(old_fact_id, new_fact_id, transition_type, reason, created_at)
		VALUES (?,?,?,?,?)`, c.SupersedesID, next, "supersede", "model_replace", now); err != nil {
		return false, err
	}
	return true, nil
}

type factNote struct {
	Section      string `json:"section,omitempty"`
	Stability    string `json:"stability,omitempty"`
	Counterparty string `json:"counterparty,omitempty"`
	// MergeDepth 已经整理过几次；>=1 的条目不再参与合并，避免反复改写同一段摘要。
	MergeDepth int `json:"merge_depth,omitempty"`
}

func encodeFactNote(c factCandidate) string {
	note := factNote{Section: c.Section, Stability: c.Stability, Counterparty: c.Counterparty}
	if note.Section == "" && note.Stability == "" && note.Counterparty == "" && note.MergeDepth == 0 {
		return ""
	}
	b, err := json.Marshal(note)
	if err != nil {
		return ""
	}
	return string(b)
}

func decodeFactNote(raw string) factNote {
	var note factNote
	if strings.TrimSpace(raw) == "" {
		return note
	}
	_ = json.Unmarshal([]byte(raw), &note)
	return note
}

// reuseFactTx 审核判定与已有事实重复时，只追加出现时间和来源，不新增行。
func (m *Memory) reuseFactTx(tx *sql.Tx, c factCandidate, now int64) error {
	var existingSrc string
	if err := tx.QueryRow(`SELECT source_msg_ids FROM mem_facts
		WHERE id=? AND status IN ('active','conflicted')`, c.ReuseID).Scan(&existingSrc); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	}
	_, err := tx.Exec(`UPDATE mem_facts
		SET last_seen_ts=?, confidence=MAX(confidence,?), source_msg_ids=?
		WHERE id=?`,
		now, c.Confidence, mergeIDs(existingSrc, c.SourceIDs), c.ReuseID)
	return err
}

func looksLikeCommand(s string) bool {
	t := strings.TrimSpace(s)
	if t == "" {
		return false
	}
	return strings.HasPrefix(t, "/") || strings.HasPrefix(t, "#") || strings.HasPrefix(t, "／") || strings.HasPrefix(t, "＃")
}

// stripQuotedContent 去掉消息里的 [回复: ...] 引用块，避免把引用作者的话当成当前发送者自述。
func stripQuotedContent(content string) string {
	markers := []string{"[回复:", "[回复：", "[回复 ", "[引用:", "[引用：", "[引用 "}
	for {
		start := -1
		markerLen := 0
		for _, marker := range markers {
			if idx := strings.Index(content, marker); idx >= 0 && (start < 0 || idx < start) {
				start = idx
				markerLen = len(marker)
			}
		}
		if start < 0 {
			return content
		}
		end := strings.Index(content[start+markerLen:], "]")
		if end < 0 {
			return content[:start]
		}
		content = content[:start] + content[start+markerLen+end+1:]
	}
}

// normalizeFactValue 抹平空白、标点和大小写，用于判断同一事实的不同写法。
func normalizeFactValue(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.IsSymbol(r) {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// factLiveCap 同一人多值键最多保留多少条 live；单值键只留 1 条。
const factLiveCap = 8

func capLiveFactsTx(tx *sql.Tx, personID, scopeID, key, cardinality string, now int64) error {
	// 单值槽位由 upsertFactTx 的冲突规则处理；这里只裁剪多值键。
	if cardinality == CardinalitySingle || isRelationKey(key) {
		return nil
	}
	limit := factLiveCap
	rows, err := tx.Query(`SELECT id FROM mem_facts
		WHERE person_id=? AND scope_id=? AND fact_key=? AND status='active'
		ORDER BY confidence DESC, valid_from DESC, id DESC`, personID, scopeID, key)
	if err != nil {
		return err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if len(ids) <= limit {
		return nil
	}
	for _, id := range ids[limit:] {
		if _, err := tx.Exec(`UPDATE mem_facts
			SET status=?, valid_to=?, invalidated_at=?, close_reason='consolidated_cap'
			WHERE id=? AND status='active'`, FactStatusExpired, now, now, id); err != nil {
			return err
		}
	}
	return nil
}

func (m *Memory) upsertEpisodeTx(tx *sql.Tx, c episodeCandidate, now int64) (int64, error) {
	var (
		existingID  int64
		existingMsg string
	)
	err := tx.QueryRow(`SELECT id, msg_ids FROM mem_episodes
		WHERE scope_id=? AND summary=? LIMIT 1`, c.ScopeID, c.Summary).Scan(&existingID, &existingMsg)
	if err == nil {
		_, err = tx.Exec(`UPDATE mem_episodes
			SET last_seen_ts=?, event_ts=MAX(event_ts,?), msg_ids=?, msg_count=?, char_len=?,
			    importance=MAX(importance,?)
			WHERE id=?`,
			now, c.EventTS, mergeIDs(existingMsg, c.MsgIDs),
			len(c.MsgIDs), utf8.RuneCountInString(c.Summary), c.Importance, existingID)
		return existingID, err
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	// 近似重复：措辞不同但说的是同一件事，合并到旧行。
	if similarID, similarMsg, ok := similarEpisodeTx(tx, c.ScopeID, c.Summary); ok {
		_, err = tx.Exec(`UPDATE mem_episodes
			SET last_seen_ts=?, event_ts=MAX(event_ts,?), msg_ids=?, msg_count=?, importance=MAX(importance,?)
			WHERE id=?`,
			now, c.EventTS, mergeIDs(similarMsg, c.MsgIDs),
			len(c.MsgIDs), c.Importance, similarID)
		return similarID, err
	}

	kind := strings.TrimSpace(c.Kind)
	if kind == "" {
		kind = "chat"
	}
	titleSrc := strings.TrimSpace(c.TitleSrc)
	if titleSrc == "" {
		titleSrc = "llm"
	}
	topic := strings.TrimSpace(c.Topic)
	if topic == "" {
		topic = truncateRunes(c.Summary, 20)
	}

	res, err := tx.Exec(`INSERT INTO mem_episodes
		(scope_id, topic, summary, msg_ids, event_ts, last_seen_ts, importance, strength,
		 subject_role, owner_person_id, owner_role, start_ts, end_ts, msg_count, char_len,
		 kind, title_src, created_at)
		VALUES (?,?,?,?,?,?,?,1.0,?,?,?,?,?,?,?,?,?,?)`,
		c.ScopeID, topic, c.Summary, marshalIDs(c.MsgIDs),
		c.EventTS, now, c.Importance, c.SubjectRole, c.OwnerPersonID, c.SubjectRole,
		c.StartTS, c.EndTS, len(c.MsgIDs), utf8.RuneCountInString(c.Summary),
		kind, titleSrc, now)
	if err != nil {
		return 0, err
	}
	id, _ := res.LastInsertId()
	return id, nil
}

// episodeMergeSimilarity 情景合并的相似度门槛。
const episodeMergeSimilarity = 0.7

// similarEpisodeTx 在最近 200 条同 scope 情景里找近似重复。
func similarEpisodeTx(tx *sql.Tx, scopeID, summary string) (int64, string, bool) {
	rows, err := tx.Query(`SELECT id, summary, msg_ids FROM mem_episodes
		WHERE scope_id=? ORDER BY last_seen_ts DESC LIMIT 200`, scopeID)
	if err != nil {
		return 0, "", false
	}
	defer rows.Close()
	for rows.Next() {
		var (
			id     int64
			old    string
			msgIDs string
		)
		if err := rows.Scan(&id, &old, &msgIDs); err != nil {
			return 0, "", false
		}
		if summarySimilarity(summary, old) >= episodeMergeSimilarity {
			return id, msgIDs, true
		}
	}
	return 0, "", false
}

// summarySimilarity 取二元组 Jaccard 与 LCS 比例的较大值，
// 既认词面重合，也认同一件事的不同说法。
func summarySimilarity(a, b string) float64 {
	ra, rb := summaryRunes(a), summaryRunes(b)
	if len(ra) < 4 || len(rb) < 4 {
		return 0
	}
	return math.Max(bigramJaccard(ra, rb), lcsRatio(ra, rb))
}

func bigramJaccard(ra, rb []rune) float64 {
	sa, sb := bigramSet(ra), bigramSet(rb)
	inter := 0
	for g := range sa {
		if sb[g] {
			inter++
		}
	}
	union := len(sa) + len(sb) - inter
	if union == 0 {
		return 0
	}
	return float64(inter) / float64(union)
}

func lcsRatio(ra, rb []rune) float64 {
	prev := make([]int, len(rb)+1)
	cur := make([]int, len(rb)+1)
	for i := 1; i <= len(ra); i++ {
		for j := 1; j <= len(rb); j++ {
			if ra[i-1] == rb[j-1] {
				cur[j] = prev[j-1] + 1
			} else if prev[j] > cur[j-1] {
				cur[j] = prev[j]
			} else {
				cur[j] = cur[j-1]
			}
		}
		prev, cur = cur, prev
	}
	longest := prev[len(rb)]
	shortest := len(ra)
	if len(rb) < shortest {
		shortest = len(rb)
	}
	if shortest == 0 {
		return 0
	}
	return float64(longest) / float64(shortest)
}

func summaryRunes(s string) []rune {
	out := make([]rune, 0, len(s))
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			out = append(out, unicode.ToLower(r))
		}
	}
	return out
}

func bigramSet(runes []rune) map[string]bool {
	out := make(map[string]bool, len(runes))
	for i := 0; i+2 <= len(runes); i++ {
		out[string(runes[i:i+2])] = true
	}
	return out
}

func (m *Memory) touchMemberTx(tx *sql.Tx, scopeID, personID, name, role string, now int64) error {
	_, err := tx.Exec(`INSERT INTO mem_members(scope_id, person_id, display_name, role, role_source, updated_at)
		VALUES (?,?,?,?, 'auto', ?)
		ON CONFLICT(scope_id, person_id) DO UPDATE SET
			display_name = CASE WHEN mem_members.role_source='manual'
				THEN mem_members.display_name ELSE excluded.display_name END,
			role = CASE WHEN mem_members.role_source='manual'
				THEN mem_members.role ELSE excluded.role END,
			updated_at = excluded.updated_at`,
		scopeID, personID, name, role, now)
	return err
}

const (
	profileMaxChars  = 600
	profileMaxPerKey = 3
)

var (
	profileSectionOrder = []string{"身份设定", "关系设定", "稳定了解", "相处偏好", "近期互动", "不确定信息"}
	profileSectionCaps  = map[string]int{
		"身份设定": 4, "关系设定": 4, "稳定了解": 6,
		"相处偏好": 5, "近期互动": 2, "不确定信息": 2,
	}
)

// nonProfileKeys 是“这句话本身”的泛键，只进账本与召回，不进画像。
// 注意只匹配独立的泛键，像“习惯_游戏”这种具体槽位不受影响。
var nonProfileKeys = map[string]bool{
	"陈述": true, "观点": true, "自我评价": true, "习惯": true,
	"事实": true, "信息": true, "吐槽": true, "碎碎念": true,
}

func isNonProfileKey(key string) bool {
	return nonProfileKeys[displayFactKey(key)]
}

type profileFact struct {
	ID          int64
	ScopeID     string
	Key         string
	Value       string
	Note        string
	Status      string
	Cardinality string
}

// profileSectionFor 按事实键把画像分到固定栏目。
func profileSectionFor(key string) string {
	k := displayFactKey(key)
	switch {
	case isRelationKey(key) || strings.HasPrefix(k, "关系_"):
		return "关系设定"
	case strings.HasPrefix(k, "喜欢_"), strings.HasPrefix(k, "讨厌_"), k == "称呼", k == "消费习惯":
		return "相处偏好"
	case k == "计划", k == "近期计划", k == "约定":
		return "近期互动"
	case k == "姓名", k == "昵称", k == "性别", k == "年龄", k == "生日",
		k == "职业", k == "所在地", k == "学校", k == "学历", k == "语言",
		k == "身份", k == "自称":
		return "身份设定"
	case k == "失误", k == "教训", k == "被误解":
		return "不确定信息"
	default:
		return "稳定了解"
	}
}

// profileScopeTag 给画像里的关系标注来源，避免不同群的角色扮演混在一起。
func profileScopeTag(scopeID string) string {
	switch {
	case strings.HasPrefix(scopeID, "group:"):
		return "群 " + strings.TrimPrefix(scopeID, "group:")
	case strings.HasPrefix(scopeID, "private:local_"):
		return "本地"
	case strings.HasPrefix(scopeID, "private:"):
		return "私聊"
	default:
		return "未知"
	}
}

// renderProfileFacts 把事实按固定栏目渲染成画像；同值跨栏只保留一次。
func renderProfileFacts(facts []profileFact) (string, []int64) {
	buckets := make(map[string][]string)
	bucketIDs := make(map[string][]int64)
	seenValue := make(map[string]bool)
	perKey := make(map[string]int)
	total := 0

	for _, f := range facts {
		// 无键陈述是“这句话本身”，属于原文层，不进画像，避免碎片占满栏目。
		if isStatementKey(f.Key) {
			continue
		}
		// 泛键是“这句话本身”的桶，不是稳定槽位；只留在账本和召回里。
		if isNonProfileKey(f.Key) {
			continue
		}
		k := displayFactKey(f.Key)
		note := decodeFactNote(f.Note)
		section := note.Section
		if section == "" || !judgeSections[section] {
			section = profileSectionFor(f.Key)
		}
		if f.Status == FactStatusConflicted || note.Stability == "uncertain" {
			section = "不确定信息"
		}
		value := strings.TrimSpace(f.Value)
		if value == "" {
			continue
		}
		// 关系带来源群，跨群角色扮演不会混成同一条。
		if isRelationKey(f.Key) {
			value = value + "（" + profileScopeTag(f.ScopeID) + "）"
		}
		nv := normalizeFactValue(value)
		if nv == "" || seenValue[nv] {
			continue
		}
		limit := profileMaxPerKey
		if f.Cardinality == CardinalitySingle {
			limit = 1
		}
		if perKey[k] >= limit || len(buckets[section]) >= profileSectionCaps[section] {
			continue
		}
		// 关系用完整键交给 factText，其余用展示键（去掉旧前缀）。
		labelKey := k
		if isRelationKey(f.Key) {
			labelKey = f.Key
		}
		line := "- " + factText(labelKey, value)
		if total+len([]rune(line))+1 > profileMaxChars {
			break
		}
		seenValue[nv] = true
		perKey[k]++
		total += len([]rune(line)) + 1
		buckets[section] = append(buckets[section], line)
		bucketIDs[section] = append(bucketIDs[section], f.ID)
	}

	var (
		b    strings.Builder
		ids  []int64
		used bool
	)
	for _, title := range profileSectionOrder {
		lines := buckets[title]
		if len(lines) == 0 {
			continue
		}
		used = true
		b.WriteString("## ")
		b.WriteString(title)
		b.WriteString("\n")
		for _, line := range lines {
			b.WriteString(line)
			b.WriteString("\n")
		}
		b.WriteString("\n")
		ids = append(ids, bucketIDs[title]...)
	}
	if !used {
		return "", nil
	}
	return strings.TrimSpace(b.String()), ids
}

func (m *Memory) roleFor(senderID, senderName string) string {
	if senderID == "system" || senderName == "系统" {
		return "system"
	}
	m.mu.Lock()
	botID := m.botID
	m.mu.Unlock()
	if botID != "" && senderID == botID {
		return "bot"
	}
	return "human"
}

// ── 小工具 ──

func factText(key, value string) string {
	if key == "" || isStatementKey(key) {
		return value
	}
	if isRelationKey(key) {
		return "关系：" + value
	}
	return key + "：" + value
}

func quoteRange(content, evidence string) (int, int) {
	idx := strings.Index(content, evidence)
	if idx < 0 {
		return -1, -1
	}
	start := utf8.RuneCountInString(content[:idx])
	return start, start + utf8.RuneCountInString(evidence)
}

func marshalIDs(ids []int64) string {
	if len(ids) == 0 {
		return "[]"
	}
	sorted := append([]int64(nil), ids...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	out := sorted[:0]
	for _, id := range sorted {
		if id <= 0 {
			continue
		}
		if len(out) == 0 || out[len(out)-1] != id {
			out = append(out, id)
		}
	}
	b, _ := json.Marshal(out)
	return string(b)
}

func mergeIDs(existing string, add []int64) string {
	var prev []int64
	if strings.TrimSpace(existing) != "" {
		_ = json.Unmarshal([]byte(existing), &prev)
	}
	return marshalIDs(append(prev, add...))
}

func truncateRunes(s string, max int) string {
	if max <= 0 || utf8.RuneCountInString(s) <= max {
		return s
	}
	r := []rune(s)
	return string(r[:max])
}

var (
	memoryLogMu   sync.Mutex
	memoryLogFile string
)

// logExtractedMemories 把本批通过规则闸的记忆追加到 log/memory.log。
// 只写抽取结果，不写原始消息，便于人工检查记忆质量。
func logExtractedMemories(facts []factCandidate, episodes []episodeCandidate) {
	if len(facts) == 0 && len(episodes) == 0 {
		return
	}
	path := memoryLogPath()
	if path == "" {
		return
	}
	scope := ""
	if len(facts) > 0 {
		scope = facts[0].ScopeID
	} else {
		scope = episodes[0].ScopeID
	}
	label := memoryScopeLabel(scope)
	ts := time.Now().Format("2006-01-02 15:04:05")

	var b strings.Builder
	if len(facts) > 0 {
		fmt.Fprintf(&b, "[%s] %s 抽到 %d 条事实（落库时自动去重合并）\n", ts, label, len(facts))
		for _, c := range facts {
			name := c.PersonName
			if name == "" {
				name = c.PersonID
			}
			fmt.Fprintf(&b, "  - %s：%s\n", name, factText(c.Key, c.Value))
		}
	}
	if len(episodes) > 0 {
		fmt.Fprintf(&b, "[%s] %s 抽到 %d 条情景\n", ts, label, len(episodes))
		for _, c := range episodes {
			name := c.OwnerName
			if name == "" {
				name = c.OwnerPersonID
			}
			if name != "" {
				fmt.Fprintf(&b, "  - %s：%s（重要度 %.1f）\n", name, c.Summary, c.Importance)
			} else {
				fmt.Fprintf(&b, "  - %s（重要度 %.1f）\n", c.Summary, c.Importance)
			}
		}
	}

	memoryLogMu.Lock()
	defer memoryLogMu.Unlock()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.WriteString(b.String())
}

// memoryLogPath 只在已存在的 log 目录里写文件，找不到就跳过（测试环境不会产生文件）。
func memoryLogPath() string {
	memoryLogMu.Lock()
	defer memoryLogMu.Unlock()
	if memoryLogFile != "" {
		return memoryLogFile
	}
	dir := paths.Join("log")
	if st, err := os.Stat(dir); err == nil && st.IsDir() {
		memoryLogFile = filepath.Join(dir, "memory.log")
		return memoryLogFile
	}
	return ""
}

// resetMemoryLog 清空可读记忆日志，让重跑日志只反映当前记忆库。
func resetMemoryLog() {
	path := memoryLogPath()
	if path == "" {
		return
	}
	memoryLogMu.Lock()
	defer memoryLogMu.Unlock()
	_ = os.Truncate(path, 0)
}

func memoryScopeLabel(scope string) string {
	switch {
	case strings.HasPrefix(scope, "group:"):
		return "群 " + strings.TrimPrefix(scope, "group:")
	case strings.HasPrefix(scope, "private:"):
		return "私聊 " + strings.TrimPrefix(scope, "private:")
	}
	return scope
}

func logWarnw(msg string, kv ...any) {
	if logger.Sugar != nil {
		logger.Sugar.Warnw(msg, kv...)
	}
}
