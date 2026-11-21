package memory

// fact_consolidate.go 人物事实整理：把同一个人的碎片事实合并成更少的条目。
// 触发条件：距上次整理满 1 小时，且这期间有新事实。
// 整理单位是人（跨群）；同一件事在每个群各保留一条合并后的结果，避免召回丢群。
// 只整理 active，不碰 conflicted；旧条目标已取代，不物理删除。

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"YaraFlow/internal/llm"
	"YaraFlow/internal/logger"
)

var factNumberPattern = regexp.MustCompile(`\d+`)

const (
	factConsolidateInterval   = 10 * time.Minute
	factConsolidateMinAge     = time.Hour
	factConsolidateMaxFacts   = 24
	factConsolidateMaxChars   = 2400
	factConsolidateMaxPerRun  = 3
	factConsolidateValueRunes = 100
)

// FactConsolidateReport 一次整理的结果，供后台日志与命令行预演使用。
type FactConsolidateReport struct {
	DryRun  bool                    `json:"dry_run"`
	Scanned int                     `json:"scanned"`
	Groups  int                     `json:"groups"`
	Merged  int                     `json:"merged"`
	Dropped int                     `json:"dropped"`
	Skipped int                     `json:"skipped"`
	People  []FactConsolidatePerson `json:"people"`
}

type FactConsolidatePerson struct {
	PersonID string                    `json:"person_id"`
	Facts    int                       `json:"facts"`
	Groups   int                       `json:"groups"`
	Merged   int                       `json:"merged"`
	Dropped  int                       `json:"dropped"`
	Note     string                    `json:"note,omitempty"`
	Proposed []FactConsolidateProposal `json:"proposed,omitempty"`
}

// FactConsolidateProposal 预演时展示“准备怎么改”，方便人工确认。
type FactConsolidateProposal struct {
	Action string   `json:"action"`
	IDs    []int64  `json:"ids"`
	Value  string   `json:"value,omitempty"`
	Before []string `json:"before,omitempty"`
}

type factConsolidateItem struct {
	ID          int64
	ScopeID     string
	Key         string
	Value       string
	Note        string
	Confidence  float64
	LastSeen    int64
	Cardinality string
	SourceIDs   []int64
	MergeDepth  int
}

type factConsolidateGroup struct {
	IDs       flexibleIDs `json:"ids"`
	Key       string      `json:"key"`
	Value     string      `json:"value"`
	Section   string      `json:"section"`
	Stability string      `json:"stability"`
}

type factConsolidateOutput struct {
	Groups []factConsolidateGroup `json:"groups"`
	Drop   flexibleIDs            `json:"drop"`
}

// flexibleIDs 兼容模型把 id 写成数字或字符串。
type flexibleIDs []int64

func (ids *flexibleIDs) UnmarshalJSON(data []byte) error {
	var raw []json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	for _, item := range raw {
		var n int64
		if err := json.Unmarshal(item, &n); err == nil {
			*ids = append(*ids, n)
			continue
		}
		var s string
		if err := json.Unmarshal(item, &s); err == nil {
			if v, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64); err == nil {
				*ids = append(*ids, v)
			}
		}
	}
	return nil
}

const factConsolidateSystemPrompt = `你是事实整理器。下面是这个人的活跃事实（最多 40 条，可能来自不同群）。
把它们整理得更少、更稳定，只输出 JSON，不要解释。

规则：
1. 同一件事的多条合并成一条，value 写成一句完整的话，保留时间、地点、数字、结论。
2. 一次性排障、临时状态、当天琐事、纯吐槽 → 放进 drop。
3. 只合并同一件事的连续碎片；不同主题、不同对象、不同时间的事不要合并。
4. 不同对象、不同日期的独立事件不要合并；关系类事实已经排除在输入之外。
5. 泛键（陈述/观点/习惯/自我评价）能归到具体槽位就改 key；原条已经是具体槽位就不要改 key。
6. 稳定的身份、自我描述、偏好、关系、约定不能放进 drop；drop 只用于纯寒暄、纯情绪、一次性排障、看不懂的碎片。
7. value 只写事实本身，不要带日期、群号、「发布」这类元信息。
8. 同一个 id 不能同时出现在 groups 和 drop。
9. merged=true 是之前整理过的摘要，可以和新事实继续合并；合并时必须保留它已有的信息，不要丢细节。旧事实不会出现在输入里。
10. 不要编造原文没有的信息；拿不准就不要合并。
11. 没提到的 id 保持原样；groups 只放“至少 2 条要合并”的组。

输出：
{"groups":[{"ids":[1,2],"key":"","value":"合并后的文本","section":"身份设定|关系设定|稳定了解|相处偏好|近期互动|不确定信息","stability":"stable|recent|uncertain"}],"drop":[3,4]}`

func (m *Memory) factConsolidateLoop() {
	defer m.factConsolidateWG.Done()
	ticker := time.NewTicker(factConsolidateInterval)
	defer ticker.Stop()
	for {
		select {
		case <-m.factConsolidateStop:
			return
		case <-ticker.C:
			if m.chatModel() == nil {
				continue
			}
			report, err := m.ConsolidateFactsOnce(context.Background(), false, factConsolidateMaxPerRun, false)
			if err != nil {
				logWarnw("[记忆] 人物事实整理失败", "error", err)
				continue
			}
			if report.Merged > 0 || report.Dropped > 0 {
				logger.Sugar.Infow("[记忆] 人物事实整理完成",
					"people", len(report.People), "groups", report.Groups,
					"merged", report.Merged, "dropped", report.Dropped)
			}
		}
	}
}

// ConsolidateFactsOnce 整理最多 limit 个“有新事实且满一小时”的人。
// dryRun 只生成报告；allowDrop=false 时只合并、不丢弃（后台默认）。
func (m *Memory) ConsolidateFactsOnce(ctx context.Context, dryRun bool, limit int, allowDrop bool) (FactConsolidateReport, error) {
	report := FactConsolidateReport{DryRun: dryRun, People: []FactConsolidatePerson{}}
	if limit <= 0 {
		limit = factConsolidateMaxPerRun
	}
	m.factConsolidateMu.Lock()
	defer m.factConsolidateMu.Unlock()

	people, err := m.factConsolidateCandidates(ctx, limit)
	if err != nil {
		return report, err
	}
	for _, personID := range people {
		report.Scanned++
		person, skipped := m.consolidatePersonLocked(ctx, personID, dryRun, allowDrop)
		if skipped {
			report.Skipped++
		}
		report.Groups += person.Groups
		report.Merged += person.Merged
		report.Dropped += person.Dropped
		report.People = append(report.People, person)
	}
	return report, nil
}

// ConsolidatePersonNow 手动整理指定的人：跳过“满一小时”的等待，立即执行。
// 前端“整理”按钮走这里；dryRun 只返回预演。
func (m *Memory) ConsolidatePersonNow(ctx context.Context, personID string, dryRun, allowDrop bool) (FactConsolidatePerson, error) {
	personID = strings.TrimSpace(personID)
	if personID == "" {
		return FactConsolidatePerson{}, fmt.Errorf("person_id 不能为空")
	}
	m.factConsolidateMu.Lock()
	defer m.factConsolidateMu.Unlock()
	person, _ := m.consolidatePersonLocked(ctx, personID, dryRun, allowDrop)
	return person, nil
}

func (m *Memory) consolidatePersonLocked(ctx context.Context, personID string, dryRun, allowDrop bool) (FactConsolidatePerson, bool) {
	person := FactConsolidatePerson{PersonID: personID}
	items, err := m.loadFactConsolidateItems(ctx, personID)
	if err != nil {
		person.Note = err.Error()
		if !dryRun {
			m.setFactConsolidateAttempt(ctx, personID, m.now().UnixMilli())
		}
		return person, true
	}
	person.Facts = len(items)
	if len(items) < 2 {
		person.Note = "少于 2 条，跳过"
		if !dryRun {
			m.setFactConsolidatedAt(ctx, personID, m.latestFactSeen(items))
		}
		return person, true
	}

	out, err := m.askFactConsolidation(ctx, items)
	if err != nil {
		person.Note = err.Error()
		if !dryRun {
			m.setFactConsolidateAttempt(ctx, personID, m.now().UnixMilli())
		}
		return person, true
	}
	byID := make(map[int64]factConsolidateItem, len(items))
	for _, item := range items {
		byID[item.ID] = item
	}
	validGroups := validConsolidateGroups(out, byID)
	person.Groups = len(validGroups)
	merged, dropped, err := m.applyFactConsolidation(ctx, personID, items, out, dryRun, allowDrop)
	if err != nil {
		person.Note = err.Error()
		if !dryRun {
			m.setFactConsolidateAttempt(ctx, personID, m.now().UnixMilli())
		}
		return person, true
	}
	person.Merged = merged
	person.Dropped = dropped
	if dryRun {
		person.Proposed = factConsolidateProposals(validGroups, out.Drop, byID)
	} else {
		// 一批只处理前 24 条；如果这个人还有没进本批的事实，只记“尝试”，
		// 一小时后继续下一批，避免一次性把大人物塞爆模型。
		remaining, countErr := m.countConsolidatableFacts(ctx, personID)
		if countErr == nil && remaining > len(items) {
			m.setFactConsolidateAttempt(ctx, personID, m.now().UnixMilli())
		} else {
			m.setFactConsolidatedAt(ctx, personID, m.now().UnixMilli())
		}
	}
	return person, false
}

func (m *Memory) countConsolidatableFacts(ctx context.Context, personID string) (int, error) {
	var n int
	err := m.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM mem_facts
		WHERE person_id=? AND status='active' AND fact_key NOT LIKE '关系:%'`, personID).Scan(&n)
	return n, err
}

// factConsolidateCandidates 返回“有新事实、且距上次整理满一小时”的人，最近的优先。
func (m *Memory) factConsolidateCandidates(ctx context.Context, limit int) ([]string, error) {
	rows, err := m.db.QueryContext(ctx, `
		SELECT person_id, MAX(last_seen_ts) AS last_new
		FROM mem_facts
		WHERE status='active' AND person_id<>''
		GROUP BY person_id
		ORDER BY last_new DESC`)
	if err != nil {
		return nil, err
	}
	type candidate struct {
		personID string
		lastNew  int64
	}
	var all []candidate
	for rows.Next() {
		var c candidate
		if err := rows.Scan(&c.personID, &c.lastNew); err != nil {
			rows.Close()
			return nil, err
		}
		all = append(all, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	now := m.now().UnixMilli()
	var out []string
	for _, c := range all {
		lastSuccess := m.factConsolidatedAt(ctx, c.personID)
		if c.lastNew <= lastSuccess {
			continue
		}
		// 失败也算一次尝试：一小时内不再反复打同一个人的模型。
		lastAttempt := m.factConsolidateAttemptAt(ctx, c.personID)
		if lastAttempt < lastSuccess {
			lastAttempt = lastSuccess
		}
		if lastAttempt > 0 && now-lastAttempt < factConsolidateMinAge.Milliseconds() {
			continue
		}
		out = append(out, c.personID)
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (m *Memory) factConsolidatedAt(ctx context.Context, personID string) int64 {
	return m.memStateInt(ctx, "fact_consolidated:"+personID)
}

func (m *Memory) factConsolidateAttemptAt(ctx context.Context, personID string) int64 {
	return m.memStateInt(ctx, "fact_consolidate_attempt:"+personID)
}

func (m *Memory) memStateInt(ctx context.Context, key string) int64 {
	var raw string
	if err := m.db.QueryRowContext(ctx, `SELECT value FROM mem_state WHERE key=?`, key).Scan(&raw); err != nil {
		return 0
	}
	var ts int64
	_, _ = fmt.Sscanf(strings.TrimSpace(raw), "%d", &ts)
	return ts
}

func (m *Memory) setFactConsolidatedAt(ctx context.Context, personID string, ts int64) {
	m.setMemStateInt(ctx, "fact_consolidated:"+personID, ts)
	m.setMemStateInt(ctx, "fact_consolidate_attempt:"+personID, ts)
}

func (m *Memory) setFactConsolidateAttempt(ctx context.Context, personID string, ts int64) {
	m.setMemStateInt(ctx, "fact_consolidate_attempt:"+personID, ts)
}

func (m *Memory) setMemStateInt(ctx context.Context, key string, ts int64) {
	if ts <= 0 {
		ts = m.now().UnixMilli()
	}
	if _, err := m.db.ExecContext(ctx, `INSERT INTO mem_state(key,value,updated_at)
		VALUES(?,?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value, updated_at=excluded.updated_at`,
		key, fmt.Sprintf("%d", ts), m.now().UnixMilli()); err != nil {
		logWarnw("[记忆] 记录事实整理时间失败", "key", key, "error", err)
	}
}

// loadFactConsolidateItems 读取该人的活跃事实，泛键和最近出现的优先。
func (m *Memory) loadFactConsolidateItems(ctx context.Context, personID string) ([]factConsolidateItem, error) {
	rows, err := m.db.QueryContext(ctx, `
		SELECT id, scope_id, fact_key, value_text, value_note, confidence, last_seen_ts,
		       cardinality, source_msg_ids
		FROM mem_facts
		WHERE person_id=? AND status='active' AND fact_key NOT LIKE '关系:%'
		ORDER BY CASE WHEN fact_key LIKE 'statement:%' OR fact_key IN
			('陈述','观点','自我评价','习惯','事实','信息','吐槽','碎碎念') THEN 0 ELSE 1 END,
			last_seen_ts DESC, id DESC
		LIMIT ?`, personID, factConsolidateMaxFacts)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []factConsolidateItem
	usedChars := 0
	for rows.Next() {
		var (
			item   factConsolidateItem
			srcRaw string
		)
		if err := rows.Scan(&item.ID, &item.ScopeID, &item.Key, &item.Value, &item.Note,
			&item.Confidence, &item.LastSeen, &item.Cardinality, &srcRaw); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(srcRaw), &item.SourceIDs)
		item.MergeDepth = decodeFactNote(item.Note).MergeDepth
		valueChars := utf8.RuneCountInString(item.Value)
		if usedChars+valueChars > factConsolidateMaxChars && len(out) > 0 {
			break
		}
		item.Value = truncateRunes(item.Value, factConsolidateValueRunes)
		usedChars += utf8.RuneCountInString(item.Value)
		out = append(out, item)
	}
	return out, rows.Err()
}

func (m *Memory) latestFactSeen(items []factConsolidateItem) int64 {
	var latest int64
	for _, item := range items {
		if item.LastSeen > latest {
			latest = item.LastSeen
		}
	}
	if latest <= 0 {
		latest = m.now().UnixMilli()
	}
	return latest
}

func (m *Memory) askFactConsolidation(ctx context.Context, items []factConsolidateItem) (factConsolidateOutput, error) {
	type input struct {
		ID       int64  `json:"id"`
		Scope    string `json:"scope"`
		Key      string `json:"key"`
		Value    string `json:"value"`
		LastSeen string `json:"last_seen"`
		Merged   bool   `json:"merged,omitempty"`
	}
	payload := make([]input, 0, len(items))
	for _, item := range items {
		payload = append(payload, input{
			ID: item.ID, Scope: item.ScopeID, Key: item.Key, Value: item.Value,
			LastSeen: time.UnixMilli(item.LastSeen).Local().Format("2006-01-02"),
			Merged:   item.MergeDepth > 0,
		})
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return factConsolidateOutput{}, err
	}
	text, err := m.callExtractModel(ctx, factConsolidateSystemPrompt, string(body))
	if err != nil {
		return factConsolidateOutput{}, err
	}
	return parseFactConsolidation(text)
}

// factConsolidateProposals 把模型输出转成可读的预演条目。
func factConsolidateProposals(groups []factConsolidateGroup, drop flexibleIDs, byID map[int64]factConsolidateItem) []FactConsolidateProposal {
	label := func(id int64) string {
		item, ok := byID[id]
		if !ok {
			return ""
		}
		if item.Key == "" || isStatementKey(item.Key) {
			return item.Value
		}
		return item.Key + "：" + item.Value
	}
	var proposals []FactConsolidateProposal
	mergedIDs := make(map[int64]bool)
	for _, group := range groups {
		p := FactConsolidateProposal{Action: "merge", Value: group.Value}
		for _, id := range group.IDs {
			p.IDs = append(p.IDs, id)
			p.Before = append(p.Before, label(id))
			mergedIDs[id] = true
		}
		proposals = append(proposals, p)
	}
	var (
		dropIDs []int64
		before  []string
	)
	for _, id := range drop {
		if _, ok := byID[id]; !ok || mergedIDs[id] {
			continue
		}
		dropIDs = append(dropIDs, id)
		before = append(before, label(id))
	}
	if len(dropIDs) > 0 {
		proposals = append(proposals, FactConsolidateProposal{Action: "drop", IDs: dropIDs, Before: before})
	}
	return proposals
}

// validConsolidateGroups 只保留“id 全部在输入里、没有重复、且至少 2 条”的组。
// 模型偶尔会编出输入里没有的 id，这种组整组丢弃，避免把不存在的事实合并进来。
func validConsolidateGroups(out factConsolidateOutput, byID map[int64]factConsolidateItem) []factConsolidateGroup {
	var groups []factConsolidateGroup
	seen := make(map[int64]bool)
	for _, group := range out.Groups {
		ids := make([]int64, 0, len(group.IDs))
		local := make(map[int64]bool, len(group.IDs))
		valid := true
		for _, id := range group.IDs {
			_, ok := byID[id]
			if !ok || seen[id] || local[id] {
				valid = false
				break
			}
			local[id] = true
			ids = append(ids, id)
		}
		if !valid || len(ids) < 2 {
			continue
		}
		for _, id := range ids {
			seen[id] = true
		}
		group.IDs = flexibleIDs(ids)
		groups = append(groups, group)
	}
	return groups
}

func parseFactConsolidation(raw string) (factConsolidateOutput, error) {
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
		return factConsolidateOutput{}, fmt.Errorf("事实整理结果不是 JSON: %q", truncateRunes(raw, 160))
	}
	obj := firstJSONObject(s[start:])
	if obj == "" {
		return factConsolidateOutput{}, fmt.Errorf("事实整理结果不是完整 JSON: %q", truncateRunes(raw, 160))
	}
	var out factConsolidateOutput
	if err := json.Unmarshal([]byte(obj), &out); err != nil {
		return factConsolidateOutput{}, fmt.Errorf("解析事实整理 JSON 失败: %w", err)
	}
	return out, nil
}

// applyFactConsolidation 把合并组和丢弃项落到库里。
// 同一个合并在每个来源群各保留一条合并后的结果，避免别的群召回不到。
func (m *Memory) applyFactConsolidation(ctx context.Context, personID string, items []factConsolidateItem,
	out factConsolidateOutput, dryRun, allowDrop bool) (merged, dropped int, err error) {
	byID := make(map[int64]factConsolidateItem, len(items))
	for _, item := range items {
		byID[item.ID] = item
	}
	validGroups := validConsolidateGroups(out, byID)
	mergedIDs := make(map[int64]bool)
	for _, group := range validGroups {
		for _, id := range group.IDs {
			mergedIDs[id] = true
		}
	}
	dropIDs := make([]int64, 0, len(out.Drop))
	if allowDrop {
		for _, id := range out.Drop {
			if _, ok := byID[id]; !ok || mergedIDs[id] {
				continue
			}
			mergedIDs[id] = true
			dropIDs = append(dropIDs, id)
		}
	}

	mergeCount := 0
	for _, group := range validGroups {
		mergeCount += maxInt(0, len(group.IDs)-countDistinctScopes(group.IDs, byID))
	}
	merged = mergeCount
	dropped = len(dropIDs)
	if dryRun {
		return merged, dropped, nil
	}

	now := m.now().UnixMilli()
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, err
	}
	defer tx.Rollback()

	for _, group := range validGroups {
		if err := applyConsolidateGroupTx(tx, personID, group, byID, now); err != nil {
			return 0, 0, err
		}
	}
	for _, id := range dropIDs {
		if _, err := tx.Exec(`UPDATE mem_facts
			SET status=?, valid_to=?, invalidated_at=?, close_reason='consolidated_drop'
			WHERE id=? AND status='active'`, FactStatusExpired, now, now, id); err != nil {
			return 0, 0, err
		}
		_, _ = tx.Exec(`INSERT INTO mem_fact_transitions
			(old_fact_id, new_fact_id, transition_type, reason, created_at)
			VALUES (?,?,?,?,?)`, id, nil, "consolidate_drop",
			truncateRunes(factConsolidateLabel(byID[id]), 200), now)
	}
	if err := tx.Commit(); err != nil {
		return 0, 0, err
	}
	return merged, dropped, nil
}

func applyConsolidateGroupTx(tx *sql.Tx, personID string, group factConsolidateGroup,
	byID map[int64]factConsolidateItem, now int64) error {
	value := truncateRunes(strings.TrimSpace(group.Value), 60)
	if value == "" {
		return nil
	}
	key := strings.TrimSpace(group.Key)
	section := strings.TrimSpace(group.Section)
	stability := strings.TrimSpace(group.Stability)

	// 按 scope 分组：每个群保留一条合并结果，其余取代。
	byScope := make(map[string][]factConsolidateItem)
	for _, id := range group.IDs {
		item := byID[id]
		byScope[item.ScopeID] = append(byScope[item.ScopeID], item)
	}
	scopes := make([]string, 0, len(byScope))
	for scope := range byScope {
		scopes = append(scopes, scope)
	}
	sort.Strings(scopes)
	for _, scope := range scopes {
		list := byScope[scope]
		sort.SliceStable(list, func(i, j int) bool {
			if list[i].Confidence != list[j].Confidence {
				return list[i].Confidence > list[j].Confidence
			}
			if list[i].LastSeen != list[j].LastSeen {
				return list[i].LastSeen > list[j].LastSeen
			}
			return list[i].ID < list[j].ID
		})
		base := list[0]
		// 已经整理过的摘要再合并时，防止越合越短、把数字/细节弄丢。
		if base.MergeDepth > 0 && mergeLosesDetail(base.Value, value) {
			logger.Sugar.Debugw("[记忆] 合并会丢失细节，跳过该组",
				"person", personID, "scope", scope, "old", base.Value, "new", value)
			continue
		}
		// 只允许把泛键/无键陈述折叠到具体槽位；具体槽位之间不互相改键，避免制造冲突。
		baseKey := base.Key
		if key != "" && (isNonProfileKey(base.Key) || isStatementKey(base.Key) || strings.TrimSpace(base.Key) == "") {
			baseKey = key
		}
		cardinality := base.Cardinality
		if cardinality == "" {
			cardinality = CardinalitySet
		}
		groupHash := factConflictGroup(base.ScopeID, baseKey, cardinality, value)
		// 合并后如果和同群另一个活跃的单值事实撞车，只进待确认，不静默并行。
		status := FactStatusActive
		var validTo any
		closeReason := ""
		if cardinality == CardinalitySingle {
			var other int
			if err := tx.QueryRow(`SELECT COUNT(*) FROM mem_facts
				WHERE person_id=? AND scope_id=? AND conflict_group=? AND status='active' AND id<>?`,
				personID, base.ScopeID, groupHash, base.ID).Scan(&other); err != nil {
				return err
			}
			if other > 0 {
				status = FactStatusConflicted
				validTo = now
				closeReason = FactStatusConflicted
			}
		}
		note := decodeFactNote(base.Note)
		for _, item := range list {
			if depth := decodeFactNote(item.Note).MergeDepth; depth >= note.MergeDepth {
				note.MergeDepth = depth + 1
			}
		}
		if note.MergeDepth == 0 {
			note.MergeDepth = 1
		}
		if judgeSections[section] {
			note.Section = section
		}
		if judgeStabilities[stability] {
			note.Stability = stability
		}
		sourceIDs := make([]int64, 0, len(group.IDs))
		seenSrc := make(map[int64]bool)
		var lastSeen int64
		for _, item := range list {
			for _, id := range item.SourceIDs {
				if id > 0 && !seenSrc[id] {
					seenSrc[id] = true
					sourceIDs = append(sourceIDs, id)
				}
			}
			if item.LastSeen > lastSeen {
				lastSeen = item.LastSeen
			}
		}
		if _, err := tx.Exec(`UPDATE mem_facts
			SET value_text=?, fact_key=?, value_note=?, source_msg_ids=?, conflict_group=?,
			    last_seen_ts=?, status=?, valid_to=?, invalidated_at=NULL, close_reason=?
			WHERE id=?`,
			value, baseKey, encodeFactNoteValue(note), marshalIDs(sourceIDs), groupHash,
			lastSeen, status, validTo, closeReason, base.ID); err != nil {
			return err
		}
		// 把 base 原来的文本留在流水里，方便回查“合并前是什么”。
		_, _ = tx.Exec(`INSERT INTO mem_fact_transitions
			(old_fact_id, new_fact_id, transition_type, reason, created_at)
			VALUES (?,?,?,?,?)`, base.ID, base.ID, "consolidate_base",
			truncateRunes(factConsolidateLabel(base), 200), now)
		for _, item := range list[1:] {
			if _, err := tx.Exec(`UPDATE mem_facts
				SET status=?, valid_to=?, invalidated_at=?, close_reason='consolidated', superseded_by=?
				WHERE id=? AND status='active'`,
				FactStatusSuperseded, now, now, base.ID, item.ID); err != nil {
				return err
			}
			_, _ = tx.Exec(`INSERT INTO mem_fact_transitions
				(old_fact_id, new_fact_id, transition_type, reason, created_at)
				VALUES (?,?,?,?,?)`, item.ID, base.ID, "consolidate",
				truncateRunes(factConsolidateLabel(item), 200), now)
		}
	}
	return nil
}

func encodeFactNoteValue(note factNote) string {
	if note.Section == "" && note.Stability == "" && note.Counterparty == "" {
		return ""
	}
	b, err := json.Marshal(note)
	if err != nil {
		return ""
	}
	return string(b)
}

// mergeLosesDetail 判断再次合并是否丢了细节：明显变短，或旧文本里的数字不见了。
func mergeLosesDetail(oldValue, merged string) bool {
	oldRunes := []rune(strings.TrimSpace(oldValue))
	newRunes := []rune(strings.TrimSpace(merged))
	if len(oldRunes) == 0 || len(newRunes) == 0 {
		return false
	}
	if len(newRunes)*10 < len(oldRunes)*7 {
		return true
	}
	for _, n := range factNumberPattern.FindAllString(oldValue, -1) {
		if !strings.Contains(merged, n) {
			return true
		}
	}
	return false
}

func factConsolidateLabel(item factConsolidateItem) string {
	if item.Key == "" || isStatementKey(item.Key) {
		return item.Value
	}
	return item.Key + "：" + item.Value
}

func countDistinctScopes(ids []int64, byID map[int64]factConsolidateItem) int {
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		seen[byID[id].ScopeID] = true
	}
	return len(seen)
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
