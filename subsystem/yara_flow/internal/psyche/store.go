package psyche

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"
)

// Store 心灵状态与活动日志的 SQLite 读写。
type Store struct {
	db  *sql.DB
	mu  sync.RWMutex
	cur State
}

// NewStore 加载状态；数据库里没有记录时按 defaultEnabled 初始化一行。
func NewStore(db *sql.DB, defaultEnabled, defaultAutoWatch bool) (*Store, error) {
	s := &Store{db: db}
	if err := s.init(defaultEnabled); err != nil {
		return nil, err
	}
	if err := s.Reload(); err != nil {
		return nil, err
	}
	// 上次进程在办公任务中途退出：任务会被 RecoverTasks 标成 interrupted，
	// 这里残留的"正在做 file"也要清掉，否则会一直显示在弄那件事。
	if s.cur.ActivityKind == "file" {
		_ = s.ClearStaleActivity("file")
	}
	// 首次建行时把 last_tick 对齐到现在，避免上来就补算很久；同时应用配置里的 auto_watch 默认值。
	if s.cur.LastTick == 0 {
		c := s.cur
		_ = s.SaveDrives(c.Energy, c.Boredom, c.Curiosity, c.Social, c.Expression, nowUnix(), false, 0)
		_ = s.SetAutoWatch(defaultAutoWatch)
	}
	return s, nil
}

func (s *Store) init(defaultEnabled bool) error {
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM psyche_state WHERE id=1`).Scan(&n); err != nil {
		return fmt.Errorf("读取心灵状态失败: %w", err)
	}
	if n > 0 {
		return nil
	}
	enabled := 0
	if defaultEnabled {
		enabled = 1
	}
	_, err := s.db.Exec(
		`INSERT INTO psyche_state (id, enabled, updated_at) VALUES (1, ?, ?)`,
		enabled, nowUnix(),
	)
	return err
}

// Reload 从数据库重新读一次状态。
func (s *Store) Reload() error {
	row := s.db.QueryRow(`
		SELECT enabled,
		       activity_kind, activity_title, activity_started_at, activity_until, activity_note,
		       recent_kind, recent_title, recent_summary, recent_note, recent_at,
		       d_energy, d_boredom, d_curiosity, d_social, d_expression,
		       last_tick, last_think_at, sleeping, auto_watch, next_autowatch_at,
		       last_error, updated_at
		FROM psyche_state WHERE id=1`)

	var st State
	var enabled, sleeping, autoWatch int
	if err := row.Scan(
		&enabled,
		&st.ActivityKind, &st.ActivityTitle, &st.ActivityStartedAt, &st.ActivityUntil, &st.ActivityNote,
		&st.RecentKind, &st.RecentTitle, &st.RecentSummary, &st.RecentNote, &st.RecentAt,
		&st.Energy, &st.Boredom, &st.Curiosity, &st.Social, &st.Expression,
		&st.LastTick, &st.LastThinkAt, &sleeping, &autoWatch, &st.NextAutoWatchAt,
		&st.LastError, &st.UpdatedAt,
	); err != nil {
		return fmt.Errorf("读取心灵状态失败: %w", err)
	}
	st.Enabled = enabled != 0
	st.Sleeping = sleeping != 0
	st.AutoWatch = autoWatch != 0

	s.mu.Lock()
	s.cur = st
	s.mu.Unlock()
	return nil
}

// Current 返回内存中的状态快照。
func (s *Store) Current() State {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cur
}

// SetEnabled 切换运行时开关。
func (s *Store) SetEnabled(enabled bool) error {
	v := 0
	if enabled {
		v = 1
	}
	_, err := s.db.Exec(`UPDATE psyche_state SET enabled=?, updated_at=? WHERE id=1`, v, nowUnix())
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.cur.Enabled = enabled
	s.cur.UpdatedAt = nowUnix()
	s.mu.Unlock()
	return nil
}

// SetAutoWatch 切换"是否允许自己找视频看"。
func (s *Store) SetAutoWatch(enabled bool) error {
	v := 0
	if enabled {
		v = 1
	}
	_, err := s.db.Exec(`UPDATE psyche_state SET auto_watch=?, updated_at=? WHERE id=1`, v, nowUnix())
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.cur.AutoWatch = enabled
	s.cur.UpdatedAt = nowUnix()
	s.mu.Unlock()
	return nil
}

// SaveDrives 保存驱力快照与心跳时间。
func (s *Store) SaveDrives(energy, boredom, curiosity, social, expression float64, lastTick int64, sleeping bool, nextAuto int64) error {
	sv := 0
	if sleeping {
		sv = 1
	}
	now := nowUnix()
	_, err := s.db.Exec(`
		UPDATE psyche_state
		SET d_energy=?, d_boredom=?, d_curiosity=?, d_social=?, d_expression=?,
		    last_tick=?, sleeping=?, next_autowatch_at=?, updated_at=?
		WHERE id=1`,
		energy, boredom, curiosity, social, expression, lastTick, sv, nextAuto, now)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.cur.Energy = energy
	s.cur.Boredom = boredom
	s.cur.Curiosity = curiosity
	s.cur.Social = social
	s.cur.Expression = expression
	s.cur.LastTick = lastTick
	s.cur.Sleeping = sleeping
	s.cur.NextAutoWatchAt = nextAuto
	s.cur.UpdatedAt = now
	s.mu.Unlock()
	return nil
}

// UpdateDrivesCache 只更新内存中的驱力快照，不写数据库。
// 心跳每 10 秒走一次这里，约每 60 秒才真正落盘一次。
func (s *Store) UpdateDrivesCache(energy, boredom, curiosity, social, expression float64, lastTick int64, sleeping bool) {
	s.mu.Lock()
	s.cur.Energy = energy
	s.cur.Boredom = boredom
	s.cur.Curiosity = curiosity
	s.cur.Social = social
	s.cur.Expression = expression
	s.cur.LastTick = lastTick
	s.cur.Sleeping = sleeping
	s.mu.Unlock()
}

// BeginActivity 标记当前活动开始。
func (s *Store) BeginActivity(kind, title string, until int64) error {
	now := nowUnix()
	_, err := s.db.Exec(`
		UPDATE psyche_state
		SET activity_kind=?, activity_title=?, activity_started_at=?, activity_until=?,
		    activity_note='', last_error='', updated_at=?
		WHERE id=1`, kind, title, now, until, now)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.cur.ActivityKind = kind
	s.cur.ActivityTitle = title
	s.cur.ActivityStartedAt = now
	s.cur.ActivityUntil = until
	s.cur.ActivityNote = ""
	s.cur.LastError = ""
	s.cur.UpdatedAt = now
	s.mu.Unlock()
	return nil
}

// SetActivityNote 更新当前活动的一句感受。
func (s *Store) SetActivityNote(note string) error {
	now := nowUnix()
	_, err := s.db.Exec(`UPDATE psyche_state SET activity_note=?, updated_at=? WHERE id=1`, note, now)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.cur.ActivityNote = note
	s.cur.UpdatedAt = now
	s.mu.Unlock()
	return nil
}

// FinishActivity 结束当前活动，并写入"最近一次"。
func (s *Store) FinishActivity(kind, title, summary, note string) error {
	now := nowUnix()
	_, err := s.db.Exec(`
		UPDATE psyche_state
		SET activity_kind='', activity_title='', activity_started_at=0, activity_until=0, activity_note='',
		    recent_kind=?, recent_title=?, recent_summary=?, recent_note=?, recent_at=?,
		    last_error='', updated_at=?
		WHERE id=1`, kind, title, summary, note, now, now)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.cur.ActivityKind = ""
	s.cur.ActivityTitle = ""
	s.cur.ActivityStartedAt = 0
	s.cur.ActivityUntil = 0
	s.cur.ActivityNote = ""
	s.cur.RecentKind = kind
	s.cur.RecentTitle = title
	s.cur.RecentSummary = summary
	s.cur.RecentNote = note
	s.cur.RecentAt = now
	s.cur.LastError = ""
	s.cur.UpdatedAt = now
	s.mu.Unlock()
	return nil
}

// SetRecent 只更新"刚刚做过什么"，不动正在进行的活动。
// 办公任务在后台完成时用它：不能把同时在进行的生活活动清掉。
func (s *Store) SetRecent(kind, title, summary, note string) error {
	now := nowUnix()
	_, err := s.db.Exec(`
		UPDATE psyche_state
		SET recent_kind=?, recent_title=?, recent_summary=?, recent_note=?, recent_at=?,
		    updated_at=?
		WHERE id=1`, kind, title, summary, note, now, now)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.cur.RecentKind = kind
	s.cur.RecentTitle = title
	s.cur.RecentSummary = summary
	s.cur.RecentNote = note
	s.cur.RecentAt = now
	s.cur.UpdatedAt = now
	s.mu.Unlock()
	return nil
}

// ClearStaleActivity 清掉指定类型的残留活动（只动 activity 字段，不写错误）。
func (s *Store) ClearStaleActivity(kind string) error {
	now := nowUnix()
	_, err := s.db.Exec(`
		UPDATE psyche_state
		SET activity_kind='', activity_title='', activity_started_at=0, activity_until=0,
		    activity_note='', updated_at=?
		WHERE id=1 AND activity_kind=?`, now, kind)
	if err != nil {
		return err
	}
	s.mu.Lock()
	if s.cur.ActivityKind == kind {
		s.cur.ActivityKind = ""
		s.cur.ActivityTitle = ""
		s.cur.ActivityStartedAt = 0
		s.cur.ActivityUntil = 0
		s.cur.ActivityNote = ""
		s.cur.UpdatedAt = now
	}
	s.mu.Unlock()
	return nil
}

// FinishTaskActivity 办公任务收尾：只有"当前活动仍然是这个任务"时才清空，
// 避免任务期间后来开始的活动被一起清掉；否则只写"刚刚做过什么"。
func (s *Store) FinishTaskActivity(kind, title, summary, note string) error {
	now := nowUnix()
	res, err := s.db.Exec(`
		UPDATE psyche_state
		SET activity_kind='', activity_title='', activity_started_at=0, activity_until=0, activity_note='',
		    recent_kind=?, recent_title=?, recent_summary=?, recent_note=?, recent_at=?,
		    last_error='', updated_at=?
		WHERE id=1 AND activity_kind=? AND activity_title=?`,
		kind, title, summary, note, now, now, kind, title)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		s.mu.Lock()
		s.cur.ActivityKind = ""
		s.cur.ActivityTitle = ""
		s.cur.ActivityStartedAt = 0
		s.cur.ActivityUntil = 0
		s.cur.ActivityNote = ""
		s.cur.RecentKind = kind
		s.cur.RecentTitle = title
		s.cur.RecentSummary = summary
		s.cur.RecentNote = note
		s.cur.RecentAt = now
		s.cur.LastError = ""
		s.cur.UpdatedAt = now
		s.mu.Unlock()
		return nil
	}
	return s.SetRecent(kind, title, summary, note)
}

// FailActivity 结束当前活动并记录错误。
func (s *Store) FailActivity(errMsg string) error {
	now := nowUnix()
	_, err := s.db.Exec(`
		UPDATE psyche_state
		SET activity_kind='', activity_title='', activity_started_at=0, activity_until=0, activity_note='',
		    last_error=?, updated_at=?
		WHERE id=1`, errMsg, now)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.cur.ActivityKind = ""
	s.cur.ActivityTitle = ""
	s.cur.ActivityStartedAt = 0
	s.cur.ActivityUntil = 0
	s.cur.ActivityNote = ""
	s.cur.LastError = errMsg
	s.cur.UpdatedAt = now
	s.mu.Unlock()
	return nil
}

// InsertAct 写入一条活动日志，返回 id。
func (s *Store) InsertAct(a Act) (int64, error) {
	if a.TS == 0 {
		a.TS = nowUnix()
	}
	ok := 0
	if a.OK {
		ok = 1
	}
	res, err := s.db.Exec(`
		INSERT INTO psyche_acts (ts, activity, target, title, result, note, ok, tokens, duration_ms, error)
		VALUES (?,?,?,?,?,?,?,?,?,?)`,
		a.TS, a.Activity, a.Target, a.Title, a.Result, a.Note, ok, a.Tokens, a.DurationMS, a.Error)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// Acts 返回最近的活动日志（按时间倒序）。
func (s *Store) Acts(limit int) ([]Act, error) {
	if limit <= 0 || limit > 200 {
		limit = 20
	}
	rows, err := s.db.Query(`
		SELECT id, ts, activity, target, title, result, note, ok, tokens, duration_ms, error
		FROM psyche_acts WHERE activity <> ? ORDER BY ts DESC, id DESC LIMIT ?`, usageActivity, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]Act, 0, limit)
	for rows.Next() {
		var a Act
		var ok int
		if err := rows.Scan(&a.ID, &a.TS, &a.Activity, &a.Target, &a.Title, &a.Result,
			&a.Note, &ok, &a.Tokens, &a.DurationMS, &a.Error); err != nil {
			return nil, err
		}
		a.OK = ok != 0
		out = append(out, a)
	}
	return out, rows.Err()
}

// ActsPage 按 id 游标往前翻活动记录：beforeID=0 取第一页，返回列表和是否还有更早的。
func (s *Store) ActsPage(limit int, beforeID int64) ([]Act, bool, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	q := `SELECT id, ts, activity, target, title, result, note, ok, tokens, duration_ms, error
		FROM psyche_acts WHERE activity <> ?`
	args := []any{usageActivity}
	if beforeID > 0 {
		q += ` AND id < ?`
		args = append(args, beforeID)
	}
	q += ` ORDER BY ts DESC, id DESC LIMIT ?`
	args = append(args, limit+1)

	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()

	out := make([]Act, 0, limit+1)
	for rows.Next() {
		var a Act
		var ok int
		if err := rows.Scan(&a.ID, &a.TS, &a.Activity, &a.Target, &a.Title, &a.Result,
			&a.Note, &ok, &a.Tokens, &a.DurationMS, &a.Error); err != nil {
			return nil, false, err
		}
		a.OK = ok != 0
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	hasMore := len(out) > limit
	if hasMore {
		out = out[:limit]
	}
	return out, hasMore, nil
}

// RecentDetails 把最近的活动日志解析成统一的"可记忆细节"。
// 所有生活活动（B 站、以后网页/搜索/文件）都走这一个出口，聊天侧不关心具体活动类型。
func (s *Store) RecentDetails(limit int) ([]LifeDetail, error) {
	acts, err := s.Acts(limit)
	if err != nil {
		return nil, err
	}
	out := make([]LifeDetail, 0, len(acts))
	for _, a := range acts {
		d := parseActDetail(a)
		if d.Title == "" && d.Summary == "" {
			continue
		}
		out = append(out, d)
	}
	return out, nil
}

// parseActDetail 兼容两种 result 结构：
//   - B 站：{"video":{"title","url"},"summary":{"summary","feeling","key_points"}}
//   - 通用：{"title","url","summary","key_points","feeling"}
func parseActDetail(a Act) LifeDetail {
	d := LifeDetail{
		ID:       a.ID,
		TS:       a.TS,
		Activity: a.Activity,
		Title:    a.Title,
		Feeling:  a.Note,
		OK:       a.OK,
	}
	if strings.TrimSpace(a.Result) == "" {
		return d
	}

	var nested struct {
		Video struct {
			Title string `json:"title"`
			URL   string `json:"url"`
		} `json:"video"`
		Summary struct {
			Summary   string   `json:"summary"`
			Feeling   string   `json:"feeling"`
			KeyPoints []string `json:"key_points"`
		} `json:"summary"`
	}
	var flat struct {
		Title     string   `json:"title"`
		URL       string   `json:"url"`
		Summary   string   `json:"summary"`
		KeyPoints []string `json:"key_points"`
		Feeling   string   `json:"feeling"`
		NotePath  string   `json:"note_path"`
	}
	_ = json.Unmarshal([]byte(a.Result), &nested)
	_ = json.Unmarshal([]byte(a.Result), &flat)

	if nested.Video.Title != "" || nested.Summary.Summary != "" {
		d.Title = firstNonEmpty(d.Title, nested.Video.Title)
		d.URL = nested.Video.URL
		d.Summary = cleanText(nested.Summary.Summary, 600)
		d.KeyPoints = nested.Summary.KeyPoints
		d.Feeling = firstNonEmpty(d.Feeling, nested.Summary.Feeling)
	} else {
		d.Title = firstNonEmpty(d.Title, flat.Title)
		d.URL = flat.URL
		d.Summary = cleanText(flat.Summary, 600)
		d.KeyPoints = flat.KeyPoints
		d.Feeling = firstNonEmpty(d.Feeling, flat.Feeling)
	}
	d.NotePath = strings.TrimSpace(flat.NotePath)
	if len(d.KeyPoints) > 5 {
		d.KeyPoints = d.KeyPoints[:5]
	}
	return d
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// CountActs 统计某类活动在 since 之后的次数；target 非空时只看该会话。
func (s *Store) CountActs(activity, target string, since int64) (int, error) {
	q := `SELECT COUNT(*) FROM psyche_acts WHERE activity=? AND ts>=?`
	args := []any{activity, since}
	if target != "" {
		q += ` AND target=?`
		args = append(args, target)
	}
	var n int
	err := s.db.QueryRow(q, args...).Scan(&n)
	return n, err
}

// usageActivity 是纯 token 记账用的伪活动名：它只参与预算统计，不出现在活动日志里。
const usageActivity = "llm"

// RecordUsage 记录一次心灵侧模型调用的 token 消耗。
// 复用 psyche_acts 记账，"今日用量"和活动日志里的 tokens 是同一份数据，重启也不会丢。
func (s *Store) RecordUsage(kind string, tokens int) error {
	if tokens <= 0 {
		return nil
	}
	_, err := s.db.Exec(`
		INSERT INTO psyche_acts (ts, activity, target, title, result, note, ok, tokens, duration_ms, error)
		VALUES (?,?,?,?,?,?,?,?,?,?)`,
		nowUnix(), usageActivity, kind, "", "", "", 1, tokens, 0, "")
	return err
}

// TokensSince 统计 since 之后心灵侧模型调用消耗的 token 总量。
func (s *Store) TokensSince(since int64) (int, error) {
	var n int
	err := s.db.QueryRow(
		`SELECT COALESCE(SUM(tokens),0) FROM psyche_acts WHERE ts>=?`, since).Scan(&n)
	return n, err
}

// FailureStreak 从最近一次活动往前数连续失败次数，并返回最后一次失败的时间。
// 中间出现一次成功就停止，所以成功会自动清零。
func (s *Store) FailureStreak(activity string, limit int) (int, int64, error) {
	if limit <= 0 || limit > 50 {
		limit = 10
	}
	rows, err := s.db.Query(`
		SELECT ts, ok FROM psyche_acts
		WHERE activity=? ORDER BY ts DESC, id DESC LIMIT ?`, activity, limit)
	if err != nil {
		return 0, 0, err
	}
	defer rows.Close()

	streak := 0
	var lastFailAt int64
	for rows.Next() {
		var ts int64
		var ok int
		if err := rows.Scan(&ts, &ok); err != nil {
			return streak, lastFailAt, err
		}
		if ok != 0 {
			break
		}
		streak++
		if lastFailAt == 0 {
			lastFailAt = ts
		}
	}
	return streak, lastFailAt, rows.Err()
}

// WatchedRecently 判断某个 BVID 在 since 之后是否已经成功看过。
// 失败记录不算，避免一次网络错误把视频也挡 6 小时。
func (s *Store) WatchedRecently(bvid string, since int64) (bool, error) {
	var n int
	err := s.db.QueryRow(
		`SELECT COUNT(*) FROM psyche_acts WHERE activity='bilibili' AND target=? AND ok=1 AND ts>=?`,
		bvid, since).Scan(&n)
	return n > 0, err
}

// LastActAt 取某类活动最近一次的时间；没有则 0。
func (s *Store) LastActAt(activity, target string) (int64, error) {
	q := `SELECT COALESCE(MAX(ts),0) FROM psyche_acts WHERE activity=?`
	args := []any{activity}
	if target != "" {
		q += ` AND target=?`
		args = append(args, target)
	}
	var ts int64
	err := s.db.QueryRow(q, args...).Scan(&ts)
	return ts, err
}

// LastActForTarget 最近一次成功的某类活动记录，用来补"这个视频我上次看的是什么"。
func (s *Store) LastActForTarget(activity, target string) (*Act, error) {
	if strings.TrimSpace(target) == "" {
		return nil, nil
	}
	var a Act
	err := s.db.QueryRow(`SELECT id, ts, activity, target, title, result, note, ok, tokens, duration_ms, error
		FROM psyche_acts WHERE activity=? AND target=? AND ok=1
		ORDER BY ts DESC, id DESC LIMIT 1`, activity, target).
		Scan(&a.ID, &a.TS, &a.Activity, &a.Target, &a.Title, &a.Result, &a.Note,
			&a.OK, &a.Tokens, &a.DurationMS, &a.Error)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	return &a, nil
}

// AddStimulus 入队一条待看；同一 ref_id 7 天内只入队一次。
func (s *Store) AddStimulus(st Stimulus) (bool, error) {
	if st.RefID == "" {
		return false, nil
	}
	if st.CreatedAt == 0 {
		st.CreatedAt = nowUnix()
	}
	if st.Kind == "" {
		st.Kind = "bilibili_link"
	}
	if st.Status == "" {
		st.Status = "pending"
	}
	if st.Interest <= 0 {
		st.Interest = 0.5
	}
	if st.Source == "" {
		st.Source = "group"
	}

	// 队列上限：全局 20、单群 5，防止搬运群一下刷满。
	// 用户明确让她记的内容不受上限约束。
	if st.Source != "user" {
		var pending int
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM psyche_stimuli WHERE status='pending'`).Scan(&pending); err != nil {
			return false, err
		}
		if pending >= maxPendingStimuli {
			// 满了就淘汰一条兴趣最低的旧待看；新条目不比它更值得看就直接放弃。
			if !s.evictLowestPending(st.Interest, "") {
				return false, nil
			}
		}
		if st.GroupID != "" {
			var groupPending int
			if err := s.db.QueryRow(
				`SELECT COUNT(*) FROM psyche_stimuli WHERE status='pending' AND group_id=?`,
				st.GroupID,
			).Scan(&groupPending); err != nil {
				return false, err
			}
			if groupPending >= maxPendingStimuliPerGrp {
				if !s.evictLowestPending(st.Interest, st.GroupID) {
					return false, nil
				}
			}
		}
	}

	since := time.Now().Add(-7 * 24 * time.Hour).Unix()
	var n int
	if err := s.db.QueryRow(
		`SELECT COUNT(*) FROM psyche_stimuli WHERE ref_id=? AND created_at>=?`,
		st.RefID, since,
	).Scan(&n); err != nil {
		return false, err
	}
	if n > 0 {
		return false, nil
	}

	_, err := s.db.Exec(`
		INSERT INTO psyche_stimuli
		(kind, ref_id, url, context, group_id, person_id, sender_name, interest, status, source, created_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
		st.Kind, st.RefID, st.URL, st.Context, st.GroupID, st.PersonID, st.SenderName,
		st.Interest, st.Status, st.Source, st.CreatedAt)
	if err != nil {
		return false, err
	}
	return true, nil
}

// ExpireStimuli 把超过 days 天没动的待看标记为 expired，避免列表无限变长。
func (s *Store) ExpireStimuli(days int) (int64, error) {
	if days <= 0 {
		days = 7
	}
	cutoff := nowUnix() - int64(days)*86400
	res, err := s.db.Exec(
		`UPDATE psyche_stimuli SET status='expired' WHERE status='pending' AND created_at < ?`, cutoff)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// evictLowestPending 队列满时淘汰兴趣最低、最老的一条；新条目兴趣不高于它就放弃。
func (s *Store) evictLowestPending(newInterest float64, groupID string) bool {
	q := `SELECT id, interest FROM psyche_stimuli WHERE status='pending'`
	args := []any{}
	if groupID != "" {
		q += ` AND group_id=?`
		args = append(args, groupID)
	}
	q += ` ORDER BY interest ASC, created_at ASC LIMIT 1`
	var id int64
	var interest float64
	if err := s.db.QueryRow(q, args...).Scan(&id, &interest); err != nil {
		return false
	}
	if newInterest <= interest {
		return false
	}
	if _, err := s.db.Exec(`UPDATE psyche_stimuli SET status='expired' WHERE id=?`, id); err != nil {
		return false
	}
	return true
}

// Stimuli 返回待看/已看队列（待看按兴趣从高到低）。
func (s *Store) Stimuli(status string, limit int) ([]Stimulus, error) {
	if status == "" {
		status = "pending"
	}
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	rows, err := s.db.Query(`
		SELECT id, kind, ref_id, url, context, group_id, person_id, sender_name,
		       interest, status, source, created_at, opened_at
		FROM psyche_stimuli WHERE status=? ORDER BY interest DESC, created_at DESC, id DESC LIMIT ?`,
		status, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]Stimulus, 0, limit)
	for rows.Next() {
		var st Stimulus
		if err := rows.Scan(&st.ID, &st.Kind, &st.RefID, &st.URL, &st.Context, &st.GroupID,
			&st.PersonID, &st.SenderName, &st.Interest, &st.Status, &st.Source, &st.CreatedAt, &st.OpenedAt); err != nil {
			return nil, err
		}
		out = append(out, st)
	}
	return out, rows.Err()
}

// StimulusByID 取一条待看。
func (s *Store) StimulusByID(id int64) (*Stimulus, error) {
	var st Stimulus
	err := s.db.QueryRow(`
		SELECT id, kind, ref_id, url, context, group_id, person_id, sender_name,
		       interest, status, source, created_at, opened_at
		FROM psyche_stimuli WHERE id=?`, id).
		Scan(&st.ID, &st.Kind, &st.RefID, &st.URL, &st.Context, &st.GroupID,
			&st.PersonID, &st.SenderName, &st.Interest, &st.Status, &st.Source, &st.CreatedAt, &st.OpenedAt)
	if err != nil {
		return nil, err
	}
	return &st, nil
}

// SetStimulusStatus 更新待看状态（opened / ignored / pending）。
func (s *Store) SetStimulusStatus(id int64, status string) error {
	var openedAt int64
	if status == "opened" {
		openedAt = nowUnix()
	}
	_, err := s.db.Exec(
		`UPDATE psyche_stimuli SET status=?, opened_at=? WHERE id=?`,
		status, openedAt, id)
	return err
}

// AddThought 写入一条念头（模板生成，零 LLM）。
func (s *Store) AddThought(kind, content string, importance float64) error {
	return s.addThought(kind, content, importance, "template")
}

// AddThinkThought 写入一条模型想出来的念头。
func (s *Store) AddThinkThought(kind, content string, importance float64) error {
	return s.addThought(kind, content, importance, "think")
}

func (s *Store) addThought(kind, content string, importance float64, source string) error {
	if content == "" {
		return nil
	}
	if kind == "" {
		kind = "thought"
	}
	if importance <= 0 {
		importance = 0.5
	}
	_, err := s.db.Exec(`
		INSERT INTO psyche_thoughts (ts, kind, content, importance, source)
		VALUES (?,?,?,?,?)`,
		nowUnix(), kind, content, importance, source)
	return err
}

// ResetAutoTimers 在进程启动时把自主计时对齐到现在：
// 停机期间攒下的“该想一想了”和“该自己安排了”不带进新进程，避免刚启动就跑一轮。
func (s *Store) ResetAutoTimers(now, nextAuto int64) error {
	_, err := s.db.Exec(
		`UPDATE psyche_state SET last_think_at=?, next_autowatch_at=?, updated_at=? WHERE id=1`,
		now, nextAuto, now,
	)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.cur.LastThinkAt = now
	s.cur.NextAutoWatchAt = nextAuto
	s.mu.Unlock()
	return nil
}

// SaveLastThink 记录本次思考完成的时间。
func (s *Store) SaveLastThink(ts int64) error {
	_, err := s.db.Exec(`UPDATE psyche_state SET last_think_at=?, updated_at=? WHERE id=1`, ts, nowUnix())
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.cur.LastThinkAt = ts
	s.mu.Unlock()
	return nil
}

// InsertDiary 写入/更新当天日记（同一天只保留一篇）。
func (s *Store) InsertDiary(d Diary) (int64, error) {
	if d.Day == "" {
		d.Day = time.Now().Format("2006-01-02")
	}
	if d.CreatedAt == 0 {
		d.CreatedAt = nowUnix()
	}
	_, err := s.db.Exec(`
		INSERT INTO psyche_diaries (day, content, mood_summary, thought_count, created_at)
		VALUES (?,?,?,?,?)
		ON CONFLICT(day) DO UPDATE SET
			content=excluded.content,
			mood_summary=excluded.mood_summary,
			thought_count=excluded.thought_count,
			created_at=excluded.created_at`,
		d.Day, d.Content, d.MoodSummary, d.ThoughtCount, d.CreatedAt)
	if err != nil {
		return 0, err
	}
	var id int64
	if err := s.db.QueryRow(`SELECT id FROM psyche_diaries WHERE day=?`, d.Day).Scan(&id); err != nil {
		return 0, err
	}
	return id, nil
}

// Diaries 返回最近的日记（按时间倒序）。
func (s *Store) Diaries(limit int) ([]Diary, error) {
	if limit <= 0 || limit > 100 {
		limit = 10
	}
	rows, err := s.db.Query(`
		SELECT id, day, content, mood_summary, thought_count, created_at
		FROM psyche_diaries ORDER BY created_at DESC, id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]Diary, 0, limit)
	for rows.Next() {
		var d Diary
		if err := rows.Scan(&d.ID, &d.Day, &d.Content, &d.MoodSummary, &d.ThoughtCount, &d.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// Self 读取自我卡。
func (s *Store) Self() (SelfCard, error) {
	var tastes, doing, caring, narrative string
	var updated int64
	err := s.db.QueryRow(
		`SELECT tastes, doing, caring, narrative, updated_at FROM psyche_self WHERE id=1`,
	).Scan(&tastes, &doing, &caring, &narrative, &updated)
	if err != nil {
		return SelfCard{}, err
	}
	var sc SelfCard
	_ = json.Unmarshal([]byte(tastes), &sc.Tastes)
	_ = json.Unmarshal([]byte(doing), &sc.Doing)
	_ = json.Unmarshal([]byte(caring), &sc.Caring)
	sc.Narrative = narrative
	sc.UpdatedAt = updated
	return sc, nil
}

// SaveSelf 写入自我卡。
func (s *Store) SaveSelf(sc SelfCard) error {
	tastes, _ := json.Marshal(sc.Tastes)
	doing, _ := json.Marshal(sc.Doing)
	caring, _ := json.Marshal(sc.Caring)
	if sc.UpdatedAt == 0 {
		sc.UpdatedAt = nowUnix()
	}
	_, err := s.db.Exec(`
		UPDATE psyche_self SET tastes=?, doing=?, caring=?, narrative=?, updated_at=? WHERE id=1`,
		string(tastes), string(doing), string(caring), sc.Narrative, sc.UpdatedAt)
	return err
}

// CountDiariesSince 统计某时间之后写了多少篇日记。
func (s *Store) CountDiariesSince(ts int64) (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM psyche_diaries WHERE created_at > ?`, ts).Scan(&n)
	return n, err
}

// LatestDiaryAt 返回最后一篇日记的时间，没有则 0。
func (s *Store) LatestDiaryAt() (int64, error) {
	var ts int64
	err := s.db.QueryRow(`SELECT COALESCE(MAX(created_at),0) FROM psyche_diaries`).Scan(&ts)
	return ts, err
}

// ThoughtsSince 返回某时间之后、还没有被日记消化过的念头（按时间正序）。
func (s *Store) ThoughtsSince(ts int64, limit int) ([]Thought, error) {
	if limit <= 0 || limit > 200 {
		limit = 60
	}
	rows, err := s.db.Query(`
		SELECT id, ts, kind, content, importance, source
		FROM psyche_thoughts
		WHERE ts > ? AND kind != 'reflection'
		ORDER BY ts ASC, id ASC LIMIT ?`, ts, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]Thought, 0, limit)
	for rows.Next() {
		var t Thought
		if err := rows.Scan(&t.ID, &t.TS, &t.Kind, &t.Content, &t.Importance, &t.Source); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// ThoughtImportanceSince 统计某时间之后念头的重要度之和与条数，用来判断该不该写日记。
func (s *Store) ThoughtImportanceSince(ts int64) (float64, int, error) {
	var sum sql.NullFloat64
	var n int
	err := s.db.QueryRow(`
		SELECT COALESCE(SUM(importance),0), COUNT(*)
		FROM psyche_thoughts
		WHERE ts > ? AND kind != 'reflection'`, ts).Scan(&sum, &n)
	if err != nil {
		return 0, 0, err
	}
	return sum.Float64, n, nil
}

// Thoughts 返回最近的念头（按时间倒序）。
func (s *Store) Thoughts(limit int) ([]Thought, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	rows, err := s.db.Query(`
		SELECT id, ts, kind, content, importance, source
		FROM psyche_thoughts ORDER BY ts DESC, id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]Thought, 0, limit)
	for rows.Next() {
		var t Thought
		if err := rows.Scan(&t.ID, &t.TS, &t.Kind, &t.Content, &t.Importance, &t.Source); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// ThoughtsPage 按 id 游标往前翻念头：beforeID=0 取第一页，返回列表和是否还有更早的。
func (s *Store) ThoughtsPage(limit int, beforeID int64) ([]Thought, bool, error) {
	if limit <= 0 || limit > 100 {
		limit = 30
	}
	q := `SELECT id, ts, kind, content, importance, source FROM psyche_thoughts`
	args := []any{}
	if beforeID > 0 {
		q += ` WHERE id < ?`
		args = append(args, beforeID)
	}
	q += ` ORDER BY ts DESC, id DESC LIMIT ?`
	args = append(args, limit+1)

	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()

	out := make([]Thought, 0, limit+1)
	for rows.Next() {
		var t Thought
		if err := rows.Scan(&t.ID, &t.TS, &t.Kind, &t.Content, &t.Importance, &t.Source); err != nil {
			return nil, false, err
		}
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	hasMore := len(out) > limit
	if hasMore {
		out = out[:limit]
	}
	return out, hasMore, nil
}

func nowUnix() int64 { return time.Now().Unix() }

const maxActiveWishes = 5

// Wishes 返回愿望列表；status 为空时返回全部。
func (s *Store) Wishes(status string, limit int) ([]Wish, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	q := `SELECT id, title, detail, source, status, progress, direction, done_condition, linked_activity,
			rounds_started, max_rounds, blocked_reason, blocker_rounds, last_round_at, created_at, updated_at
		FROM psyche_wishes`
	args := []any{}
	if strings.TrimSpace(status) != "" {
		q += ` WHERE status = ?`
		args = append(args, status)
	}
	q += ` ORDER BY CASE status WHEN 'active' THEN 0 WHEN 'paused' THEN 1 ELSE 2 END, updated_at DESC LIMIT ?`
	args = append(args, limit)

	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Wish, 0, limit)
	for rows.Next() {
		var w Wish
		if err := rows.Scan(&w.ID, &w.Title, &w.Detail, &w.Source, &w.Status, &w.Progress, &w.Direction,
			&w.DoneCondition, &w.LinkedActivity, &w.RoundsStarted, &w.MaxRounds,
			&w.BlockedReason, &w.BlockerRounds, &w.LastRoundAt, &w.CreatedAt, &w.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// ActiveWishes 返回正在推进的愿望（最多 maxActiveWishes 条）。
func (s *Store) ActiveWishes(limit int) ([]Wish, error) {
	return s.Wishes("active", limit)
}

// WishByID 按 ID 读取一条愿望。
func (s *Store) WishByID(id int64) (*Wish, error) {
	var w Wish
	err := s.db.QueryRow(`SELECT id, title, detail, source, status, progress, direction, done_condition, linked_activity,
			rounds_started, max_rounds, blocked_reason, blocker_rounds, last_round_at, created_at, updated_at
		FROM psyche_wishes WHERE id=?`, id).
		Scan(&w.ID, &w.Title, &w.Detail, &w.Source, &w.Status, &w.Progress, &w.Direction,
			&w.DoneCondition, &w.LinkedActivity, &w.RoundsStarted, &w.MaxRounds,
			&w.BlockedReason, &w.BlockerRounds, &w.LastRoundAt, &w.CreatedAt, &w.UpdatedAt)
	if err != nil {
		return nil, err
	}
	return &w, nil
}

// AddWish 新增一条愿望；active 超过上限时先暂停最旧的一条。
func (s *Store) AddWish(w Wish) (int64, error) {
	if strings.TrimSpace(w.Title) == "" {
		return 0, fmt.Errorf("愿望不能没有标题")
	}
	if w.Status == "" {
		w.Status = "active"
	}
	if w.Source == "" {
		w.Source = "self"
	}
	if w.MaxRounds <= 0 {
		w.MaxRounds = 24
	}
	now := nowUnix()
	if w.CreatedAt == 0 {
		w.CreatedAt = now
	}
	w.UpdatedAt = now

	if w.Status == "active" {
		var n int
		_ = s.db.QueryRow(`SELECT COUNT(*) FROM psyche_wishes WHERE status='active'`).Scan(&n)
		if n >= maxActiveWishes {
			var oldest int64
			if err := s.db.QueryRow(`SELECT id FROM psyche_wishes WHERE status='active' ORDER BY updated_at ASC LIMIT 1`).Scan(&oldest); err == nil && oldest > 0 {
				_, _ = s.db.Exec(`UPDATE psyche_wishes SET status='paused', updated_at=? WHERE id=?`, now, oldest)
			}
		}
	}

	res, err := s.db.Exec(`
		INSERT INTO psyche_wishes (title, detail, source, status, progress, direction, done_condition, linked_activity,
			rounds_started, max_rounds, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`,
		w.Title, w.Detail, w.Source, w.Status, w.Progress, w.Direction, w.DoneCondition, w.LinkedActivity,
		w.RoundsStarted, w.MaxRounds, w.CreatedAt, w.UpdatedAt)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// UpdateWish 更新状态和/或进度；两者都为空时不写。
func (s *Store) UpdateWish(id int64, status, progress string) error {
	if id <= 0 {
		return fmt.Errorf("愿望 ID 无效")
	}
	if strings.TrimSpace(status) == "" && strings.TrimSpace(progress) == "" {
		return nil
	}
	now := nowUnix()
	switch {
	case strings.TrimSpace(status) != "" && strings.TrimSpace(progress) != "":
		_, err := s.db.Exec(`UPDATE psyche_wishes SET status=?, progress=?, updated_at=? WHERE id=?`, status, progress, now, id)
		return err
	case strings.TrimSpace(status) != "":
		_, err := s.db.Exec(`UPDATE psyche_wishes SET status=?, updated_at=? WHERE id=?`, status, now, id)
		return err
	default:
		_, err := s.db.Exec(`UPDATE psyche_wishes SET progress=?, updated_at=? WHERE id=?`, progress, now, id)
		return err
	}
}

// UpdateWishDirection 记下她给下一轮指的方向；空字符串等于清空。
func (s *Store) UpdateWishDirection(id int64, direction string) error {
	if id <= 0 {
		return fmt.Errorf("愿望 ID 无效")
	}
	_, err := s.db.Exec(`UPDATE psyche_wishes SET direction=?, updated_at=? WHERE id=?`,
		strings.TrimSpace(direction), nowUnix(), id)
	return err
}

// ClearWishDirection 一轮已经开跑，方向用掉了就清空，避免每一轮都重复同一句。
func (s *Store) ClearWishDirection(id int64) error {
	return s.UpdateWishDirection(id, "")
}

// MarkWishRound 记录一轮已经开始：轮次 +1，同时留下时间用于限速。
func (s *Store) MarkWishRound(id int64, at int64) error {
	if id <= 0 {
		return fmt.Errorf("愿望 ID 无效")
	}
	if at <= 0 {
		at = nowUnix()
	}
	_, err := s.db.Exec(`UPDATE psyche_wishes
		SET rounds_started = rounds_started + 1, last_round_at=?, updated_at=?
		WHERE id=?`, at, nowUnix(), id)
	return err
}

// NoteWishBlocker 记录一轮卡住的原因：同一个原因连续出现才累计，
// 累计到 wishBlockedAfterRounds 次才把 active 的愿望标成 blocked。
// 暂停/已结束的愿望只记原因，状态保持不变。
func (s *Store) NoteWishBlocker(id int64, reason string) (int, error) {
	if id <= 0 {
		return 0, fmt.Errorf("愿望 ID 无效")
	}
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = "这次没做成"
	}
	var (
		status     string
		prevReason string
		prevRounds int
	)
	if err := s.db.QueryRow(`SELECT status, blocked_reason, blocker_rounds FROM psyche_wishes WHERE id=?`, id).
		Scan(&status, &prevReason, &prevRounds); err != nil {
		return 0, err
	}
	rounds := 1
	if strings.TrimSpace(prevReason) == reason {
		rounds = prevRounds + 1
	}
	if status == "active" && rounds >= wishBlockedAfterRounds {
		status = "blocked"
	}
	_, err := s.db.Exec(`UPDATE psyche_wishes
		SET status=?, blocked_reason=?, blocker_rounds=?, updated_at=?
		WHERE id=?`, status, reason, rounds, nowUnix(), id)
	return rounds, err
}

// SetWishBlocked 直接把愿望标成阻塞（轮次用满这类结构性原因，不用等连续三轮）。
func (s *Store) SetWishBlocked(id int64, reason string) error {
	if id <= 0 {
		return fmt.Errorf("愿望 ID 无效")
	}
	_, err := s.db.Exec(`UPDATE psyche_wishes
		SET status='blocked', blocked_reason=?, updated_at=? WHERE id=?`,
		strings.TrimSpace(reason), nowUnix(), id)
	return err
}

// ClearWishBlocker 有一轮做成了/有进展时清掉阻塞计数，下一次卡住重新从 1 开始。
func (s *Store) ClearWishBlocker(id int64) error {
	if id <= 0 {
		return nil
	}
	_, err := s.db.Exec(`UPDATE psyche_wishes SET blocked_reason='', blocker_rounds=0, updated_at=? WHERE id=?`,
		nowUnix(), id)
	return err
}

// DeleteWish 彻底删掉一条已经结束的愿望；active/paused 需要先结束，避免误删正在做的事。
func (s *Store) DeleteWish(id int64) error {
	if id <= 0 {
		return fmt.Errorf("愿望 ID 无效")
	}
	res, err := s.db.Exec(`DELETE FROM psyche_wishes WHERE id=? AND status IN ('done','dropped')`, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return fmt.Errorf("只能删掉已经做完或不做了的愿望")
	}
	return nil
}

// ── 待确认操作 ──

// AddPendingOp 把一次不可逆操作放进待确认队列，返回待办 id。
func (s *Store) AddPendingOp(op, detail, payload string) (int64, error) {
	res, err := s.db.Exec(`
		INSERT INTO psyche_pending_ops (ts, op, detail, payload, status)
		VALUES (?,?,?,?, 'pending')`,
		nowUnix(), op, detail, payload)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// PendingOps 返回待确认操作；status 为空时返回全部。
func (s *Store) PendingOps(status string, limit int) ([]PendingOp, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	q := `SELECT id, ts, op, detail, payload, status, COALESCE(resolved_at,0)
		FROM psyche_pending_ops`
	args := []any{}
	if strings.TrimSpace(status) != "" {
		q += ` WHERE status = ?`
		args = append(args, status)
	}
	q += ` ORDER BY ts DESC, id DESC LIMIT ?`
	args = append(args, limit)

	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]PendingOp, 0, limit)
	for rows.Next() {
		var p PendingOp
		if err := rows.Scan(&p.ID, &p.TS, &p.Op, &p.Detail, &p.Payload, &p.Status, &p.ResolvedAt); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// PendingOpByID 按 id 取一条待确认操作。
func (s *Store) PendingOpByID(id int64) (*PendingOp, error) {
	var p PendingOp
	err := s.db.QueryRow(`
		SELECT id, ts, op, detail, payload, status, COALESCE(resolved_at,0)
		FROM psyche_pending_ops WHERE id=?`, id).
		Scan(&p.ID, &p.TS, &p.Op, &p.Detail, &p.Payload, &p.Status, &p.ResolvedAt)
	if err != nil {
		return nil, err
	}
	return &p, nil
}

// ResolvePendingOp 批准/拒绝/过期一条待办。
func (s *Store) ResolvePendingOp(id int64, status string) error {
	_, err := s.db.Exec(
		`UPDATE psyche_pending_ops SET status=?, resolved_at=? WHERE id=?`,
		status, nowUnix(), id)
	return err
}

// ExpirePendingOps 把超过 olderThan 秒还没处理的待办标成 expired，返回条数。
func (s *Store) ExpirePendingOps(olderThan int64) (int64, error) {
	if olderThan <= 0 {
		olderThan = 24 * 3600
	}
	res, err := s.db.Exec(
		`UPDATE psyche_pending_ops SET status='expired', resolved_at=?
		 WHERE status='pending' AND ts < ?`,
		nowUnix(), nowUnix()-olderThan)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// AddBiliEvent 记一条 B 站互动；同一条通知重复轮询到时直接忽略。
func (s *Store) AddBiliEvent(e BiliEvent) (bool, error) {
	if e.Status == "" {
		e.Status = "new"
	}
	now := nowUnix()
	if e.CreatedAt == 0 {
		e.CreatedAt = now
	}
	res, err := s.db.Exec(`
		INSERT OR IGNORE INTO psyche_bili_events
		(kind, source_id, rpid, root_rpid, aid, bvid, video_title, actor_mid, actor_name,
		 content, my_comment, thread_text, event_time, status, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		e.Kind, e.SourceID, e.Rpid, e.RootRpid, e.AID, e.BVID, e.VideoTitle,
		e.ActorMid, e.ActorName, e.Content, e.MyComment, e.ThreadText,
		e.EventTime, e.Status, e.CreatedAt, now)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// BiliEvents 按状态返回互动事件；status 为空时返回全部。
func (s *Store) BiliEvents(status string, limit int) ([]BiliEvent, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	q := `SELECT id, kind, source_id, rpid, root_rpid, aid, bvid, video_title,
			actor_mid, actor_name, content, my_comment, thread_text, event_time, status, created_at
		FROM psyche_bili_events`
	args := []any{}
	if st := strings.TrimSpace(status); st != "" {
		q += ` WHERE status=?`
		args = append(args, st)
	}
	q += ` ORDER BY event_time DESC, id DESC LIMIT ?`
	args = append(args, limit)

	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]BiliEvent, 0, limit)
	for rows.Next() {
		var e BiliEvent
		if err := rows.Scan(&e.ID, &e.Kind, &e.SourceID, &e.Rpid, &e.RootRpid, &e.AID,
			&e.BVID, &e.VideoTitle, &e.ActorMid, &e.ActorName, &e.Content, &e.MyComment,
			&e.ThreadText, &e.EventTime, &e.Status, &e.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// RecentBiliEvents 返回最近 7 天里还没处理完的互动（new/seen）。
func (s *Store) RecentBiliEvents(limit int) ([]BiliEvent, error) {
	if limit <= 0 {
		limit = 3
	}
	q := `SELECT id, kind, source_id, rpid, root_rpid, aid, bvid, video_title,
			actor_mid, actor_name, content, my_comment, thread_text, event_time, status, created_at
		FROM psyche_bili_events
		WHERE status IN ('new','seen') AND event_time >= ?
		ORDER BY event_time DESC, id DESC LIMIT ?`
	rows, err := s.db.Query(q, nowUnix()-7*24*3600, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]BiliEvent, 0, limit)
	for rows.Next() {
		var e BiliEvent
		if err := rows.Scan(&e.ID, &e.Kind, &e.SourceID, &e.Rpid, &e.RootRpid, &e.AID,
			&e.BVID, &e.VideoTitle, &e.ActorMid, &e.ActorName, &e.Content, &e.MyComment,
			&e.ThreadText, &e.EventTime, &e.Status, &e.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// BiliEventByID 按本地 id 取一条互动。
func (s *Store) BiliEventByID(id int64) (*BiliEvent, error) {
	var e BiliEvent
	err := s.db.QueryRow(`SELECT id, kind, source_id, rpid, root_rpid, aid, bvid, video_title,
			actor_mid, actor_name, content, my_comment, thread_text, event_time, status, created_at
		FROM psyche_bili_events WHERE id=?`, id).
		Scan(&e.ID, &e.Kind, &e.SourceID, &e.Rpid, &e.RootRpid, &e.AID,
			&e.BVID, &e.VideoTitle, &e.ActorMid, &e.ActorName, &e.Content, &e.MyComment,
			&e.ThreadText, &e.EventTime, &e.Status, &e.CreatedAt)
	if err != nil {
		return nil, err
	}
	return &e, nil
}

// SetBiliEventStatus 更新事件状态（seen/handled/ignored）。
func (s *Store) SetBiliEventStatus(id int64, status string) error {
	if id <= 0 || strings.TrimSpace(status) == "" {
		return nil
	}
	_, err := s.db.Exec(`UPDATE psyche_bili_events SET status=?, updated_at=? WHERE id=?`,
		status, nowUnix(), id)
	return err
}

// UpdateBiliEventThread 更新一条互动的事件快照和整条线程文本。
func (s *Store) UpdateBiliEventThread(id int64, threadText string) error {
	_, err := s.db.Exec(`UPDATE psyche_bili_events SET thread_text=?, updated_at=? WHERE id=?`,
		threadText, nowUnix(), id)
	return err
}

// BiliEventIDBySource 按 B 站通知 ID 查本地行号。
func (s *Store) BiliEventIDBySource(kind string, sourceID int64) int64 {
	var id int64
	_ = s.db.QueryRow(`SELECT id FROM psyche_bili_events WHERE kind=? AND source_id=?`,
		kind, sourceID).Scan(&id)
	return id
}

// UpdateBiliThreadByRoot 同一楼层有新回复时，把整条线程快照同步给这一层的所有事件。
func (s *Store) UpdateBiliThreadByRoot(aid, rootRpid int64, threadText string) {
	if aid <= 0 || rootRpid <= 0 || strings.TrimSpace(threadText) == "" {
		return
	}
	_, _ = s.db.Exec(`UPDATE psyche_bili_events SET thread_text=?, updated_at=?
		WHERE aid=? AND (root_rpid=? OR rpid=?)`,
		threadText, nowUnix(), aid, rootRpid, rootRpid)
}

// AddBiliOutbox 记一条她准备发/已经发出的 B 站评论。
func (s *Store) AddBiliOutbox(o BiliOutbox) (int64, error) {
	if o.Status == "" {
		o.Status = "pending"
	}
	now := nowUnix()
	if o.CreatedAt == 0 {
		o.CreatedAt = now
	}
	res, err := s.db.Exec(`
		INSERT INTO psyche_bili_outbox
		(event_id, kind, aid, bvid, video_title, root_rpid, parent_rpid, rpid,
		 content, status, test, error, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		o.EventID, o.Kind, o.AID, o.BVID, o.VideoTitle, o.RootRpid, o.ParentRpid,
		o.Rpid, o.Content, o.Status, boolInt(o.Test), o.Error, o.CreatedAt, now)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// UpdateBiliOutbox 更新发送结果。
func (s *Store) UpdateBiliOutbox(id int64, status string, rpid int64, errMsg string) error {
	_, err := s.db.Exec(`UPDATE psyche_bili_outbox
		SET status=?, rpid=?, error=?, updated_at=? WHERE id=?`,
		status, rpid, errMsg, nowUnix(), id)
	return err
}

// DeleteBiliOutbox 只删除本地发送记录，不撤回 B 站上的评论。
func (s *Store) DeleteBiliOutbox(id int64) error {
	if id <= 0 {
		return nil
	}
	_, err := s.db.Exec(`DELETE FROM psyche_bili_outbox WHERE id=?`, id)
	return err
}

// BiliOutbox 返回发送记录；testOnly 只取测试期内容。
func (s *Store) BiliOutbox(status string, limit int, testOnly bool) ([]BiliOutbox, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	q := `SELECT id, event_id, kind, aid, bvid, video_title, root_rpid, parent_rpid,
			rpid, content, status, test, error, created_at
		FROM psyche_bili_outbox`
	var (
		conds []string
		args  []any
	)
	if st := strings.TrimSpace(status); st != "" {
		conds = append(conds, "status=?")
		args = append(args, st)
	}
	if testOnly {
		conds = append(conds, "test=1")
	}
	if len(conds) > 0 {
		q += " WHERE " + strings.Join(conds, " AND ")
	}
	q += " ORDER BY created_at DESC, id DESC LIMIT ?"
	args = append(args, limit)

	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]BiliOutbox, 0, limit)
	for rows.Next() {
		var o BiliOutbox
		var test int
		if err := rows.Scan(&o.ID, &o.EventID, &o.Kind, &o.AID, &o.BVID, &o.VideoTitle,
			&o.RootRpid, &o.ParentRpid, &o.Rpid, &o.Content, &o.Status, &test,
			&o.Error, &o.CreatedAt); err != nil {
			return nil, err
		}
		o.Test = test != 0
		out = append(out, o)
	}
	return out, rows.Err()
}

// LastBiliOutboxAt 最近一次写操作的时间，用来做最小间隔。
func (s *Store) LastBiliOutboxAt() int64 {
	var ts int64
	_ = s.db.QueryRow(`SELECT COALESCE(MAX(created_at),0) FROM psyche_bili_outbox
		WHERE status IN ('pending','sent','review')`).Scan(&ts)
	return ts
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
