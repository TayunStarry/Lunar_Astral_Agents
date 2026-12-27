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
// 整个管线在独立后台协程里串行执行，人格回合只负责把批次入队，不等待模型调用；
// 队列本身是操作性状态，落盘到 database/memory/rotation_queue.json，进程重启后继续。

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"LunarSubsystem/LunarHarness/agents/MemoryOrganizer"
	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/logger"
	"LunarSubsystem/LunarHarness/engine/memory"
	"LunarSubsystem/LunarHarness/engine/persistence"
	"LunarSubsystem/LunarHarness/engine/runmode"
)

const (
	// rotationQueueFile 轮转队列（操作性状态，不是记忆库内容）。
	rotationQueueFile = "database/memory/rotation_queue.json"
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
	ID        string         `json:"id"`
	CreatedAt int64          `json:"created_at"`
	Attempts  int            `json:"attempts,omitempty"`
	Items     []rotationItem `json:"items"`
}

// rotationQueueState 轮转队列与后台协程状态。
type rotationQueueState struct {
	mu          sync.Mutex
	jobs        []rotationJob
	prevSummary string
	saved       string
	started     bool
	// persistEnabled 仅运行时开启：单元测试不入盘，避免污染真实数据目录。
	persistEnabled bool
	wake           chan struct{}
	stopCh         chan struct{}
	wg             sync.WaitGroup
}

var rotationQueue rotationQueueState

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
)

// startMemoryRotation 启动轮转协程并载入上次未完成的队列。
func startMemoryRotation() {
	rotationQueue.mu.Lock()
	if rotationQueue.started {
		rotationQueue.mu.Unlock()
		return
	}
	rotationQueue.started = true
	rotationQueue.persistEnabled = true
	rotationQueue.wake = make(chan struct{}, 1)
	rotationQueue.stopCh = make(chan struct{})
	rotationQueue.loadLocked()
	pending := len(rotationQueue.jobs)
	stop, wake := rotationQueue.stopCh, rotationQueue.wake
	rotationQueue.mu.Unlock()

	rotationQueue.wg.Add(1)
	go rotationLoop(stop, wake)
	logger.Info(lunarCoreModule, "[记忆轮转] 后台整理管线已启动，待处理任务 %d 个", pending)
}

// stopMemoryRotation 停止轮转协程；未完成任务保留在磁盘队列里，下次启动继续。
func stopMemoryRotation(timeout time.Duration) {
	rotationQueue.mu.Lock()
	if !rotationQueue.started {
		rotationQueue.mu.Unlock()
		return
	}
	rotationQueue.started = false
	stop := rotationQueue.stopCh
	rotationQueue.stopCh = nil
	rotationQueue.mu.Unlock()

	close(stop)
	done := make(chan struct{})
	go func() {
		rotationQueue.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(timeout):
		logger.Warn(lunarCoreModule, "[记忆轮转] 停止等待超时，未完成任务保留在磁盘队列")
	}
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
	started := rotationQueue.started
	rotationQueue.mu.Unlock()

	logger.Info(lunarCoreModule, "[记忆轮转] 已入队 %d 条记忆（%d 个用户分区）", len(items), countNamespaces(items))
	if started {
		notifyRotation()
	}
}

// notifyRotation 唤醒后台协程；已有待处理信号时不重复排队。
func notifyRotation() {
	rotationQueue.mu.Lock()
	wake := rotationQueue.wake
	rotationQueue.mu.Unlock()
	if wake == nil {
		return
	}
	select {
	case wake <- struct{}{}:
	default:
	}
}

// rotationLoop 串行消费轮转任务。
// 每轮先排空队列再等待唤醒：启动时恢复的未完成任务不需要等下一次入队才开始处理。
func rotationLoop(stop <-chan struct{}, wake <-chan struct{}) {
	defer rotationQueue.wg.Done()
	for {
		// 纯服务器模式：暂停人格记忆整理，不消费队列；关闭后自动继续。
		if runmode.PureServerMode() {
			select {
			case <-stop:
				return
			case <-time.After(300 * time.Millisecond):
			}
			continue
		}
		for {
			job, ok := peekRotationJob()
			if !ok {
				break
			}
			if err := processRotationJob(job); err != nil {
				attempts := job.Attempts + 1
				logger.Warn(lunarCoreModule, "[记忆轮转] 任务 %s 第 %d 次整理失败: %v", job.ID, attempts, err)
				if attempts >= rotationMaxAttempts {
					if fallbackErr := fallbackRotationJob(job); fallbackErr == nil {
						finishRotationJob(job.ID)
						logger.Warn(lunarCoreModule, "[记忆轮转] 任务 %s 已改用本地兜底整理入库", job.ID)
						continue
					} else {
						logger.Error(lunarCoreModule, "[记忆轮转] 任务 %s 兜底入库失败: %v", job.ID, fallbackErr)
					}
				}
				updateRotationAttempt(job.ID, attempts)
				if !waitRotationRetry(stop, attempts) {
					return
				}
				continue
			}
			finishRotationJob(job.ID)
		}
		select {
		case <-stop:
			return
		case <-wake:
		}
	}
}

// waitRotationRetry 指数退避等待；收到停止信号时返回 false。
func waitRotationRetry(stop <-chan struct{}, attempts int) bool {
	shift := attempts - 1
	if shift > 4 {
		shift = 4
	}
	delay := rotationRetryBackoff * time.Duration(1<<shift)
	select {
	case <-stop:
		return false
	case <-time.After(delay):
		return true
	}
}

// processRotationJob 执行一次完整轮转：摘要 → 过滤 → 标准化 → 落库。
func processRotationJob(job rotationJob) error {
	if !ensureMemoryReady() {
		return fmt.Errorf("记忆库未就绪")
	}

	ctx, cancel := context.WithTimeout(context.Background(), rotationJobTimeout)
	defer cancel()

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
	report, err := memory.AppendRotationRecords(ctx, records)
	if err != nil {
		return err
	}
	// 摘要只在整批成功后进入滚动摘要，失败重试时不会把同一批重复承接两次。
	if jobSummary != "" {
		setRotationPreviousSummary(jobSummary)
	}
	logger.Info(lunarCoreModule, "[记忆轮转] 已入库 %d 条（重复跳过 %d，非法拒绝 %d）",
		report.Written, report.Duplicated, report.Rejected)
	return nil
}

// fallbackRotationJob 模型不可用时的本地兜底：确定性去重 + 有损压缩（只留主干）。
func fallbackRotationJob(job rotationJob) error {
	if !ensureMemoryReady() {
		return fmt.Errorf("记忆库未就绪")
	}
	items, _ := filterRotationItems(job.Items)
	records := fallbackRotationRecords(items)
	if len(records) == 0 {
		return nil
	}
	logger.Info(lunarCoreModule, "[记忆轮转] 本地兜底：原始 %d 条 → 入档 %d 条（其余按重复、空值或有损压缩丢弃）", len(items), len(records))
	_, err := memory.AppendRotationRecords(context.Background(), records)
	return err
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

// installRotationSummary 把摘要挂到近期窗口最顶部（仅上下文，不落盘、不入库）。
func installRotationSummary(text string) {
	if dialogueRole == nil {
		return
	}
	dialogueRole.setRotationSummary(text)
}

// rotationPreviousSummary 上一轮摘要：滚动摘要需要承接更早的内容。
func rotationPreviousSummary() string {
	rotationQueue.mu.Lock()
	defer rotationQueue.mu.Unlock()
	return rotationQueue.prevSummary
}

// setRotationPreviousSummary 记录本轮摘要，供下一轮承接。
func setRotationPreviousSummary(text string) {
	rotationQueue.mu.Lock()
	rotationQueue.prevSummary = text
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

// updateRotationAttempt 记录一次失败并落盘，重启后继续退避。
func updateRotationAttempt(id string, attempts int) {
	rotationQueue.mu.Lock()
	defer rotationQueue.mu.Unlock()
	for index := range rotationQueue.jobs {
		if rotationQueue.jobs[index].ID == id {
			rotationQueue.jobs[index].Attempts = attempts
			break
		}
	}
	rotationQueue.saveLocked()
}

// loadLocked 载入磁盘队列；文件损坏时丢弃并继续。
func (q *rotationQueueState) loadLocked() {
	if strings.TrimSpace(config.LocalDir) == "" {
		return
	}
	raw, ok := persistence.ReadFileBytes(rotationQueueFile)
	if !ok || len(raw) == 0 {
		return
	}
	var jobs []rotationJob
	if err := json.Unmarshal(raw, &jobs); err != nil {
		logger.Warn(lunarCoreModule, "[记忆轮转] 队列文件损坏，已忽略: %v", err)
		return
	}
	q.jobs = jobs
	q.saved = string(raw)
	if len(jobs) > 0 {
		logger.Info(lunarCoreModule, "[记忆轮转] 已恢复 %d 个未完成任务", len(jobs))
	}
}

// saveLocked 原子落盘队列；内容未变化时跳过写入。
func (q *rotationQueueState) saveLocked() {
	if !q.persistEnabled || strings.TrimSpace(config.LocalDir) == "" {
		return
	}
	raw, err := json.MarshalIndent(q.jobs, "", "  ")
	if err != nil {
		logger.Warn(lunarCoreModule, "[记忆轮转] 队列序列化失败: %v", err)
		return
	}
	text := string(raw)
	if text == q.saved {
		return
	}
	if err := persistence.WriteFileAtomic(rotationQueueFile, raw); err != nil {
		logger.Warn(lunarCoreModule, "[记忆轮转] 队列落盘失败: %v", err)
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
