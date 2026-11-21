package migrate

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
)

func init() {
	Register(Migration{
		Version:     73,
		Description: "旧四层记忆塔数据导入 mem_facts / mem_episodes / mem_profiles（可重复执行 + 内置对账）",
		Up:          importTowerMemory,
	})
}

// 旧账本里按单值语义处理的键：同一人同一键只保留最新一条 live。
// 与 internal/memory 的单值键白名单保持一致，这里独立一份避免迁移层反向依赖。
var legacySingleKeys = map[string]bool{
	"姓名": true, "昵称": true, "性别": true, "年龄": true,
	"职业": true, "所在地": true, "学校": true, "学历": true, "语言": true,
	"作息": true, "关系_对象": true, "自称": true, "计划": true,
}

type legacyClaim struct {
	ClaimID    string
	ScopeType  string
	ScopeID    string
	FactKey    string
	ValueText  string
	Status     string
	Confidence float64
	ValidFrom  string
	ValidTo    string
	FirstSeen  string
	LastSeen   string
	CreatedAt  string
	UpdatedAt  string
}

type legacyEpisode struct {
	ID         string
	GroupID    string
	Summary    string
	Topic      string
	EventTS    string
	Strength   float64
	LastSeen   string
	Users      string
	Ref        string
	CreatedAt  string
	Importance float64
	SourceRef  string
}

type legacyProfile struct {
	PersonID     string
	Version      int
	Text         string
	FactClaimIDs string
	UpdatedAt    string
	ManualEdited int
}

// importTowerMemory 把旧塔三张表导入扁平记忆表。
//
// 作用域口径：
//   - fact_claims scope_type=person → mem_facts(scope_id=private:<person>, person_id=<person>)
//   - fact_claims scope_type=group  → mem_facts(scope_id=group:<群号>, person_id=”)
//   - 其它（global 等）             → private:local_self，person_id=”
//   - tower_episodes group_id 非空  → group:<群号>；为空（心灵自身经历）→ private:local_self
//
// 状态口径：active/conflicted 记为 live；同一单值键多条 live 时保留 last_confirmed_at 最新的一条，
// 其余以 close_reason='tower_import_superseded' 关闭；superseded/retracted 作为已关闭历史导入。
//
// 可重复执行：每行写入前先按自然键查重，重复执行不会新增行。
// 对账：导入后逐条核对旧行都能在新表找到；任何一条缺失即返回错误，
// 迁移链在这里中止，074 不会执行，旧表原样保留。
func importTowerMemory(tx *sql.Tx) error {
	hasClaims, err := legacyTableExists(tx, "fact_claims")
	if err != nil {
		return err
	}
	hasEpisodes, err := legacyTableExists(tx, "tower_episodes")
	if err != nil {
		return err
	}
	hasProfiles, err := legacyTableExists(tx, "profile_snapshots")
	if err != nil {
		return err
	}
	if !hasClaims && !hasEpisodes && !hasProfiles {
		// 全新库没有旧表，无需导入。
		return nil
	}
	if hasClaims {
		if err := importLegacyClaims(tx); err != nil {
			return err
		}
	}
	if hasEpisodes {
		if err := importLegacyEpisodes(tx); err != nil {
			return err
		}
	}
	if hasProfiles {
		if err := importLegacyProfiles(tx); err != nil {
			return err
		}
	}
	return reconcileTowerImport(tx, hasClaims, hasEpisodes, hasProfiles)
}

func legacyTableExists(tx *sql.Tx, name string) (bool, error) {
	var n int
	err := tx.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?`, name).Scan(&n)
	return n > 0, err
}

// ── 事实 ──

func importLegacyClaims(tx *sql.Tx) error {
	rows, err := tx.Query(`SELECT claim_id, scope_type, scope_id, fact_key, value_text, status, confidence,
		COALESCE(valid_from,''), COALESCE(valid_to,''), first_observed_at, last_confirmed_at, created_at, updated_at
		FROM fact_claims
		ORDER BY scope_id, fact_key, last_confirmed_at DESC, claim_id ASC`)
	if err != nil {
		return fmt.Errorf("迁移073: 读取 fact_claims 失败: %w", err)
	}
	var claims []legacyClaim
	for rows.Next() {
		var c legacyClaim
		if err := rows.Scan(&c.ClaimID, &c.ScopeType, &c.ScopeID, &c.FactKey, &c.ValueText, &c.Status,
			&c.Confidence, &c.ValidFrom, &c.ValidTo, &c.FirstSeen, &c.LastSeen, &c.CreatedAt, &c.UpdatedAt); err != nil {
			rows.Close()
			return fmt.Errorf("迁移073: 解析 fact_claims 失败: %w", err)
		}
		claims = append(claims, c)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	hasMessages, err := legacyTableExists(tx, "messages")
	if err != nil {
		return err
	}

	for _, c := range claims {
		personID, scopeID := legacyFactScope(c.ScopeType, c.ScopeID)
		key := strings.TrimSpace(c.FactKey)
		value := strings.TrimSpace(c.ValueText)
		if key == "" || value == "" {
			continue
		}

		live := c.Status == "active" || c.Status == "conflicted"
		validFrom := parseLegacyTS(c.ValidFrom)
		if validFrom <= 0 {
			validFrom = parseLegacyTS(c.FirstSeen)
		}
		if validFrom <= 0 {
			validFrom = parseLegacyTS(c.CreatedAt)
		}
		if validFrom <= 0 {
			validFrom = time.Now().UnixMilli()
		}
		firstSeen := parseLegacyTS(c.FirstSeen)
		if firstSeen <= 0 {
			firstSeen = validFrom
		}
		lastSeen := parseLegacyTS(c.LastSeen)
		if lastSeen < validFrom {
			lastSeen = validFrom
		}
		createdAt := parseLegacyTS(c.CreatedAt)
		if createdAt <= 0 {
			createdAt = validFrom
		}

		// 单值键：按 last_confirmed_at 倒序处理，第一条 live 保留，其余转历史，保证「保留最新」。
		// 不用 UPDATE 关闭旧值：重复执行时旧的 live 已经是历史，UPDATE 会写出非法时间区间。
		validTo := int64(0)
		closeReason := ""
		if live && legacySingleKeys[key] {
			var liveCount int
			var liveSince int64
			if err := tx.QueryRow(`SELECT COUNT(*), COALESCE(MAX(valid_from),0) FROM mem_facts
				WHERE person_id=? AND scope_id=? AND fact_key=? AND valid_to IS NULL`,
				personID, scopeID, key).Scan(&liveCount, &liveSince); err != nil {
				return err
			}
			if liveCount > 0 {
				live = false
				validTo = validFrom
				if liveSince > validTo {
					validTo = liveSince
				}
				closeReason = "tower_import_superseded"
			}
		}
		if !live && closeReason == "" {
			validTo = parseLegacyTS(c.ValidTo)
			if validTo <= 0 {
				validTo = parseLegacyTS(c.UpdatedAt)
			}
			if validTo < validFrom {
				validTo = validFrom
			}
			closeReason = "tower_import:" + c.Status
		}

		exists, err := legacyFactExists(tx, personID, scopeID, key, value, live, validTo)
		if err != nil {
			return err
		}
		if exists {
			// 重复执行时只刷新见到时间，不新增行。
			if _, err := tx.Exec(`UPDATE mem_facts SET last_seen_ts=MAX(last_seen_ts, ?)
				WHERE person_id=? AND scope_id=? AND fact_key=? AND value_text=? AND valid_to IS NULL`,
				lastSeen, personID, scopeID, key, value); err != nil {
				return err
			}
			continue
		}

		validToArg := any(nil)
		invalidatedArg := any(nil)
		if !live {
			validToArg = validTo
			invalidatedArg = validTo
		}

		msgIDs, err := legacyFactMsgIDs(tx, c.ClaimID, hasMessages)
		if err != nil {
			return err
		}
		srcJSON, err := json.Marshal(msgIDs)
		if err != nil {
			return err
		}
		speaker := personID
		if _, err := tx.Exec(`INSERT INTO mem_facts
			(person_id, scope_id, fact_key, value_text, value_note, speaker_id, source_msg_ids,
			 confidence, sensitivity, valid_from, valid_to, invalidated_at, close_reason,
			 first_seen_ts, last_seen_ts, created_at, evidence_quote, quote_start, quote_end)
			VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			personID, scopeID, key, value, "", speaker, string(srcJSON),
			c.Confidence, "", validFrom, validToArg, invalidatedArg, closeReason,
			firstSeen, lastSeen, createdAt, "", -1, -1); err != nil {
			return fmt.Errorf("迁移073: 写入事实 %s/%s 失败: %w", personID, key, err)
		}
	}
	return nil
}

func legacyFactScope(scopeType, scopeID string) (personID, scopeIDOut string) {
	switch scopeType {
	case "person":
		if strings.TrimSpace(scopeID) == "" {
			return "", "private:local_self"
		}
		return scopeID, "private:" + scopeID
	case "group":
		if strings.TrimSpace(scopeID) == "" {
			return "", "private:local_self"
		}
		return "", "group:" + scopeID
	default:
		return "", "private:local_self"
	}
}

func legacyFactExists(tx *sql.Tx, personID, scopeID, key, value string, live bool, validTo int64) (bool, error) {
	var n int
	var err error
	if live {
		err = tx.QueryRow(`SELECT COUNT(*) FROM mem_facts
			WHERE person_id=? AND scope_id=? AND fact_key=? AND value_text=? AND valid_to IS NULL`,
			personID, scopeID, key, value).Scan(&n)
	} else {
		if validTo <= 0 {
			validTo = 0
		}
		err = tx.QueryRow(`SELECT COUNT(*) FROM mem_facts
			WHERE person_id=? AND scope_id=? AND fact_key=? AND value_text=?
			  AND (valid_to IS NULL OR valid_to=?)`,
			personID, scopeID, key, value, validTo).Scan(&n)
	}
	return n > 0, err
}

// legacyFactMsgIDs 取证据消息 id；证据指向不存在的消息时退回哨兵 0（满足非空 JSON 约束）。
func legacyFactMsgIDs(tx *sql.Tx, claimID string, hasMessages bool) ([]int64, error) {
	rows, err := tx.Query(`SELECT evidence_id FROM fact_evidence
		WHERE claim_id=? AND evidence_type='message' ORDER BY observed_at LIMIT 20`, claimID)
	if err != nil {
		return nil, err
	}
	var ids []int64
	seen := make(map[int64]bool)
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			rows.Close()
			return nil, err
		}
		id, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
		if err != nil || id <= 0 || seen[id] {
			continue
		}
		if hasMessages {
			var n int
			if err := tx.QueryRow(`SELECT COUNT(*) FROM messages WHERE id=?`, id).Scan(&n); err != nil {
				rows.Close()
				return nil, err
			}
			if n == 0 {
				continue
			}
		}
		seen[id] = true
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	if len(ids) == 0 {
		// 0 是触发器约定的「无原文」哨兵。
		ids = []int64{0}
	}
	return ids, nil
}

// ── 情景 ──

func importLegacyEpisodes(tx *sql.Tx) error {
	rows, err := tx.Query(`SELECT id, COALESCE(group_id,''), summary, COALESCE(topic,''),
		event_ts, strength, last_seen, COALESCE(users,'[]'), COALESCE(ref,''), created_at,
		importance, COALESCE(source_ref,'')
		FROM tower_episodes ORDER BY event_ts ASC, id ASC`)
	if err != nil {
		return fmt.Errorf("迁移073: 读取 tower_episodes 失败: %w", err)
	}
	var eps []legacyEpisode
	for rows.Next() {
		var e legacyEpisode
		if err := rows.Scan(&e.ID, &e.GroupID, &e.Summary, &e.Topic, &e.EventTS, &e.Strength,
			&e.LastSeen, &e.Users, &e.Ref, &e.CreatedAt, &e.Importance, &e.SourceRef); err != nil {
			rows.Close()
			return fmt.Errorf("迁移073: 解析 tower_episodes 失败: %w", err)
		}
		eps = append(eps, e)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	for _, e := range eps {
		summary := strings.TrimSpace(e.Summary)
		if summary == "" {
			continue
		}
		scopeID := "private:local_self"
		if strings.TrimSpace(e.GroupID) != "" {
			scopeID = "group:" + strings.TrimSpace(e.GroupID)
		}

		var n int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM mem_episodes WHERE scope_id=? AND summary=?`,
			scopeID, summary).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			continue
		}

		eventTS := parseLegacyTS(e.EventTS)
		if eventTS <= 0 {
			eventTS = parseLegacyTS(e.CreatedAt)
		}
		if eventTS <= 0 {
			eventTS = time.Now().UnixMilli()
		}
		lastSeen := parseLegacyTS(e.LastSeen)
		if lastSeen < eventTS {
			lastSeen = eventTS
		}
		createdAt := parseLegacyTS(e.CreatedAt)
		if createdAt <= 0 {
			createdAt = eventTS
		}
		importance := e.Importance
		if importance <= 0 {
			importance = 0.5
		}
		if importance > 1 {
			importance = 1
		}
		strength := e.Strength
		if strength <= 0 {
			strength = 1
		}

		topic := strings.TrimSpace(e.Topic)
		if topic == "" {
			topic = truncateLegacy(summary, 20)
		}
		kind := "tower_import"
		subjectRole := "human"
		ownerPersonID := ""
		ownerRole := ""
		if strings.HasPrefix(strings.TrimSpace(e.Ref), "psyche:") {
			kind = "psyche"
			subjectRole = "bot"
			ownerPersonID = "local_self"
			ownerRole = "bot"
		} else if first := firstLegacyUser(e.Users); first != "" {
			ownerPersonID = first
			ownerRole = "human"
		}

		if _, err := tx.Exec(`INSERT INTO mem_episodes
			(scope_id, topic, summary, msg_ids, event_ts, last_seen_ts, importance, strength,
			 subject_role, owner_person_id, owner_role, start_ts, end_ts, msg_count, char_len,
			 kind, title_src, created_at)
			VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			scopeID, topic, summary, "[]", eventTS, lastSeen, importance, strength,
			subjectRole, ownerPersonID, ownerRole, 0, 0, 0, len([]rune(summary)),
			kind, strings.TrimSpace(e.Ref)+strings.TrimSpace(e.SourceRef), createdAt); err != nil {
			return fmt.Errorf("迁移073: 写入情景 %s 失败: %w", e.ID, err)
		}
	}
	return nil
}

func firstLegacyUser(raw string) string {
	var users []string
	if err := json.Unmarshal([]byte(raw), &users); err != nil {
		return ""
	}
	for _, u := range users {
		if s := strings.TrimSpace(u); s != "" {
			return s
		}
	}
	return ""
}

// ── 画像 ──

func importLegacyProfiles(tx *sql.Tx) error {
	rows, err := tx.Query(`SELECT person_id, profile_version, COALESCE(profile_text,''),
		COALESCE(fact_claim_ids,'[]'), updated_at, COALESCE(manual_edited,0)
		FROM profile_snapshots`)
	if err != nil {
		return fmt.Errorf("迁移073: 读取 profile_snapshots 失败: %w", err)
	}
	var profiles []legacyProfile
	for rows.Next() {
		var p legacyProfile
		if err := rows.Scan(&p.PersonID, &p.Version, &p.Text, &p.FactClaimIDs, &p.UpdatedAt, &p.ManualEdited); err != nil {
			rows.Close()
			return fmt.Errorf("迁移073: 解析 profile_snapshots 失败: %w", err)
		}
		profiles = append(profiles, p)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	for _, p := range profiles {
		personID := strings.TrimSpace(p.PersonID)
		if personID == "" {
			continue
		}
		var n int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM mem_profiles WHERE person_id=?`, personID).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			// 新写入路径已经在维护这张画像，旧快照不覆盖。
			continue
		}

		text := strings.TrimSpace(p.Text)
		factIDs, liveLines, err := mapLegacyProfileFacts(tx, personID, p.FactClaimIDs)
		if err != nil {
			return err
		}
		if text == "" {
			text = strings.Join(liveLines, "\n")
		}
		if text == "" && len(factIDs) == 0 {
			continue
		}
		idsJSON, err := json.Marshal(factIDs)
		if err != nil {
			return err
		}
		updatedAt := parseLegacyTS(p.UpdatedAt)
		if updatedAt <= 0 {
			updatedAt = time.Now().UnixMilli()
		}
		version := p.Version
		if version <= 0 {
			version = 1
		}
		if _, err := tx.Exec(`INSERT OR IGNORE INTO mem_profiles
			(person_id, text, fact_ids, version, manual_edited, updated_at)
			VALUES (?,?,?,?,?,?)`,
			personID, text, string(idsJSON), version, p.ManualEdited, updatedAt); err != nil {
			return fmt.Errorf("迁移073: 写入画像 %s 失败: %w", personID, err)
		}
	}
	return nil
}

// mapLegacyProfileFacts 把旧 claim_id 列表换成 mem_facts 主键，顺带回读 live 事实用于补画像文本。
func mapLegacyProfileFacts(tx *sql.Tx, personID, rawClaimIDs string) ([]int64, []string, error) {
	var claimIDs []string
	_ = json.Unmarshal([]byte(rawClaimIDs), &claimIDs)

	var ids []int64
	seen := make(map[int64]bool)
	for _, claimID := range claimIDs {
		var key, value string
		err := tx.QueryRow(`SELECT fact_key, value_text FROM fact_claims WHERE claim_id=?`, claimID).Scan(&key, &value)
		if err == sql.ErrNoRows {
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		var id int64
		err = tx.QueryRow(`SELECT id FROM mem_facts
			WHERE person_id=? AND fact_key=? AND value_text=? ORDER BY id LIMIT 1`,
			personID, key, value).Scan(&id)
		if err == sql.ErrNoRows {
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}

	rows, err := tx.Query(`SELECT fact_key, value_text FROM mem_facts
		WHERE person_id=? AND valid_to IS NULL ORDER BY fact_key, id`, personID)
	if err != nil {
		return nil, nil, err
	}
	var lines []string
	for rows.Next() {
		var key, value string
		if err := rows.Scan(&key, &value); err != nil {
			rows.Close()
			return nil, nil, err
		}
		lines = append(lines, "- "+key+"："+value)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, nil, err
	}
	rows.Close()
	return ids, lines, nil
}

// ── 对账 ──

// reconcileTowerImport 逐条核对旧行能在新表找到映射；有缺失即中止迁移（074 不会执行）。
func reconcileTowerImport(tx *sql.Tx, hasClaims, hasEpisodes, hasProfiles bool) error {
	var missing []string

	if hasClaims {
		rows, err := tx.Query(`SELECT claim_id, scope_type, scope_id, fact_key, value_text FROM fact_claims`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var claimID, scopeType, scopeID, key, value string
			if err := rows.Scan(&claimID, &scopeType, &scopeID, &key, &value); err != nil {
				rows.Close()
				return err
			}
			if strings.TrimSpace(key) == "" || strings.TrimSpace(value) == "" {
				// 导入阶段跳过的空键/空值行同样不参与对账。
				continue
			}
			personID, newScope := legacyFactScope(scopeType, scopeID)
			var n int
			if err := tx.QueryRow(`SELECT COUNT(*) FROM mem_facts
				WHERE person_id=? AND scope_id=? AND fact_key=? AND value_text=?`,
				personID, newScope, strings.TrimSpace(key), strings.TrimSpace(value)).Scan(&n); err != nil {
				rows.Close()
				return err
			}
			if n == 0 {
				missing = append(missing, "fact:"+claimID)
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
	}

	if hasEpisodes {
		rows, err := tx.Query(`SELECT id, COALESCE(group_id,''), summary FROM tower_episodes`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var id, groupID, summary string
			if err := rows.Scan(&id, &groupID, &summary); err != nil {
				rows.Close()
				return err
			}
			if strings.TrimSpace(summary) == "" {
				continue
			}
			scopeID := "private:local_self"
			if strings.TrimSpace(groupID) != "" {
				scopeID = "group:" + strings.TrimSpace(groupID)
			}
			var n int
			if err := tx.QueryRow(`SELECT COUNT(*) FROM mem_episodes WHERE scope_id=? AND summary=?`,
				scopeID, strings.TrimSpace(summary)).Scan(&n); err != nil {
				rows.Close()
				return err
			}
			if n == 0 {
				missing = append(missing, "episode:"+id)
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
	}

	if hasProfiles {
		rows, err := tx.Query(`SELECT person_id FROM profile_snapshots`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var personID string
			if err := rows.Scan(&personID); err != nil {
				rows.Close()
				return err
			}
			if strings.TrimSpace(personID) == "" {
				continue
			}
			var n int
			if err := tx.QueryRow(`SELECT COUNT(*) FROM mem_profiles WHERE person_id=?`, personID).Scan(&n); err != nil {
				rows.Close()
				return err
			}
			if n == 0 {
				missing = append(missing, "profile:"+personID)
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
	}

	if len(missing) > 0 {
		if len(missing) > 20 {
			missing = missing[:20]
		}
		return fmt.Errorf("迁移073 对账失败：%d 条旧记录在新表找不到映射（示例：%s）；已中止，旧表保留",
			len(missing), strings.Join(missing, ", "))
	}
	return nil
}

// ── 工具 ──

// parseLegacyTS 解析旧塔的时间文本（UTC，形如 2006-01-02 15:04:05），失败返回 0。
func parseLegacyTS(raw string) int64 {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0
	}
	for _, layout := range []string{"2006-01-02 15:04:05", time.RFC3339Nano, time.RFC3339, "2006-01-02"} {
		if t, err := time.ParseInLocation(layout, s, time.UTC); err == nil {
			return t.UnixMilli()
		}
	}
	return 0
}

func truncateLegacy(s string, max int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= max {
		return string(r)
	}
	return string(r[:max])
}
