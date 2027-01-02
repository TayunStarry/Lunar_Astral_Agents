package persona

// memory_rotation.go 近期窗口轮转的完整压缩与整理管线。
//
// 触发只有一处：近期窗口触顶、批量把最早的若干条移出窗口时（writeContext）。
// 一次轮转按固定顺序执行：
//  1. 摘要：把本次移出的全部内容整理成一段简短摘要，只放在近期窗口最顶部作为
//     上下文压缩参考；允许有损，不携带用户标识，也不写入任何记忆库；
//  2. 分用户价值过滤：以发言人为单位逐条评估，无留存价值与冗余条目直接丢弃；
//  3. 智能体标准化：交给记忆整理专用智能体合并压缩、超长有损压缩、低价值直接丢弃；
//  4. 远期落库：只写最终条目，单条不超过 MaxRetainedRunes（只拒绝，不静默截断）。
//
// 记忆库是「印象」而不是「数据库」：允许模糊、有损、丢弃，优先保留主干与长期有用的信息。
// 整条管线只在 Tick 的「小憩（memory_nap）」独占槽里串行执行：人格回合只负责入队；
// 正在进行的思考 / 回合结束后，小憩才启动，并通过独占推理会话把所有待整理任务连续做完，
// 期间其他推理在门闸处等待；小憩开始 / 结束会推送 Napping 状态驱动桌宠小憩动画。
// 队列本身是操作性状态，落盘到 database/json/rotation_queue.json，进程重启后继续。

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"LunarSubsystem/LunarHarness/agents/MemoryOrganizer"
	"LunarSubsystem/LunarHarness/engine/agentstatus"
	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/database"
	"LunarSubsystem/LunarHarness/engine/devmode"
	"LunarSubsystem/LunarHarness/engine/logger"
	"LunarSubsystem/LunarHarness/engine/memory"
	"LunarSubsystem/LunarHarness/engine/persistence"
	"LunarSubsystem/LunarHarness/protocol/agentbase"
)

// rotationQueueFile 轮转队列（操作性状态，不是记忆库内容）。
var rotationQueueFile = database.RelFor("rotation_queue.json")

const (
	// rotationStandardizeBatch 单个标准化请求的条目上限：
	// 控制模型输入长度，同时让同一批内的重复更容易被识别。
	rotationStandardizeBatch = 16
	// rotationStandardizeRunes 单个标准化请求的正文总字数上限：
	// 超长日记类记录不会把一批撑爆上下文。
	rotationStandardizeRunes = 6000
	// rotationMaxAttempts 单个轮转任务的模型尝试次数（含首次）。
	rotationMaxAttempts = 2
	// rotationRetryBackoff 首次重试前的等待；之后按倍数递增。
	rotationRetryBackoff = 20 * time.Second
	// rotationJobTimeout 单个轮转任务的总超时。
	rotationJobTimeout = 10 * time.Minute
	// rotationSummaryRunes 摘要的硬上限。
	rotationSummaryRunes = MemoryOrganizer.SummaryMaxRunes
	// rotationQueueVersion 队列状态文件版本（对象结构：任务 + 滚动摘要 + 窗口顶部摘要）。
	rotationQueueVersion = 1
)

// rotationItem 一条等待轮转的记忆。
type rotationItem struct {
	Namespace string `json:"namespace"`
	Role      string `json:"role,omitempty"`
	Content   string `json:"content"`
	Timestamp int64  `json:"timestamp,omitempty"`
}

// rotationJob 一次窗口轮转对应的完整整理任务。
type rotationJob struct {
	ID        string `json:"id"`
	CreatedAt int64  `json:"created_at"`
	Attempts  int    `json:"attempts,omitempty"`
	// NextAttemptAt 失败退避后的可再次尝试时间（Unix 毫秒）；0 表示立即可处理。
	NextAttemptAt int64          `json:"next_attempt_at,omitempty"`
	Items         []rotationItem `json:"items"`
}

// rotationQueueState 轮转队列状态（由 Tick 小憩槽串行消费，没有独立后台协程）。
type rotationQueueState struct {
	mu          sync.Mutex
	jobs        []rotationJob
	prevSummary string
	// windowSummary 近期窗口顶部当前展示的压缩摘要；与 prevSummary 一起落盘，重启后恢复。
	windowSummary string
	saved         string
	started       bool
	// persistEnabled 仅运行时开启：单元测试不入盘，避免污染真实数据目录。
	persistEnabled bool
}

// rotationQueueFileState 轮转状态文件结构：队列任务与两份压缩摘要同盘保存，
// 进程重启后既能继续整理未完成任务，也能恢复窗口顶部的压缩参考，避免上下文断档。
type rotationQueueFileState struct {
	Version         int           `json:"version"`
	Jobs            []rotationJob `json:"jobs,omitempty"`
	PreviousSummary string        `json:"previous_summary,omitempty"`
	WindowSummary   string        `json:"window_summary,omitempty"`
}

var rotationQueue rotationQueueState

// rotationActive 小憩是否正在独占执行记忆整理：用于状态展示与窗口快速旁白判定。
var rotationActive atomic.Bool

// memoryRotationActive 报告记忆整理是否正在进行。
func memoryRotationActive() bool {
	return rotationActive.Load()
}

// 模型调用注入点：测试替换为确定性桩，生产默认走记忆整理智能体。
var (
	rotationSummarizeHook = func(ctx context.Context, previous string, items []MemoryOrganizer.SummaryInput, limit int) (string, error) {
		return MemoryOrganizer.Summarize(ctx, previous, items, limit)
	}
	rotationStandardizeHook = func(ctx context.Context, contents []string, limit int) (MemoryOrganizer.BatchResult, error) {
		return MemoryOrganizer.Standardize(ctx, contents, limit)
	}
	rotationFitHook = func(ctx context.Context, text string, limit int) ([]string, error) {
		return MemoryOrganizer.Fit(ctx, text, limit)
	}
	// 记忆库读写注入点：测试替换为确定性桩，生产默认走真实记忆库。
	rotationMemoryReadyHook = ensureMemoryReady
	rotationAppendHook      = func(ctx context.Context, records []memory.RotationRecord) (memory.RotationWriteReport, error) {
		return memory.AppendRotationRecords(ctx, records)
	}
	// 记忆整理完成后按受影响用户分区刷新“之前聊过啥”的粗略印象。
	rotationImpressionHook = func(ctx context.Context, namespaces []string) error {
		if !memory.Ready() {
			return nil
		}
		return memory.RefreshUserImpressions(ctx, namespaces)
	}
)

// startMemoryRotation 载入上次未完成的队列；实际整理由 Tick 的 memory_nap 体系独占执行。
func startMemoryRotation() {
	rotationQueue.mu.Lock()
	if rotationQueue.started {
		rotationQueue.mu.Unlock()
		return
	}
	rotationQueue.started = true
	rotationQueue.persistEnabled = true
	rotationQueue.loadLocked()
	pending := len(rotationQueue.jobs)
	windowSummary := rotationQueue.windowSummary
	rotationQueue.mu.Unlock()
	if windowSummary != "" {
		installRotationSummary(windowSummary)
		logger.Info(lunarCoreModule, "[记忆轮转] 已恢复窗口顶部压缩摘要（%d 字）", len([]rune(windowSummary)))
	}
	logger.Info(lunarCoreModule, "[记忆轮转] 队列已载入，待处理任务 %d 个（由小憩独占整理）", pending)
}

// stopMemoryRotation 停止队列写入标记；正在执行的小憩由 Tick 调度器停止时取消。
// 未完成任务保留在磁盘队列里，下次启动继续。
func stopMemoryRotation() {
	rotationQueue.mu.Lock()
	defer rotationQueue.mu.Unlock()
	if !rotationQueue.started {
		return
	}
	rotationQueue.started = false
	logger.Info(lunarCoreModule, "[记忆轮转] 已停止入队标记，未完成任务保留在磁盘队列（%d 个）", len(rotationQueue.jobs))
}

// enqueueRotation 把一批被挤出窗口的消息排进轮转队列。
//
// 只做取料与入队：不调用模型、不写记忆库，额外的开销只有一次队列落盘。
func enqueueRotation(messages []PostMessage) {
	items := rotationItemsFromMessages(messages)
	if len(items) == 0 {
		return
	}
	job := rotationJob{
		ID:        newID(),
		CreatedAt: time.Now().Unix(),
		Items:     items,
	}
	rotationQueue.mu.Lock()
	rotationQueue.jobs = append(rotationQueue.jobs, job)
	rotationQueue.saveLocked()
	rotationQueue.mu.Unlock()

	logger.Info(lunarCoreModule, "[记忆轮转] 已入队 %d 条记忆（%d 个用户分区），将在本轮结束后的小憩中整理", len(items), countNamespaces(items))
}

// rotationDueCount 返回当前可进入小憩处理的任务数：严格按队列顺序，
// 队首任务仍在退避中时返回 0，避免后续任务越过前序任务或空转小憩。
func rotationDueCount(now time.Time) int {
	nowMS := now.UnixMilli()
	rotationQueue.mu.Lock()
	defer rotationQueue.mu.Unlock()
	if len(rotationQueue.jobs) == 0 || rotationQueue.jobs[0].NextAttemptAt > nowMS {
		return 0
	}
	count := 0
	for _, job := range rotationQueue.jobs {
		if job.NextAttemptAt > nowMS {
			break
		}
		count++
	}
	return count
}

// rotationPendingCount 返回队列中的任务总数（含退避中）。
func rotationPendingCount() int {
	rotationQueue.mu.Lock()
	defer rotationQueue.mu.Unlock()
	return len(rotationQueue.jobs)
}

// runMemoryNap 小憩：以独占推理会话连续料理完当前所有到期的记忆整理任务。
//
// 顺序约定：
//   - 开始前等待正在进行的普通推理自然结束（先完成当前思维链 / 回合）；
//   - 整个小憩期间其他推理在独占门闸处排队（先完成记忆整理再执行其他推理）；
//   - 失败任务写入退避时间并结束本次小憩，退避期间让出推理槽，到期后再进入下一次小憩。
func runMemoryNap(ctx context.Context) error {
	if devmode.Enabled() || rotationDueCount(time.Now()) == 0 {
		return nil
	}
	rotationQueue.mu.Lock()
	pending := len(rotationQueue.jobs)
	rotationQueue.mu.Unlock()
	sessionCtx, releaseSession, err := agentbase.BeginExclusiveInference(ctx)
	if err != nil {
		return err
	}
	defer releaseSession()
	// 一次小憩只显示一轮「记忆整理」实况：内部多次模型调用并入同一轮，不与别的任务交错。
	MemoryOrganizer.BeginLive()
	defer MemoryOrganizer.EndLive()

	rotationActive.Store(true)
	agentstatus.Push(agentstatus.Napping)
	defer func() {
		agentstatus.Clear(agentstatus.Napping)
		rotationActive.Store(false)
	}()
	logger.Info(lunarCoreModule, "[小憩] 开始整理记忆，待处理任务 %d 个", pending)
	for {
		if devmode.Enabled() {
			break
		}
		if err := sessionCtx.Err(); err != nil {
			return err
		}
		job, ok := peekRotationJob()
		if !ok {
			break
		}
		if job.NextAttemptAt > time.Now().UnixMilli() {
			break
		}
		if err := processRotationJob(sessionCtx, job); err != nil {
			if sessionCtx.Err() != nil {
				return sessionCtx.Err()
			}
			attempts := job.Attempts + 1
			logger.Warn(lunarCoreModule, "[小憩] 任务 %s 第 %d 次整理失败: %v", job.ID, attempts, err)
			if attempts >= rotationMaxAttempts {
				if fallbackErr := fallbackRotationJob(sessionCtx, job); fallbackErr == nil {
					finishRotationJob(job.ID)
					logger.Warn(lunarCoreModule, "[小憩] 任务 %s 已改用本地兜底整理入库", job.ID)
					continue
				} else {
					logger.Error(lunarCoreModule, "[小憩] 任务 %s 兜底入库失败: %v", job.ID, fallbackErr)
					if sessionCtx.Err() != nil {
						return sessionCtx.Err()
					}
				}
			}
			scheduleRotationRetry(job.ID, attempts)
			break
		}
		finishRotationJob(job.ID)
	}
	logger.Info(lunarCoreModule, "[小憩] 记忆整理结束，队列剩余 %d 个任务", rotationPendingCount())
	return nil
}

// rotationRetryDelay 失败退避：按尝试次数指数递增，最多 16 倍基础退避。
func rotationRetryDelay(attempts int) time.Duration {
	if attempts < 1 {
		attempts = 1
	}
	shift := attempts - 1
	if shift > 4 {
		shift = 4
	}
	return rotationRetryBackoff * time.Duration(1<<shift)
}

// processRotationJob 执行一次完整轮转：摘要 → 过滤 → 标准化 → 落库。
func processRotationJob(parent context.Context, job rotationJob) error {
	if parent == nil {
		parent = context.Background()
	}
	if !rotationMemoryReadyHook() {
		return fmt.Errorf("记忆库未就绪")
	}

	ctx, cancel := context.WithTimeout(parent, rotationJobTimeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return err
	}

	items, stats := filterRotationItems(job.Items)
	logRotationStats(stats)
	jobSummary := ""
	if len(job.Items) > 0 {
		summary, err := rotationSummarizeHook(ctx, rotationPreviousSummary(), toSummaryInputs(job.Items), rotationSummaryRunes)
		if err != nil {
			logger.Warn(lunarCoreModule, "[记忆轮转] 摘要生成失败，本轮不更新窗口顶部摘要: %v", err)
		} else if summary = scrubRotationSummary(summary, job.Items); summary != "" {
			installRotationSummary(summary)
			jobSummary = summary
		}
	}
	if len(items) == 0 {
		if jobSummary != "" {
			setRotationPreviousSummary(jobSummary)
		}
		return nil
	}
	records, err := standardizeRotationItems(ctx, items)
	if err != nil {
		return err
	}
	if len(records) == 0 {
		if jobSummary != "" {
			setRotationPreviousSummary(jobSummary)
		}
		logger.Info(lunarCoreModule, "[记忆轮转] 本轮没有最终留存条目")
		return nil
	}
	report, err := rotationAppendHook(ctx, records)
	if err != nil {
		return err
	}
	// 摘要只在整批成功后进入滚动摘要，失败重试时不会把同一批重复承接两次。
	if jobSummary != "" {
		setRotationPreviousSummary(jobSummary)
	}
	logger.Info(lunarCoreModule, "[小憩] 已入库 %d 条（重复跳过 %d，非法拒绝 %d）",
		report.Written, report.Duplicated, report.Rejected)
	if report.Written > 0 {
		refreshRotationImpressions(ctx, records)
	}
	return nil
}

// refreshRotationImpressions 记忆整理更新了用户分区后，刷新这些用户的粗略印象。
// 失败只记日志，不影响已完成入库的结果。
func refreshRotationImpressions(ctx context.Context, records []memory.RotationRecord) {
	seen := make(map[string]bool, len(records))
	namespaces := make([]string, 0, len(records))
	for _, rec := range records {
		ns := strings.TrimSpace(rec.Namespace)
		if ns == "" || seen[ns] {
			continue
		}
		seen[ns] = true
		namespaces = append(namespaces, ns)
	}
	if len(namespaces) == 0 {
		return
	}
	if err := rotationImpressionHook(ctx, namespaces); err != nil {
		logger.Warn(lunarCoreModule, "[记忆轮转] 用户印象刷新失败（不影响已入库结果）: %v", err)
	}
}

// fallbackRotationJob 模型不可用时的本地兜底：确定性去重 + 有损压缩（只留主干）。
func fallbackRotationJob(ctx context.Context, job rotationJob) error {
	if !rotationMemoryReadyHook() {
		return fmt.Errorf("记忆库未就绪")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	items, _ := filterRotationItems(job.Items)
	records := fallbackRotationRecords(items)
	if len(records) == 0 {
		return nil
	}
	logger.Info(lunarCoreModule, "[小憩] 本地兜底：原始 %d 条 → 入档 %d 条（其余按重复、空值或有损压缩丢弃）", len(items), len(records))
	if _, err := rotationAppendHook(ctx, records); err != nil {
		return err
	}
	refreshRotationImpressions(ctx, records)
	return nil
}

// ==== 分用户价值过滤 ====

// rotationFilterStats 过滤统计（按分区计数）。
type rotationFilterStats struct {
	Total   int
	Kept    int
	Dropped map[string]int
}

// filterRotationItems 以发言人为单位过滤无留存价值的条目。
//
// 丢弃规则只覆盖明确没有信息量的内容：空正文、纯标点/表情、纯资源句柄、
// 纯寒暄应答，以及同一分区内逐字符重复的记录（保留最早一条）。
func filterRotationItems(items []rotationItem) ([]rotationItem, rotationFilterStats) {
	stats := rotationFilterStats{Total: len(items), Dropped: make(map[string]int)}
	kept := make([]rotationItem, 0, len(items))
	seen := make(map[string]map[string]bool)
	for _, item := range items {
		namespace := strings.TrimSpace(item.Namespace)
		content := strings.TrimSpace(item.Content)
		if namespace == "" || content == "" || isLowValueMemory(content) {
			stats.Dropped[namespace]++
			continue
		}
		index := seen[namespace]
		if index == nil {
			index = make(map[string]bool)
			seen[namespace] = index
		}
		if index[content] {
			stats.Dropped[namespace]++
			continue
		}
		index[content] = true
		kept = append(kept, item)
	}
	stats.Kept = len(kept)
	return kept, stats
}

// logRotationStats 输出一次过滤的统计。
func logRotationStats(stats rotationFilterStats) {
	if stats.Total == 0 {
		return
	}
	namespaces := make([]string, 0, len(stats.Dropped))
	for name, count := range stats.Dropped {
		if count > 0 {
			namespaces = append(namespaces, name+"="+strconv.Itoa(count))
		}
	}
	sort.Strings(namespaces)
	logger.Info(lunarCoreModule, "[记忆轮转] 价值过滤：保留 %d/%d 条，丢弃 %s",
		stats.Kept, stats.Total, strings.Join(namespaces, " "))
}

// isLowValueMemory 判断一条正文是否明确没有留存价值。
func isLowValueMemory(content string) bool {
	text := strings.TrimSpace(content)
	if text == "" {
		return true
	}
	if pureHandleText(text) {
		return true
	}
	// 去掉常见句读与空白后仍为空：纯标点 / 表情。
	compact := strings.Trim(text, " \t\r\n，。！？、；：,.!?;:~～…—-·")
	if compact == "" {
		return true
	}
	if backchannelSet[strings.ToLower(compact)] {
		return true
	}
	for _, r := range compact {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.Is(unicode.Han, r) {
			return false
		}
	}
	return true
}

// pureHandleText 判断正文是否只由资源句柄组成（没有可读内容）。
func pureHandleText(text string) bool {
	for _, field := range strings.Fields(text) {
		if !strings.HasPrefix(field, "@") {
			return false
		}
		body := field[1:]
		dot := strings.IndexAny(body, ".:：")
		if dot <= 0 {
			return false
		}
		kind := body[:dot]
		if len(kind) != 1 || !unicode.IsLetter(rune(kind[0])) {
			return false
		}
		seq := body[dot+1:]
		if cut := strings.IndexAny(seq, ":："); cut >= 0 {
			seq = seq[:cut]
		}
		if _, err := strconv.Atoi(seq); err != nil {
			return false
		}
	}
	return true
}

// backchannelSet 纯寒暄 / 应答词：没有事实，也不承载关系变化。
var backchannelSet = map[string]bool{
	"嗯": true, "嗯嗯": true, "嗯呢": true, "哦": true, "噢": true, "喔": true,
	"啊": true, "哈": true, "哈哈": true, "哈哈哈": true, "嘿嘿": true,
	"好": true, "好的": true, "好呀": true, "好哦": true, "行": true, "可以": true,
	"收到": true, "在": true, "在呢": true, "在的": true, "在吗": true,
	"谢谢": true, "谢啦": true, "早安": true, "早": true, "拜拜": true, "88": true,
	"ok": true, "okay": true,
}

// ==== 智能体标准化 ====

// standardizeRotationItems 按用户分区调用记忆整理智能体，返回最终可入库条目。
func standardizeRotationItems(ctx context.Context, items []rotationItem) ([]memory.RotationRecord, error) {
	grouped := make(map[string][]rotationItem)
	namespaces := make([]string, 0)
	for _, item := range items {
		if _, exists := grouped[item.Namespace]; !exists {
			namespaces = append(namespaces, item.Namespace)
		}
		grouped[item.Namespace] = append(grouped[item.Namespace], item)
	}
	sort.Strings(namespaces)

	records := make([]memory.RotationRecord, 0, len(items))
	kept := make(map[string]map[string]bool, len(namespaces))
	for _, namespace := range namespaces {
		group := grouped[namespace]
		seen := make(map[string]bool)
		kept[namespace] = seen
		for _, chunk := range rotationChunks(group) {
			contents := make([]string, 0, len(chunk))
			for _, item := range chunk {
				contents = append(contents, item.Content)
			}
			result, err := rotationStandardizeHook(ctx, contents, memory.MaxRetainedRunes)
			if err != nil {
				return nil, fmt.Errorf("分区 %q 标准化失败: %w", namespace, err)
			}
			entries := result.Entries
			// 记忆允许模糊：模型给多了只留前若干条，不为了保真把整批都写进库。
			if len(entries) > MemoryOrganizer.RetainPerBatchMax {
				logger.Info(lunarCoreModule, "[记忆轮转] 分区 %q 本批 %d 条压缩到 %d 条", namespace, len(entries), MemoryOrganizer.RetainPerBatchMax)
				entries = entries[:MemoryOrganizer.RetainPerBatchMax]
			}
			entries = fitStandardizedEntries(ctx, entries)
			// 压缩后可能变多（模型拆句），仍按每批上限收敛，避免一批流水账挤占记忆库。
			if len(entries) > MemoryOrganizer.RetainPerBatchMax {
				logger.Info(lunarCoreModule, "[记忆轮转] 分区 %q 压缩后仍有 %d 条，按上限丢弃尾部", namespace, len(entries))
				entries = entries[:MemoryOrganizer.RetainPerBatchMax]
			}
			stamp := chunk[0].Timestamp
			role := chunk[0].Role
			for _, entry := range entries {
				if seen[entry] {
					continue
				}
				seen[entry] = true
				records = append(records, memory.RotationRecord{
					Namespace: namespace,
					Role:      role,
					Content:   entry,
					Timestamp: stamp,
				})
			}
		}
	}
	return records, nil
}

// rotationChunks 按条数与总字数双上限切批。
func rotationChunks(items []rotationItem) [][]rotationItem {
	chunks := make([][]rotationItem, 0, len(items)/rotationStandardizeBatch+1)
	start := 0
	for start < len(items) {
		end := start
		runes := 0
		for end < len(items) && end-start < rotationStandardizeBatch {
			size := len([]rune(items[end].Content))
			if end > start && runes+size > rotationStandardizeRunes {
				break
			}
			runes += size
			end++
		}
		chunks = append(chunks, items[start:end])
		start = end
	}
	return chunks
}

// fitStandardizedEntries 统一记忆格式，并处理仍然超长的条目。
//
// 记忆库允许有损：超长条目先交给智能体压缩；压缩失败或结果仍超限时直接丢弃，
// 不再为了保真做机械拆分，也不因此让整轮任务失败。
func fitStandardizedEntries(ctx context.Context, entries []string) []string {
	out := make([]string, 0, len(entries))
	for _, raw := range entries {
		entry := normalizeMemoryEntry(raw)
		if entry == "" {
			continue
		}
		if len([]rune(entry)) <= memory.MaxRetainedRunes {
			out = append(out, entry)
			continue
		}
		pieces, err := rotationFitHook(ctx, entry, memory.MaxRetainedRunes)
		if err != nil {
			logger.Warn(lunarCoreModule, "[记忆轮转] 超长条目压缩失败，直接丢弃: %v", err)
			continue
		}
		if len(pieces) == 0 {
			logger.Info(lunarCoreModule, "[记忆轮转] 模型判定超长条目无留存价值，已丢弃")
			continue
		}
		if len(pieces) > 1 {
			logger.Info(lunarCoreModule, "[记忆轮转] 超长条目被拆成 %d 条短记忆", len(pieces))
		}
		for _, piece := range pieces {
			normalized := normalizeMemoryEntry(piece)
			if normalized == "" {
				continue
			}
			if len([]rune(normalized)) > memory.MaxRetainedRunes {
				logger.Warn(lunarCoreModule, "[记忆轮转] 压缩结果仍超限，丢弃该条")
				continue
			}
			out = append(out, normalized)
		}
	}
	return out
}

// normalizeMemoryEntry 剥离可能被模型回抄的发言前缀，并压成单段纯文本。
func normalizeMemoryEntry(text string) string {
	body := memory.CleanChatBody(text)
	if body == "" {
		return ""
	}
	return strings.TrimSpace(memory.ContextRecord{Detail: body}.String())
}

// ==== 本地兜底 ====

// fallbackRotationRecords 不依赖模型，按确定性规则生成入库条目。
//
// 记忆库允许有损：每条最多留一句主干，超出上限的部分直接舍弃；同一分区内逐字符
// 重复的条目只留一条。这里不追求信息完整，只保证不把模型不可用变成记忆断档。
func fallbackRotationRecords(items []rotationItem) []memory.RotationRecord {
	records := make([]memory.RotationRecord, 0, len(items))
	seen := make(map[string]map[string]bool)
	for _, item := range items {
		namespace := strings.TrimSpace(item.Namespace)
		if namespace == "" {
			continue
		}
		piece := compressMemoryText(item.Content, memory.MaxRetainedRunes)
		if piece == "" {
			continue
		}
		index := seen[namespace]
		if index == nil {
			index = make(map[string]bool)
			seen[namespace] = index
		}
		if index[piece] {
			continue
		}
		index[piece] = true
		records = append(records, memory.RotationRecord{
			Namespace: namespace,
			Role:      item.Role,
			Content:   piece,
			Timestamp: item.Timestamp,
		})
	}
	return records
}

// compressMemoryText 把一段正文压成不超过上限的一句主干。
//
// 优先停在句末，其次停在逗号，都没有时按上限硬切；被舍弃的部分用省略号标记，
// 这是记忆库允许的有损压缩，不是逐字保真的存档。
func compressMemoryText(text string, limit int) string {
	body := normalizeMemoryEntry(text)
	runes := []rune(body)
	if len(runes) == 0 {
		return ""
	}
	if limit <= 0 || len(runes) <= limit {
		return body
	}
	// 省略号也算一个字符：先留出 1 字预算，再找断句点。
	budget := limit - 1
	if budget <= 0 {
		return ""
	}
	cut := budget
	if index := lastBreakRune(runes, budget, "。！？；\n"); index > 0 {
		cut = index
	} else if index := lastBreakRune(runes, budget, "，、,"); index > 0 {
		cut = index
	}
	head := strings.TrimSpace(string(runes[:cut]))
	if head == "" {
		return ""
	}
	if cut < len(runes) {
		head += "…"
	}
	return head
}

// lastBreakRune 在 [limit/2, limit] 内从后往前找断句标点，返回切点（标点后一位）。
func lastBreakRune(runes []rune, limit int, marks string) int {
	for i := limit; i > limit/2; i-- {
		if i >= len(runes) {
			continue
		}
		if strings.ContainsRune(marks, runes[i-1]) {
			return i
		}
	}
	return 0
}

// ==== 摘要与窗口 ====

// rotationHandlePattern 资源句柄（@A.12 / @F.3:xxx）：摘要里不属于用户身份，也不该出现。
var rotationHandlePattern = regexp.MustCompile(`@[A-Za-z]\.[0-9]+(?:[:：][^\s，。；]*)?`)

// scrubRotationSummary 清除摘要中的用户标识。
//
// 提示词已经要求模型不要写昵称，这里再做一次确定性兜底：把本批出现过的分区名
// 统一替换为「对方」，资源句柄替换为「附件」，并剥掉可能被回抄的发言前缀。
func scrubRotationSummary(summary string, items []rotationItem) string {
	text := memory.CleanChatBody(summary)
	if strings.TrimSpace(text) == "" {
		return ""
	}
	names := make([]string, 0)
	seen := make(map[string]bool)
	for _, item := range items {
		name := strings.TrimSpace(item.Namespace)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		names = append(names, name)
	}
	// 长名字优先替换，避免短名字先命中把长名字切碎。
	sort.Slice(names, func(i, j int) bool {
		return len([]rune(names[i])) > len([]rune(names[j]))
	})
	for _, name := range names {
		text = strings.ReplaceAll(text, name, "对方")
	}
	text = rotationHandlePattern.ReplaceAllString(text, "附件")
	return strings.TrimSpace(text)
}

// installRotationSummary 把摘要挂到近期窗口最顶部，并随轮转状态落盘。
//
// 摘要仍然只作为模型窗口的压缩参考，不进入 Messages、不写记忆库；
// 落盘仅用于进程重启后恢复同一份窗口摘要，避免重启后上下文“失忆”。
func installRotationSummary(text string) {
	text = strings.TrimSpace(text)
	if dialogueRole != nil {
		dialogueRole.setRotationSummary(text)
	}
	rotationQueue.mu.Lock()
	if rotationQueue.windowSummary != text {
		rotationQueue.windowSummary = text
		rotationQueue.saveLocked()
	}
	rotationQueue.mu.Unlock()
}

// rotationPreviousSummary 上一轮摘要：滚动摘要需要承接更早的内容。
func rotationPreviousSummary() string {
	rotationQueue.mu.Lock()
	defer rotationQueue.mu.Unlock()
	return rotationQueue.prevSummary
}

// setRotationPreviousSummary 记录本轮摘要，供下一轮承接，并随轮转状态落盘。
func setRotationPreviousSummary(text string) {
	text = strings.TrimSpace(text)
	rotationQueue.mu.Lock()
	if rotationQueue.prevSummary != text {
		rotationQueue.prevSummary = text
		rotationQueue.saveLocked()
	}
	rotationQueue.mu.Unlock()
}

// toSummaryInputs 把轮转条目转成摘要素材。
func toSummaryInputs(items []rotationItem) []MemoryOrganizer.SummaryInput {
	out := make([]MemoryOrganizer.SummaryInput, 0, len(items))
	for _, item := range items {
		out = append(out, MemoryOrganizer.SummaryInput{
			Speaker:   item.Namespace,
			Timestamp: item.Timestamp,
			Content:   item.Content,
		})
	}
	return out
}

// ==== 队列读写 ====

// peekRotationJob 查看队首任务（不弹出）。
func peekRotationJob() (rotationJob, bool) {
	rotationQueue.mu.Lock()
	defer rotationQueue.mu.Unlock()
	if len(rotationQueue.jobs) == 0 {
		return rotationJob{}, false
	}
	return rotationQueue.jobs[0], true
}

// finishRotationJob 任务成功后从队列移除并落盘。
func finishRotationJob(id string) {
	rotationQueue.mu.Lock()
	defer rotationQueue.mu.Unlock()
	for index, job := range rotationQueue.jobs {
		if job.ID != id {
			continue
		}
		rotationQueue.jobs = append(rotationQueue.jobs[:index], rotationQueue.jobs[index+1:]...)
		break
	}
	rotationQueue.saveLocked()
}

// scheduleRotationRetry 记录一次失败与下次可尝试时间并落盘；本次小憩据此结束让出推理槽。
func scheduleRotationRetry(id string, attempts int) {
	delay := rotationRetryDelay(attempts)
	nextAttemptAt := time.Now().Add(delay).UnixMilli()
	rotationQueue.mu.Lock()
	for index := range rotationQueue.jobs {
		if rotationQueue.jobs[index].ID == id {
			rotationQueue.jobs[index].Attempts = attempts
			rotationQueue.jobs[index].NextAttemptAt = nextAttemptAt
			break
		}
	}
	rotationQueue.saveLocked()
	rotationQueue.mu.Unlock()
	logger.Warn(lunarCoreModule, "[记忆轮转] 任务 %s 将在 %s 后重试", id, delay)
}

// loadLocked 载入磁盘状态；文件损坏或版本不符时丢弃并继续。
func (q *rotationQueueState) loadLocked() {
	if strings.TrimSpace(config.LocalDir) == "" {
		return
	}
	raw, ok := persistence.ReadFileBytes(rotationQueueFile)
	if !ok || len(raw) == 0 {
		return
	}
	var snapshot rotationQueueFileState
	if err := json.Unmarshal(raw, &snapshot); err != nil {
		logger.Warn(lunarCoreModule, "[记忆轮转] 状态文件损坏，已忽略: %v", err)
		return
	}
	if snapshot.Version != rotationQueueVersion {
		logger.Warn(lunarCoreModule, "[记忆轮转] 状态文件版本不符（%d != %d），已忽略", snapshot.Version, rotationQueueVersion)
		return
	}
	q.jobs = snapshot.Jobs
	q.prevSummary = snapshot.PreviousSummary
	q.windowSummary = snapshot.WindowSummary
	q.saved = string(raw)
	if len(q.jobs) > 0 {
		logger.Info(lunarCoreModule, "[记忆轮转] 已恢复 %d 个未完成任务", len(q.jobs))
	}
	if q.prevSummary != "" {
		logger.Info(lunarCoreModule, "[记忆轮转] 已恢复滚动摘要（%d 字）", len([]rune(q.prevSummary)))
	}
}

// saveLocked 原子落盘队列与压缩摘要；内容未变化时跳过写入。
func (q *rotationQueueState) saveLocked() {
	if !q.persistEnabled || strings.TrimSpace(config.LocalDir) == "" {
		return
	}
	snapshot := rotationQueueFileState{
		Version:         rotationQueueVersion,
		Jobs:            q.jobs,
		PreviousSummary: q.prevSummary,
		WindowSummary:   q.windowSummary,
	}
	raw, err := json.MarshalIndent(snapshot, "", "  ")
	if err != nil {
		logger.Warn(lunarCoreModule, "[记忆轮转] 状态序列化失败: %v", err)
		return
	}
	text := string(raw)
	if text == q.saved {
		return
	}
	if err := persistence.WriteFileAtomic(rotationQueueFile, raw); err != nil {
		logger.Warn(lunarCoreModule, "[记忆轮转] 状态落盘失败: %v", err)
		return
	}
	q.saved = text
}

// ==== 统计辅助 ====

// countNamespaces 统计条目覆盖的用户分区数。
func countNamespaces(items []rotationItem) int {
	seen := make(map[string]bool, len(items))
	for _, item := range items {
		seen[item.Namespace] = true
	}
	return len(seen)
}
