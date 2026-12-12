package console

import (
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// logsRebuildMinInterval 日志屏内容重建的最小间隔。
//
// 绘图时原生进度条与采样日志每秒几十条，逐条重建意味着每帧都要把整屏日志
// 重新折行、重排一次；重绘把输入处理挤掉，界面就表现为「按键没反应」。
// 限制重建频率后每帧只做一次轻量判断，尾行由补刷唤醒落到屏幕上。
const logsRebuildMinInterval = 80 * time.Millisecond

var logsRefreshPending atomic.Bool

// scheduleLogsRefresh 排一次延迟唤醒，确保被节流掉的尾行最终会刷新出来。
func scheduleLogsRefresh() {
	if logsRefreshPending.CompareAndSwap(false, true) {
		time.AfterFunc(logsRebuildMinInterval, func() {
			logsRefreshPending.Store(false)
			wakeTUI()
		})
	}
}

// logsState 日志视图状态（多个日志屏共用同一结构）
//
// 不走 bubbles/viewport：日志需要「按显示宽度软折行 + 跟随/暂停 + 位置指示」
// 三件套，自建定高行窗口反而更少意外，且与列表窗口共用同一套滚动语义。
type logsState struct {
	source  LogSource
	offset  int
	follow  bool
	lines   int    // 当前内容行数（位置指示与滚动步长用）
	lastSeq uint64 // 上次构建时的日志追加版本号（不能用条数：环形缓冲满后长度不变）
	lastW   int    // 上次构建时的折行宽度
	cache   []string
	builtAt time.Time // 上次重建时间（节流用）
	// renderLine 单行渲染器（nil=按级别/来源着色；绘图引擎屏注入专用排版）
	renderLine func(LogLine) string
}

// newLogsState 构建指定来源的日志视图
func newLogsState(source LogSource) logsState {
	return logsState{source: source, follow: true}
}

// reset 丢弃缓存并要求重新构建（清空日志或重新进入日志屏时调用）
func (s *logsState) reset() {
	s.offset = 0
	s.follow = true
	s.cache = nil
	s.lastSeq = 0
	s.lastW = 0
	s.lines = 0
	s.builtAt = time.Time{}
}

// render 单行渲染：优先使用注入的专用渲染器
func (s *logsState) render(line LogLine) string {
	if s.renderLine != nil {
		return s.renderLine(line)
	}
	return renderLogLine(line)
}

// content 构建（或复用缓存的）折行后的内容行。
// 必须同时被 Update（刷新行数供滚动计算）与 View（实际取内容）调用：
// 只在 View 里更新的派生状态不会写回模型，按键时便看不到真实行数。
func (s *logsState) content(width int) []string {
	logs, version := GetLogsWithVersion(s.source)
	if s.cache != nil && version == s.lastSeq && width == s.lastW {
		return s.cache
	}
	if s.cache != nil && width == s.lastW && time.Since(s.builtAt) < logsRebuildMinInterval {
		// 高频追加：这一帧先沿用上一份内容，避免每帧整屏重排把按键处理饿死。
		scheduleLogsRefresh()
		return s.cache
	}
	if width < 8 {
		width = 8
	}
	lines := make([]string, 0, len(logs)+1)
	for _, line := range logs {
		lines = append(lines, wrapPlain(s.render(line), width)...)
	}
	s.cache = lines
	s.lastSeq = version
	s.lastW = width
	s.builtAt = time.Now()
	s.lines = len(lines)
	return s.cache
}

// syncViewMetrics 刷新「滚动窗口」相关的派生度量（行数）。
// Update 与 View 共用：日志/实况这类内容的行数决定滚动上限，
// 若只在 View 中计算，按方向键时拿到的行数会一直是 0，滚动便不会生效。
func (m *appModel) syncViewMetrics() {
	switch m.screen {
	case screenLogs:
		w, _ := m.frameFor("", "", nil).bodySize()
		m.logView.content(w)
	case screenAgent:
		w, h := m.frameFor("", "", nil).bodySize()
		streamW, _ := agentStreamWidth(w)
		turnGap, sectionGap := agentGapsFor(h)
		m.agent.total = len(m.agentLines(maxInt(20, streamW-4), m.agent.expand, turnGap, sectionGap))
	}
}

// updateLogs 「系统日志」屏事件：左右方向键切换分类，上下方向键滚动。
func (m appModel) updateLogs(msg tea.Msg) (tea.Model, tea.Cmd) {
	s := &m.logView

	switch msg := msg.(type) {
	case tea.KeyMsg:
		key := msg.String()
		switch key {
		case "ctrl+c":
			return m, tea.Quit
		case "esc":
			return m, nil
		case "left", "h":
			m.switchLogCategory(-1)
			return m, nil
		case "right", "l":
			m.switchLogCategory(1)
			return m, nil
		case "c":
			ClearLogs(s.source)
			s.reset()
			m.setNotice("已清空「"+logCategoryTitles[s.source]+"」日志缓冲", false)
			return m, nil
		}
		if next, follow, ok := scrollKey(s.offset, key, s.lines, m.bodyPage(), s.follow); ok {
			s.offset, s.follow = next, follow
			return m, nil
		}
	}
	return m, nil
}

// switchLogCategory 切换日志分类（重置视图缓存，绘图分类注入专用行排版）。
func (m *appModel) switchLogCategory(delta int) {
	n := len(logCategories)
	if n == 0 {
		return
	}
	cur := 0
	for i, category := range logCategories {
		if category == m.logCat {
			cur = i
			break
		}
	}
	next := ((cur+delta)%n + n) % n
	m.logCat = logCategories[next]
	m.logView = newLogsState(m.logCat)
	m.setNotice("日志分类："+logCategoryTitles[m.logCat], false)
}

// logsKeys 系统日志屏键位
func logsKeys() []keyHint {
	return []keyHint{
		kh("←/→", "切换分类"),
		kh("↑↓", "滚动"),
		kh("f", "跟随"),
		kh("c", "清空"),
	}
}

// viewSystemLogs 「系统日志」屏渲染：分类标签条 + 日志窗口。
func (m appModel) viewSystemLogs() string {
	title := "系统日志"
	f := m.frameFor(title, "", logsKeys())
	w, h := f.bodySize()

	tabs := logCategoryTabs(w, m.logCat)

	lines := m.logView.content(w)
	headRows := len(tabs)
	if len(lines) == 0 {
		body := append([]string{}, tabs...)
		body = append(body, emptyState("暂无日志", "当前通道还没有任何输出。", "启动对应功能后此处实时刷新 · 左右方向键切换分类", w, maxInt(1, h-headRows))...)
		f.status = logStatusText(scrollInfo{}, m.logView.follow)
		return f.render(body)
	}

	winH := maxInt(1, h-headRows)
	win, offset, info := windowLines(lines, m.logView.offset, winH, m.logView.follow)
	m.logView.offset = offset

	body := append([]string{}, tabs...)
	body = append(body, win...)

	f.status = logStatusText(info, m.logView.follow)
	return f.render(body)
}

// logCategoryTabs 分类标签条：当前分类反白高亮，其余弱化。
func logCategoryTabs(width int, current LogSource) []string {
	parts := make([]string, 0, len(logCategories))
	for _, category := range logCategories {
		label := " " + logCategoryTitles[category] + " "
		if category == current {
			parts = append(parts, selRowStyle.Render(label))
		} else {
			parts = append(parts, faintStyle.Render(label))
		}
	}
	line := "  " + strings.Join(parts, " ")
	return []string{fitWidth(line, width)}
}

// logStatusText 日志屏底栏状态：位置区间 + 跟随状态。
//
// 状态只占底栏右侧一行，不再在日志窗底部单开一行——那一行会永久吃掉一条日志的
// 可视高度，而底栏本来就有位置可放（用户反馈的「状态占掉太多行」）。
func logStatusText(info scrollInfo, follow bool) string {
	state := okStyle.Render("● 跟随")
	if !follow {
		state = warnStyle.Render("‖ 暂停")
	}
	pos := fmt.Sprintf("共 %d 行", info.Total)
	if info.Total > info.View && info.View > 0 {
		pos = fmt.Sprintf("%d-%d/%d 行",
			info.Top+1, minInt(info.Top+info.View, info.Total), info.Total)
	}
	return dimStyle.Render(pos) + "  " + state
}
