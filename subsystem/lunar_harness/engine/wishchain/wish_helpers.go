package wishchain

// wish_helpers.go 愿望内部辅助函数、期限解析与主键生成。

import (
	"crypto/rand"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

// moodStrength 不同愿望事件对心情的影响强度。
func moodStrength(reason string) float64 {
	switch reason {
	case "completed":
		return 0.22
	case "overdue":
		return 0.20
	case "postponed":
		return 0.18
	case "near":
		return 0.12
	default:
		return 0.10
	}
}

// pendingLocked 返回按优先级排序的待实现愿望；调用方需持有锁。
func pendingLocked() []Wish {
	out := make([]Wish, 0, len(state.Wishes))
	for _, item := range state.Wishes {
		if item.Status == StatusPending {
			out = append(out, item)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Priority != out[j].Priority {
			return out[i].Priority < out[j].Priority
		}
		dueI, okI := ParseDue(out[i].Due)
		dueJ, okJ := ParseDue(out[j].Due)
		switch {
		case okI && okJ:
			if !dueI.Equal(dueJ) {
				return dueI.Before(dueJ)
			}
		case okI != okJ:
			return okI
		}
		return out[i].CreatedAt < out[j].CreatedAt
	})
	return out
}

// countPendingLocked 待实现数量；调用方需持有锁。
func countPendingLocked() int {
	count := 0
	for _, item := range state.Wishes {
		if item.Status == StatusPending {
			count++
		}
	}
	return count
}

// nextPriorityLocked 取 0-15 中最小可用优先级；调用方需持有锁。
func nextPriorityLocked() int {
	used := make(map[int]bool, MaxPending)
	for _, item := range state.Wishes {
		if item.Status == StatusPending {
			used[item.Priority] = true
		}
	}
	for priority := MinPriority; priority <= MaxPriority; priority++ {
		if !used[priority] {
			return priority
		}
	}
	return MaxPriority
}

// validatePriority 校验优先级范围。
func validatePriority(priority int) error {
	if priority < MinPriority || priority > MaxPriority {
		return fmt.Errorf("优先级必须是 %d-%d 的整数（0 最高）", MinPriority, MaxPriority)
	}
	return nil
}

// findLocked 查找愿望下标；未找到返回 -1。
func findLocked(id string) int {
	for index := range state.Wishes {
		if state.Wishes[index].ID == id {
			return index
		}
	}
	return -1
}

// matchesKeywords 关键词为空时全部命中；否则内容包含任一关键词即命中。
func matchesKeywords(item Wish, keywords []string) bool {
	if len(keywords) == 0 {
		return true
	}
	content := strings.ToLower(item.Content)
	for _, keyword := range keywords {
		if strings.Contains(content, strings.ToLower(keyword)) {
			return true
		}
	}
	return false
}

// formatWishLine 单条愿望的展示文本。
func formatWishLine(item Wish) string {
	due := "无期限"
	if parsed, ok := ParseDue(item.Due); ok {
		due = parsed.Format("2006-01-02 15:04")
	}
	if isOverdue(item, time.Now()) {
		due = "已逾期"
	}
	return fmt.Sprintf("P%d｜%s｜%s｜ID:%s", item.Priority, due, item.Content, item.ID)
}

// normalizeDue 归一化期限；空串表示没有期限。
func normalizeDue(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	normalized := NormalizeTime(raw)
	if normalized == "" {
		return "", fmt.Errorf("无法解析时间格式 %q", raw)
	}
	return normalized, nil
}

// ParseDue 解析愿望期限。
func ParseDue(raw string) (time.Time, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, false
	}
	parsed, err := time.ParseInLocation("2006-01-02T15:04:05", raw, time.Local)
	if err != nil {
		return time.Time{}, false
	}
	return parsed, true
}

// NormalizeTime 归一化时间格式；无法解析返回空串。
func NormalizeTime(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	for _, layout := range timeLayouts {
		if parsed, err := time.ParseInLocation(layout, trimmed, time.Local); err == nil {
			return formatISO(parsed)
		}
	}
	if match := cnDateRegex.FindStringSubmatch(trimmed); match != nil {
		year, _ := strconv.Atoi(match[1])
		month, _ := strconv.Atoi(match[2])
		day, _ := strconv.Atoi(match[3])
		hour, _ := strconv.Atoi(match[4])
		minute, _ := strconv.Atoi(match[5])
		second := 0
		if match[6] != "" {
			second, _ = strconv.Atoi(match[6])
		}
		return formatISO(time.Date(year, time.Month(month), day, hour, minute, second, 0, time.Local))
	}
	return ""
}

// formatISO 统一时间文本。
func formatISO(value time.Time) string { return value.Format("2006-01-02T15:04:05") }

// generateID 生成 UUID v4 形式的主键。
func generateID() string {
	buf := make([]byte, 16)
	_, _ = rand.Read(buf)
	buf[6] = (buf[6] & 0x0f) | 0x40
	buf[8] = (buf[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", buf[0:4], buf[4:6], buf[6:8], buf[8:10], buf[10:16])
}
