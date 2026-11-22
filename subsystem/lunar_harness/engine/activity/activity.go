package activity

// activity.go 月华「刚刚在做的事情」状态：唯一状态源、线程安全、JSON 持久化。
//
// 状态按事件类型分别保存：同类型再次发生只更新自己的文案，不会覆盖其它类型。
// 跨自然日时整表清空，保证运行时消息里只出现今天真正执行过的事件类型。
//
// 业务链条只需一行调用即可写入，例如：
//
//	activity.Set(activity.KindWatch, "月华刚刚观看了《xxx》的内容")
//
// 运行时消息通过 Entries() 读取，按固定顺序渲染为多条「事件类型：文案」。

import (
	"encoding/json"
	"sort"
	"strings"
	"time"

	"LunarSubsystem/LunarHarness/engine/console/logger"
	"LunarSubsystem/LunarHarness/engine/persistence"
)

const module = "Activity"

// Set 写入某个事件类型最近一次的活动描述并立即持久化。
//
// 空文案视为没有可展示的信息，不写入也不清除已有记录（调用方应避免传空）。
func Set(kind, text string) {
	kind = strings.TrimSpace(kind)
	text = strings.TrimSpace(text)
	if kind == "" || text == "" {
		return
	}
	ensureLoaded()
	mu.Lock()
	ensureDailyLocked(time.Now())
	if state.Entries == nil {
		state.Entries = map[string]string{}
	}
	state.Entries[kind] = text
	state.Version = stateVersion
	state.UpdatedAt = time.Now().Unix()
	saveLocked()
	mu.Unlock()
}

// Clear 删除某个事件类型的活动描述。
func Clear(kind string) {
	kind = strings.TrimSpace(kind)
	if kind == "" {
		return
	}
	ensureLoaded()
	mu.Lock()
	defer mu.Unlock()
	if state.Entries == nil {
		return
	}
	if _, ok := state.Entries[kind]; !ok {
		return
	}
	delete(state.Entries, kind)
	state.UpdatedAt = time.Now().Unix()
	saveLocked()
}

// Entries 返回当天已执行事件类型的活动条目，按固定顺序排列。
//
// 没有记录时返回空切片；未执行的事件类型不会出现在结果中。
func Entries() []Entry {
	ensureLoaded()
	mu.Lock()
	defer mu.Unlock()
	ensureDailyLocked(time.Now())
	return entriesLocked()
}

// Line 渲染运行时消息用的多行活动描述；没有记录时返回空串。
func Line() string {
	entries := Entries()
	if len(entries) == 0 {
		return ""
	}
	lines := make([]string, 0, len(entries))
	for _, entry := range entries {
		lines = append(lines, "- "+entry.Label+"："+entry.Text)
	}
	return fieldPrefix + "\n" + strings.Join(lines, "\n")
}

// entriesLocked 按固定顺序收集非空条目；调用方需持有锁。
func entriesLocked() []Entry {
	if len(state.Entries) == 0 {
		return nil
	}
	out := make([]Entry, 0, len(state.Entries))
	seen := make(map[string]bool, len(state.Entries))
	for _, kind := range kindOrder {
		text := strings.TrimSpace(state.Entries[kind])
		if text == "" {
			continue
		}
		seen[kind] = true
		out = append(out, Entry{Kind: kind, Label: kindLabel(kind), Text: text})
	}
	// 未登记的 kind 放在最后，按名称排序，避免渲染顺序随机。
	extra := make([]string, 0)
	for kind, text := range state.Entries {
		if seen[kind] || strings.TrimSpace(text) == "" {
			continue
		}
		extra = append(extra, kind)
	}
	sort.Strings(extra)
	for _, kind := range extra {
		out = append(out, Entry{Kind: kind, Label: kindLabel(kind), Text: strings.TrimSpace(state.Entries[kind])})
	}
	return out
}

// kindLabel 返回事件类型的中文名；未登记时原样返回。
func kindLabel(kind string) string {
	if label, ok := kindLabels[kind]; ok {
		return label
	}
	return kind
}

// ensureLoaded 首次访问时从磁盘恢复；并发首访由二次检查兜住。
func ensureLoaded() {
	mu.Lock()
	defer mu.Unlock()
	if loaded {
		return
	}
	loadLocked()
	loaded = true
}

// loadLocked 读取持久化状态；调用方需持有锁。
func loadLocked() {
	state = State{Version: stateVersion}
	raw, ok := persistence.ReadFileBytes(stateFile)
	if !ok {
		return
	}
	var saved State
	if err := json.Unmarshal(raw, &saved); err != nil {
		logger.Warn(module, "[活动] 状态文件损坏，使用空状态: %v", err)
		return
	}
	if saved.Entries == nil {
		saved.Entries = map[string]string{}
	}
	if saved.Version == 0 {
		saved.Version = stateVersion
	}
	state = saved
}

// ensureDailyLocked 跨自然日清空活动条目；调用方需持有锁。
func ensureDailyLocked(now time.Time) {
	today := now.Format(dayLayout)
	if state.Date == today {
		return
	}
	state.Date = today
	state.Entries = map[string]string{}
	state.Version = stateVersion
	state.UpdatedAt = now.Unix()
	saveLocked()
}

// saveLocked 持久化当前状态；调用方需持有锁。
func saveLocked() {
	raw, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		logger.Warn(module, "[活动] 状态序列化失败: %v", err)
		return
	}
	if err := persistence.WriteFileAtomic(stateFile, raw); err != nil {
		logger.Warn(module, "[活动] 状态写入失败: %v", err)
	}
}
