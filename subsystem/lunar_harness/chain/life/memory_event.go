package life

// memory_event.go 记忆整理执行器：不是可挑选事件，由固定步骤直接调用。
//
// 每轮做两件事：
//  1. 正文逐字符完全一致的重复记录直接丢弃，每组只保留最早一条——不调模型、不进入整合分组；
//  2. 同一分区内语义高度相似的聊天记录聚成组，逐组交给记忆整合智能体；
//     智能体通过工具调用提交「合并正文」或「整组无可整理正文的舍弃决定」：
//     合并时用一条新记录替换原组，舍弃时删除整组记录。
//     整合失败（报错 / 超时 / 未调用工具 / 参数不可用）由智能体按基座策略重试，最多 3 次尝试。
//
// 没有重复与相似组时整轮不动作、不消耗额度；任何一组整合失败都只跳过本组，绝不删除旧记录。
// 只有模型显式调用舍弃工具时才会删除记录。
//
// 触发方式只有一种：生活链每轮固定步骤四（steps.go 的 mergePendingMemories）。

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"

	"LunarSubsystem/LunarHarness/engine/agentstatus"
	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/console/logger"
	"LunarSubsystem/LunarHarness/engine/memory"
)

// consolidationGroup 同一分区内语义相近的一组记录。
type consolidationGroup struct {
	Namespace string
	Items     []memory.ConsolidationItem
}

type memoryRun struct {
	data     memoryRunData
	groups   []consolidationGroup
	index    int
	activity string
}

// NoWork 本次整理没有产生任何动作（没有相似组）。
func (r *memoryRun) NoWork() bool { return len(r.groups) == 0 }

func (r *memoryRun) Start(ctx context.Context, _ Env) error {
	if err := ensureMemoryReady(); err != nil {
		return err
	}
	items := memory.ListConsolidationItems()
	items, dropped, err := dropExactDuplicates(items)
	if err != nil {
		return err
	}
	if dropped > 0 {
		logger.Info(Module, "[记忆整理] 丢弃正文完全重复的记录 %d 条，每组只保留最早一条", dropped)
	}
	r.groups = groupSimilarItems(items, memoryClusterThreshold)
	r.data = memoryRunData{Total: len(r.groups)}
	if len(r.groups) == 0 {
		logger.Info(Module, "[记忆整理] 本次不整理：没有高相似聊天记录（共 %d 条）", len(items))
		return nil
	}
	// 有实际整理工作才开始「小憩」；空轮不改变人物状态。
	agentstatus.Push(agentstatus.Napping)
	grouped := 0
	for _, group := range r.groups {
		grouped += len(group.Items)
	}
	logger.Info(Module, "[记忆整理] 相似聊天记录 %d 条聚成 %d 组，逐组合并", grouped, len(r.groups))
	return nil
}

// Next 执行下一组整理。
func (r *memoryRun) Next(ctx context.Context, env Env) (EventStep, error) {
	step, err := r.nextStep(ctx, env)
	// 整理结束或失败：主动收起「小憩」，不必等状态到期。
	if err != nil || step.Done {
		agentstatus.Clear(agentstatus.Napping)
	}
	switch {
	case err != nil:
	case step.Done:
		r.activity = r.finishActivity()
	default:
		r.activity = fmt.Sprintf("在整理记忆（已完成 %d/%d 组）", r.data.Index, r.data.Total)
	}
	return step, err
}

// ActivityText 返回本步骤对应的状态文案。
func (r *memoryRun) ActivityText() string { return r.activity }

func (r *memoryRun) finishActivity() string {
	if len(r.groups) == 0 {
		return "翻了翻记忆，暂时没有要整理的"
	}
	return fmt.Sprintf("整理完记忆：%d 组都处理好了", len(r.groups))
}

func (r *memoryRun) nextStep(ctx context.Context, _ Env) (EventStep, error) {
	if r.index >= len(r.groups) {
		return EventStep{Done: true, Record: "小憩了片刻", Detail: "全部相似组完成"}, nil
	}
	group := r.groups[r.index]
	if err := processConsolidationGroup(ctx, group); err != nil {
		logger.Warn(Module, "[记忆整理] 第 %d/%d 组整理失败，保留原记录不动: %v", r.index+1, len(r.groups), err)
	}
	r.index++
	r.data.Index = r.index
	if r.index >= len(r.groups) {
		return EventStep{Done: true, Record: "小憩了片刻", Detail: "全部相似组完成"}, nil
	}
	return EventStep{
		Done:   false,
		Detail: fmt.Sprintf("第 %d/%d 组完成，本组 %d 条旧记忆", r.index, len(r.groups), len(group.Items)),
	}, nil
}

// dropExactDuplicates 丢弃正文逐字符完全一致的重复记录，每组只保留最早一条。
//
// 判定按分区进行：同一发言人目录下正文完全相同的记录才视为重复，不同分区的
// 相同正文属于不同发言人的独立记录，不能跨分区删除。保留规则是时间戳最早者；
// 时间戳相同时取 ID 较小者。ListConsolidationItems 已按「分区 → 时间 → ID」升序
// 返回，因此每个键首次出现的那条即要保留的记录。返回过滤后的条目与被丢弃条数。
func dropExactDuplicates(items []memory.ConsolidationItem) ([]memory.ConsolidationItem, int, error) {
	kept := make([]memory.ConsolidationItem, 0, len(items))
	seen := make(map[string]bool, len(items))
	dropped := make([]string, 0)
	for _, item := range items {
		key := item.Namespace + "\x00" + item.Content
		if seen[key] {
			dropped = append(dropped, item.ID)
			continue
		}
		seen[key] = true
		kept = append(kept, item)
	}
	if len(dropped) == 0 {
		return kept, 0, nil
	}
	if err := memory.RemoveChatRecords(dropped); err != nil {
		return nil, 0, fmt.Errorf("丢弃重复记录失败: %w", err)
	}
	return kept, len(dropped), nil
}

// processConsolidationGroup 处理一组高度相似的记录：有明确正文时整合成一条替换整组，
// 模型通过舍弃工具判定整组没有可整理正文时删除整组。
//
// 模型报错 / 超时 / 未调用工具 / 参数不可用 / 替换失败都只跳过本组，保留原记录不动。
// 失败重试已在智能体内由基座处理（最多 3 次尝试），这里只处理最终失败。
func processConsolidationGroup(ctx context.Context, group consolidationGroup) error {
	if len(group.Items) < 2 {
		return nil
	}
	contents := make([]string, 0, len(group.Items))
	oldIDs := make([]string, 0, len(group.Items))
	for _, item := range group.Items {
		contents = append(contents, item.Content)
		oldIDs = append(oldIDs, item.ID)
	}
	result, err := mergeHook(ctx, contents)
	if err != nil {
		return fmt.Errorf("整合模型不可用: %w", err)
	}
	if result.Discard {
		reason := strings.TrimSpace(result.Reason)
		if reason == "" {
			reason = "没有可整理的明确正文"
		}
		if err := memory.RemoveChatRecords(oldIDs); err != nil {
			return fmt.Errorf("舍弃记录失败: %w", err)
		}
		logger.Info(Module, "[记忆整理] 舍弃分区 %q 的 %d 条记录：%s", group.Namespace, len(oldIDs), reason)
		return nil
	}
	merged := make([]string, 0, len(result.Entries))
	for _, entry := range result.Entries {
		// 统一记忆格式：压成单段纯文本，去掉模型可能残留的标题/列表符号。
		normalized := memory.ContextRecord{Detail: entry}.String()
		if normalized != "" {
			merged = append(merged, normalized)
		}
	}
	if len(merged) == 0 {
		return fmt.Errorf("整理结果为空")
	}
	// 单条超限时交给记忆整理智能体决定精简还是拆分：绝不在本地静默截断。
	final := make([]string, 0, len(merged))
	for _, entry := range merged {
		if len([]rune(entry)) <= memory.MaxManagedContentRunes {
			final = append(final, entry)
			continue
		}
		fitted, err := fitHook(ctx, entry, memory.MaxManagedContentRunes)
		if err != nil {
			return fmt.Errorf("处理超长记忆失败: %w", err)
		}
		for _, piece := range fitted {
			normalized := memory.ContextRecord{Detail: piece}.String()
			if normalized != "" {
				final = append(final, normalized)
			}
		}
	}
	return memory.ReplaceChatRecords(ctx, oldIDs, final)
}

// groupSimilarItems 按分区聚合同义记录：与组内首条余弦相似度达到阈值即归入同组。
func groupSimilarItems(items []memory.ConsolidationItem, threshold float32) []consolidationGroup {
	byNamespace := make(map[string][]memory.ConsolidationItem)
	for _, item := range items {
		if len(item.Embedding) == 0 || strings.TrimSpace(item.Content) == "" {
			continue
		}
		byNamespace[item.Namespace] = append(byNamespace[item.Namespace], item)
	}
	namespaces := make([]string, 0, len(byNamespace))
	for name := range byNamespace {
		namespaces = append(namespaces, name)
	}
	sort.Strings(namespaces)

	groups := make([]consolidationGroup, 0)
	for _, name := range namespaces {
		records := byNamespace[name]
		local := make([]consolidationGroup, 0)
		for _, item := range records {
			joined := false
			for index := range local {
				if len(local[index].Items) >= memoryGroupMaxItems {
					continue
				}
				if cosineSimilarity(local[index].Items[0].Embedding, item.Embedding) >= threshold {
					local[index].Items = append(local[index].Items, item)
					joined = true
					break
				}
			}
			if !joined {
				local = append(local, consolidationGroup{Namespace: name, Items: []memory.ConsolidationItem{item}})
			}
		}
		for _, group := range local {
			if len(group.Items) >= 2 {
				groups = append(groups, group)
			}
		}
	}
	return groups
}

// cosineSimilarity 余弦相似度。
func cosineSimilarity(a, b []float32) float32 {
	if len(a) == 0 || len(a) != len(b) {
		return 0
	}
	var dot, normA, normB float64
	for index := range a {
		dot += float64(a[index]) * float64(b[index])
		normA += float64(a[index]) * float64(a[index])
		normB += float64(b[index]) * float64(b[index])
	}
	if normA == 0 || normB == 0 {
		return 0
	}
	return float32(dot / (math.Sqrt(normA) * math.Sqrt(normB)))
}

func (r *memoryRun) Snapshot() json.RawMessage {
	raw, _ := json.Marshal(r.data)
	return raw
}

func (r *memoryRun) Restore(raw json.RawMessage) error {
	if len(raw) == 0 {
		return nil
	}
	return json.Unmarshal(raw, &r.data)
}

// ==== 记忆库初始化 ====

var (
	memoryMu    sync.Mutex
	memoryReady bool
)

func ensureMemoryReady() error {
	memoryMu.Lock()
	defer memoryMu.Unlock()
	if memoryReady {
		return nil
	}
	memory.Init(config.MemoryDBDir)
	if err := memory.EnsureReady(); err != nil {
		return fmt.Errorf("记忆库初始化失败: %w", err)
	}
	memoryReady = true
	return nil
}
