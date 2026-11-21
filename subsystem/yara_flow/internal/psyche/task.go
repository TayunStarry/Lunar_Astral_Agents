package psyche

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"YaraFlow/internal/logger"
)

// errTaskAbandoned 表示运行中的任务被人为放弃；执行器看到它会把状态落成 abandoned，而不是 failed。
var errTaskAbandoned = errors.New("任务已放弃")

// 任务状态机：queued → running → done / failed；中断后进入 interrupted，等待手动续跑。
const (
	TaskQueued      = "queued"
	TaskRunning     = "running"
	TaskDone        = "done"
	TaskFailed      = "failed"
	TaskInterrupted = "interrupted"
	TaskAbandoned   = "abandoned"
)

// 任务来源决定"做完之后回到哪"。
const (
	TaskOriginChat     = "chat"     // 群聊里有人托她办事
	TaskOriginPsyche   = "psyche"   // 她自己在思考里决定要做
	TaskOriginStimulus = "stimulus" // 手动点"看看这条"
)

// StepRecord 一步台账：一次模型请求之后执行的每个工具。
type StepRecord struct {
	Index    int    `json:"i"`
	Tool     string `json:"tool"`
	Args     string `json:"args,omitempty"`
	OK       bool   `json:"ok"`
	Progress bool   `json:"new,omitempty"`
	Output   string `json:"out,omitempty"`
	// Observation 工具输出原文（单条上限 64KB）：上下文遮掉早期观测后，
	// 这段原文仍随步骤台账落库，需要时用 recall_step 按步骤号取回。
	Observation string `json:"obs,omitempty"`
	MS          int64  `json:"ms,omitempty"`
}

// WorkTask 一条办公任务。所有状态都挂在这一行上，不依赖某次函数调用。
type WorkTask struct {
	ID            int64  `json:"id"`
	Origin        string `json:"origin"`
	SourceGroup   string `json:"source_group"`
	SourceSession string `json:"source_session"`
	Requester     string `json:"requester"`
	Goal          string `json:"goal"`
	Target        string `json:"target"`
	Brief         string `json:"brief,omitempty"` // TaskBrief JSON：执行器只按这份工单干活
	Title         string `json:"title"`
	Status        string `json:"status"`
	StepNo        int    `json:"step_no"`
	Steps         string `json:"steps"`
	Artifacts     string `json:"artifacts"`
	Acceptance    string `json:"acceptance"`
	TokensUsed    int    `json:"tokens_used"`
	// PromptTokens 本任务累计发送的 prompt token；CacheHitTokens 是其中命中前缀缓存的部分。
	// 两个一起才能算缓存命中率；TokensUsed 仍是按缓存折算后的花费。
	PromptTokens   int    `json:"prompt_tokens,omitempty"`
	CacheHitTokens int    `json:"cache_hit_tokens,omitempty"`
	BudgetTokens   int    `json:"budget_tokens"`
	Attempts       int    `json:"attempts"`
	LastError      string `json:"last_error"`
	Verdict        string `json:"verdict,omitempty"`      // ResultCard JSON：做完/做一半/没做成
	FailureCode    string `json:"failure_code,omitempty"` // no_action | no_deliverable | verify_failed | off_brief ...
	WishID         int64  `json:"wish_id,omitempty"`
	Result         string `json:"result"`
	KeyPoints      string `json:"key_points"`
	Feeling        string `json:"feeling"`
	Draft          string `json:"draft"`
	CreatedAt      int64  `json:"created_at"`
	StartedAt      int64  `json:"started_at"`
	UpdatedAt      int64  `json:"updated_at"`
	FinishedAt     int64  `json:"finished_at"`
	// segmentBudget 这一段实际可用的 token（运行时算，不落库）。
	segmentBudget int
}

// TaskSpec 入队参数。
type TaskSpec struct {
	Origin      string
	SourceGroup string
	Requester   string
	Goal        string
	Target      string
	Budget      int
	Brief       TaskBrief
	WishID      int64
	// Attachments 聊天里一起发来的图片/文件 URL：入队后下载到任务目录，写进工单 inputs。
	// 办公看不到聊天上下文，光给"图片2"它只会满目录 glob（#96 白跑 4-5 轮）。
	Attachments []string
	// Auto 表示这是自主思考派出的任务；自主任务必须带可核对的完成标准。
	Auto bool
}

type taskOutcome struct {
	Task *LifeTask
	Err  error
}

// ---------- Store ----------

func (s *Store) CreateTask(t *WorkTask) (int64, error) {
	now := nowUnix()
	if t.CreatedAt == 0 {
		t.CreatedAt = now
	}
	t.UpdatedAt = now
	res, err := s.db.Exec(`
		INSERT INTO psyche_tasks (
			origin, source_group, source_session, requester, goal, target, brief, title,
			status, step_no, steps, artifacts, acceptance, tokens_used,
			prompt_tokens, cache_hit_tokens, budget_tokens,
			attempts, last_error, verdict, failure_code, wish_id, result, key_points, feeling, draft,
			created_at, started_at, updated_at, finished_at
		) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		t.Origin, t.SourceGroup, t.SourceSession, t.Requester, t.Goal, t.Target, t.Brief, t.Title,
		t.Status, t.StepNo, t.Steps, t.Artifacts, t.Acceptance, t.TokensUsed,
		t.PromptTokens, t.CacheHitTokens, t.BudgetTokens,
		t.Attempts, t.LastError, t.Verdict, t.FailureCode, t.WishID,
		t.Result, taskKeyPointsRaw(t.KeyPoints), t.Feeling, t.Draft,
		t.CreatedAt, t.StartedAt, t.UpdatedAt, t.FinishedAt)
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	t.ID = id
	return id, nil
}

func (s *Store) UpdateTask(t *WorkTask) error {
	t.UpdatedAt = nowUnix()
	_, err := s.db.Exec(`
		UPDATE psyche_tasks SET
			origin=?, source_group=?, source_session=?, requester=?, goal=?, target=?, brief=?, title=?,
			status=?, step_no=?, steps=?, artifacts=?, acceptance=?, tokens_used=?,
			prompt_tokens=?, cache_hit_tokens=?, budget_tokens=?,
			attempts=?, last_error=?, verdict=?, failure_code=?, wish_id=?,
			result=?, key_points=?, feeling=?, draft=?,
			started_at=?, updated_at=?, finished_at=?
		WHERE id=?`,
		t.Origin, t.SourceGroup, t.SourceSession, t.Requester, t.Goal, t.Target, t.Brief, t.Title,
		t.Status, t.StepNo, t.Steps, t.Artifacts, t.Acceptance, t.TokensUsed,
		t.PromptTokens, t.CacheHitTokens, t.BudgetTokens,
		t.Attempts, t.LastError, t.Verdict, t.FailureCode, t.WishID,
		t.Result, taskKeyPointsRaw(t.KeyPoints), t.Feeling, t.Draft,
		t.StartedAt, t.UpdatedAt, t.FinishedAt, t.ID)
	return err
}

// UpdateTaskBrief 只更新工单：执行过程中补齐的项目目录/交付清单要留给下一段续跑，
// 不能用整行 UpdateTask 覆盖，否则会把手里的旧快照（steps 等）写回去。
func (s *Store) UpdateTaskBrief(id int64, brief string) error {
	_, err := s.db.Exec(`UPDATE psyche_tasks SET brief=?, updated_at=? WHERE id=?`, brief, nowUnix(), id)
	return err
}

// DeleteTask 删除一条任务记录；工作区目录由 Watcher 负责一起删。
func (s *Store) DeleteTask(id int64) error {
	res, err := s.db.Exec(`DELETE FROM psyche_tasks WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("任务不存在")
	}
	return nil
}

func (s *Store) TaskByID(id int64) (*WorkTask, error) {
	row := s.db.QueryRow(`
		SELECT id, origin, source_group, source_session, requester, goal, target, brief, title,
			status, step_no, steps, artifacts, acceptance, tokens_used,
			prompt_tokens, cache_hit_tokens, budget_tokens,
			attempts, last_error, verdict, failure_code, wish_id, result, key_points, feeling, draft,
			created_at, started_at, updated_at, finished_at
		FROM psyche_tasks WHERE id=?`, id)
	var t WorkTask
	err := row.Scan(&t.ID, &t.Origin, &t.SourceGroup, &t.SourceSession, &t.Requester,
		&t.Goal, &t.Target, &t.Brief, &t.Title, &t.Status, &t.StepNo, &t.Steps, &t.Artifacts,
		&t.Acceptance, &t.TokensUsed, &t.PromptTokens, &t.CacheHitTokens, &t.BudgetTokens,
		&t.Attempts, &t.LastError,
		&t.Verdict, &t.FailureCode, &t.WishID, &t.Result, &t.KeyPoints, &t.Feeling, &t.Draft,
		&t.CreatedAt, &t.StartedAt, &t.UpdatedAt, &t.FinishedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &t, nil
}

// ActiveTaskIDByWish 返回某个愿望当前排队中或运行中的任务号；没有返回 0。
func (s *Store) ActiveTaskIDByWish(wishID int64) (int64, error) {
	if wishID <= 0 {
		return 0, nil
	}
	row := s.db.QueryRow(
		`SELECT id FROM psyche_tasks WHERE wish_id=? AND status IN (?,?) ORDER BY id DESC LIMIT 1`,
		wishID, TaskQueued, TaskRunning)
	var id int64
	err := row.Scan(&id)
	if err == sql.ErrNoRows {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return id, nil
}

// LastTaskByWish 取某个愿望最近一件已经结束的任务，给"接着这个愿望往下做"提供上下文：
// 上次做到哪、写了哪些文件、还欠什么、下一步是什么。
func (s *Store) LastTaskByWish(wishID int64) (*WorkTask, error) {
	if wishID <= 0 {
		return nil, nil
	}
	row := s.db.QueryRow(`
		SELECT id, origin, source_group, source_session, requester, goal, target, brief, title,
			status, step_no, steps, artifacts, acceptance, tokens_used,
			prompt_tokens, cache_hit_tokens, budget_tokens,
			attempts, last_error, verdict, failure_code, wish_id, result, key_points, feeling, draft,
			created_at, started_at, updated_at, finished_at
		FROM psyche_tasks WHERE wish_id=? AND status IN (?,?) ORDER BY id DESC LIMIT 1`,
		wishID, TaskDone, TaskFailed)
	var t WorkTask
	err := row.Scan(&t.ID, &t.Origin, &t.SourceGroup, &t.SourceSession, &t.Requester,
		&t.Goal, &t.Target, &t.Brief, &t.Title, &t.Status, &t.StepNo, &t.Steps, &t.Artifacts,
		&t.Acceptance, &t.TokensUsed, &t.PromptTokens, &t.CacheHitTokens, &t.BudgetTokens,
		&t.Attempts, &t.LastError,
		&t.Verdict, &t.FailureCode, &t.WishID, &t.Result, &t.KeyPoints, &t.Feeling, &t.Draft,
		&t.CreatedAt, &t.StartedAt, &t.UpdatedAt, &t.FinishedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &t, nil
}

// LatestTaskByWish 取这个愿望最近的一件任务（不限状态）。
// 派新活前要看"上一件是不是已经把段数跑满了"，LastTaskByWish 只认 done/failed，不够用。
func (s *Store) LatestTaskByWish(wishID int64) (*WorkTask, error) {
	if wishID <= 0 {
		return nil, nil
	}
	row := s.db.QueryRow(`SELECT id, status, attempts, goal, brief, updated_at FROM psyche_tasks WHERE wish_id=? ORDER BY id DESC LIMIT 1`, wishID)
	var t WorkTask
	err := row.Scan(&t.ID, &t.Status, &t.Attempts, &t.Goal, &t.Brief, &t.UpdatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &t, nil
}

// Tasks 按状态列任务；status 为空表示全部。
func (s *Store) Tasks(status string, limit int) ([]WorkTask, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	q := `SELECT id, origin, source_group, requester, goal, target, brief, title, status,
			step_no, artifacts, tokens_used, prompt_tokens, cache_hit_tokens, budget_tokens,
			attempts, last_error, verdict, failure_code, wish_id,
			result, key_points, feeling, draft,
			created_at, started_at, updated_at, finished_at
		FROM psyche_tasks`
	args := []any{}
	if status != "" {
		q += ` WHERE status=?`
		args = append(args, status)
	}
	q += ` ORDER BY id DESC LIMIT ?`
	args = append(args, limit)
	return s.scanTasks(q, args...)
}

// SearchTasks 按关键词翻历史任务（标题、目标、结果、结论），给"做过的事不用反复讲"用。
func (s *Store) SearchTasks(keyword string, limit int) ([]WorkTask, error) {
	keyword = strings.TrimSpace(keyword)
	if keyword == "" {
		return nil, fmt.Errorf("没给要搜的词")
	}
	if limit <= 0 || limit > 50 {
		limit = 10
	}
	like := "%" + keyword + "%"
	q := `SELECT id, origin, source_group, requester, goal, target, brief, title, status,
			step_no, artifacts, tokens_used, prompt_tokens, cache_hit_tokens, budget_tokens,
			attempts, last_error, verdict, failure_code, wish_id,
			result, key_points, feeling, draft,
			created_at, started_at, updated_at, finished_at
		FROM psyche_tasks
		WHERE title LIKE ? OR goal LIKE ? OR result LIKE ? OR verdict LIKE ?
		ORDER BY id DESC LIMIT ?`
	return s.scanTasks(q, like, like, like, like, limit)
}

// scanTasks 执行查询并把行扫成 WorkTask；列顺序必须与调用方的 SELECT 一致。
func (s *Store) scanTasks(q string, args ...any) ([]WorkTask, error) {
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []WorkTask
	for rows.Next() {
		var t WorkTask
		if err := rows.Scan(&t.ID, &t.Origin, &t.SourceGroup, &t.Requester, &t.Goal,
			&t.Target, &t.Brief, &t.Title, &t.Status, &t.StepNo, &t.Artifacts, &t.TokensUsed,
			&t.PromptTokens, &t.CacheHitTokens, &t.BudgetTokens,
			&t.Attempts, &t.LastError, &t.Verdict, &t.FailureCode, &t.WishID,
			&t.Result, &t.KeyPoints, &t.Feeling, &t.Draft,
			&t.CreatedAt, &t.StartedAt, &t.UpdatedAt, &t.FinishedAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// RecoverTasks 启动时把上次没跑完的 running 标成 interrupted，并返回待跑的 queued 任务。
// 不自动续跑 interrupted：避免开机就烧钱，交给任务页手动继续。
func (s *Store) RecoverTasks() ([]int64, error) {
	now := nowUnix()
	if _, err := s.db.Exec(
		`UPDATE psyche_tasks SET status=?, updated_at=? WHERE status=?`,
		TaskInterrupted, now, TaskRunning); err != nil {
		return nil, err
	}
	// 不设 LIMIT：之前固定 20 条，超过 20 的排队任务在本次进程里永远不会被取到（第 21 条起永久卡住）。
	rows, err := s.db.Query(`SELECT id FROM psyche_tasks WHERE status=? ORDER BY id ASC`, TaskQueued)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// AppendTaskStep 追加一步台账。
func (s *Store) AppendTaskStep(id int64, step StepRecord) error {
	t, err := s.TaskByID(id)
	if err != nil || t == nil {
		return err
	}
	var steps []StepRecord
	if strings.TrimSpace(t.Steps) != "" {
		_ = json.Unmarshal([]byte(t.Steps), &steps)
	}
	steps = append(steps, step)
	raw, _ := json.Marshal(steps)
	_, err = s.db.Exec(`UPDATE psyche_tasks SET step_no=?, steps=?, updated_at=? WHERE id=?`,
		len(steps), string(raw), nowUnix(), id)
	return err
}

// ---------- Watcher：队列与执行 ----------

// StartTaskWorker 启动单 worker；重复调用安全。
func (w *Watcher) StartTaskWorker() {
	w.taskOnce.Do(func() {
		// 先同步恢复一次（查库 + 后台灌队列），再启动消费循环：
		// 这样"启动后再入队"的任务只会在队列里出现一次，不会被恢复查询重复取到。
		w.queueRecoveredTasks()
		go w.taskLoop()
	})
}

func (w *Watcher) taskLoop() {
	for id := range w.taskCh {
		w.executeTaskSafely(id)
	}
}

// queueRecoveredTasks 把启动时所有 queued 任务灌进队列。
// 用独立生产者在后台灌：之前用 select+default 丢弃超量任务，
// 队列满时任务会永久留在 queued 状态；恢复端已不再按 LIMIT 20 截断。
func (w *Watcher) queueRecoveredTasks() {
	ids, err := w.store.RecoverTasks()
	if err != nil {
		logger.Sugar.Warnw("[心灵] 恢复任务失败", "error", err)
		return
	}
	go func() {
		for _, id := range ids {
			w.taskCh <- id
		}
	}()
}

// executeTaskSafely 执行一个任务，并兜住执行器 panic：
// 之前 worker 循环里没有 recover，任何一次 panic 都会带走整个任务 worker，
// 后续任务再也没人接。panic 后把任务落成 interrupted，让任务页可以手动续跑。
func (w *Watcher) executeTaskSafely(id int64) {
	defer func() {
		if rec := recover(); rec != nil {
			logger.Sugar.Errorw("[心灵] 办公任务执行 panic 已恢复", "task", id, "panic", rec)
			if t, err := w.store.TaskByID(id); err == nil && t != nil && t.Status == TaskRunning {
				t.Status = TaskInterrupted
				t.LastError = fmt.Sprintf("执行器 panic: %v", rec)
				if uerr := w.store.UpdateTask(t); uerr != nil {
					logger.Sugar.Errorw("[心灵] panic 后落 interrupted 失败", "task", id, "error", uerr)
				}
			}
		}
	}()
	w.executeTask(id)
}

// EnqueueTask 创建任务并入队，立即返回任务号。
func (w *Watcher) EnqueueTask(spec TaskSpec) (int64, error) {
	return w.enqueueTask(spec, false)
}

// StartWorkTask 聊天侧委派入口：只入队，立即返回任务号，做完再回传来源群。
// workspace 是本地聊天选定的办公区绝对路径；空表示沿用心灵默认办公目录。
func (w *Watcher) StartWorkTask(groupID, goal, requester, workspace string, attachments []string) (int64, error) {
	return w.EnqueueTask(TaskSpec{
		Origin:      TaskOriginChat,
		SourceGroup: groupID,
		Goal:        goal,
		Requester:   requester,
		Brief:       TaskBrief{Objective: goal, Workspace: strings.TrimSpace(workspace)},
		Budget:      w.officeTaskBudget(),
		Attachments: attachments,
	})
}

// attachTaskInputs 把聊天里一起发来的图片下载到任务目录，并写进工单 inputs。
// 下载失败不阻断任务：执行器会按"缺素材"收尾，而不是拿着"图片2"满目录乱找。
func (w *Watcher) attachTaskInputs(t *WorkTask, brief *TaskBrief, base *Sandbox, urls []string) {
	if t == nil || brief == nil || base == nil || len(urls) == 0 {
		return
	}
	if t.Origin != TaskOriginChat || strings.TrimSpace(brief.Workspace) != "" {
		return
	}
	sub, err := base.Sub(fmt.Sprintf("%s/%d", dirOfficeTasks, t.ID))
	if err != nil {
		logger.Sugar.Warnw("[心灵] 附件落点不可用", "task", t.ID, "error", err)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var rels []string
	for _, u := range urls {
		u = strings.TrimSpace(u)
		if u == "" {
			continue
		}
		rel, _, _, derr := sub.Download(ctx, u)
		if derr != nil {
			logger.Sugar.Warnw("[心灵] 附件下载失败", "task", t.ID, "url", truncateRunes(u, 80), "error", derr)
			continue
		}
		rels = append(rels, rel)
	}
	if len(rels) == 0 {
		return
	}
	brief.Inputs = appendUniqueStrings(brief.Inputs, rels...)
	brief.Objective += "\n输入素材已经下载到工作目录：" + strings.Join(rels, "、") + "（用 read_image 看，不要再满目录找）。"
	t.Brief = brief.Encode()
	if err := w.store.UpdateTaskBrief(t.ID, t.Brief); err != nil {
		logger.Sugar.Warnw("[心灵] 附件工单回写失败", "task", t.ID, "error", err)
	}
}

// Tasks 列出任务（status 为空表示全部）。
func (w *Watcher) Tasks(status string, limit int) ([]WorkTask, error) {
	return w.store.Tasks(status, limit)
}

// TaskDetail 返回任务本体 + 解析后的步骤台账与产物列表。
func (w *Watcher) TaskDetail(id int64) (map[string]any, error) {
	t, err := w.store.TaskByID(id)
	if err != nil || t == nil {
		return nil, err
	}
	// 列表字段一律返回空数组而不是 null：旧数据的 JSON 里可能直接存的是 "null"，
	// 反序列化后会得到 nil slice，前端读 .length 就会报 "Cannot read properties of null"。
	steps := []StepRecord{}
	if strings.TrimSpace(t.Steps) != "" {
		_ = json.Unmarshal([]byte(t.Steps), &steps)
		if steps == nil {
			steps = []StepRecord{}
		}
	}
	arts := []string{}
	if strings.TrimSpace(t.Artifacts) != "" {
		_ = json.Unmarshal([]byte(t.Artifacts), &arts)
		if arts == nil {
			arts = []string{}
		}
	}
	points := []string{}
	if strings.TrimSpace(t.KeyPoints) != "" {
		_ = json.Unmarshal([]byte(t.KeyPoints), &points)
		if points == nil {
			points = []string{}
		}
	}
	workspace := ""
	if brief := ParseTaskBrief(t.Brief); strings.TrimSpace(brief.Workspace) != "" {
		workspace = brief.Workspace
	} else if t.Origin == TaskOriginChat {
		workspace = fmt.Sprintf("%s/%d", dirOfficeTasks, t.ID)
	}
	return map[string]any{
		"task":       t,
		"brief":      ParseTaskBrief(t.Brief),
		"plan":       ParseTaskPlan(t.Acceptance),
		"verdict":    ParseResultCard(t.Verdict),
		"steps":      steps,
		"artifacts":  arts,
		"key_points": points,
		"feeling":    t.Feeling,
		"draft":      t.Draft,
		"workspace":  workspace,
	}, nil
}

// WaitTask 等一个已经入队的任务出结果，最多等 timeoutSec 秒。
// 超时不代表失败：任务还在后台跑，调用方先回一句，做完会再通知。
func (w *Watcher) WaitTask(taskID int64, timeoutSec int) (string, []string, error) {
	if timeoutSec <= 0 || timeoutSec > 60 {
		timeoutSec = 30
	}
	if t, _ := w.store.TaskByID(taskID); t != nil {
		if done, summary, arts, err := taskOutcomeFromRow(t); done {
			return summary, arts, err
		}
	}
	ch := make(chan taskOutcome, 1)
	w.taskWaitMu.Lock()
	if w.taskWait == nil {
		w.taskWait = make(map[int64]chan taskOutcome)
	}
	w.taskWait[taskID] = ch
	w.taskWaitMu.Unlock()

	// 注册后再查一次，堵住"刚好在两次检查之间跑完"的窗口。
	if t, _ := w.store.TaskByID(taskID); t != nil {
		if done, summary, arts, err := taskOutcomeFromRow(t); done {
			w.taskWaitMu.Lock()
			if cur, ok := w.taskWait[taskID]; ok && cur == ch {
				delete(w.taskWait, taskID)
			}
			w.taskWaitMu.Unlock()
			return summary, arts, err
		}
	}

	timer := time.NewTimer(time.Duration(timeoutSec) * time.Second)
	defer timer.Stop()
	select {
	case out := <-ch:
		if out.Err != nil {
			return "", nil, out.Err
		}
		if out.Task == nil {
			return "", nil, fmt.Errorf("任务没有返回结果")
		}
		return out.Task.Summary, out.Task.Artifacts, nil
	case <-timer.C:
		w.taskWaitMu.Lock()
		if cur, ok := w.taskWait[taskID]; ok && cur == ch {
			delete(w.taskWait, taskID)
		}
		w.taskWaitMu.Unlock()
		return "", nil, fmt.Errorf("还在做（任务 #%d），先回她一句，做完会自己来通知", taskID)
	}
}

// taskOutcomeFromRow 把已结束的任务行转成结果；未结束返回 done=false。
func taskOutcomeFromRow(t *WorkTask) (bool, string, []string, error) {
	switch t.Status {
	case TaskDone:
		return true, t.Result, parseArtifactsJSON(t.Artifacts), nil
	case TaskFailed:
		return true, "", nil, fmt.Errorf("%s", t.LastError)
	case TaskAbandoned:
		return true, "", nil, fmt.Errorf("任务已被放弃")
	case TaskInterrupted:
		return true, "", nil, fmt.Errorf("任务中断了，可以在心灵页让它接着做")
	}
	return false, "", nil, nil
}

// taskKeyPointsRaw 保证入库的 key_points 是合法 JSON 数组，旧数据为空时写 []。
func taskKeyPointsRaw(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "[]"
	}
	return raw
}

func parseArtifactsJSON(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var arts []string
	_ = json.Unmarshal([]byte(raw), &arts)
	return arts
}

// LatestUnfinishedTaskID 找某个群最近一次没做完的办公任务（失败/中断）。
// 群里说"继续"时用它定位接着做哪一件。
func (s *Store) LatestUnfinishedTaskID(groupID string) (int64, error) {
	row := s.db.QueryRow(
		`SELECT id FROM psyche_tasks WHERE source_group=? AND status IN (?,?) ORDER BY id DESC LIMIT 1`,
		groupID, TaskFailed, TaskInterrupted)
	var id int64
	err := row.Scan(&id)
	if err == sql.ErrNoRows {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return id, nil
}

// ResumeWorkTask 把本群最近一件没做完的任务重新排队；没有就返回 0。
func (w *Watcher) ResumeWorkTask(groupID string) (int64, error) {
	groupID = strings.TrimSpace(groupID)
	if groupID == "" {
		return 0, fmt.Errorf("没有群号，不知道该接着做哪件")
	}
	id, err := w.store.LatestUnfinishedTaskID(groupID)
	if err != nil || id == 0 {
		return 0, err
	}
	return id, w.ResumeTask(id)
}

// ResumeTask 把中断/失败/已放弃的任务重新排队；正在跑的不能重排。
func (w *Watcher) ResumeTask(id int64) error {
	t, err := w.store.TaskByID(id)
	if err != nil {
		return err
	}
	if t == nil {
		return fmt.Errorf("任务不存在")
	}
	if t.Status == TaskRunning {
		return fmt.Errorf("任务正在跑，先等它结束")
	}
	t.Status = TaskQueued
	t.LastError = ""
	t.FinishedAt = 0
	if err := w.store.UpdateTask(t); err != nil {
		return err
	}
	w.pushTask(id)
	return nil
}

// AbandonTask 放弃一个任务。还没开始的直接改状态；正在跑的通过取消入口中断，
// 执行器会在下一个模型/工具边界停下并落成 abandoned。
func (w *Watcher) AbandonTask(id int64) error {
	t, err := w.store.TaskByID(id)
	if err != nil {
		return err
	}
	if t == nil {
		return fmt.Errorf("任务不存在")
	}
	if t.Status == TaskRunning {
		w.taskCancelMu.Lock()
		cancel := w.taskCancel[id]
		w.taskCancelMu.Unlock()
		if cancel == nil {
			return fmt.Errorf("任务正在启动，稍后再试")
		}
		cancel(errTaskAbandoned)
		return nil
	}
	if t.Status == TaskDone || t.Status == TaskAbandoned {
		return fmt.Errorf("任务已经结束（%s）", t.Status)
	}
	t.Status = TaskAbandoned
	return w.store.UpdateTask(t)
}

// DeleteTask 删除任务记录，并把它自己的工作区目录一起删掉。
// 正在跑的任务不能删：目录可能还在被写。
func (w *Watcher) DeleteTask(id int64) error {
	t, err := w.store.TaskByID(id)
	if err != nil {
		return err
	}
	if t == nil {
		return fmt.Errorf("任务不存在")
	}
	if t.Status == TaskRunning {
		return fmt.Errorf("任务正在跑，先等它结束再删")
	}
	if err := w.store.DeleteTask(id); err != nil {
		return err
	}
	// 删除一条任务等于"这件事我不想再看到"：挂着的愿望必须一起停下来，
	// 否则推进器下一跳会原样再开一轮，看起来就像"删了还在"。
	if t.WishID > 0 {
		// 已经结束的愿望不用动；只有还在跑的愿望需要停下来。
		if wv, werr := w.store.WishByID(t.WishID); werr == nil && wv != nil &&
			(wv.Status == "active" || wv.Status == "blocked") {
			if err := w.store.UpdateWish(t.WishID, "paused", ""); err != nil {
				logger.Sugar.Warnw("[心灵] 删除任务时暂停愿望失败", "task", id, "wish", t.WishID, "error", err)
			} else {
				w.addThought("wish", "你删掉了这条任务，我先把它对应的愿望收起来；想接着做再去愿望页恢复。")
			}
		}
	}
	// 群聊委托的产物都在 office/tasks/<id> 工作区里，随目录一起删。
	// 她自己想做的任务产物是"她的生活"，只删任务记录，不动家目录里的东西。
	if t.Origin == TaskOriginChat {
		w.removeTaskWorkspace(id)
	}
	return nil
}

// removeTaskWorkspace 删除 office/tasks/<id>。路径必须过沙箱 Resolve，不能删到家目录外面。
func (w *Watcher) removeTaskWorkspace(id int64) {
	w.stateMu.Lock()
	box := w.lifeSandbox
	w.stateMu.Unlock()
	if box == nil {
		return
	}
	rel := fmt.Sprintf("%s/%d", dirOfficeTasks, id)
	p, err := box.Resolve(rel)
	if err != nil {
		return
	}
	if err := os.RemoveAll(p); err != nil {
		logger.Sugar.Warnw("[心灵] 删除任务工作区失败", "id", id, "error", err)
	}
}

func (w *Watcher) pushTask(id int64) {
	select {
	case w.taskCh <- id:
	default:
		go func() { w.taskCh <- id }()
	}
}

// RunTaskSync 入队并等待结果；ctx 到期时任务继续在后台跑，只是调用方不等了。
func (w *Watcher) RunTaskSync(ctx context.Context, spec TaskSpec) (*LifeTask, error) {
	id, ch, err := w.enqueueTaskWithWaiter(spec)
	if err != nil {
		return nil, err
	}
	_ = id
	select {
	case out := <-ch:
		return out.Task, out.Err
	case <-ctx.Done():
		// 调用方不等了，但任务继续在后台跑；清掉等待位，避免泄漏。
		w.taskWaitMu.Lock()
		if cur, ok := w.taskWait[id]; ok && cur == ch {
			delete(w.taskWait, id)
		}
		w.taskWaitMu.Unlock()
		return nil, ctx.Err()
	}
}

func (w *Watcher) enqueueTask(spec TaskSpec, withWaiter bool) (int64, error) {
	id, _, err := w.enqueueTaskInternal(spec, withWaiter)
	return id, err
}

func (w *Watcher) enqueueTaskWithWaiter(spec TaskSpec) (int64, chan taskOutcome, error) {
	return w.enqueueTaskInternal(spec, true)
}

func (w *Watcher) enqueueTaskInternal(spec TaskSpec, withWaiter bool) (int64, chan taskOutcome, error) {
	if !w.Enabled() {
		return 0, nil, ErrDisabled
	}
	w.stateMu.Lock()
	runner, enabled := w.workRunner, w.filesEnabled
	w.stateMu.Unlock()
	if runner == nil || !enabled {
		return 0, nil, fmt.Errorf("办公未启用（没配置办公模型池 office，或文件生活被关闭）")
	}
	goal := strings.TrimSpace(spec.Goal)
	target := strings.TrimSpace(spec.Target)
	if goal == "" {
		goal = target
	}
	if goal == "" {
		return 0, nil, fmt.Errorf("没说要弄明白什么")
	}
	if spec.Origin == "" {
		spec.Origin = TaskOriginPsyche
	}
	w.stateMu.Lock()
	box := w.lifeSandbox
	w.stateMu.Unlock()

	// 工单是心灵→办公唯一的交接物；旧入口没带工单时补一份最小边界，别让执行器裸奔。
	brief := spec.Brief
	if brief.IsZero() {
		brief = legacyBrief(spec.Origin, goal, target)
	}
	if spec.WishID > 0 {
		brief.WishID = spec.WishID
	}
	// 她经常忘记填 wish_id：按项目实体自动挂到已有愿望上，避免任务变成"孤儿"。
	if brief.WishID <= 0 && spec.Origin == TaskOriginPsyche {
		if existing := w.findWishForProject(goal, brief.Why, ""); existing != nil {
			brief.WishID = existing.ID
		}
	}
	// 暂停/结束的愿望不能推进。检查放在自动挂接之后，保证模型显式填 wish_id
	// 和任务自动挂接两条路径都被同一道门挡住，而不是只拦显式那条。
	if brief.WishID > 0 {
		if wish, err := w.store.WishByID(brief.WishID); err == nil && wish != nil && wish.Status != "active" {
			return 0, nil, fmt.Errorf("愿望 #%d「%s」当前状态是%s，不能派任务", wish.ID, wish.Title, wishStatusLabel(wish.Status))
		}
	}
	if brief.Objective == "" {
		brief.Objective = goal
	}
	// 自主任务必须有可核对完成标准：没有 done_when 的目标无法验收，也不该自动派发。
	if spec.Auto && spec.Origin == TaskOriginPsyche && len(brief.DoneWhen) == 0 {
		return 0, nil, fmt.Errorf("自主任务必须带可核对的 done_when")
	}
	// 聊天委托只拦"同一个群同一件活还在做"；自主任务由愿望推进器按轮次控制，不再做任务级准入。
	if spec.Origin == TaskOriginChat {
		if err := w.admitChatTask(spec, brief); err != nil {
			return 0, nil, err
		}
	}
	if err := brief.Normalize(spec.Origin, 0, box); err != nil {
		return 0, nil, fmt.Errorf("工单不合格：%w", err)
	}

	t := &WorkTask{
		Origin:       spec.Origin,
		SourceGroup:  strings.TrimSpace(spec.SourceGroup),
		Requester:    strings.TrimSpace(spec.Requester),
		Goal:         brief.Objective,
		Target:       target,
		Brief:        brief.Encode(),
		WishID:       brief.WishID,
		Status:       TaskQueued,
		BudgetTokens: spec.Budget,
		Acceptance:   "artifact=" + boolStr(needsArtifact(brief.Objective)),
	}
	id, err := w.store.CreateTask(t)
	if err != nil {
		return 0, nil, err
	}
	// 聊天委托的任务在入队时就把自己的根目录建好，后续所有写入都落在这里。
	// 选了办公区的任务直接落到用户目录，不再建 office/tasks/<id>。
	if t.Origin == TaskOriginChat && strings.TrimSpace(brief.Workspace) == "" {
		if box != nil {
			if p, perr := box.Resolve(fmt.Sprintf("%s/%d", dirOfficeTasks, id)); perr == nil {
				_ = os.MkdirAll(p, 0o755)
			}
		}
	}
	// 聊天里带过来的图片：下载进任务目录并写进工单，办公直接 read_image，
	// 不用拿"图片2"这种编号去满目录找。
	if len(spec.Attachments) > 0 {
		w.attachTaskInputs(t, &brief, box, spec.Attachments)
	}
	var ch chan taskOutcome
	if withWaiter {
		ch = make(chan taskOutcome, 1)
		w.taskWaitMu.Lock()
		if w.taskWait == nil {
			w.taskWait = make(map[int64]chan taskOutcome)
		}
		w.taskWait[id] = ch
		w.taskWaitMu.Unlock()
	}
	w.pushTask(id)
	logger.Sugar.Infow("[心灵] 办公任务入队", "id", id, "origin", t.Origin, "goal", truncateRunes(goal, 60))
	return id, ch, nil
}

func (w *Watcher) executeTask(id int64) {
	t, err := w.store.TaskByID(id)
	if err != nil || t == nil {
		logger.Sugar.Warnw("[心灵] 任务不存在", "id", id, "error", err)
		w.notifyTaskWaiters(id, nil, fmt.Errorf("任务不存在"))
		return
	}
	if t.Status != TaskQueued && t.Status != TaskInterrupted {
		w.notifyTaskWaiters(id, nil, fmt.Errorf("任务状态是 %s，不能执行", t.Status))
		return
	}
	if !w.Enabled() {
		// 心灵关着：任务先挂着，等她被重新打开再跑，不白白花预算。
		t.Status = TaskInterrupted
		_ = w.store.UpdateTask(t)
		w.notifyTaskWaiters(id, nil, ErrDisabled)
		return
	}
	// 单任务总预算：续段不能重新领一份。以前这里每段都重置成 60k，
	// 于是一件活能跑 6 段、36 万 token（#94/#97）。
	// 资源预算属于整件活，不是每轮重新发钱。这里改成"整件活一个池子"。
	taskBudget := t.BudgetTokens
	if taskBudget <= 0 {
		taskBudget = w.officeTaskBudget()
	}
	// 这件活的池子只记一次，不在这里放大：1.5 倍的余量只作用于"这一段的可用额"。
	// 以前把放大后的值写回 BudgetTokens，进程在 attempts++ 之前被重启就会再放大一次，
	// #99 的 60k 就是这样一路涨到 202.5k 的。
	t.BudgetTokens = taskBudget
	// 前面几段花掉的要从同一个池子里扣掉，剩下的才是这一段能用的。
	left := taskBudget - t.TokensUsed
	if left < 3000 {
		// 这件活的预算用光了：不能再靠"明天再开一段"续命，留交接等人决定。
		t.Status = TaskInterrupted
		t.LastError = fmt.Sprintf("单任务预算用完了（已用 %d / %d token）", t.TokensUsed, taskBudget)
		_ = w.store.UpdateTask(t)
		w.notifyTaskWaiters(id, nil, fmt.Errorf("%s", t.LastError))
		logger.Sugar.Infow("[心灵] 单任务预算用完，停止续跑", "id", id, "used", t.TokensUsed, "budget", taskBudget)
		return
	}
	segmentBudget := left
	// 项目/写文件/auto 第一次开段多给 1.5 倍余量（读→改→验证），只读任务不加倍。
	if t.Attempts == 0 {
		if b := ParseTaskBrief(t.Brief); b.Mode == TaskModeProject || b.Mode == TaskModeAuto || b.Mode == TaskModeWrite {
			if bigger := left * 3 / 2; bigger > left {
				segmentBudget = bigger
			}
		}
	}
	if remaining := w.remainingBudget(); remaining < segmentBudget {
		segmentBudget = remaining
	}
	if remaining := w.remainingBudget(); remaining < 3000 {
		// 不是这件活用完了，是今天整体没钱了：退回排队，额度重置后由心跳接着捡起来。
		// 以前这里落成 interrupted，聊天托的事就永久卡住——#99 跟群里说了"正在做"，
		// 实际上一次都没跑，第二天也不会自己开始。
		t.Status = TaskQueued
		t.LastError = "今天的额度不够跑这个任务了，额度重置后自动接着做"
		_ = w.store.UpdateTask(t)
		w.notifyTaskWaiters(id, nil, fmt.Errorf("%s", t.LastError))
		return
	}

	t.Status = TaskRunning
	t.StartedAt = nowUnix()
	t.Attempts++
	t.segmentBudget = segmentBudget
	_ = w.store.UpdateTask(t)

	// 单条终端命令最多可跑 600 秒，任务里可能连续跑多次；任务级上限要留出足够余量，
	// 不能让第一条长命令就把整段任务的 context 用光。
	baseCtx, cancelCause := context.WithCancelCause(context.Background())
	ctx, cancelTimeout := context.WithTimeout(baseCtx, 30*time.Minute)
	defer cancelTimeout()
	defer cancelCause(nil)
	w.taskCancelMu.Lock()
	if w.taskCancel == nil {
		w.taskCancel = make(map[int64]context.CancelCauseFunc)
	}
	w.taskCancel[id] = cancelCause
	w.taskCancelMu.Unlock()
	defer func() {
		w.taskCancelMu.Lock()
		delete(w.taskCancel, id)
		w.taskCancelMu.Unlock()
	}()

	// 让"正在做"反映办公任务：她正在弄这件事时，心跳不会同时再起一个生活活动。
	// 如果当前已经有活动（比如正在看片），不抢状态，只等任务结束后写"刚刚"。
	activityTitle := firstLine(t.Goal)
	startedActivity := false
	if st := w.store.Current(); st.ActivityKind == "" {
		if err := w.store.BeginActivity("file", activityTitle, 0); err == nil {
			startedActivity = true
		}
	}

	task, runErr := w.runTaskCore(ctx, t)
	// 本段 token 一结束就记账：成功、失败、人为放弃、后续续跑都不会重复记。
	// 交付记录里不再带 tokens，避免同一笔用量在 psyche_acts 里出现两次。
	segmentTokens := w.recordTaskTokens(task)
	if startedActivity {
		if runErr != nil {
			_ = w.store.FailActivity(firstLine(runErr.Error()))
		} else if task == nil {
			_ = w.store.FailActivity("任务没有返回结果")
		} else {
			_ = w.store.FinishTaskActivity("file", activityTitle, task.Summary, task.Feeling)
		}
	}
	// 重新读一次：步骤台账是执行过程中追加的，手里的 t 还是开始前的快照，
	// 直接用会把 steps/step_no 写回空值，任务详情就再也看不到步骤了。
	if fresh, ferr := w.store.TaskByID(id); ferr == nil && fresh != nil {
		t = fresh
	}
	// 人为放弃：不走失败/交付流程，保留已经写出的步骤和产物，状态落成 abandoned。
	if errors.Is(context.Cause(ctx), errTaskAbandoned) {
		t.Status = TaskAbandoned
		t.LastError = errTaskAbandoned.Error()
		t.TokensUsed += segmentTokens
		addSegmentUsage(t, task)
		t.FinishedAt = nowUnix()
		_ = w.store.UpdateTask(t)
		logger.Sugar.Infow("[心灵] 办公任务已放弃", "id", id, "step", t.StepNo, "tokens", segmentTokens)
		w.notifyTaskWaiters(id, nil, errTaskAbandoned)
		return
	}
	// 分段续跑时，前面几段写好的文件也要带上：最终交付/失败打包都按全部产物算。
	if task != nil {
		if raw := strings.TrimSpace(t.Artifacts); raw != "" {
			var prev []string
			if json.Unmarshal([]byte(raw), &prev) == nil && len(prev) > 0 {
				task.Artifacts = appendUniqueStrings(prev, task.Artifacts...)
			}
		}
	}
	now := nowUnix()
	card := ResultCard{TaskID: id}
	if runErr != nil {
		t.Status = TaskFailed
		t.LastError = runErr.Error()
		card.Verdict = "failed"
		card.FailureCode = failureCodeFor(runErr)
		card.NextHint = firstLine(runErr.Error())
		if task != nil {
			t.TokensUsed += segmentTokens
			addSegmentUsage(t, task)
			card.Summary = task.Summary
			card.Artifacts = task.Artifacts
			// 失败也保留已写出来的文件，下一次续接/分享能看到真实产物。
			if len(task.Artifacts) > 0 {
				if raw, err := json.Marshal(task.Artifacts); err == nil {
					t.Artifacts = string(raw)
				}
			}
			if task.FailureCode != "" {
				card.FailureCode = task.FailureCode
			}
			if len(task.Missing) > 0 {
				card.Missing = task.Missing
			}
		}
	} else {
		t.Status = TaskDone
		t.Title = task.Title
		t.Result = task.Summary
		t.TokensUsed += segmentTokens
		addSegmentUsage(t, task)
		t.Feeling = task.Feeling
		t.Draft = task.Draft
		card.Verdict = task.Verdict
		if card.Verdict == "" {
			card.Verdict = "done"
		}
		card.Title = task.Title
		card.Summary = task.Summary
		card.Artifacts = task.Artifacts
		card.Missing = task.Missing
		card.FailureCode = task.FailureCode
		card.NextHint = task.NextHint
		card.Checks = task.Checks
		card.Changes = task.Changes
		if raw, err := json.Marshal(task.Artifacts); err == nil {
			t.Artifacts = string(raw)
		}
		if raw, err := json.Marshal(task.KeyPoints); err == nil {
			t.KeyPoints = taskKeyPointsRaw(string(raw))
		}
	}
	if task != nil && !task.Plan.IsZero() {
		t.Acceptance = task.Plan.Encode()
	}
	if len(card.Artifacts) > 0 {
		card.Deliverable = card.Artifacts[0]
	}
	if task != nil && task.Deliverable != "" {
		card.Deliverable = task.Deliverable
	}
	if task != nil && len(task.Deliverables) > 0 {
		card.Deliverable = task.Deliverables[0]
	}
	if card.Deliverable == "" {
		if b := ParseTaskBrief(t.Brief); b.Deliverable != "" {
			card.Deliverable = b.Deliverable
		}
	}
	t.Verdict = card.Encode()
	t.FailureCode = card.FailureCode
	t.FinishedAt = now
	// 只做到一半（partial/blocked）不能记成 done：任务列表和下一次思考都靠状态判断"还欠活"。
	if t.Status == TaskDone && card.Verdict != "done" {
		t.Status = TaskInterrupted
		t.FinishedAt = 0
		t.LastError = "这一段只做到了 " + card.Verdict
	}
	_ = w.store.UpdateTask(t)

	// 办公一轮就结束：做没做完都只交报告，下一轮由愿望推进器决定。
	w.deliverTaskResult(t, task, runErr)
	w.notifyTaskWaiters(id, task, runErr)
}

// recordTaskTokens 把本段 office 执行消耗的 token 记进当日预算，返回计入的金额。
// 每段只记一次；续跑/放弃/失败都按本段 token 记账，交付记录不再重复带 tokens。
func (w *Watcher) recordTaskTokens(task *LifeTask) int {
	if task == nil || task.Tokens <= 0 {
		return 0
	}
	// 记账按缓存折算后的 billed 走：Tokens 是每轮重复发送的原始 prompt 总和，
	// 直接拿它当消费会把手册一样的重复上下文算成真金白银，任务会被误判超支。
	used := task.BilledTokens
	if used <= 0 {
		used = task.Tokens
	}
	w.recordUsage("file", used)
	if task.BilledTokens > 0 && task.Tokens != task.BilledTokens {
		logger.Sugar.Debugw("[心灵] 任务用量记账", "gross", task.Tokens, "billed", used,
			"cache_hit", task.CacheHitTokens)
	}
	return used
}

// addSegmentUsage 把这一段的 prompt 与缓存命中 token 累加进任务台账。
// TokensUsed 记的是按缓存折算后的花费，这两个字段只用于展示缓存命中率。
func addSegmentUsage(t *WorkTask, task *LifeTask) {
	if t == nil || task == nil {
		return
	}
	t.PromptTokens += task.PromptTokens
	t.CacheHitTokens += task.CacheHitTokens
}

// CountTasksByWishSince 统计某个愿望从某个时间点起创建的任务数（愿望轮次限速用）。
func (s *Store) CountTasksByWishSince(wishID, since int64) (int, error) {
	var n int
	err := s.db.QueryRow(
		`SELECT COUNT(1) FROM psyche_tasks WHERE wish_id=? AND created_at>=?`, wishID, since).Scan(&n)
	return n, err
}

// wishAdvanceFailCooldown 自动派活失败后同一个愿望的冷却。
const wishAdvanceFailCooldown = 15 * time.Minute

func (w *Watcher) wishAdvanceFailed(wishID int64) bool {
	w.stateMu.Lock()
	at := w.wishAdvanceFail[wishID]
	w.stateMu.Unlock()
	return at > 0 && time.Since(time.Unix(at, 0)) < wishAdvanceFailCooldown
}

func (w *Watcher) noteWishAdvanceFail(wishID int64) {
	w.stateMu.Lock()
	if w.wishAdvanceFail == nil {
		w.wishAdvanceFail = map[int64]int64{}
	}
	w.wishAdvanceFail[wishID] = time.Now().Unix()
	w.stateMu.Unlock()
}

// wishAdvanceBrief 把愿望翻译成一份最小工单：说清要做什么、这一轮往哪个方向做、怎么算做完。
// "上次做到哪/还欠什么"由任务层从上一件任务的结果卡带进来，不在这里重复。
func wishAdvanceBrief(wv *Wish) TaskBrief {
	why := strings.TrimSpace(wv.Direction)
	if why == "" {
		why = strings.TrimSpace(wv.Detail)
	}
	done := make([]string, 0, 1)
	if d := strings.TrimSpace(wv.DoneCondition); d != "" {
		done = append(done, d)
	} else {
		done = defaultDoneWhen(TaskModeAuto)
	}
	return TaskBrief{
		Objective: strings.TrimSpace(wv.Title),
		Why:       why,
		Mode:      TaskModeAuto,
		DoneWhen:  done,
	}
}

// enqueueWishAdvance 把一个愿望推进一步：派一件它自己的活，工单只写目标，文件交给办公规划。
// 愿望已经有自己的项目目录时就把这一段放进项目里：规划阶段能看到真实文件和进度，
// 不会在空工作区里定不出交付物（#93 就是这么被判成 plan_failed 的）。
func (w *Watcher) enqueueWishAdvance(wv *Wish) (int64, error) {
	if wv == nil {
		return 0, fmt.Errorf("没有要推进的愿望")
	}
	// 排队期间愿望可能已经被暂停/删除：不能在执行意图时不看状态就开轮。
	if wv.Status != "active" {
		return 0, fmt.Errorf("愿望已经%s，这一轮不推进", statusCN(wv.Status))
	}
	brief := wishAdvanceBrief(wv)
	w.stateMu.Lock()
	box := w.lifeSandbox
	w.stateMu.Unlock()
	if box != nil {
		brief.ProjectDir = findProjectByWish(box, dirLifeProjects, wv.ID)
	}
	id, err := w.EnqueueTask(TaskSpec{
		Origin: TaskOriginPsyche,
		Goal:   strings.TrimSpace(wv.Title),
		Brief:  brief,
		WishID: wv.ID,
		Budget: w.officeTaskBudget(),
		Auto:   true,
	})
	if err != nil {
		return 0, err
	}
	if err := w.store.MarkWishRound(wv.ID, time.Now().Unix()); err != nil {
		logger.Sugar.Warnw("[心灵] 愿望轮次记账失败", "wish", wv.ID, "error", err)
	}
	// 方向是"下一轮"的：这一轮已经带着它开跑了，清掉，别让后面每一轮都重复同一句。
	if err := w.store.ClearWishDirection(wv.ID); err != nil {
		logger.Sugar.Warnw("[心灵] 愿望方向清理失败", "wish", wv.ID, "error", err)
	}
	return id, nil
}

// minContinueBudget 剩余额度低于这个值就不再自动开下一段：先收尾、写交接文档，
// 把剩下的留给下一天或人工继续，避免开了一段又跑不完。
const minContinueBudget = 15000

// goalSimilarity 粗略判断两个目标是不是"同一件活换个说法"。
// 只看能定位到这件的实体：文件名/标识符和数字（242 行、242-246 这种）。
// 不按整句相似度算——中文换个说法字面差很远，但文件还是那个文件。
func goalSimilarity(a, b string) float64 {
	identsA, numsA := goalEntities(a)
	identsB, numsB := goalEntities(b)
	sharedIdent, sharedNum := 0, 0
	for k := range identsA {
		if identsB[k] {
			sharedIdent++
		}
	}
	for k := range numsA {
		if numsB[k] {
			sharedNum++
		}
	}
	if sharedIdent == 0 && sharedNum == 0 {
		return 0
	}
	if sharedIdent >= 2 || (sharedIdent >= 1 && sharedNum >= 1) || sharedNum >= 2 {
		return 1
	}
	return 0.2
}

// goalEntities 抽出目标里的"实体词"：英文标识符/文件名，以及 2 位以上的数字。
func goalEntities(s string) (idents, nums map[string]bool) {
	idents = map[string]bool{}
	nums = map[string]bool{}
	lower := strings.ToLower(s)
	var token []rune
	flush := func() {
		if len(token) == 0 {
			return
		}
		t := string(token)
		token = token[:0]
		hasLetter := false
		for _, r := range t {
			if r >= 'a' && r <= 'z' {
				hasLetter = true
				break
			}
		}
		if hasLetter && len([]rune(t)) >= 4 {
			idents[t] = true
		}
	}
	for _, r := range lower {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '.' || r == '-' {
			token = append(token, r)
			continue
		}
		flush()
	}
	flush()
	// 数字串单独扫一遍：242 和 242-246 都算命中 242。
	for _, field := range strings.FieldsFunc(lower, func(r rune) bool {
		return !(r >= '0' && r <= '9')
	}) {
		if len(field) >= 2 {
			nums[field] = true
		}
	}
	return idents, nums
}

// prevTriedActions 从历次步骤里提炼两件事：已经失败过的动作、已经读过的内容。
// 续跑时写进交接提示，避免下一段把同样的路再走一遍。
func prevTriedActions(steps []StepRecord, maxFail, maxRead int) (failures, reads []string) {
	succeeded := map[string]bool{}
	for _, s := range steps {
		if s.OK {
			succeeded[s.Tool+"|"+s.Args] = true
		}
	}
	seenF := map[string]bool{}
	seenR := map[string]bool{}
	for i := len(steps) - 1; i >= 0; i-- {
		s := steps[i]
		if s.Tool == "" || s.Tool == "submit_result" || s.Tool == "present" || s.Tool == "todo_write" {
			continue
		}
		if !s.OK {
			// 后来成功过的动作不算"死路"，别吓住下一段。
			if succeeded[s.Tool+"|"+s.Args] {
				continue
			}
			key := cleanText(s.Tool+" "+s.Args, 100)
			if key != "" && !seenF[key] && len(failures) < maxFail {
				seenF[key] = true
				failures = append(failures, key)
			}
			continue
		}
		if s.Tool == "read_file" && s.Args != "" && len(reads) < maxRead {
			key := cleanText(s.Args, 80)
			if key != "" && !seenR[key] {
				seenR[key] = true
				reads = append(reads, key)
			}
		}
	}
	return failures, reads
}

// prevFailureKeys 给执行器做"上一段失败过的动作"前缀匹配，返回"工具|参数前120字"。
// 只保留从来没成功过的动作；后来成功过的不算死路。
func prevFailureKeys(steps []StepRecord, limit int) []string {
	succeeded := map[string]bool{}
	for _, s := range steps {
		if s.OK {
			succeeded[s.Tool+"|"+s.Args] = true
		}
	}
	seen := map[string]bool{}
	var out []string
	for i := len(steps) - 1; i >= 0 && len(out) < limit; i-- {
		s := steps[i]
		if s.OK || s.Tool == "" || s.Tool == "submit_result" {
			continue
		}
		if succeeded[s.Tool+"|"+s.Args] {
			continue
		}
		key := s.Tool + "|" + s.Args
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, key)
	}
	return out
}

func (w *Watcher) notifyTaskWaiters(id int64, task *LifeTask, err error) {
	w.taskWaitMu.Lock()
	ch, ok := w.taskWait[id]
	if ok {
		delete(w.taskWait, id)
	}
	w.taskWaitMu.Unlock()
	if !ok || ch == nil {
		return
	}
	delivered := false
	select {
	case ch <- taskOutcome{Task: task, Err: err}:
		delivered = true
	default:
	}
	if !delivered {
		return
	}
	// WaitTask 已经当场拿到结果：记一笔，后续 notifyTaskDone 不再重复发一次。
	w.taskWaitMu.Lock()
	if w.taskWaited == nil {
		w.taskWaited = make(map[int64]bool)
	}
	w.taskWaited[id] = true
	w.taskWaitMu.Unlock()
}

// consumeTaskWaited 判断这个任务是否已被 WaitTask 当场消费；是则删掉标记返回 true。
func (w *Watcher) consumeTaskWaited(id int64) bool {
	w.taskWaitMu.Lock()
	defer w.taskWaitMu.Unlock()
	if !w.taskWaited[id] {
		return false
	}
	delete(w.taskWaited, id)
	return true
}

func (w *Watcher) runTaskCore(ctx context.Context, t *WorkTask) (*LifeTask, error) {
	w.stateMu.Lock()
	runner, enabled := w.workRunner, w.filesEnabled
	w.stateMu.Unlock()
	if runner == nil || !enabled {
		return nil, fmt.Errorf("办公未启用（没配置办公模型池 office，或文件生活被关闭）")
	}

	goal := strings.TrimSpace(t.Goal)
	target := strings.TrimSpace(t.Target)
	switch strings.ToLower(target) {
	case "n/a", "na", "none", "null", "-", "无", "暂无":
		target = ""
	}

	// 工单是唯一的执行依据：目标不再和链接拼在一起，链接只作为工单里的参考字段。
	brief := ParseTaskBrief(t.Brief)
	if brief.IsZero() {
		brief = legacyBrief(t.Origin, goal, target)
	}
	if brief.Objective == "" {
		brief.Objective = goal
	}

	// 群文件/待看链接：用 file_id 换新鲜直链再下，换不到就退回原链接。
	// 只有工单明确点名这条链接，或群委托本身就是为这个文件而来时，才去换。
	if brief.ReferenceURL != "" || (t.Origin == TaskOriginChat && target != "") {
		probe := brief.ReferenceURL
		if probe == "" {
			probe = target
		}
		if fresh, rerr := w.refreshFileURL(probe); rerr != nil {
			logger.Sugar.Warnw("[心灵] 换新鲜下载链接失败", "target", probe, "error", rerr)
		} else if fresh != "" {
			brief.ReferenceURL = fresh
		}
	}

	// 群聊里的后续请求（"把刚才那个文件修一下"）要把上一件任务的产物带进来，
	// 否则每个任务目录都是空的，下一次根本看不到上一次写的文件。
	w.carryOverChatInputs(t, &brief)

	workspace := strings.TrimSpace(brief.Workspace)
	workdir := ""
	if t.Origin == TaskOriginChat && workspace == "" {
		// 未选办公区时，聊天委托的任务隔离到 office/tasks/<id>；选定了办公区则直接落到用户目录。
		workdir = fmt.Sprintf("%s/%d", dirOfficeTasks, t.ID)
	}
	// 她自己分享时要填 target_group；只把最近聊过的群列出来，模型才写得出群号/群名。
	groupHint := ""
	if t.Origin != TaskOriginChat {
		groupHint = w.groupDirectory(8)
	}
	// 分段续跑：告诉这一段上次做到哪、还欠什么，避免从头重做。
	resumeNote := ""
	var resumePlan *TaskPlan
	var prevArts []string
	if raw := strings.TrimSpace(t.Artifacts); raw != "" {
		_ = json.Unmarshal([]byte(raw), &prevArts)
	}
	var prevSteps []StepRecord
	if raw := strings.TrimSpace(t.Steps); raw != "" {
		_ = json.Unmarshal([]byte(raw), &prevSteps)
	}
	if t.Attempts > 1 {
		card := ParseResultCard(t.Verdict)
		parts := []string{fmt.Sprintf("这是第 %d 段（同一件事最多 %d 段）", t.Attempts, w.officeMaxSegments())}
		if s := strings.TrimSpace(card.Summary); s != "" {
			parts = append(parts, "上次做到："+cleanText(s, 200))
		}
		if len(card.Artifacts) > 0 {
			// 用完整相对路径：project_1/main.js 到 project_8/main.js 只有目录不同，
			// 按文件名去重会只剩一个 main.js，下一段就不知道哪些已经写了。
			parts = append(parts, "已经写好的文件："+strings.Join(resumeArtifactPaths(card.Artifacts, 16), "、"))
		}
		if len(card.Missing) > 0 {
			parts = append(parts, "还没做完："+strings.Join(card.Missing, "、"))
		} else if card.Verdict == "partial" {
			parts = append(parts, "上次只做了一部分，按原始需求还有没完成的部分；已经写好的文件不要重做")
		}
		if t.LastError != "" {
			parts = append(parts, "上次卡在："+firstLine(t.LastError))
		}
		// 前几段试过并失败的动作：原样再来一遍只会再撞一次（#94/#95 每段都重跑同一条 node --test）。
		if failures, reads := prevTriedActions(prevSteps, 5, 6); len(failures) > 0 || len(reads) > 0 {
			if len(failures) > 0 {
				parts = append(parts, "前几段已经失败过的做法（不要原样重试）："+strings.Join(failures, "；"))
			}
			if len(reads) > 0 {
				parts = append(parts, "前几段已经读过的内容（除非要确认改动后的新内容，别再整份重读）："+strings.Join(reads, "、"))
			}
		}
		// 续跑段先看工作区现状，不凭上一段的叙述动手。
		parts = append(parts, "以工作区现状为准：先读文件/看目录确认，别只信上一段的说法；做完就按 JSON 收尾，给下一段留清楚交接。")
		resumeNote = strings.Join(parts, "\n")
		// 上一段的计划没装下需求（例如要 10 个只列了 8 个、又没给出缺项）：
		// 不再沿用旧计划，重新规划一次，补上漏掉的文件。
		if card.Verdict == "partial" && len(card.Missing) == 0 {
			resumePlan = nil
		} else if p := ParseTaskPlan(t.Acceptance); !p.IsZero() {
			resumePlan = &p
		}
	}
	// 同一个愿望的下一步：把上一次那件事的结果带进来，像"接着上次做"一样起步，
	// 而不是每开一个任务都从零开始（上一次写过的笔记，下一个任务还去重读）。
	if resumeNote == "" && t.WishID > 0 {
		if prev, perr := w.store.LastTaskByWish(t.WishID); perr == nil && prev != nil && prev.ID != t.ID {
			card := ParseResultCard(prev.Verdict)
			verdict := card.Verdict
			if verdict == "" {
				verdict = prev.Status
			}
			parts := []string{fmt.Sprintf("这是同一个愿望（#%d）的下一步；上一次是任务 #%d（%s）", t.WishID, prev.ID, verdict)}
			if s := strings.TrimSpace(card.Summary); s != "" {
				parts = append(parts, "上次做到："+cleanText(s, 200))
			}
			if len(card.Artifacts) > 0 {
				parts = append(parts, "上次写好的文件："+strings.Join(resumeArtifactPaths(card.Artifacts, 8), "、"))
			}
			if len(card.Missing) > 0 {
				parts = append(parts, "上次还欠："+strings.Join(card.Missing, "、"))
			}
			if card.NextHint != "" {
				parts = append(parts, "上次留下的下一步："+cleanText(card.NextHint, 80))
			}
			parts = append(parts, "接着做：做过的部分不要重做；要看旧内容就先读上面这些文件。")
			resumeNote = strings.Join(parts, "\n")
		}
	}
	// 项目/多文件任务给更长的轮次和工具次数；一次写不完还有下一段接管。
	// 轮次不设固定上限，靠"模型不再调工具"和上下文压力收尾；
	// 这里保留高上限只当安全阀，真正的刹车是缓存折算后的预算。
	maxRounds, maxCalls := lifeMaxRounds, lifeMaxToolCalls
	switch brief.Mode {
	case TaskModeProject:
		maxRounds, maxCalls = 60, 120
	case TaskModeWrite:
		maxRounds, maxCalls = 40, 80
	}
	// 同一个愿望的任务共用一条会话：下一次派发就是在这条会话里接着说，
	// 上一个任务做完、用户又发了一句话；不是另开一段从头 role 一遍。
	threadKey := ""
	if t.WishID > 0 {
		threadKey = fmt.Sprintf("wish-%d", t.WishID)
	}
	// 直接调用（测试/手动）时没有经过 executeTask 的预算计算，退回按整件活剩余算。
	segmentBudget := t.segmentBudget
	if segmentBudget <= 0 {
		segmentBudget = t.BudgetTokens - t.TokensUsed
	}
	opts := &RunOptions{
		Workdir:   workdir,
		Workspace: workspace,
		// 这一段能用的钱 = 整件活还剩多少（首次开段可能多给 1.5 倍），
		// 不是重新领一份 60k。
		BudgetTokens: segmentBudget,
		Origin:       t.Origin,
		Brief:        &brief,
		TaskID:       t.ID,
		ThreadKey:    threadKey,
		// 第一次派发这个愿望的新任务（不是同一任务重开一段）：目标算"新发的一句话"。
		NewThreadTask:  threadKey != "" && t.Attempts <= 1,
		GroupHint:      groupHint,
		GroupID:        strings.TrimSpace(t.SourceGroup),
		MaxRounds:      maxRounds,
		MaxToolCalls:   maxCalls,
		ResumeNote:     resumeNote,
		ResumePlan:     resumePlan,
		PrevArtifacts:  prevArts,
		PrevFailures:   prevFailureKeys(prevSteps, 6),
		PrevTokensUsed: t.TokensUsed,
		OnStep: func(step StepRecord) {
			if err := w.store.AppendTaskStep(t.ID, step); err != nil {
				logger.Sugar.Debugw("[心灵] 步骤落库失败", "id", t.ID, "error", err)
			}
		},
	}
	task, runErr := runner.Run(ctx, brief.Objective, opts)
	// 执行时补齐的项目目录/交付清单写回工单：下一段续跑要复用同一个目录，不能每段新建。
	if enc := brief.Encode(); enc != "" && enc != t.Brief {
		if err := w.store.UpdateTaskBrief(t.ID, enc); err != nil {
			logger.Sugar.Debugw("[心灵] 工单回写失败", "id", t.ID, "error", err)
		}
	}
	return task, runErr
}

// carryOverChatInputs 群聊续接：需求里点名的文件如果在上一次任务里产出过，
// 就复制到本任务目录并加进只读输入，避免"修正刚才那个文件"变成空目录里找文件。
func (w *Watcher) carryOverChatInputs(t *WorkTask, brief *TaskBrief) {
	if t == nil || brief == nil || t.Origin != TaskOriginChat || brief.Objective == "" || strings.TrimSpace(brief.Workspace) != "" {
		return
	}
	w.stateMu.Lock()
	box := w.lifeSandbox
	w.stateMu.Unlock()
	if box == nil {
		return
	}
	old, err := w.store.Tasks("", 20)
	if err != nil {
		return
	}
	workdir := fmt.Sprintf("%s/%d", dirOfficeTasks, t.ID)
	brought := 0
	for _, prev := range old {
		if prev.ID == t.ID || prev.SourceGroup != t.SourceGroup {
			continue
		}
		// Tasks 列表不带 artifacts，按 id 取完整记录。
		full, ferr := w.store.TaskByID(prev.ID)
		if ferr != nil || full == nil || strings.TrimSpace(full.Artifacts) == "" {
			continue
		}
		var arts []string
		if json.Unmarshal([]byte(full.Artifacts), &arts) != nil {
			continue
		}
		for _, a := range arts {
			if brought >= 3 {
				return
			}
			name := filepath.Base(strings.TrimSuffix(a, "/"))
			if name == "" || containsString(brief.Inputs, name) || !mentionsFile(brief.Objective, name) {
				continue
			}
			src, serr := box.Resolve(a)
			if serr != nil {
				continue
			}
			if info, statErr := os.Stat(src); statErr != nil || info.IsDir() {
				continue
			}
			dst, derr := box.Resolve(workdir + "/" + name)
			if derr != nil {
				continue
			}
			if _, statErr := os.Stat(dst); statErr != nil {
				data, rerr := os.ReadFile(src)
				if rerr != nil {
					continue
				}
				if merr := os.MkdirAll(filepath.Dir(dst), 0o755); merr != nil {
					continue
				}
				if werr := os.WriteFile(dst, data, 0o644); werr != nil {
					continue
				}
			}
			brief.Inputs = appendUniqueStrings(brief.Inputs, name)
			brought++
		}
	}
}

// mentionsFile 判断需求里有没有点名某个文件（全名或去掉后缀的主干）。
func mentionsFile(goal, name string) bool {
	if strings.Contains(goal, name) {
		return true
	}
	stem := strings.TrimSuffix(name, filepath.Ext(name))
	return len([]rune(stem)) >= 4 && strings.Contains(goal, stem)
}

// taskActActivity 任务审计用的 activity 键：只读任务单独记账，
// 不让它们成功时把写文件的失败冷却清零，也不让它们失败时把写文件冷却拖长。
func taskActActivity(t *WorkTask) string {
	if t != nil && strings.EqualFold(ParseTaskBrief(t.Brief).Mode, TaskModeRead) {
		return "file_read"
	}
	return "file"
}

// deliverTaskResult 处理"做完之后"的副作用：活动记录、念头、满足感、分享与通知。
func (w *Watcher) deliverTaskResult(t *WorkTask, task *LifeTask, runErr error) {
	if runErr != nil {
		payload, _ := json.Marshal(map[string]any{
			"failure_code": failureCodeFor(runErr),
			"next_hint":    firstLine(runErr.Error()),
			"summary":      "",
			"task_id":      t.ID,
		})
		act := Act{Activity: taskActActivity(t), Target: t.Target, Title: firstLine(t.Goal), OK: false,
			Error: runErr.Error(), Result: string(payload)}
		if task != nil {
			act.Tokens = task.Tokens
			act.DurationMS = task.DurationMS
			if task.FailureCode != "" {
				payload, _ = json.Marshal(map[string]any{
					"failure_code": task.FailureCode,
					"next_hint":    firstLine(runErr.Error()),
					"summary":      task.Summary,
					"task_id":      t.ID,
				})
				act.Result = string(payload)
			}
		}
		_, _ = w.insertAct(act)
		if t.Origin != TaskOriginChat {
			w.addThought("activity_fail", fmt.Sprintf("想弄明白「%s」，没弄成：%s", firstLine(t.Goal), firstLine(runErr.Error())))
			// 失败也要写回愿望：否则愿望里还留着思考时自报的"已经跑通/已落到文件"，
			// 下一轮思考会把没发生的事当既成事实。
			w.updateWishFromTask(t, task, runErr)
		}
		if t.Origin == TaskOriginChat {
			// 没做成也别让委托人干等：已经写出来的都打包发过去，并说明原因。
			var sent []string
			failed := 0
			if task != nil && len(task.Artifacts) > 0 {
				if task.Verdict == "" {
					task.Verdict = "failed"
				}
				if strings.TrimSpace(task.Summary) == "" {
					task.Summary = firstLine(runErr.Error())
				}
				sent, failed = w.sendTaskArtifacts(t.SourceGroup, task, t.ID, true)
			}
			w.notifyTaskDone(t, task, runErr, sent, failed)
		}
		w.clearTaskStimulus(t, "failed")
		return
	}
	if task == nil {
		return
	}

	payload, _ := json.Marshal(map[string]any{
		"title":        task.Title,
		"url":          t.Target,
		"summary":      task.Summary,
		"key_points":   task.KeyPoints,
		"feeling":      task.Feeling,
		"draft":        task.Draft,
		"artifacts":    task.Artifacts,
		"steps":        task.Steps,
		"task_id":      t.ID,
		"verdict":      task.Verdict,
		"failure_code": task.FailureCode,
		"missing":      task.Missing,
		"next_hint":    task.NextHint,
	})
	actID, _ := w.insertAct(Act{
		Activity: taskActActivity(t),
		Target:   t.Target,
		Title:    task.Title,
		Result:   string(payload),
		Note:     task.Feeling,
		OK:       true,
		// 本段 token 已由 recordUsage("file") 记账，这里再带一遍会重复计数。
		Tokens:     0,
		DurationMS: task.DurationMS,
	})
	// 办公任务不打断当前生活活动，但要让它进入"刚刚做过什么"，
	// 否则聊天里问"你刚弄完了什么"只能看到上一首歌/上一个视频。
	_ = w.store.SetRecent("file", task.Title, task.Summary, task.Feeling)
	w.updateWishFromTask(t, task, nil)

	if t.Origin != TaskOriginChat {
		// 结果写进活动记录与念头：念头给前台/日记看，下一轮思考则通过
		// roomSnapshot 里的结果卡和愿望进度看到产物路径，不会重复派同一件事。
		detail := cleanText(task.Summary, 60)
		if len(task.Artifacts) > 0 {
			detail += "；产物：" + strings.Join(resumeArtifactPaths(task.Artifacts, 3), "、")
		}
		if strings.TrimSpace(task.NextHint) != "" {
			detail += "；下一步：" + cleanText(task.NextHint, 40)
		}
		w.addThought("activity_done", fmt.Sprintf("「%s」弄完了：%s", cleanText(task.Title, 40), detail))
		w.applyFileSatisfaction()
		go storeActivityEpisode("file", task.Title, task.Summary, task.Feeling, time.Now(), activityRef(actID))
	}
	// 只有真正做完的任务才消耗待看；blocked/failed 保留链接，下一轮还能重试。
	if taskVerdictSucceeded(task.Verdict) {
		w.clearTaskStimulus(t, "opened")
	} else {
		w.clearTaskStimulus(t, "failed")
	}

	groupID := strings.TrimSpace(t.SourceGroup)
	switch t.Origin {
	case TaskOriginChat:
		// 聊天来源：产物由任务层直接发，保证"做完 = 文件真的到群里"；
		// 没做完、或这是分段跑完的项目，都把全部产物打成一个包发过去并在包里说明。
		force := t.Attempts > 1 || (task.Verdict != "" && task.Verdict != "done")
		sent, failed := w.sendTaskArtifacts(groupID, task, t.ID, force)
		w.notifyTaskDone(t, task, nil, sent, failed)
	case TaskOriginPsyche, TaskOriginStimulus:
		// 她自己决定分享 / 手动点开：模型可能填了群名或别的群号，
		// 先解析成真实群号；解析不到就回退来源群，绝不凭空造一个群号发出去。
		groupID, needApproval := w.shareTargetFor(task, groupID)
		if needsArtifact(t.Goal) && len(task.Artifacts) == 0 && claimsArtifact(task.Draft) {
			task.Draft = ""
		}
		w.shareWorkResult(groupID, task, needApproval)
	}
}

// shareTargetFor 决定这次分享发到哪个群，以及要不要审批。
// 换到别的群属于"越出这次任务的来源范围"，文件要先过审批。
func (w *Watcher) shareTargetFor(task *LifeTask, source string) (string, bool) {
	source = strings.TrimSpace(source)
	raw := ""
	if task != nil {
		raw = strings.TrimSpace(task.TargetGroup)
	}
	if raw == "" {
		return source, false
	}
	resolved, ok := w.resolveShareGroup(raw, source)
	if !ok {
		logger.Sugar.Warnw("[心灵] 目标群解析不到，回退来源群", "target", raw, "source", source)
		return source, false
	}
	return resolved, resolved != source
}

// maxFilesBeforePackage 超过这个数量就不再逐个发，自动打包成一个压缩包。
const maxFilesBeforePackage = 3

// packIfMany 文件多于 3 个时自动打包到 office/tmp，返回压缩包和一句说明。
// 打包失败就退回逐个发，不让发送流程因为压缩失败而中断。
func (w *Watcher) packIfMany(box *Sandbox, files []string, tag string) ([]string, string) {
	if box == nil || len(files) <= maxFilesBeforePackage {
		return files, ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	dest := fmt.Sprintf("%s/分享包-%s.zip", dirOfficeTmp, tag)
	rel, size, err := box.CreateArchive(ctx, dest, files)
	if err != nil {
		logger.Sugar.Warnw("[心灵] 自动打包失败，改为逐个发", "files", len(files), "error", err)
		return files, ""
	}
	note := fmt.Sprintf("已打包成 %s（%s）", rel, humanSize(size))
	logger.Sugar.Infow("[心灵] 文件较多，已自动打包", "files", len(files), "zip", rel)
	return []string{rel}, note
}

// pickDeliverables 决定这次要发哪些文件，交付只认模型在 JSON 里填的那一份。
// explicitOnly=true（心灵自己的分享）：留空就是这次不分享文件，不再拿 artifacts 顶替；
// explicitOnly=false（聊天委托）：委托人等着成品，没填时退回打包文件或全部产物兜底。
func pickDeliverables(task *LifeTask, explicitOnly bool) []string {
	if task == nil {
		return nil
	}
	if len(task.Deliverables) > 0 {
		return task.Deliverables
	}
	if explicitOnly {
		return nil
	}
	for _, a := range task.Artifacts {
		l := strings.ToLower(a)
		if strings.HasSuffix(l, ".zip") || strings.HasSuffix(l, ".7z") ||
			strings.HasSuffix(l, ".tar.gz") || strings.HasSuffix(l, ".tgz") {
			return []string{a}
		}
	}
	return task.Artifacts
}

func isLocalTaskScope(scope string) bool {
	return strings.HasPrefix(strings.TrimSpace(scope), "local:")
}

// internalArtifact 只给她自己看的内部文件：交接、进度、项目索引。
// 这些跟着成品一起发出去，既没意义又像把草稿塞给人家（#96 的 HANDOFF.md 就这么进了分享包）。
func internalArtifact(rel string) bool {
	base := strings.ToLower(filepath.Base(normalizeRelPath(rel)))
	switch base {
	case "handoff.md", "progress.md", "features.json", "project.json", "project.md", "deliverables.md":
		return true
	}
	return strings.HasPrefix(base, "handoff-") && strings.HasSuffix(base, ".md")
}

// shareableArtifacts 过滤掉内部文件和临时素材，只留能发给别人的东西。
func shareableArtifacts(files []string) []string {
	out := make([]string, 0, len(files))
	for _, f := range files {
		if internalArtifact(f) || isScratchPath(f) {
			continue
		}
		out = append(out, f)
	}
	return out
}

// sendTaskArtifacts 把任务产物直接发到来源群；force=true（没做完）时连同原因说明打成一个包。
func (w *Watcher) sendTaskArtifacts(groupID string, task *LifeTask, taskID int64, force bool) ([]string, int) {
	groupID = strings.TrimSpace(groupID)
	if groupID == "" || strings.HasPrefix(groupID, "private_") || task == nil {
		return nil, 0
	}
	// 卡在"缺委托人还没给的资料"、又没有点名交付物时，不要把半成品打包丢回去；
	// 这种情况该做的是一次说明，不是发文件（交付与 done 解耦的第一条）。
	if task.Verdict == "blocked" && len(task.Deliverables) == 0 {
		logger.Sugar.Infow("[心灵] 任务缺资料，未发送文件", "task", taskID, "group", groupID)
		return nil, 0
	}
	if isLocalTaskScope(groupID) {
		files := pickDeliverables(task, false)
		if force && len(task.Deliverables) == 0 {
			files = task.Artifacts
		}
		return shareableArtifacts(files), 0
	}
	w.stateMu.Lock()
	sendFile := w.fileSendFn
	box := w.lifeSandbox
	w.stateMu.Unlock()
	if sendFile == nil || box == nil {
		return nil, 0
	}
	files := pickDeliverables(task, false)
	if force && len(task.Deliverables) == 0 {
		// 没点名交付物时才退回"已经写出来的文件"，而且内部交接/进度不往外发。
		files = task.Artifacts
	}
	files = shareableArtifacts(files)
	if len(files) == 0 {
		return nil, 0
	}
	files = w.bundleForShare(box, files, task, taskID, force)
	incomplete := force && task.Verdict != "" && task.Verdict != "done"
	sent, failed := w.sendFiles(groupID, box, sendFile, files)
	if len(sent) > 0 {
		logger.Sugar.Infow("[心灵] 任务产物已发群", "group", groupID, "files", sent, "incomplete", incomplete)
		payload, _ := json.Marshal(map[string]any{"files": sent, "title": task.Title, "task_id": taskID, "incomplete": incomplete})
		_, _ = w.insertAct(Act{
			Activity: "share", Target: groupID, Title: "把任务产物发到群里",
			Result: string(payload), OK: true,
		})
	}
	return sent, failed
}

// bundleForShare 决定发什么：
// - 正常完成：交付物（多个就按原规则打包）；
// - 没做完：全部产物 + 一份原因说明，打成一个包。
func (w *Watcher) bundleForShare(box *Sandbox, files []string, task *LifeTask, taskID int64, force bool) []string {
	tag := fmt.Sprintf("%d", taskID)
	if name := sanitizeName(cleanText(task.Title, 24)); name != "" {
		tag = name
	}
	if !force {
		out, _ := w.packIfMany(box, files, tag)
		return out
	}
	incomplete := task.Verdict != "" && task.Verdict != "done"
	if !incomplete {
		// 多段跑完的完整项目：文件多才打包，一两个就逐个发，别为了一份文档塞个压缩包。
		if len(files) <= maxFilesBeforePackage {
			return files
		}
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		dest := fmt.Sprintf("%s/分享包-%s.zip", dirOfficeTmp, tag)
		rel, size, err := box.CreateArchive(ctx, dest, files)
		if err != nil {
			logger.Sugar.Warnw("[心灵] 项目打包失败，改为逐个发", "files", len(files), "error", err)
			return files
		}
		logger.Sugar.Infow("[心灵] 项目产物已打包", "files", len(files), "zip", rel, "size", humanSize(size))
		return []string{rel}
	}
	// 包里放一份说明：即使群消息被刷走，打开压缩包也知道为什么没做完。
	note := fmt.Sprintf("%s/未完成说明-%s.md", dirOfficeTmp, tag)
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n这次没有全部完成。\n\n原因：%s\n\n已经做出来的文件：\n", task.Title, taskReason(task))
	for _, f := range baseNames(files) {
		b.WriteString("- " + f + "\n")
	}
	if _, _, err := box.WriteText(note, b.String(), false); err == nil {
		files = append(files, note)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	dest := fmt.Sprintf("%s/未完成-%s.zip", dirOfficeTmp, tag)
	rel, size, err := box.CreateArchive(ctx, dest, files)
	if err != nil {
		logger.Sugar.Warnw("[心灵] 未完成打包失败，改为逐个发", "files", len(files), "error", err)
		return files
	}
	logger.Sugar.Infow("[心灵] 未完成产物已打包", "files", len(files), "zip", rel, "size", humanSize(size))
	return []string{rel}
}

// sendFiles 逐个把文件发到群里，返回成功的路径与失败数。
func (w *Watcher) sendFiles(groupID string, box *Sandbox, sendFile func(groupID, filePath, fileName string) error, files []string) ([]string, int) {
	var sent []string
	failed := 0
	for _, rel := range files {
		p, err := box.Resolve(rel)
		if err != nil {
			failed++
			continue
		}
		info, serr := os.Stat(p)
		if serr != nil || info.IsDir() {
			failed++
			continue
		}
		if err := sendFile(groupID, p, filepath.Base(p)); err != nil {
			logger.Sugar.Warnw("[心灵] 任务产物发群失败", "file", rel, "error", err)
			failed++
			continue
		}
		sent = append(sent, filepath.ToSlash(rel))
	}
	return sent, failed
}

// taskReason 把"为什么没做完"压成一句人能读懂的话。
func taskReason(task *LifeTask) string {
	if task == nil {
		return ""
	}
	var parts []string
	switch task.Verdict {
	case "partial":
		parts = append(parts, "只完成了一部分")
	case "failed":
		parts = append(parts, "没做成")
	case "blocked":
		parts = append(parts, "卡住了，需要人决定")
	}
	if len(task.Missing) > 0 {
		parts = append(parts, "还缺："+strings.Join(task.Missing, "、"))
	}
	if task.NextHint != "" {
		parts = append(parts, task.NextHint)
	}
	if len(parts) == 0 {
		parts = append(parts, cleanText(task.Summary, 120))
	}
	return strings.Join(parts, "；")
}

// notifyTaskDone 把完成事件送回来源群，由那个群的 planner 组织语言。
func (w *Watcher) notifyTaskDone(t *WorkTask, task *LifeTask, runErr error, sent []string, failed int) {
	groupID := strings.TrimSpace(t.SourceGroup)
	if groupID == "" {
		return
	}
	// mode=wait 的调用方已经当场拿到结果，不再重复回执（默认去重，不影响 async）。
	if w.consumeTaskWaited(t.ID) {
		logger.Sugar.Debugw("[心灵] 任务结果已被 WaitTask 消费，跳过重复通知", "task", t.ID, "group", groupID)
		return
	}
	if strings.HasPrefix(groupID, "private_") {
		// 私聊回执目前不开放（产品未拍板）：至少留痕，避免看起来像回执丢失。
		logger.Sugar.Debugw("[心灵] QQ 私聊任务不回传", "task", t.ID, "group", groupID)
		return
	}
	if isLocalTaskScope(groupID) {
		w.stateMu.Lock()
		fn := w.localTaskNotifyFn
		w.stateMu.Unlock()
		if fn == nil {
			return
		}
		var b strings.Builder
		verdict := ""
		if task != nil {
			verdict = task.Verdict
		}
		workspace := strings.TrimSpace(ParseTaskBrief(t.Brief).Workspace)
		where := "文件在本地任务目录"
		if workspace != "" {
			where = "文件在办公区 " + workspace
		}
		done := runErr == nil && (verdict == "" || verdict == "done")
		if done {
			b.WriteString("（办公任务做好了）")
			if task != nil {
				fmt.Fprintf(&b, "%s：%s", cleanText(task.Title, 40), cleanText(task.Summary, 120))
				if len(task.Artifacts) > 0 {
					fmt.Fprintf(&b, "（产出 %d 个文件：%s）", len(task.Artifacts), strings.Join(baseNames(task.Artifacts), "、"))
				}
			}
			b.WriteString("。这是你自己刚做出来的成果，用你的口吻告诉用户；" + where + "。")
		} else {
			word := "没做成"
			switch verdict {
			case "partial":
				word = "做了一部分"
			case "blocked":
				word = "卡住了"
			}
			fmt.Fprintf(&b, "（办公任务%s）", word)
			if task != nil {
				if strings.TrimSpace(task.Summary) != "" {
					b.WriteString(cleanText(task.Summary, 110))
				}
				if len(task.Missing) > 0 {
					b.WriteString("；还差：" + cleanText(strings.Join(task.Missing, "、"), 100))
				}
				if len(task.Artifacts) > 0 {
					fmt.Fprintf(&b, "（已有 %d 个文件：%s）", len(task.Artifacts), strings.Join(baseNames(task.Artifacts), "、"))
				}
			}
			b.WriteString("。用你的口吻说明哪些做完了、哪些没做，不要夸大；" + where + "。")
		}
		fn(b.String())
		return
	}
	w.stateMu.Lock()
	fn := w.taskNotifyFn
	w.stateMu.Unlock()
	if fn == nil {
		return
	}
	var b strings.Builder
	// 这条事件是发给"她自己"的：让聊天侧明白这是她刚安排办公做出来的成果，
	// 不是群里别人发来的文件，也不是让她去搜某个文件。
	verdict := ""
	if task != nil {
		verdict = task.Verdict
	}
	done := runErr == nil && (verdict == "" || verdict == "done")
	if !done {
		word := "没做成"
		switch verdict {
		case "partial":
			word = "做了一部分"
		case "blocked":
			word = "卡住了"
		}
		reason := ""
		// 模型自己的 summary 通常比内部验收错误更适合对人说：
		// 例如需求太模糊时它会说"需要先确认做什么"，而校验错误只会列出骨架文件名（#47）。
		if task != nil && strings.TrimSpace(task.Summary) != "" {
			reason = cleanText(task.Summary, 110)
		} else if runErr != nil {
			reason = firstLine(runErr.Error())
		}
		fmt.Fprintf(&b, "（你自己安排办公做的任务%s）", word)
		if task != nil && task.Verdict == "partial" {
			// partial 时模型自己的 summary/title 经常数错文件，直接用原始需求和实际产物说话。
			b.WriteString(cleanText(t.Goal, 45) + "：")
			fmt.Fprintf(&b, "实际产出 %d 个文件", len(task.Artifacts))
		} else {
			// 没做成时不用模型自拟的标题（常把需求原文当标题），直接说原始需求。
			if task != nil && strings.TrimSpace(t.Goal) != "" {
				b.WriteString(cleanText(t.Goal, 45) + "：")
			}
			if reason != "" {
				b.WriteString(reason)
			}
			if task != nil && len(task.Artifacts) > 0 {
				fmt.Fprintf(&b, "（实际产出 %d 个文件）", len(task.Artifacts))
			}
		}
		if len(sent) > 0 {
			b.WriteString("。你已经把成果打包成《" + strings.Join(baseNames(sent), "、") + "》作为文件发到群里了")
		}
		if task != nil && len(task.Missing) > 0 &&
			(task.Verdict != "failed" || strings.TrimSpace(task.Summary) == "") {
			b.WriteString("；还差：" + cleanText(strings.Join(task.Missing, "、"), 100))
		} else if task != nil && task.Verdict == "partial" {
			b.WriteString("；按计划还有没做完的部分")
		}
		b.WriteString("。用你的口吻向委托人说明哪些做完了、哪些还没做，别把没做的说成做了；这不是别人发给你的文件。")
	} else if task != nil {
		fmt.Fprintf(&b, "（你自己安排办公做的任务做好了）%s：%s", cleanText(task.Title, 40), cleanText(task.Summary, 120))
		if len(task.Artifacts) > 0 {
			fmt.Fprintf(&b, "（产出 %d 个文件）", len(task.Artifacts))
		}
		if len(sent) > 0 {
			// 只报文件名：内部相对路径会被聊天侧当成群消息去搜。
			b.WriteString("；你已经把《")
			b.WriteString(strings.Join(baseNames(sent), "、"))
			b.WriteString("》作为文件发到群里了")
		} else if len(task.Artifacts) > 0 {
			b.WriteString("；做出来的文件：")
			b.WriteString(strings.Join(baseNames(task.Artifacts), "、"))
			if failed > 0 {
				b.WriteString("（这次没发出去）")
			}
		}
		b.WriteString("。这是你自己刚做出来的成果，不是别人发来的文件；用你的口吻向委托人汇报，别报流水账。")
	} else {
		return
	}
	fn(groupID, b.String())
}

// resumeArtifactPaths 给续跑提示列出已经写好的文件路径（保留目录，按完整路径去重）。
func resumeArtifactPaths(paths []string, max int) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		p = strings.TrimSpace(filepath.ToSlash(p))
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
		if max > 0 && len(out) >= max {
			break
		}
	}
	return out
}

// baseNames 把内部相对路径换成人能读的文件名；去重、保持顺序。
func baseNames(paths []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		name := filepath.Base(strings.TrimSuffix(strings.TrimSpace(p), "/"))
		if name == "" || name == "." || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, name)
	}
	return out
}

// updateWishFromTask 把这一轮任务的结果写回愿望：done 收尾、partial 留进度、
// 卡住按原因累计，同一原因连续三轮才把愿望停掉。
// 只有 active 的愿望会因此改变状态；暂停中的愿望只更新进度，不会被重新激活。
func (w *Watcher) updateWishFromTask(t *WorkTask, task *LifeTask, runErr error) {
	if t == nil || t.WishID <= 0 {
		return
	}
	verdict := ""
	if task != nil {
		verdict = task.Verdict
	}
	if runErr != nil {
		verdict = "failed"
	}
	cur, err := w.store.WishByID(t.WishID)
	if err != nil || cur == nil {
		return
	}
	active := cur.Status == "active"

	switch verdict {
	case "done":
		if task == nil {
			return
		}
		progress := ""
		if task.Deliverable != "" {
			progress = "已写到 " + cleanText(task.Deliverable, 60)
		} else if task.Title != "" {
			progress = "做完了：" + cleanText(task.Title, 40)
		}
		if progress == "" {
			progress = "做完了"
		}
		_ = w.store.ClearWishBlocker(t.WishID)
		status := ""
		if active {
			status = "done"
		}
		if err := w.store.UpdateWish(t.WishID, status, progress); err != nil {
			logger.Sugar.Debugw("[心灵] 更新愿望进度失败", "wish", t.WishID, "error", err)
		}
	case "partial":
		if task == nil {
			return
		}
		progress := "推进了一轮"
		if len(task.Missing) > 0 {
			progress += "，还缺：" + cleanText(strings.Join(task.Missing, "、"), 60)
		} else if s := firstLine(task.Summary); s != "" {
			progress += "：" + cleanText(s, 60)
		}
		_ = w.store.ClearWishBlocker(t.WishID)
		if err := w.store.UpdateWish(t.WishID, "", progress); err != nil {
			logger.Sugar.Debugw("[心灵] 更新愿望进度失败", "wish", t.WishID, "error", err)
		}
	default:
		reason := wishBlockerReason(task, runErr)
		if err := w.store.UpdateWish(t.WishID, "", "卡在："+cleanText(reason, 60)); err != nil {
			logger.Sugar.Debugw("[心灵] 更新愿望进度失败", "wish", t.WishID, "error", err)
		}
		rounds, berr := w.store.NoteWishBlocker(t.WishID, reason)
		if berr != nil {
			logger.Sugar.Debugw("[心灵] 记录愿望阻塞失败", "wish", t.WishID, "error", berr)
			return
		}
		if rounds >= wishBlockedAfterRounds {
			logger.Sugar.Infow("[心灵] 同一原因连续卡住，先停下这个愿望", "wish", t.WishID, "rounds", rounds, "reason", cleanText(reason, 80))
		}
	}
}

// wishBlockerReason 把"这一轮为什么没成"压成一句可比较的原因。
// 优先用缺项/结论这类稳定的描述；next_hint 里常带具体文件名，逐轮变化会导致
// "同一原因"永远对不上，阻塞计数就攒不起来。
func wishBlockerReason(task *LifeTask, runErr error) string {
	if runErr != nil {
		if code := failureCodeFor(runErr); code != "" {
			return code + "：" + firstLine(runErr.Error())
		}
		return firstLine(runErr.Error())
	}
	if task != nil {
		if len(task.Missing) > 0 {
			return "还缺：" + strings.Join(task.Missing, "、")
		}
		if s := firstLine(task.Summary); s != "" {
			return s
		}
		if s := firstLine(task.NextHint); s != "" {
			return s
		}
	}
	return "这次没做成"
}

// taskVerdictSucceeded 判断这次是否真的把事做成了。
// blocked/failed 不能算"读过/消耗掉"待看，否则群文件链接会一次失败就被标 opened，
// 后面的重试再也找不到它。
func taskVerdictSucceeded(verdict string) bool {
	switch strings.ToLower(strings.TrimSpace(verdict)) {
	case "", "done", "opened":
		return true
	default:
		return false
	}
}

// clearTaskStimulus 只有当任务确实是"为了这条待看"而发起时，才动待看状态。
// 以前只要任务失败，就会把 t.Target 对应的待看标成 failed——哪怕它只是被顺手带上的链接。
func (w *Watcher) clearTaskStimulus(t *WorkTask, status string) {
	if t == nil || strings.TrimSpace(t.Target) == "" {
		return
	}
	if t.Origin == TaskOriginPsyche {
		// 她自己发起的任务：只有真的把这条链接当参考、并且成功打开了，才标记待看；
		// 失败时不动它，下次还能再试。
		b := ParseTaskBrief(t.Brief)
		if status != "opened" || strings.TrimSpace(b.ReferenceURL) == "" {
			return
		}
	}
	w.clearStimulus(t.Target, status)
}

func (w *Watcher) clearStimulus(target, status string) {
	target = strings.TrimSpace(target)
	if target == "" {
		return
	}
	if list, err := w.store.Stimuli("pending", 30); err == nil {
		for _, s := range list {
			if s.URL == target {
				_ = w.store.SetStimulusStatus(s.ID, status)
			}
		}
	}
}

func boolStr(v bool) string {
	if v {
		return "true"
	}
	return "false"
}
