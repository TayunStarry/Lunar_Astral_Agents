package wishchain

// wish.go 愿望的增删改查、优先级、到期通知与结算。
//
// 容量规则：待实现列表最多 16 条；优先级取 0-15 的整数，0 为最高优先级。
// 每次写入都会原子落盘到统一持久化文件。

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"LunarSubsystem/LunarHarness/engine/logger"
)

// AutoPriority 表示由系统自动分配最低可用优先级。
const AutoPriority = -1

// List 返回按优先级从高到低排序的待实现愿望副本。
func List() []Wish {
	mu.Lock()
	defer mu.Unlock()
	ensureLoadedLocked()
	return pendingLocked()
}

// All 返回全部愿望（待实现在前，已完成在后）。
func All() []Wish {
	mu.Lock()
	defer mu.Unlock()
	ensureLoadedLocked()
	pending := pendingLocked()
	out := append([]Wish(nil), pending...)
	completed := make([]Wish, 0)
	for _, item := range state.Wishes {
		if item.Status == StatusCompleted {
			completed = append(completed, item)
		}
	}
	sort.SliceStable(completed, func(i, j int) bool { return completed[i].CompletedAt > completed[j].CompletedAt })
	return append(out, completed...)
}

// CountPending 返回待实现愿望数量。
func CountPending() int {
	mu.Lock()
	defer mu.Unlock()
	ensureLoadedLocked()
	return countPendingLocked()
}

// Add 新增一条愿望；priority 传 AutoPriority 时自动取最低可用优先级。
func Add(content, due string, priority int) (Wish, error) {
	content = strings.TrimSpace(content)
	if content == "" {
		return Wish{}, fmt.Errorf("愿望内容不能为空")
	}
	normalizedDue, err := normalizeDue(due)
	if err != nil {
		return Wish{}, err
	}

	mu.Lock()
	defer mu.Unlock()
	ensureLoadedLocked()
	if countPendingLocked() >= MaxPending {
		return Wish{}, ErrCapacity
	}
	if priority == AutoPriority {
		priority = nextPriorityLocked()
	}
	if err := validatePriority(priority); err != nil {
		return Wish{}, err
	}
	now := time.Now().Unix()
	item := Wish{
		ID:        generateID(),
		Content:   content,
		Due:       normalizedDue,
		Priority:  priority,
		Status:    StatusPending,
		CreatedAt: now,
		UpdatedAt: now,
	}
	state.Wishes = append(state.Wishes, item)
	saveLocked()
	logger.Info(Module, "[愿望] 新增 %s：P%d %s（%s）", item.ID, item.Priority, item.Content, item.Due)
	return item, nil
}

// Update 改写愿望：内容 / 期限 / 优先级至少提供一个；priority 传 AutoPriority 表示不改。
func Update(id, content, due string, priority int) (Wish, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return Wish{}, fmt.Errorf("愿望 ID 不能为空")
	}
	content = strings.TrimSpace(content)
	due = strings.TrimSpace(due)
	if content == "" && due == "" && priority == AutoPriority {
		return Wish{}, fmt.Errorf("至少需要提供内容、期限或优先级")
	}
	normalizedDue, err := normalizeDue(due)
	if err != nil {
		return Wish{}, err
	}
	if priority != AutoPriority {
		if err := validatePriority(priority); err != nil {
			return Wish{}, err
		}
	}

	mu.Lock()
	defer mu.Unlock()
	ensureLoadedLocked()
	index := findLocked(id)
	if index < 0 {
		return Wish{}, fmt.Errorf("未找到愿望 %s", id)
	}
	item := &state.Wishes[index]
	if item.Status == StatusCompleted {
		return Wish{}, fmt.Errorf("愿望 %s 已完成，不能再改写", id)
	}
	if content != "" {
		item.Content = content
	}
	if normalizedDue != "" {
		if oldDue, ok := ParseDue(item.Due); ok {
			if newDue, ok := ParseDue(normalizedDue); ok && newDue.After(oldDue) {
				item.PostponedCount++
				// 延期后重新进入临近 / 逾期判断。
				item.NearSettled = false
				item.Notified = false
			}
		}
		item.Due = normalizedDue
		// 期限改到未来后重新允许一次到期提醒。
		if newDue, ok := ParseDue(normalizedDue); ok && newDue.After(time.Now()) {
			item.Notified = false
			item.NearSettled = false
		}
	}
	if priority != AutoPriority {
		item.Priority = priority
	}
	item.UpdatedAt = time.Now().Unix()
	saveLocked()
	logger.Info(Module, "[愿望] 改写 %s：P%d %s（%s）", item.ID, item.Priority, item.Content, item.Due)
	return *item, nil
}

// SetPriority 只调整优先级。
func SetPriority(id string, priority int) (Wish, error) {
	if err := validatePriority(priority); err != nil {
		return Wish{}, err
	}
	id = strings.TrimSpace(id)
	mu.Lock()
	defer mu.Unlock()
	ensureLoadedLocked()
	index := findLocked(id)
	if index < 0 {
		return Wish{}, fmt.Errorf("未找到愿望 %s", id)
	}
	item := &state.Wishes[index]
	if item.Status == StatusCompleted {
		return Wish{}, fmt.Errorf("愿望 %s 已完成，不能再调整优先级", id)
	}
	item.Priority = priority
	item.UpdatedAt = time.Now().Unix()
	saveLocked()
	logger.Info(Module, "[愿望] 调整优先级 %s：P%d %s", item.ID, item.Priority, item.Content)
	return *item, nil
}

// Complete 标记愿望完成。
func Complete(id string) (Wish, error) {
	id = strings.TrimSpace(id)
	mu.Lock()
	defer mu.Unlock()
	ensureLoadedLocked()
	index := findLocked(id)
	if index < 0 {
		return Wish{}, fmt.Errorf("未找到愿望 %s", id)
	}
	item := &state.Wishes[index]
	if item.Status == StatusCompleted {
		return *item, nil
	}
	now := time.Now().Unix()
	item.Status = StatusCompleted
	item.CompletedAt = now
	item.UpdatedAt = now
	item.CompletedSettled = false
	saveLocked()
	logger.Info(Module, "[愿望] 完成 %s：%s", item.ID, item.Content)
	return *item, nil
}

// Delete 删除愿望。
func Delete(id string) (Wish, error) {
	id = strings.TrimSpace(id)
	mu.Lock()
	defer mu.Unlock()
	ensureLoadedLocked()
	index := findLocked(id)
	if index < 0 {
		return Wish{}, fmt.Errorf("未找到愿望 %s", id)
	}
	deleted := state.Wishes[index]
	state.Wishes = append(state.Wishes[:index], state.Wishes[index+1:]...)
	saveLocked()
	logger.Info(Module, "[愿望] 删除 %s：%s", deleted.ID, deleted.Content)
	return deleted, nil
}

// Get 读取单条愿望。
func Get(id string) (Wish, bool) {
	id = strings.TrimSpace(id)
	mu.Lock()
	defer mu.Unlock()
	ensureLoadedLocked()
	index := findLocked(id)
	if index < 0 {
		return Wish{}, false
	}
	return state.Wishes[index], true
}

// Query 按关键词筛选愿望并返回可直接交给模型的结果文本。
func Query(keywords []string) string {
	trimmed := make([]string, 0, len(keywords))
	for _, keyword := range keywords {
		if value := strings.TrimSpace(keyword); value != "" {
			trimmed = append(trimmed, value)
		}
	}
	all := All()
	if len(all) == 0 {
		return "当前没有待实现的愿望。"
	}
	matched := make([]Wish, 0, len(all))
	for _, item := range all {
		if matchesKeywords(item, trimmed) {
			matched = append(matched, item)
		}
	}
	if len(matched) == 0 {
		return fmt.Sprintf("当前共有 %d 条愿望，但没有命中关键词「%s」的愿望。",
			len(all), strings.Join(trimmed, "、"))
	}
	var builder strings.Builder
	if len(trimmed) > 0 {
		builder.WriteString(fmt.Sprintf("当前共有 %d 条愿望，命中「%s」的有 %d 条（按优先级排序）",
			len(all), strings.Join(trimmed, "、"), len(matched)))
	} else {
		builder.WriteString(fmt.Sprintf("当前共有 %d 条愿望（按优先级排序）", len(matched)))
	}
	for _, item := range matched {
		builder.WriteString("\n")
		builder.WriteString(formatWishLine(item))
	}
	return builder.String()
}
