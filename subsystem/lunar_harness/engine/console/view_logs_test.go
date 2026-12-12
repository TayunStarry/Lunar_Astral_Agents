package console

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// ageLogsBuild 把「上次重建时间」向前拨一个节流窗口。
//
// 等价于「距离上一帧已经过去了不止一个 logsRebuildMinInterval」，
// 让用例能稳定地走到重建分支，不必真的 sleep 一帧。
func ageLogsBuild(s *logsState) {
	if !s.builtAt.IsZero() {
		s.builtAt = s.builtAt.Add(-logsRebuildMinInterval)
	}
}

// TestLogsStateRefreshesWhenRingBufferFull 回归：日志缓冲满 1000 条后 len(logs) 不再变化，
// 旧实现用长度做缓存键，导致日志屏永远停在旧内容（表现为 “1453-1479/1479 行” 后不再更新）。
//
// 缓存键必须是追加版本号；重建本身的节流由 TestLogsThrottleDefersThenRefreshes 覆盖，
// 这里把节流窗口拨过去，只验证「版本变了就一定会重建」。
func TestLogsStateRefreshesWhenRingBufferFull(t *testing.T) {
	ClearLogs(SourceRaw)
	t.Cleanup(func() { ClearLogs(SourceRaw) })

	s := newLogsState(SourceRaw)
	for i := 0; i < logStoreCap; i++ {
		pushLog(LogLine{Source: "stdout", Level: "INFO", Text: fmt.Sprintf("line-%d", i)}, SourceRaw)
	}
	first := s.content(120)
	if len(first) != logStoreCap {
		t.Fatalf("首次折行行数 = %d，期望 %d", len(first), logStoreCap)
	}
	if !strings.Contains(first[len(first)-1], "line-999") {
		t.Fatalf("首次末尾不是 line-999: %q", first[len(first)-1])
	}

	// 再追加一条：环形缓冲长度仍是 logStoreCap，但内容已滚动。
	pushLog(LogLine{Source: "stdout", Level: "INFO", Text: "line-latest"}, SourceRaw)
	ageLogsBuild(&s)
	second := s.content(120)
	if len(second) != logStoreCap {
		t.Fatalf("追加后折行行数 = %d，期望 %d", len(second), logStoreCap)
	}
	if !strings.Contains(second[len(second)-1], "line-latest") {
		t.Fatalf("缓冲满后视图没有刷新到最新日志，末尾=%q", second[len(second)-1])
	}
	if strings.Contains(second[0], "line-0") {
		t.Fatalf("缓冲满后最旧日志应被挤出，首行=%q", second[0])
	}
}

// TestLogsThrottleDefersThenRefreshes 日志屏重建节流：一个窗口内沿用上一份内容
// （不整屏重排把按键处理饿死），但必须排一次延迟唤醒，窗口过后刷到最新。
//
// 这条守住节流的两个边界：不能「节流成永远不刷新」，也不能「节流后没人叫醒界面」。
func TestLogsThrottleDefersThenRefreshes(t *testing.T) {
	ClearLogs(SourceRaw)
	t.Cleanup(func() { ClearLogs(SourceRaw) })
	logsRefreshPending.Store(false)
	t.Cleanup(func() { logsRefreshPending.Store(false) })

	s := newLogsState(SourceRaw)
	pushLog(LogLine{Source: "stdout", Level: "INFO", Text: "line-0"}, SourceRaw)
	first := s.content(120)
	if len(first) == 0 || !strings.Contains(first[len(first)-1], "line-0") {
		t.Fatalf("首次构建内容不对: %+v", first)
	}

	// 窗口内追加：这一帧先沿用旧内容，并排入延迟唤醒。
	pushLog(LogLine{Source: "stdout", Level: "INFO", Text: "line-1"}, SourceRaw)
	second := s.content(120)
	if !strings.Contains(second[len(second)-1], "line-0") {
		t.Fatalf("节流窗口内不应重建，末尾=%q", second[len(second)-1])
	}
	if !logsRefreshPending.Load() {
		t.Fatal("被节流掉的内容必须排一次延迟唤醒，否则尾行永远刷不出来")
	}

	// 延迟唤醒落地后，下一帧必须重建到最新内容。
	deadline := time.Now().Add(2 * time.Second)
	for logsRefreshPending.Load() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if logsRefreshPending.Load() {
		t.Fatal("延迟唤醒没有复位，刷新通道被永久占用")
	}
	third := s.content(120)
	if !strings.Contains(third[len(third)-1], "line-1") {
		t.Fatalf("延迟唤醒后仍未刷新到最新日志，末尾=%q", third[len(third)-1])
	}
}

// TestLogCategoriesNoDrawPage 绘画不再在系统日志保留专属分页：
// 采样进度只走运行状态进度条，日志标签条不应出现「绘图」。
func TestLogCategoriesNoDrawPage(t *testing.T) {
	for _, category := range logCategories {
		if category == SourceDraw {
			t.Fatal("系统日志不应再包含绘画分类")
		}
	}
	tabs := strings.Join(logCategoryTabs(120, SourceRaw), "\n")
	if strings.Contains(tabs, "绘图") {
		t.Fatalf("日志标签条不应出现「绘图」分页:\n%s", tabs)
	}
	for _, want := range []string{"原始", "警告", "对话", "生活", "后勤"} {
		if !strings.Contains(tabs, want) {
			t.Fatalf("日志标签条缺少 %q:\n%s", want, tabs)
		}
	}
}
