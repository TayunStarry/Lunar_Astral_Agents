package webui

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"YaraFlow/internal/logger"
	"YaraFlow/internal/memory"
	"YaraFlow/internal/storage"
)

// memoryModule 记忆模块句柄：由主程序在装配完成后注入。
// 未注入时搜索/统计仍可直接读 mem_* 表（只读降级），但语义召回不生效。
var memoryModule *memory.Memory

// SetMemoryModule 注入记忆模块，供记忆调试/画像页面使用。
func SetMemoryModule(m *memory.Memory) {
	memoryModule = m
}

// TowerMemoryItem 记忆条目的对外 JSON 展示（沿用旧字段名，前端无需改结构）。
type TowerMemoryItem struct {
	ID           string  `json:"id"`
	Layer        string  `json:"layer"`
	Content      string  `json:"content"`
	GroupID      string  `json:"group_id"`
	UserID       string  `json:"user_id"`
	Source       string  `json:"source"`
	SourceText   string  `json:"source_text,omitempty"`
	Confidence   float32 `json:"confidence"`
	AccessCount  int     `json:"access_count"`
	Distilled    bool    `json:"distilled"`
	FactKey      string  `json:"fact_key,omitempty"`
	CreatedAt    string  `json:"created_at"`
	UpdatedAt    string  `json:"updated_at"`
	Section      string  `json:"section,omitempty"`
	SectionKey   string  `json:"section_key,omitempty"`
	Status       string  `json:"status,omitempty"`
	ValidTo      string  `json:"valid_to,omitempty"`
	Stability    string  `json:"stability,omitempty"`
	Counterparty string  `json:"counterparty,omitempty"`
	SubjectRole  string  `json:"subject_role,omitempty"`
	Cardinality  string  `json:"cardinality,omitempty"`
}

// factNoteJSON 对应 mem_facts.value_note 里的结构化标注。
type factNoteJSON struct {
	Section      string `json:"section"`
	Stability    string `json:"stability"`
	Counterparty string `json:"counterparty"`
}

type MemoryDebugRequest struct {
	Query       string   `json:"query"`
	SessionID   string   `json:"session_id"`
	GroupID     string   `json:"group_id"`
	Limit       int      `json:"limit"`
	SearchMode  string   `json:"search_mode"`
	SourceKinds []string `json:"source_kinds"`
}

type MemoryDebugResult struct {
	Success      bool              `json:"success"`
	Query        string            `json:"query"`
	SearchMode   string            `json:"search_mode"`
	Hits         []TowerMemoryItem `json:"hits"`
	TotalHits    int               `json:"total_hits"`
	ProcessingMs int64             `json:"processing_ms"`
}

// recallItemToJSON 把 internal/memory 的召回行转成前端条目。
func recallItemToJSON(it memory.RecallItem) TowerMemoryItem {
	layer := "semantic"
	if it.Kind == memory.KindEpisode {
		layer = "episodic"
	}
	source := "记忆账本"
	if it.Kind == memory.KindEpisode {
		source = "情景记忆"
	}
	item := TowerMemoryItem{
		ID:         strconv.FormatInt(it.ID, 10),
		Layer:      layer,
		Content:    it.Text,
		UserID:     it.PersonID,
		Source:     source,
		SourceText: it.Label,
		Confidence: it.Score,
		Status:     "active",
	}
	if it.EventTS > 0 {
		t := time.UnixMilli(it.EventTS)
		item.CreatedAt = t.Format("2006-01-02 15:04:05")
		item.UpdatedAt = item.CreatedAt
	}
	return item
}

func (s *Server) handleMemoryDebug(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		jsonError(w, 405, "Method not allowed")
		return
	}

	var req MemoryDebugRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, 400, "Invalid request body: "+err.Error())
		return
	}
	if strings.TrimSpace(req.Query) == "" {
		jsonError(w, 400, "Query is required")
		return
	}
	if req.Limit <= 0 {
		req.Limit = 10
	}

	start := time.Now()
	var hits []TowerMemoryItem
	if memoryModule != nil {
		// 页面上不指定群/会话时按跨作用域检索；指定了才收窄。
		reqOpts := memory.RecallRequest{Query: req.Query, TopK: req.Limit}
		for _, kind := range req.SourceKinds {
			switch strings.ToLower(strings.TrimSpace(kind)) {
			case "fact", "semantic":
				reqOpts.Kinds = append(reqOpts.Kinds, memory.KindFact)
			case "episode", "episodic":
				reqOpts.Kinds = append(reqOpts.Kinds, memory.KindEpisode)
			}
		}
		if strings.TrimSpace(req.GroupID) != "" || strings.TrimSpace(req.SessionID) != "" {
			reqOpts.Scope = memory.ScopeFor(req.GroupID, req.SessionID)
		} else {
			reqOpts.AllScopes = true
		}
		items, err := memoryModule.Recall(context.Background(), reqOpts)
		if err != nil {
			logger.Sugar.Warnw("[记忆] 调试检索失败", "error", err)
		}
		for _, it := range items {
			hits = append(hits, recallItemToJSON(it))
		}
	} else {
		hits = searchFactsLike(req.Query, req.Limit)
	}

	jsonResponse(w, MemoryDebugResult{
		Success:      true,
		Query:        req.Query,
		SearchMode:   req.SearchMode,
		Hits:         hits,
		TotalHits:    len(hits),
		ProcessingMs: time.Since(start).Milliseconds(),
	})
}

// searchFactsLike 记忆模块未装配时的只读降级：按关键词模糊匹配 live 事实。
func searchFactsLike(query string, limit int) []TowerMemoryItem {
	db := storage.GetDB()
	if db == nil {
		return nil
	}
	rows, err := db.Query(`SELECT id, person_id, scope_id, fact_key, value_text, confidence,
		first_seen_ts, last_seen_ts, value_note, subject_role, status, cardinality FROM mem_facts
		WHERE valid_to IS NULL AND (value_text LIKE ? OR fact_key LIKE ?)
		ORDER BY last_seen_ts DESC LIMIT ?`,
		"%"+query+"%", "%"+query+"%", limit)
	if err != nil {
		return nil
	}
	defer rows.Close()
	return scanFactItems(rows)
}

type factRowScanner interface {
	Next() bool
	Scan(dest ...any) error
}

// parseMemoryDateRange 把 YYYY-MM-DD 转成毫秒时间戳；to 包含当天。
func parseMemoryDateRange(fromRaw, toRaw string) (int64, int64) {
	var fromMS, toMS int64
	if t, err := time.ParseInLocation("2006-01-02", strings.TrimSpace(fromRaw), time.Local); err == nil {
		fromMS = t.UnixMilli()
	}
	if t, err := time.ParseInLocation("2006-01-02", strings.TrimSpace(toRaw), time.Local); err == nil {
		toMS = t.Add(24*time.Hour).UnixMilli() - 1
	}
	return fromMS, toMS
}

// memorySectionKey 把中文栏目名映射成前端分组用的英文 key。
func memorySectionKey(section string) string {
	switch section {
	case "身份设定":
		return "identity"
	case "关系设定":
		return "relationship"
	case "稳定了解":
		return "stable_facts"
	case "相处偏好":
		return "interaction"
	case "近期互动":
		return "recent"
	case "不确定信息":
		return "uncertain"
	default:
		return ""
	}
}

func scanFactItems(rows factRowScanner) []TowerMemoryItem {
	var out []TowerMemoryItem
	for rows.Next() {
		var (
			id          int64
			personID    string
			scopeID     string
			factKey     string
			valueText   string
			confidence  float64
			firstSeen   int64
			lastSeen    int64
			note        string
			subjectRole string
			status      string
			cardinality string
		)
		if err := rows.Scan(&id, &personID, &scopeID, &factKey, &valueText, &confidence,
			&firstSeen, &lastSeen, &note, &subjectRole, &status, &cardinality); err != nil {
			continue
		}
		if status == "" {
			status = "active"
		}
		var parsed factNoteJSON
		if strings.TrimSpace(note) != "" {
			_ = json.Unmarshal([]byte(note), &parsed)
		}
		created := time.UnixMilli(firstSeen).Format("2006-01-02 15:04:05")
		updated := time.UnixMilli(lastSeen).Format("2006-01-02 15:04:05")
		out = append(out, TowerMemoryItem{
			ID:           strconv.FormatInt(id, 10),
			Layer:        "semantic",
			Content:      valueText,
			UserID:       personID,
			Source:       "记忆账本",
			Confidence:   float32(confidence),
			FactKey:      factKey,
			CreatedAt:    created,
			UpdatedAt:    updated,
			Status:       status,
			Cardinality:  cardinality,
			GroupID:      strings.TrimPrefix(scopeID, "group:"),
			Section:      parsed.Section,
			SectionKey:   memorySectionKey(parsed.Section),
			Stability:    parsed.Stability,
			Counterparty: parsed.Counterparty,
			SubjectRole:  subjectRole,
		})
	}
	return out
}

// PersonProfileJSON 人物画像的对外 JSON 结构。
type PersonProfileJSON struct {
	PersonID    string            `json:"person_id"`
	Name        string            `json:"name"`
	ProfileText string            `json:"profile_text"`
	FactCount   int               `json:"fact_count"`
	Conflicts   int               `json:"conflicts"`
	Memories    []TowerMemoryItem `json:"memories"`
}

func (s *Server) handleProfileList(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" {
		jsonError(w, 405, "Method not allowed")
		return
	}
	db := storage.GetDB()
	if db == nil {
		jsonError(w, 503, "数据库未就绪")
		return
	}

	limit := 100
	if limitStr := r.URL.Query().Get("limit"); limitStr != "" {
		if v, err := strconv.Atoi(limitStr); err == nil && v > 0 {
			limit = v
		}
	}

	// 画像不再是独立快照：人物列表直接来自事实账本，正文按需读时渲染。
	rows, err := db.Query(`SELECT person_id, COUNT(*) AS n, MAX(last_seen_ts) AS updated_at
		FROM mem_facts WHERE status IN ('active','conflicted')
		GROUP BY person_id ORDER BY updated_at DESC LIMIT ?`, limit)
	if err != nil {
		jsonError(w, 500, "获取人物画像列表失败: "+err.Error())
		return
	}
	defer rows.Close()

	list := make([]PersonProfileJSON, 0, limit)
	for rows.Next() {
		var (
			pid       string
			n         int
			updatedAt int64
		)
		if err := rows.Scan(&pid, &n, &updatedAt); err != nil {
			continue
		}
		text := ""
		var manualEdited int
		if err := db.QueryRow(`SELECT text, manual_edited FROM mem_profiles WHERE person_id=?`, pid).
			Scan(&text, &manualEdited); err != nil || manualEdited == 0 {
			if memoryModule != nil {
				if rendered, renderErr := memoryModule.ProfileCard(r.Context(), pid, 0); renderErr == nil {
					text = rendered
				}
			}
		}
		list = append(list, PersonProfileJSON{
			PersonID:    pid,
			Name:        pid,
			ProfileText: text,
			FactCount:   n,
			Memories: []TowerMemoryItem{{
				ID:        pid,
				Layer:     "profile",
				Content:   text,
				UserID:    pid,
				Source:    "画像投影",
				UpdatedAt: time.UnixMilli(updatedAt).Format("2006-01-02 15:04:05"),
				Status:    "active",
			}},
		})
	}

	// 用成员表里的昵称代替裸 QQ 号；查不到才退回 ID。
	if memoryModule != nil && len(list) > 0 {
		ids := make([]string, 0, len(list))
		for _, p := range list {
			ids = append(ids, p.PersonID)
		}
		if names, err := memoryModule.DisplayNames(r.Context(), ids); err == nil {
			for i := range list {
				if name := strings.TrimSpace(names[list[i].PersonID]); name != "" {
					list[i].Name = name
				}
			}
		}
	}

	jsonResponse(w, map[string]any{
		"success": true,
		"data":    list,
		"total":   len(list),
	})
}

// handleProfileConsolidate 手动整理某个人的事实：同事件合并、一次性内容丢弃。
func (s *Server) handleProfileConsolidate(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		jsonError(w, 405, "Method not allowed")
		return
	}
	var req struct {
		PersonID string `json:"person_id"`
		DryRun   bool   `json:"dry_run"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, 400, "Invalid request body: "+err.Error())
		return
	}
	if memoryModule == nil {
		jsonError(w, 503, "记忆模块未就绪")
		return
	}
	if strings.TrimSpace(req.PersonID) == "" {
		jsonError(w, 400, "person_id 不能为空")
		return
	}
	// 预演走同步，方便命令行/调试看结果。
	if req.DryRun {
		person, err := memoryModule.ConsolidatePersonNow(r.Context(), req.PersonID, true, true)
		if err != nil {
			jsonError(w, 500, "整理预演失败: "+err.Error())
			return
		}
		jsonResponse(w, map[string]any{
			"success": true,
			"data":    person,
			"message": fmt.Sprintf("预演：将合并 %d 组，丢弃 %d 条", person.Groups, person.Dropped),
		})
		return
	}
	// 真正整理放后台跑：模型可能慢到超过 HTTP 超时，不能把页面卡住。
	// 后台只合并、不丢弃，避免自动删掉有价值的事实。
	go func(personID string) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		person, err := memoryModule.ConsolidatePersonNow(ctx, personID, false, false)
		if err != nil {
			logger.Sugar.Warnw("[记忆] 手动整理失败", "person", personID, "error", err)
			return
		}
		logger.Sugar.Infow("[记忆] 手动整理完成",
			"person", personID, "facts", person.Facts,
			"groups", person.Groups, "merged", person.Merged)
	}(strings.TrimSpace(req.PersonID))
	jsonResponse(w, map[string]any{
		"success": true,
		"message": "整理已在后台开始，稍后刷新画像查看",
	})
}

func (s *Server) handleProfileDetail(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" {
		jsonError(w, 405, "Method not allowed")
		return
	}
	personID := r.URL.Query().Get("person_id")
	if personID == "" {
		jsonError(w, 400, "person_id is required")
		return
	}
	db := storage.GetDB()
	if db == nil {
		jsonError(w, 503, "数据库未就绪")
		return
	}

	var profileText string
	var manualEdited int
	_ = db.QueryRow(`SELECT text, manual_edited FROM mem_profiles WHERE person_id = ?`, personID).
		Scan(&profileText, &manualEdited)
	// 未人工编辑时，画像正文是事实的读时视图；不要在页面上显示过期的旧投影。
	if manualEdited == 0 && memoryModule != nil {
		if text, renderErr := memoryModule.ProfileCard(r.Context(), personID, 0); renderErr == nil {
			profileText = text
		}
	}

	rows, err := db.Query(`SELECT id, person_id, scope_id, fact_key, value_text, confidence,
		first_seen_ts, last_seen_ts, value_note, subject_role, status, cardinality FROM mem_facts
		WHERE person_id = ? AND status IN ('active','conflicted')
		ORDER BY CASE status WHEN 'active' THEN 0 ELSE 1 END, last_seen_ts DESC LIMIT 200`, personID)
	if err != nil {
		jsonError(w, 500, "获取人物事实失败: "+err.Error())
		return
	}
	defer rows.Close()
	items := scanFactItems(rows)

	if strings.TrimSpace(profileText) == "" && len(items) == 0 {
		jsonError(w, 404, "未找到该用户人物画像（尚无长期记忆）")
		return
	}

	// 昵称优先，查不到才显示 ID。
	name := personID
	if memoryModule != nil {
		if names, nameErr := memoryModule.DisplayNames(r.Context(), []string{personID}); nameErr == nil {
			if n := strings.TrimSpace(names[personID]); n != "" {
				name = n
			}
		}
	}

	jsonResponse(w, map[string]any{
		"success": true,
		"data": PersonProfileJSON{
			PersonID:    personID,
			Name:        name,
			ProfileText: profileText,
			FactCount:   len(items),
			Memories:    items,
		},
	})
}

// handleProfileUpdate 支持两种编辑：
//  1. 传 profile_text：手动覆盖画像投影正文，标记 manual_edited，此后自动投影不再覆盖。
//  2. 传 name（旧行为）：画像由事实自动聚合，这里只回执说明。
func (s *Server) handleProfileUpdate(w http.ResponseWriter, r *http.Request) {
	if r.Method != "PUT" {
		jsonError(w, 405, "Method not allowed")
		return
	}
	db := storage.GetDB()
	if db == nil {
		jsonError(w, 503, "数据库未就绪")
		return
	}

	var req PersonProfileJSON
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, 400, "Invalid request body: "+err.Error())
		return
	}
	if req.PersonID == "" {
		jsonError(w, 400, "person_id is required")
		return
	}

	if text := strings.TrimSpace(req.ProfileText); text != "" {
		now := time.Now().UnixMilli()
		if _, err := db.Exec(`INSERT INTO mem_profiles(person_id, text, fact_ids, version, manual_edited, updated_at)
			VALUES(?, ?, '[]', 1, 1, ?)
			ON CONFLICT(person_id) DO UPDATE SET text = excluded.text, manual_edited = 1, updated_at = excluded.updated_at`,
			req.PersonID, text, now); err != nil {
			jsonError(w, 500, "保存画像失败: "+err.Error())
			return
		}
		jsonResponse(w, map[string]any{
			"success": true,
			"message": "画像已保存（手动编辑内容不会被自动投影覆盖）",
		})
		return
	}

	jsonResponse(w, map[string]any{
		"success": true,
		"message": "画像由记忆事实自动聚合，已忽略昵称写入",
	})
}

// handleProfileDelete 真删画像：关闭该人全部 live 事实 + 删除画像投影。
// 历史仍保留在 mem_facts（valid_to 已写入），必要时可回溯。
func (s *Server) handleProfileDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method != "DELETE" {
		jsonError(w, 405, "Method not allowed")
		return
	}
	db := storage.GetDB()
	if db == nil {
		jsonError(w, 503, "数据库未就绪")
		return
	}
	personID := r.URL.Query().Get("person_id")
	if personID == "" {
		jsonError(w, 400, "person_id is required")
		return
	}

	now := time.Now().UnixMilli()
	res, err := db.Exec(`UPDATE mem_facts SET valid_to = ?, invalidated_at = ?, close_reason = 'webui_delete'
		WHERE person_id = ? AND valid_to IS NULL`, now, now, personID)
	if err != nil {
		jsonError(w, 500, "删除画像失败: "+err.Error())
		return
	}
	closed, _ := res.RowsAffected()
	if _, err := db.Exec(`DELETE FROM mem_profiles WHERE person_id = ?`, personID); err != nil {
		logger.Sugar.Warnw("[画像] 删除投影失败", "person_id", personID, "error", err)
	}

	jsonResponse(w, map[string]any{
		"success": true,
		"message": "已撤回 " + strconv.FormatInt(closed, 10) + " 条事实并清除画像投影",
	})
}

// handleProfileConflictResolve 冲突裁定：选中一条作为当前值，同冲突组的其他候选关旧。
func (s *Server) handleProfileConflictResolve(w http.ResponseWriter, r *http.Request) {
	if r.Method != "PUT" {
		jsonError(w, 405, "Method not allowed")
		return
	}
	var req struct {
		PersonID string `json:"person_id"`
		ClaimID  string `json:"claim_id"`
		Reason   string `json:"reason"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, 400, "Invalid request body: "+err.Error())
		return
	}
	factID, err := strconv.ParseInt(strings.TrimSpace(req.ClaimID), 10, 64)
	if err != nil || factID <= 0 {
		jsonError(w, 400, "claim_id 无效")
		return
	}
	db := storage.GetDB()
	if db == nil {
		jsonError(w, 503, "数据库未就绪")
		return
	}
	var group string
	if err := db.QueryRow(`SELECT conflict_group FROM mem_facts
		WHERE id=? AND person_id=? AND status IN ('active','conflicted')`,
		factID, req.PersonID).Scan(&group); err != nil {
		jsonError(w, 404, "没有找到待裁定的事实")
		return
	}
	now := time.Now().UnixMilli()
	tx, err := db.Begin()
	if err != nil {
		jsonError(w, 500, err.Error())
		return
	}
	defer tx.Rollback()
	if req.PersonID != "" && group != "" {
		if _, err := tx.Exec(`UPDATE mem_facts
			SET status='superseded', valid_to=?, invalidated_at=?, close_reason='manual_resolve'
			WHERE person_id=? AND conflict_group=? AND id<>? AND status IN ('active','conflicted')`,
			now, now, req.PersonID, group, factID); err != nil {
			jsonError(w, 500, err.Error())
			return
		}
	}
	if _, err := tx.Exec(`UPDATE mem_facts
		SET status='active', valid_to=NULL, invalidated_at=NULL, close_reason=''
		WHERE id=?`, factID); err != nil {
		jsonError(w, 500, err.Error())
		return
	}
	if err := tx.Commit(); err != nil {
		jsonError(w, 500, err.Error())
		return
	}
	jsonResponse(w, map[string]any{"success": true, "message": "已采用这条说法，其余候选标记为已取代"})
}

// displayFactKeyForAPI 隐藏内部键：statement:* 不展示，关系键统一显示“关系”。
func displayFactKeyForAPI(key string) string {
	key = strings.TrimSpace(key)
	if strings.HasPrefix(key, "statement:") {
		return ""
	}
	if strings.HasPrefix(key, "关系") {
		return "关系"
	}
	return key
}

// handleProfileExport 导出人物画像与活跃事实。
func (s *Server) handleProfileExport(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" {
		jsonError(w, 405, "Method not allowed")
		return
	}
	personID := r.URL.Query().Get("person_id")
	if personID == "" {
		jsonError(w, 400, "person_id is required")
		return
	}
	db := storage.GetDB()
	if db == nil {
		jsonError(w, 503, "数据库未就绪")
		return
	}

	text := "# 人物画像：" + personID + "\n\n"
	var profileText string
	_ = db.QueryRow(`SELECT text FROM mem_profiles WHERE person_id = ?`, personID).Scan(&profileText)
	if strings.TrimSpace(profileText) != "" {
		text += profileText + "\n"
	}

	rows, err := db.Query(`SELECT fact_key, value_text FROM mem_facts
		WHERE person_id = ? AND status='active' ORDER BY last_seen_ts DESC LIMIT 100`, personID)
	if err == nil {
		n := 0
		for rows.Next() {
			var key, value string
			if rows.Scan(&key, &value) == nil {
				n++
				if label := displayFactKeyForAPI(key); label != "" {
					text += strconv.Itoa(n) + ". " + label + "：" + value + "\n"
				} else {
					text += strconv.Itoa(n) + ". " + value + "\n"
				}
			}
		}
		rows.Close()
	}
	if strings.TrimSpace(profileText) == "" && !strings.Contains(text, "：") {
		text += "（暂无长期记忆）\n"
	}

	filename := "profile_" + personID + ".md"
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	w.Header().Set("Content-Disposition", "attachment; filename="+strconv.Quote(filename))
	w.WriteHeader(http.StatusOK)
	w.Write([]byte(text))
}

func (s *Server) handleMemoryStats(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" {
		jsonError(w, 405, "Method not allowed")
		return
	}
	db := storage.GetDB()
	if db == nil {
		jsonError(w, 503, "数据库未就绪")
		return
	}

	var facts, closed, conflicted, superseded, expired, botFacts, episodes, profiles, chatEpisodes, psycheEpisodes int
	_ = db.QueryRow(`SELECT COUNT(*) FROM mem_facts WHERE status = 'active'`).Scan(&facts)
	_ = db.QueryRow(`SELECT COUNT(*) FROM mem_facts WHERE status IN ('superseded','expired')`).Scan(&closed)
	_ = db.QueryRow(`SELECT COUNT(*) FROM mem_facts WHERE status = 'conflicted'`).Scan(&conflicted)
	_ = db.QueryRow(`SELECT COUNT(*) FROM mem_facts WHERE status = 'superseded'`).Scan(&superseded)
	_ = db.QueryRow(`SELECT COUNT(*) FROM mem_facts WHERE status = 'expired'`).Scan(&expired)
	_ = db.QueryRow(`SELECT COUNT(*) FROM mem_facts WHERE status = 'active' AND subject_role = 'bot'`).Scan(&botFacts)
	_ = db.QueryRow(`SELECT COUNT(*) FROM mem_episodes`).Scan(&episodes)
	_ = db.QueryRow(`SELECT COUNT(*) FROM mem_episodes WHERE kind = 'chat'`).Scan(&chatEpisodes)
	_ = db.QueryRow(`SELECT COUNT(*) FROM mem_episodes WHERE kind = 'psyche'`).Scan(&psycheEpisodes)
	_ = db.QueryRow(`SELECT COUNT(*) FROM mem_profiles`).Scan(&profiles)

	jsonResponse(w, map[string]any{
		"success": true,
		"stats": map[string]any{
			"success":         true,
			"active":          facts,
			"closed":          closed,
			"bot_facts":       botFacts,
			"conflicted":      conflicted,
			"superseded":      superseded,
			"expired":         expired,
			"episodes":        episodes,
			"chat_episodes":   chatEpisodes,
			"psyche_episodes": psycheEpisodes,
			"profiles":        profiles,
			"total":           facts + episodes,
		},
	})
}

func (s *Server) handleMemoryIngest(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		jsonError(w, 405, "Method not allowed")
		return
	}
	jsonError(w, 400, "记忆已改为自动抽取：手动写入请直接在对话里说，或把消息落库后由记忆流水线处理")
}

func (s *Server) handleMemoryDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method != "DELETE" {
		jsonError(w, 405, "Method not allowed")
		return
	}
	recID := r.URL.Query().Get("id")
	if recID == "" {
		jsonError(w, 400, "ID is required")
		return
	}
	db := storage.GetDB()
	if db == nil {
		jsonError(w, 503, "数据库未就绪")
		return
	}
	id, err := strconv.ParseInt(recID, 10, 64)
	if err != nil {
		jsonError(w, 400, "Invalid ID")
		return
	}

	now := time.Now().UnixMilli()
	res, err := db.Exec(`UPDATE mem_facts
		SET status='expired', valid_to=?, invalidated_at=?, close_reason='webui_delete'
		WHERE id=? AND status IN ('active','conflicted')`, now, now, id)
	if err != nil {
		jsonError(w, 500, "Delete failed: "+err.Error())
		return
	}
	if n, _ := res.RowsAffected(); n > 0 {
		_, _ = db.Exec(`INSERT INTO mem_fact_transitions
			(old_fact_id, new_fact_id, transition_type, reason, created_at)
			VALUES (?,?,?,?,?)`, id, nil, "webui_retract", "webui_delete", now)
	}

	jsonResponse(w, map[string]any{
		"success": true,
		"message": "这条事实已关闭，不再进入画像和召回",
	})
}

// handleMemoryFactUpdate 手工修正一条事实：改值、标为人工确认，并把同组其他活跃值降为待确认。
func (s *Server) handleMemoryFactUpdate(w http.ResponseWriter, r *http.Request) {
	if r.Method != "PUT" {
		jsonError(w, 405, "Method not allowed")
		return
	}
	var req struct {
		ID      int64  `json:"id"`
		Value   string `json:"value"`
		Section string `json:"section"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, 400, "Invalid request body: "+err.Error())
		return
	}
	value := strings.TrimSpace(req.Value)
	if req.ID <= 0 || value == "" {
		jsonError(w, 400, "id 和 value 不能为空")
		return
	}
	db := storage.GetDB()
	if db == nil {
		jsonError(w, 503, "数据库未就绪")
		return
	}

	var (
		personID, scopeID, key, cardinality, oldValue, note string
	)
	if err := db.QueryRow(`SELECT person_id, scope_id, fact_key, cardinality, value_text, value_note
		FROM mem_facts WHERE id=? AND status IN ('active','conflicted')`, req.ID).
		Scan(&personID, &scopeID, &key, &cardinality, &oldValue, &note); err != nil {
		jsonError(w, 404, "没有找到这条事实")
		return
	}
	if cardinality == "" {
		cardinality = memory.CardinalitySet
	}
	group := memory.FactConflictGroup(scopeID, key, cardinality, value)
	now := time.Now().UnixMilli()

	tx, err := db.Begin()
	if err != nil {
		jsonError(w, 500, err.Error())
		return
	}
	defer tx.Rollback()

	// 手工改过的值优先：同组其他活跃值降为待确认，不静默并存。
	if _, err := tx.Exec(`UPDATE mem_facts
		SET status='conflicted', valid_to=?, close_reason='conflicted'
		WHERE person_id=? AND scope_id=? AND conflict_group=? AND id<>? AND status='active'`,
		now, personID, scopeID, group, req.ID); err != nil {
		jsonError(w, 500, err.Error())
		return
	}
	var parsed factNoteJSON
	if strings.TrimSpace(note) != "" {
		_ = json.Unmarshal([]byte(note), &parsed)
	}
	if section := strings.TrimSpace(req.Section); section != "" {
		parsed.Section = section
	}
	encodedNote := note
	if b, err := json.Marshal(parsed); err == nil && (parsed.Section != "" || parsed.Stability != "" || parsed.Counterparty != "") {
		encodedNote = string(b)
	}
	if _, err := tx.Exec(`UPDATE mem_facts
		SET value_text=?, value_note=?, conflict_group=?, authority='manual',
		    status='active', valid_to=NULL, invalidated_at=NULL, close_reason='',
		    last_seen_ts=?, evidence_quote='', quote_start=-1, quote_end=-1
		WHERE id=?`, value, encodedNote, group, now, req.ID); err != nil {
		jsonError(w, 500, err.Error())
		return
	}
	_, _ = tx.Exec(`INSERT INTO mem_fact_transitions
		(old_fact_id, new_fact_id, transition_type, reason, created_at)
		VALUES (?,?,?,?,?)`, req.ID, req.ID, "manual_edit",
		truncateWebuiText(oldValue, 160), now)
	if err := tx.Commit(); err != nil {
		jsonError(w, 500, err.Error())
		return
	}
	jsonResponse(w, map[string]any{"success": true, "message": "已修正这条事实"})
}

func truncateWebuiText(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= n {
		return string(r)
	}
	return string(r[:n]) + "…"
}

func (s *Server) handleMemoryList(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" {
		jsonError(w, 405, "Method not allowed")
		return
	}
	db := storage.GetDB()
	if db == nil {
		jsonError(w, 503, "数据库未就绪")
		return
	}

	limit := 50
	if limitStr := r.URL.Query().Get("limit"); limitStr != "" {
		v, err := strconv.Atoi(limitStr)
		if err != nil || v <= 0 {
			jsonError(w, 400, "Invalid limit parameter")
			return
		}
		limit = v
	}
	offset := 0
	if offStr := r.URL.Query().Get("offset"); offStr != "" {
		if v, err := strconv.Atoi(offStr); err == nil && v > 0 {
			offset = v
		}
	}

	// status: live(默认活跃) / conflicted(待确认) / closed(已取代或过期) / all / bot。
	status := strings.TrimSpace(r.URL.Query().Get("status"))
	where := []string{"status = 'active'"}
	switch status {
	case "conflicted":
		where = []string{"status = 'conflicted'"}
	case "closed":
		where = []string{"status IN ('superseded','expired')"}
	case "all":
		where = []string{"1=1"}
	case "bot":
		where = append(where, "subject_role = 'bot'")
	}
	args := make([]any, 0, 8)

	if q := strings.TrimSpace(r.URL.Query().Get("q")); q != "" {
		where = append(where, "(value_text LIKE ? OR fact_key LIKE ?)")
		args = append(args, "%"+q+"%", "%"+q+"%")
	}
	if gid := strings.TrimSpace(r.URL.Query().Get("group_id")); gid != "" {
		scopeID := gid
		if !strings.HasPrefix(scopeID, "group:") && !strings.HasPrefix(scopeID, "private:") {
			scopeID = "group:" + scopeID
		}
		where = append(where, "scope_id = ?")
		args = append(args, scopeID)
	}
	if fromMS, toMS := parseMemoryDateRange(r.URL.Query().Get("from"), r.URL.Query().Get("to")); fromMS > 0 || toMS > 0 {
		if fromMS > 0 {
			where = append(where, "last_seen_ts >= ?")
			args = append(args, fromMS)
		}
		if toMS > 0 {
			where = append(where, "last_seen_ts <= ?")
			args = append(args, toMS)
		}
	}
	switch strings.TrimSpace(r.URL.Query().Get("source")) {
	case "group":
		where = append(where, "scope_id LIKE 'group:%'")
	case "private":
		where = append(where, "scope_id LIKE 'private:%'", "scope_id NOT LIKE 'private:local_%'")
	case "local":
		where = append(where, "scope_id LIKE 'private:local_%'")
	case "bot":
		where = append(where, "subject_role = 'bot'")
	}
	whereSQL := strings.Join(where, " AND ")
	order := "last_seen_ts DESC"
	switch strings.TrimSpace(r.URL.Query().Get("sort")) {
	case "oldest":
		order = "last_seen_ts ASC"
	case "confidence":
		order = "confidence DESC, last_seen_ts DESC"
	}

	rows, err := db.Query(`SELECT id, person_id, scope_id, fact_key, value_text, confidence,
		first_seen_ts, last_seen_ts, value_note, subject_role, status, cardinality FROM mem_facts
		WHERE `+whereSQL+` ORDER BY `+order+` LIMIT ? OFFSET ?`, append(args, limit, offset)...)
	if err != nil {
		jsonError(w, 500, "Failed to list memories: "+err.Error())
		return
	}
	defer rows.Close()
	results := scanFactItems(rows)

	var total int
	_ = db.QueryRow(`SELECT COUNT(*) FROM mem_facts WHERE `+whereSQL, args...).Scan(&total)

	jsonResponse(w, map[string]any{
		"success": true,
		"data":    results,
		"total":   total,
	})
}

// TowerEpisodeItem 经历的对外 JSON（不含向量）。
type TowerEpisodeItem struct {
	ID         string   `json:"id"`
	GroupID    string   `json:"group_id"`
	Kind       string   `json:"kind"`
	Summary    string   `json:"summary"`
	Topic      string   `json:"topic"`
	EventTime  string   `json:"event_time"`
	Strength   float64  `json:"strength"`
	Importance float64  `json:"importance"`
	Users      []string `json:"users,omitempty"`
	Ref        string   `json:"ref,omitempty"`
}

// handleMemoryEpisodes 列出经历（mem_episodes），供前端"经历"视图展示。
func (s *Server) handleMemoryEpisodes(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" {
		jsonError(w, 405, "Method not allowed")
		return
	}
	db := storage.GetDB()
	if db == nil {
		jsonError(w, 503, "数据库未就绪")
		return
	}
	limit := 100
	if ls := r.URL.Query().Get("limit"); ls != "" {
		if v, err := strconv.Atoi(ls); err == nil && v > 0 {
			limit = v
		}
	}
	offset := 0
	if offStr := r.URL.Query().Get("offset"); offStr != "" {
		if v, err := strconv.Atoi(offStr); err == nil && v > 0 {
			offset = v
		}
	}

	kind := strings.TrimSpace(r.URL.Query().Get("kind"))
	if kind != "" && kind != "chat" && kind != "psyche" {
		jsonError(w, 400, "Invalid kind parameter")
		return
	}
	scopeID := strings.TrimSpace(r.URL.Query().Get("scope_id"))
	if scopeID == "" {
		if gid := strings.TrimSpace(r.URL.Query().Get("group_id")); gid != "" {
			if strings.HasPrefix(gid, "group:") || strings.HasPrefix(gid, "private:") {
				scopeID = gid
			} else {
				scopeID = "group:" + gid
			}
		}
	}
	where := []string{"1=1"}
	args := make([]any, 0, 2)
	if kind != "" {
		where = append(where, "kind=?")
		args = append(args, kind)
	}
	if scopeID != "" {
		where = append(where, "scope_id=?")
		args = append(args, scopeID)
	}
	if q := strings.TrimSpace(r.URL.Query().Get("q")); q != "" {
		where = append(where, "(summary LIKE ? OR topic LIKE ?)")
		args = append(args, "%"+q+"%", "%"+q+"%")
	}
	if fromMS, toMS := parseMemoryDateRange(r.URL.Query().Get("from"), r.URL.Query().Get("to")); fromMS > 0 || toMS > 0 {
		if fromMS > 0 {
			where = append(where, "event_ts >= ?")
			args = append(args, fromMS)
		}
		if toMS > 0 {
			where = append(where, "event_ts <= ?")
			args = append(args, toMS)
		}
	}
	whereSQL := strings.Join(where, " AND ")
	order := "event_ts DESC"
	switch strings.TrimSpace(r.URL.Query().Get("sort")) {
	case "oldest":
		order = "event_ts ASC"
	}

	rows, err := db.Query(`SELECT id, scope_id, topic, summary, event_ts, strength, importance, title_src, kind
		FROM mem_episodes WHERE `+whereSQL+` ORDER BY `+order+` LIMIT ? OFFSET ?`,
		append(args, limit, offset)...)
	if err != nil {
		jsonError(w, 500, "Failed to list episodes: "+err.Error())
		return
	}
	defer rows.Close()

	out := make([]TowerEpisodeItem, 0, limit)
	for rows.Next() {
		var (
			id         int64
			scopeID    string
			topic      string
			summary    string
			eventTS    int64
			strength   float64
			importance float64
			titleSrc   string
			kind       string
		)
		if err := rows.Scan(&id, &scopeID, &topic, &summary, &eventTS, &strength, &importance, &titleSrc, &kind); err != nil {
			continue
		}
		out = append(out, TowerEpisodeItem{
			ID:         strconv.FormatInt(id, 10),
			GroupID:    strings.TrimPrefix(scopeID, "group:"),
			Kind:       kind,
			Summary:    summary,
			Topic:      topic,
			EventTime:  time.UnixMilli(eventTS).Format("2006-01-02 15:04:05"),
			Strength:   strength,
			Importance: importance,
			Ref:        titleSrc,
		})
	}

	var epTotal int
	_ = db.QueryRow(`SELECT COUNT(*) FROM mem_episodes WHERE `+whereSQL, args...).Scan(&epTotal)

	jsonResponse(w, map[string]any{
		"success": true,
		"data":    out,
		"total":   epTotal,
	})
}
