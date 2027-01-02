package ui

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gdamore/tcell/v2"

	"LunarSubsystem/AstralDeck/internal/backend"
	"LunarSubsystem/AstralDeck/internal/contract"
)

// Run owns the terminal event loop. Rendering stays pure; all mutations happen here.
func (a *App) Run() error {
	return a.RunContext(context.Background())
}

// refreshInterval returns the reconciliation cadence. Reduced motion lowers the
// redraw cadence instead of animating the screen.
func (a *App) refreshInterval() time.Duration {
	if a.th.ReducedMotion {
		return time.Second
	}
	return 400 * time.Millisecond
}

// RunContext is Run with cooperative cancellation from the embedding host.
func (a *App) RunContext(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	s, err := tcell.NewScreen()
	if err != nil {
		return err
	}
	if err := s.Init(); err != nil {
		return err
	}
	a.screen = s
	if !a.th.NoMouse {
		s.EnableMouse()
	}
	s.SetStyle(a.th.Base())
	events := make(chan tcell.Event, 128)
	done := make(chan struct{})
	go func() {
		for {
			ev := s.PollEvent()
			if ev == nil {
				return
			}
			select {
			case events <- ev:
			case <-done:
				return
			}
		}
	}()
	defer func() {
		close(done)
		s.Fini()
	}()

	a.refreshAll()
	a.render(s)
	s.Show()

	// Gateway clients expose SSE; use it to wake the log view as soon as an
	// event lands, while the ticker below still reconciles snapshots.
	streamCh := make(chan struct{}, 1)
	streamCtx, stopStream := context.WithCancel(ctx)
	defer stopStream()
	if ls, ok := a.be.(logStreamer); ok {
		go a.pumpLogStream(streamCtx, ls, a.snap.Seq+1, streamCh)
	}

	ticker := time.NewTicker(a.refreshInterval())
	defer ticker.Stop()
	for !a.quit {
		select {
		case <-ctx.Done():
			a.quit = true
		case ev, ok := <-events:
			if !ok {
				return nil
			}
			a.handleEvent(ev)
			if a.quit {
				break
			}
			a.render(s)
			s.Show()
		case <-streamCh:
			if a.connMode != ConnPaused {
				a.refreshLogs()
				if a.overlay.Kind == OverlayExports {
					a.refreshJobs()
				}
			}
			if a.quit {
				break
			}
			a.render(s)
			s.Show()
		case <-ticker.C:
			a.onTick()
			if a.quit {
				break
			}
			a.render(s)
			s.Show()
		}
	}
	return nil
}

// logStreamer is implemented by network clients that can follow incremental
// log events (deck/v1 SSE). Embedded and demo backends simply omit it.
type logStreamer interface {
	Stream(ctx context.Context, from uint64, onEvent func(contract.LogEvent)) error
}

func (a *App) pumpLogStream(ctx context.Context, ls logStreamer, from uint64, wake chan<- struct{}) {
	last := uint64(0)
	if from > 1 {
		last = from - 1
	}
	for ctx.Err() == nil {
		_ = ls.Stream(ctx, from, func(ev contract.LogEvent) {
			if ev.Seq > last {
				last = ev.Seq
			}
			select {
			case wake <- struct{}{}:
			default:
			}
		})
		if ctx.Err() != nil {
			return
		}
		next := max(last+1, from)
		from = next
		select {
		case <-ctx.Done():
			return
		case <-time.After(800 * time.Millisecond):
		}
	}
}

func (a *App) handleEvent(ev tcell.Event) {
	switch e := ev.(type) {
	case *tcell.EventKey:
		a.handleKey(e)
	case *tcell.EventMouse:
		a.handleMouse(e)
	case *tcell.EventResize:
		if a.screen != nil {
			a.screen.Sync()
		}
	}
}

func (a *App) onTick() {
	if a.connMode == ConnPaused {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		seq, err := a.be.LatestSeq(ctx)
		cancel()
		if err == nil && seq > a.pausedAtSeq {
			a.buffered = int(seq - a.pausedAtSeq)
		}
		if a.overlay.Kind == OverlayExports {
			a.refreshJobs()
		}
		return
	}
	a.refreshAll()
}

func trimErr(err error) string {
	if err == nil {
		return ""
	}
	s := err.Error()
	if strings.Contains(strings.ToLower(s), "deadline exceeded") || strings.Contains(strings.ToLower(s), "timeout") {
		s = "请求超时"
	}
	if len(s) > 100 {
		s = s[:100] + "…"
	}
	return s
}

func (a *App) refreshAll() {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	snap, err := a.be.Snapshot(ctx)
	if err != nil {
		a.handleSnapshotError(err)
		return
	}
	a.applySnapshot(snap)
	a.refreshLogs()
	a.refreshJobs()
	a.refreshSecurity()
}

func (a *App) refreshSecurity() {
	provider, ok := a.be.(desktopSecurityProvider)
	if !ok {
		a.securityLoaded = true
		a.securityErr = "仅本机控制台提供桌面操作密钥与解锁"
		a.security = contract.DesktopSecurity{}
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	sec, err := provider.DesktopSecurity(ctx)
	if err != nil {
		a.securityLoaded = true
		a.securityErr = trimErr(err)
		return
	}
	a.security = sec
	a.securityLoaded = true
	a.securityErr = ""
}

func (a *App) handleSnapshotError(err error) {
	if a.haveSnap {
		a.connMode = ConnReconnecting
	} else {
		a.connMode = ConnUnavailable
	}
	if a.reconnectCount < 999 {
		a.reconnectCount++
	}
	a.connErr = trimErr(err)
}

func (a *App) applySnapshot(snap contract.Snapshot) {
	wasPaused := a.connMode == ConnPaused
	a.snap = snap
	a.haveSnap = true
	if !a.proxyFormInit {
		n := snap.Network.Proxy
		a.proxyBackend = n.DefaultBackendPort
		if a.proxyBackend <= 0 {
			a.proxyBackend = 36789
		}
		a.proxyPort = n.DefaultProxyPort
		if a.proxyPort <= 0 {
			a.proxyPort = a.proxyBackend + 5
		}
		a.proxyIP = n.DefaultIP
		if a.proxyIP == "" && len(n.LocalIPs) > 0 {
			a.proxyIP = n.LocalIPs[0]
		}
		a.proxyFormInit = true
	}
	a.lastUpdated = a.now()
	a.connErr = ""
	a.reconnectCount = 0
	if wasPaused {
		a.connMode = ConnPaused
		a.pausedAtSeq = snap.Seq
		a.buffered = 0
	} else {
		a.connMode = ConnLive
	}
	a.clampSelections()
}

func (a *App) refreshLogs() {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	res, err := a.be.QueryLogs(ctx, a.currentLogQuery(a.logsLimit, true))
	if err != nil {
		return
	}
	a.logRes = res
	if a.followLogs {
		if len(res.Items) > 0 {
			a.logSel = len(res.Items) - 1
		} else {
			a.logSel = 0
		}
	} else {
		a.logSel = clampInt(a.logSel, 0, maxInt(0, len(res.Items)-1))
	}
}

func (a *App) refreshJobs() {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	jobs, err := a.be.ListExports(ctx)
	if err != nil {
		return
	}
	sort.SliceStable(jobs, func(i, j int) bool {
		if jobs[i].StartedAt.Equal(jobs[j].StartedAt) {
			return jobs[i].ID > jobs[j].ID
		}
		return jobs[i].StartedAt.After(jobs[j].StartedAt)
	})
	a.exports = jobs
	if a.overlay.Kind == OverlayExports {
		a.overlay.Jobs = jobs
		a.overlay.JobSel = clampInt(a.overlay.JobSel, 0, maxInt(0, len(jobs)-1))
	}
}

func (a *App) clampSelections() {
	a.traceSel = clampInt(a.traceSel, 0, maxInt(0, len(a.filteredTurns())-1))
	if t, ok := a.selectedTurn(); ok {
		if r, rok := a.runForTurn(t); rok && len(r.Steps) > 0 {
			a.stepSel = clampInt(a.stepSel, 0, len(r.Steps)-1)
		} else {
			a.stepSel = 0
		}
	}
	models := a.filteredModels()
	a.modelSel = clampInt(a.modelSel, 0, maxInt(0, len(models)-1))
	groups := a.configGroups()
	a.configGroupSel = clampInt(a.configGroupSel, 0, maxInt(0, len(groups)-1))
	entries := a.filteredConfigEntries()
	a.configSel = clampInt(a.configSel, 0, maxInt(0, len(entries)-1))
	items := a.attentionItems()
	a.overviewSel = clampInt(a.overviewSel, 0, maxInt(0, len(items)-1))
	a.taskSel = clampInt(a.taskSel, 0, maxInt(0, len(a.filteredTasks())-1))
}

func (a *App) hasRunningExports() int {
	n := 0
	for _, j := range a.exports {
		if j.State == "queued" || j.State == "running" {
			n++
		}
	}
	return n
}

// ---- key handling ----

func (a *App) handleKey(ev *tcell.EventKey) {
	if ev.Key() == tcell.KeyCtrlC {
		a.requestQuit()
		return
	}
	if a.prompt.Kind != PromptNone {
		a.handlePromptKey(ev)
		return
	}
	if a.overlay.Kind != OverlayNone {
		a.pendingG = false
		a.handleOverlayKey(ev)
		return
	}
	wasPendingG := a.pendingG
	a.pendingG = false
	key := ev.Key()
	if key == tcell.KeyRune {
		r := ev.Rune()
		if r >= '1' && r <= '9' && int(r-'1') < PageCount {
			a.switchPage(int(r - '1'))
			return
		}
		switch r {
		case ':':
			a.startCommandPrompt()
		case '/':
			a.startFilterPrompt()
		case '?':
			a.showHelp()
		case 'q':
			a.requestQuit()
		case 'p':
			a.togglePause()
		case 'r':
			a.manualRefresh()
		case 'w':
			a.openFrontendWindow("chat")
		case 'l':
			a.jumpLogsFromContext()
		case 'e':
			a.openExportForContext()
		case 'E':
			a.openExportsOverlay()
		case 'a':
			a.openActionsForContext()
		case 'f':
			a.followLatestAction()
		case 't':
			if a.page == PageLogs {
				a.showTimeAbs = !a.showTimeAbs
				if a.showTimeAbs {
					a.setToast("日志时间：绝对时间", "info")
				} else {
					a.setToast("日志时间：相对时间", "info")
				}
			}
		case 'i':
			if a.page == PageLogs {
				a.toggleImportantFilter()
			}
		case 'u':
			switch a.page {
			case PageConfig:
				a.undoConfigChange()
			case PageSecurity:
				a.startDesktopKeyPrompt()
			}
		case 'c':
			if a.page == PageLogs {
				a.confirmClearLogs()
			}
		case 's':
			switch a.page {
			case PageNetwork:
				if a.snap.Network.Proxy.Running {
					a.confirmProxyStop()
				}
			case PageSecurity:
				if a.security.Unlocked {
					a.confirmDesktopLock()
				}
			}
		case 'x':
			if a.page == PageSecurity && a.security.Running {
				a.confirmDesktopStop()
			}
		case '[':
			a.cycleSubView(-1)
		case ']':
			a.cycleSubView(1)
		case 'g':
			if wasPendingG {
				a.moveSelectionEdge(-1)
			} else {
				a.pendingG = true
			}
		case 'G':
			a.moveSelectionEdge(1)
		case 'j':
			a.moveSelectionAmount(1)
		case 'k':
			a.moveSelectionAmount(-1)
		case ' ':
			if a.page == PageLogs {
				a.openFullLog()
			} else {
				a.handleEnter()
			}
		}
		return
	}
	switch key {
	case tcell.KeyEsc:
		a.handleEscRoot()
	case tcell.KeyTab:
		a.cycleFocus(1)
	case tcell.KeyBacktab:
		a.cycleFocus(-1)
	case tcell.KeyUp:
		a.moveSelectionAmount(-1)
	case tcell.KeyDown:
		a.moveSelectionAmount(1)
	case tcell.KeyPgUp:
		a.moveSelectionAmount(-8)
	case tcell.KeyPgDn:
		a.moveSelectionAmount(8)
	case tcell.KeyHome:
		a.moveSelectionEdge(-1)
	case tcell.KeyEnd:
		a.moveSelectionEdge(1)
	case tcell.KeyLeft:
		a.handleHorizontal(-1)
	case tcell.KeyRight:
		a.handleHorizontal(1)
	case tcell.KeyEnter:
		a.handleEnter()
	case tcell.KeyBackspace, tcell.KeyBackspace2:
		a.handleBackspaceRoot()
	}
}

func (a *App) handleHorizontal(dir int) {
	switch a.page {
	case PageConfig:
		if dir > 0 {
			a.switchFocusTo(1)
		} else {
			a.switchFocusTo(0)
		}
	case PageExecution:
		a.cycleTracePane(dir)
	case PageLogs:
		a.cycleSubView(dir)
	case PageNetwork:
		a.cycleProxyIP(dir)
	case PageSecurity:
		a.moveSecurityFocus(dir)
	}
}

func (a *App) handleEscRoot() {
	if a.page == PageLogs && a.logScope.Origin >= 0 && a.logScope.Origin != PageLogs {
		origin := a.logScope.Origin
		a.clearLogScope()
		a.setLogView(0)
		a.switchPage(origin)
		a.setToast("已返回来源页", "info")
		return
	}
	if a.page == PageLogs && (a.hasLogScope() || strings.TrimSpace(a.logsText) != "" || a.logView != 0) {
		a.clearLogScope()
		a.setLogView(0)
		a.refreshLogs()
		a.setToast("已清除日志范围与筛选", "info")
		return
	}
	if strings.TrimSpace(a.filters[a.page]) != "" {
		a.filters[a.page] = ""
		a.resetSelectionForPage(a.page)
		a.setToast("已清除筛选", "info")
		return
	}
	a.setToast("已在顶层页面", "muted")
}

func (a *App) handleBackspaceRoot() {
	if a.page == PageLogs {
		if a.hasLogScope() || strings.TrimSpace(a.logsText) != "" || a.logView != 0 {
			a.clearLogScope()
			a.setLogView(0)
			a.refreshLogs()
			a.setToast("已清除日志范围与筛选", "info")
		}
		return
	}
	if strings.TrimSpace(a.filters[a.page]) != "" {
		a.filters[a.page] = ""
		a.resetSelectionForPage(a.page)
		a.setToast("已清除筛选", "info")
	}
}

func (a *App) clearLogScope() {
	a.logScope = logScope{Origin: -1}
	a.logsText = ""
	a.logSel = 0
	a.followLogs = true
	a.logsLimit = 200
	a.overlay = overlayState{}
}

func (a *App) setLogView(view int) {
	a.logView = view
	a.logSel = 0
	a.followLogs = true
}

func (a *App) switchPage(p int) {
	p = clampInt(p, 0, PageCount-1)
	if a.page == PageLogs && p != PageLogs {
		a.logScope.Origin = -1
	}
	a.page = p
	a.pendingG = false
	a.resetSelectionForPage(p)
}

func (a *App) resetSelectionForPage(p int) {
	switch p {
	case PageOverview:
		items := a.attentionItems()
		a.overviewSel = clampInt(a.overviewSel, 0, maxInt(0, len(items)-1))
	case PageExecution:
		// 进入执行页默认定位最新一轮，避免打开页面先看到旧消息。
		turns := a.filteredTurns()
		if len(turns) > 0 {
			a.traceSel = len(turns) - 1
			a.traceScroll = [3]int{}
			if r, ok := a.runForTurn(turns[a.traceSel]); ok {
				a.resetStepForRun(r)
			}
		} else {
			a.traceSel = 0
		}
		a.tracePane = clampInt(a.tracePane, 0, 2)
	case PageInference:
		a.modelSel = clampInt(a.modelSel, 0, maxInt(0, len(a.filteredModels())-1))
	case PageConfig:
		a.configSel = clampInt(a.configSel, 0, maxInt(0, len(a.filteredConfigEntries())-1))
	case PageCreative:
		a.taskSel = clampInt(a.taskSel, 0, maxInt(0, len(a.filteredTasks())-1))
	}
}

func (a *App) cycleSubView(dir int) {
	wrap := func(v, n int) int { return ((v+dir)%n + n) % n }
	switch a.page {
	case PageExecution:
		a.cycleTracePane(dir)
	case PageLogs:
		a.logView = wrap(a.logView, 3)
		a.logSel = 0
		a.followLogs = true
		a.logsLimit = 200
		a.refreshLogs()
	}
}

func (a *App) cycleFocus(dir int) {
	if a.page == PageExecution {
		a.cycleTracePane(dir)
		return
	}
	if a.page == PageNetwork {
		a.networkFocus = clampInt(a.networkFocus+dir, 0, 3)
		return
	}
	if a.page == PageSecurity {
		a.securityFocus = ((a.securityFocus+dir)%3 + 3) % 3
		return
	}
	if a.page != PageConfig {
		return
	}
	cur := a.focuses[a.page]
	next := 1
	if cur == 1 {
		next = 0
	}
	if dir < 0 {
		next = 1 - cur
	}
	a.switchFocusTo(next)
}

func (a *App) switchFocusTo(idx int) {
	if a.page != PageConfig {
		return
	}
	idx = clampInt(idx, 0, 1)
	a.focuses[a.page] = idx
	a.configSel = clampInt(a.configSel, 0, maxInt(0, len(a.filteredConfigEntries())-1))
}

func (a *App) moveSelectionAmount(delta int) {
	if delta == 0 {
		return
	}
	switch a.page {
	case PageOverview:
		n := len(a.attentionItems())
		if n > 0 {
			a.overviewSel = clampInt(a.overviewSel+delta, 0, n-1)
		}
	case PageExecution:
		a.moveTraceSelection(delta)
	case PageInference:
		n := len(a.filteredModels())
		if n > 0 {
			a.modelSel = clampInt(a.modelSel+delta, 0, n-1)
		}
	case PageLogs:
		a.moveLogSelection(delta)
	case PageConfig:
		if a.focuses[PageConfig] == 0 {
			groups := a.configGroups()
			if len(groups) == 0 {
				return
			}
			next := clampInt(a.configGroupSel+delta, 0, len(groups)-1)
			if next != a.configGroupSel {
				a.configGroupSel = next
				a.configSel = 0
			}
		} else {
			n := len(a.filteredConfigEntries())
			if n > 0 {
				a.configSel = clampInt(a.configSel+delta, 0, n-1)
			}
		}
	case PageNetwork:
		a.networkFocus = clampInt(a.networkFocus+delta, 0, 3)
	case PageSecurity:
		a.securityFocus = clampInt(a.securityFocus+delta, 0, 2)
	case PageCreative:
		n := len(a.filteredTasks())
		if n > 0 {
			a.taskSel = clampInt(a.taskSel+delta, 0, n-1)
		}
	}
}

func (a *App) moveSelectionEdge(dir int) {
	switch a.page {
	case PageExecution:
		n := len(a.filteredTurns())
		if n > 0 {
			if dir < 0 {
				a.traceSel = 0
			} else {
				a.traceSel = n - 1
			}
			a.traceScroll = [3]int{}
		}
	case PageOverview:
		n := len(a.attentionItems())
		if n > 0 {
			if dir < 0 {
				a.overviewSel = 0
			} else {
				a.overviewSel = n - 1
			}
		}
	case PageInference:
		n := len(a.filteredModels())
		if n > 0 {
			if dir < 0 {
				a.modelSel = 0
			} else {
				a.modelSel = n - 1
			}
		}
	case PageCreative:
		n := len(a.filteredTasks())
		if n > 0 {
			if dir < 0 {
				a.taskSel = 0
			} else {
				a.taskSel = n - 1
			}
		}
	case PageLogs:
		groups := a.logGroups()
		if len(groups) == 0 {
			return
		}
		if dir < 0 {
			a.logSel = groups[0].End
			a.followLogs = false
		} else {
			a.logSel = groups[len(groups)-1].End
			a.followLogs = true
		}
	case PageConfig:
		if a.focuses[PageConfig] == 0 {
			groups := a.configGroups()
			if len(groups) > 0 {
				if dir < 0 {
					a.configGroupSel = 0
				} else {
					a.configGroupSel = len(groups) - 1
				}
				a.configSel = 0
			}
		} else {
			n := len(a.filteredConfigEntries())
			if n > 0 {
				if dir < 0 {
					a.configSel = 0
				} else {
					a.configSel = n - 1
				}
			}
		}
	}
}

// ---- log grouping and selection ----

type logGroup struct {
	Key   string
	Start int
	End   int
	Count int
	Ev    contract.LogEvent
}

func logSignature(ev contract.LogEvent) string {
	return strings.Join([]string{ev.Code, ev.Component, ev.Level, ev.Kind, ev.RunID, ev.StepID, ev.AgentID, ev.ModelID, ev.Message}, "|")
}

func (a *App) logGroups() []logGroup {
	items := a.logRes.Items
	if len(items) == 0 {
		return nil
	}
	var groups []logGroup
	for i := 0; i < len(items); {
		j := i + 1
		sig := logSignature(items[i])
		for j < len(items) && logSignature(items[j]) == sig {
			j++
		}
		count := j - i
		key := fmt.Sprintf("%s|seq=%d", sig, items[i].Seq)
		if count > 1 && !a.expandedLogGroups[key] {
			groups = append(groups, logGroup{Key: key, Start: i, End: j - 1, Count: count, Ev: items[j-1]})
			i = j
			continue
		}
		for k := i; k < j; k++ {
			groups = append(groups, logGroup{Key: fmt.Sprintf("%s|single=%d", key, k), Start: k, End: k, Count: 1, Ev: items[k]})
		}
		i = j
	}
	return groups
}

func (a *App) selectedLogGroupIndex(groups []logGroup) int {
	if len(groups) == 0 {
		return 0
	}
	for i, g := range groups {
		if a.logSel >= g.Start && a.logSel <= g.End {
			return i
		}
	}
	if a.logSel < groups[0].Start {
		return 0
	}
	return len(groups) - 1
}

func (a *App) moveLogSelection(delta int) {
	groups := a.logGroups()
	if len(groups) == 0 {
		return
	}
	idx := a.selectedLogGroupIndex(groups)
	next := clampInt(idx+delta, 0, len(groups)-1)
	a.logSel = groups[next].End
	a.followLogs = next >= len(groups)-1
}

func (a *App) toggleLogGroupAtSelection() bool {
	groups := a.logGroups()
	if len(groups) == 0 {
		return false
	}
	idx := a.selectedLogGroupIndex(groups)
	g := groups[idx]
	if g.Count <= 1 {
		return false
	}
	a.expandedLogGroups[g.Key] = !a.expandedLogGroups[g.Key]
	a.logSel = g.End
	if a.expandedLogGroups[g.Key] {
		a.setToast(fmt.Sprintf("已展开 %d 条重复日志", g.Count), "info")
	} else {
		a.setToast(fmt.Sprintf("已折叠 %d 条重复日志", g.Count), "info")
	}
	return true
}

func (a *App) jumpLogMatch(dir int) {
	items := a.logRes.Items
	if len(items) == 0 {
		return
	}
	start := clampInt(a.logSel, 0, len(items)-1)
	for i := start + dir; i >= 0 && i < len(items); i += dir {
		ev := items[i]
		if ev.Important || ev.Level == contract.LevelError || ev.Level == contract.LevelFatal {
			a.logSel = i
			a.followLogs = i >= len(items)-1
			return
		}
	}
	a.setToast("没有更多重点或错误日志", "warn")
}

func (a *App) toggleImportantFilter() {
	if a.logView == 1 {
		a.logView = 0
	} else {
		a.logView = 1
	}
	a.logSel = 0
	a.followLogs = true
	a.logsLimit = 200
	a.refreshLogs()
}

func (a *App) followLatestAction() {
	switch a.page {
	case PageExecution:
		if n := len(a.filteredTurns()); n > 0 {
			a.traceSel = n - 1
			a.traceScroll = [3]int{}
			a.setToast("已定位最新模型轮次", "info")
		}
	case PageLogs:
		a.followLogs = true
		a.logSel = maxInt(0, len(a.logRes.Items)-1)
		a.refreshLogs()
		a.setToast("已回到最新并恢复跟随", "info")
	case PageOverview:
		a.overviewSel = 0
		a.setToast("已定位最新关注事项", "info")
	default:
		a.setToast("当前页没有跟随视图", "muted")
	}
}

func (a *App) handleEnter() {
	switch a.page {
	case PageOverview:
		if it, ok := a.selectedOverviewAttention(); ok {
			a.jumpAttention(it)
		}
	case PageExecution:
		a.openTraceDetail()
	case PageInference:
		a.openModelDetail()
	case PageLogs:
		if !a.toggleLogGroupAtSelection() {
			a.openFullLog()
		}
	case PageConfig:
		if a.focuses[PageConfig] == 0 {
			a.switchFocusTo(1)
		} else {
			a.editSelectedConfig()
		}
	case PageNetwork:
		a.networkActivate()
	case PageSecurity:
		a.securityActivate()
	case PageCreative:
		a.openTaskDetail()
	}
}

// ---- pause / refresh / quit ----

func (a *App) togglePause() {
	if a.connMode == ConnPaused {
		a.connMode = ConnLive
		a.buffered = 0
		a.refreshAll()
		a.setToast("已恢复实时刷新", "ok")
		return
	}
	a.connMode = ConnPaused
	a.pausedAtSeq = a.snap.Seq
	a.buffered = 0
	a.setToast("已暂停实时刷新 · 页面保持可读，按 p 恢复", "warn")
}

func (a *App) manualRefresh() {
	a.refreshAll()
	if a.connMode == ConnPaused {
		a.setToast("已刷新一次（仍处于暂停状态）", "info")
		return
	}
	if a.connMode == ConnLive {
		a.setToast("已刷新", "info")
	} else {
		a.setToast("刷新失败："+a.connErr, "error")
	}
}

func (a *App) requestQuit() {
	running := a.hasRunningExports()
	if running == 0 {
		a.quit = true
		return
	}
	lines := []detailLine{
		{Text: fmt.Sprintf("有 %d 个导出任务仍在后台运行；退出后将失去任务进度视图（文件可能继续写入或被中断）。", running), Tone: "warn"},
		{Text: "确认退出 Astral Deck？", Tone: ""},
	}
	if a.overlay.Kind != OverlayNone {
		a.closeOverlay()
	}
	a.overlay = overlayState{Kind: OverlayConfirm, Confirm: &confirmState{Title: "确认退出", Lines: lines, Action: "quit", Local: true}, ActionPage: a.page}
}

// ---- prompts ----

func (a *App) startPrompt(kind promptKind, label, hint, prefill string) {
	a.prompt = promptState{Kind: kind, Label: label, Hint: hint, Value: []rune(prefill)}
}

func (a *App) startFilterPrompt() {
	var prefill, label, hint string
	if a.page == PageLogs {
		prefill = a.logsText
		label = "搜索日志"
		hint = "Enter 应用 · Esc 取消 · 留空清除"
	} else {
		prefill = a.filters[a.page]
		label = "筛选" + pageNames[a.page]
		hint = "Enter 应用 · Esc 取消 · 留空清除"
	}
	a.startPrompt(PromptFilter, label, hint, prefill)
}

func (a *App) startCommandPrompt() {
	a.startPrompt(PromptCommand, "命令", "Enter 执行 · Esc 取消 · :help", "")
}

func (a *App) handlePromptKey(ev *tcell.EventKey) {
	if a.prompt.Kind == PromptConfigEdit && a.prompt.ConfigKind == "enum" {
		a.handleEnumPromptKey(ev)
		return
	}
	switch ev.Key() {
	case tcell.KeyEsc:
		a.prompt = promptState{}
	case tcell.KeyEnter:
		a.submitPrompt()
	case tcell.KeyBackspace, tcell.KeyBackspace2:
		a.prompt.ReplaceOnType = false
		if len(a.prompt.Value) > 0 {
			a.prompt.Value = a.prompt.Value[:len(a.prompt.Value)-1]
		}
		a.prompt.Err = ""
	case tcell.KeyCtrlU:
		a.prompt.Value = nil
		a.prompt.ReplaceOnType = false
		a.prompt.Err = ""
	case tcell.KeyRune:
		r := ev.Rune()
		if r >= 32 && r != 127 {
			if a.prompt.ReplaceOnType {
				a.prompt.Value = nil
				a.prompt.ReplaceOnType = false
			}
			a.prompt.Value = append(a.prompt.Value, r)
			a.prompt.Err = ""
		}
	}
}

// handleEnumPromptKey 枚举编辑态：←/→ 或 ↑/↓ 切换候选项，也可直接输入；Enter 保存，Esc 取消。
func (a *App) handleEnumPromptKey(ev *tcell.EventKey) {
	switch ev.Key() {
	case tcell.KeyEsc:
		a.prompt = promptState{}
	case tcell.KeyEnter:
		a.submitPrompt()
	case tcell.KeyLeft, tcell.KeyUp:
		a.cycleEnumPrompt(-1)
	case tcell.KeyRight, tcell.KeyDown:
		a.cycleEnumPrompt(1)
	case tcell.KeyBackspace, tcell.KeyBackspace2:
		a.prompt.ReplaceOnType = false
		if len(a.prompt.Value) > 0 {
			a.prompt.Value = a.prompt.Value[:len(a.prompt.Value)-1]
		}
		a.prompt.Err = ""
	case tcell.KeyCtrlU:
		a.prompt.Value = nil
		a.prompt.ReplaceOnType = false
		a.prompt.Err = ""
	case tcell.KeyRune:
		r := ev.Rune()
		if r == ' ' {
			a.cycleEnumPrompt(1)
			return
		}
		if r >= 32 && r != 127 {
			if a.prompt.ReplaceOnType {
				a.prompt.Value = nil
				a.prompt.ReplaceOnType = false
			}
			a.prompt.Value = append(a.prompt.Value, r)
			a.prompt.Err = ""
		}
	}
}

func (a *App) cycleEnumPrompt(dir int) {
	e, ok := a.configEntryByPath(a.prompt.ConfigPath)
	if !ok || len(e.Options) == 0 {
		return
	}
	cur := string(a.prompt.Value)
	idx := 0
	for i, opt := range e.Options {
		if opt == cur {
			idx = i
			break
		}
	}
	n := len(e.Options)
	next := ((idx+dir)%n + n) % n
	a.prompt.Value = []rune(e.Options[next])
	a.prompt.ReplaceOnType = false
	a.prompt.Err = ""
}

func (a *App) submitPrompt() {
	p := a.prompt
	if p.Kind == PromptNone {
		return
	}
	val := string(p.Value)
	if p.Kind == PromptConfigEdit {
		e, ok := a.configEntryByPath(p.ConfigPath)
		if !ok {
			a.prompt = promptState{}
			a.setToast("未找到配置项", "error")
			return
		}
		raw := strings.TrimSpace(val)
		if e.Kind == "secret" && raw == "" {
			a.prompt = promptState{}
			a.setToast("未修改密钥", "info")
			return
		}
		v, err := parseConfigEditValue(e, raw)
		if err != nil {
			a.prompt.ReplaceOnType = false
			a.prompt.Err = err.Error()
			a.setToast("无效值："+err.Error(), "error")
			return
		}
		if contract.StringValue(v) == contract.StringValue(e.Value) {
			a.prompt = promptState{}
			a.setToast("未改变当前生效值", "info")
			return
		}
		if ok, msg := a.saveConfigChange(e, v); !ok {
			a.prompt.ReplaceOnType = false
			a.prompt.Err = msg
			a.setToast(msg, "error")
			return
		}
		a.prompt = promptState{}
		return
	}
	if p.Kind == PromptProxyPort {
		port, err := strconv.Atoi(strings.TrimSpace(val))
		if err != nil || port < 1 || port > 65535 {
			a.setToast("端口须为 1–65535 的整数", "error")
			return
		}
		if p.ConfigPath == "backend" {
			if port == a.proxyPort {
				a.setToast("代理端口与后端端口不能相同", "error")
				return
			}
			a.proxyBackend = port
		} else {
			if port == a.proxyBackend {
				a.setToast("代理端口与后端端口不能相同", "error")
				return
			}
			a.proxyPort = port
		}
		a.prompt = promptState{}
		a.setToast(fmt.Sprintf("端口已设为 %d（Enter 在操作行启动）", port), "info")
		return
	}
	if p.Kind == PromptDesktopKey {
		key := strings.TrimSpace(val)
		a.prompt = promptState{}
		if key == "" {
			a.setToast("请先输入桌面操作密钥", "error")
			return
		}
		a.performBackendAction("desktop.unlock", PageSecurity, "desktop-key", "", map[string]any{"key": key})
		return
	}
	a.prompt = promptState{}
	val = strings.TrimSpace(val)
	switch p.Kind {
	case PromptFilter:
		a.applyFilter(val)
	case PromptCommand:
		a.runCommand(val)
	}
}

func (a *App) applyFilter(val string) {
	if a.page == PageLogs {
		a.logsText = val
		a.logsLimit = 200
		a.logSel = 0
		a.followLogs = true
		a.refreshLogs()
		if val == "" {
			a.setToast("已清除日志搜索", "info")
		} else {
			a.setToast("已应用日志搜索："+val, "info")
		}
		return
	}
	a.filters[a.page] = val
	a.resetSelectionForPage(a.page)
	if val == "" {
		a.setToast("已清除筛选", "info")
	} else {
		a.setToast("已应用筛选："+val, "info")
	}
}

func (a *App) runCommand(raw string) {
	if raw == "" {
		return
	}
	lower := strings.ToLower(raw)
	fields := strings.Fields(raw)
	first := strings.ToLower(fields[0])
	switch first {
	case "1", "overview", "总览":
		a.switchPage(PageOverview)
		return
	case "2", "execution", "exec", "trace", "thinking", "stream", "live", "agents", "执行", "思考", "实况", "智能体", "输出", "流式":
		a.switchPage(PageExecution)
		return
	case "3", "resources", "resource", "资源":
		a.switchPage(PageInference)
		return
	case "4", "logs", "日志":
		if len(fields) > 1 {
			a.commandLogs(fields[1:])
			return
		}
		a.switchPage(PageLogs)
		return
	case "5", "config", "配置":
		a.switchPage(PageConfig)
	case "6", "network", "网络", "proxy", "代理":
		a.switchPage(PageNetwork)
	case "7", "security", "安全", "desktop", "桌面":
		a.switchPage(PageSecurity)
		return
	case "8", "creative", "创作", "绘画", "音乐":
		a.switchPage(PageCreative)
		return
	case "help", "?", "帮助":
		a.showHelp()
		return
	case "frontend", "window", "前端", "窗口", "前端页面":
		rest := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(raw), fields[0]))
		a.openFrontendWindow(rest)
		return
	case "back", "返回":
		a.handleEscRoot()
		return
	case "export", "导出":
		a.openExportForContext()
		return
	case "jobs", "tasks", "任务", "导出记录":
		a.openExportsOverlay()
		return
	case "pause", "暂停":
		if a.connMode != ConnPaused {
			a.togglePause()
		}
		return
	case "resume", "恢复":
		if a.connMode == ConnPaused {
			a.togglePause()
		} else {
			a.manualRefresh()
		}
		return
	case "refresh", "刷新":
		a.manualRefresh()
		return
	case "home", "top":
		a.moveSelectionEdge(-1)
		return
	case "end", "bottom":
		a.moveSelectionEdge(1)
		return
	case "quit", "exit", "退出":
		a.requestQuit()
		return
	case "ascii":
		a.th.ASCII = true
		a.setToast("已切换为 ASCII 字形", "info")
		return
	case "unicode":
		a.th.ASCII = false
		a.setToast("已切换为 Unicode 字形", "info")
		return
	case "filter", "筛选", "搜索":
		rest := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(raw), fields[0]))
		a.applyFilter(rest)
		return
	case "clear":
		if a.page == PageLogs {
			a.clearLogScope()
			a.setLogView(0)
			a.refreshLogs()
			a.setToast("已清除日志范围与筛选", "info")
		} else {
			a.filters[a.page] = ""
			a.resetSelectionForPage(a.page)
		}
		return
	}
	if strings.HasPrefix(lower, "logs ") || strings.HasPrefix(raw, "日志 ") {
		a.commandLogs(fields[1:])
		return
	}
	a.setToast("未知命令："+first+"（输入 :help 查看可用命令）", "error")
}

func (a *App) commandLogs(tokens []string) {
	a.logScope = logScope{Origin: -1}
	a.logsText = ""
	a.logView = 0
	a.followLogs = true
	a.logsLimit = 200
	a.logSel = 0
	var textParts []string
	for _, tok := range tokens {
		kv := strings.SplitN(tok, "=", 2)
		if len(kv) == 2 {
			switch strings.ToLower(kv[0]) {
			case "run":
				a.logScope.RunID = strings.TrimPrefix(kv[1], "#")
				continue
			case "step":
				a.logScope.StepID = kv[1]
				continue
			case "agent":
				a.logScope.AgentID = kv[1]
				continue
			case "model":
				a.logScope.ModelID = kv[1]
				continue
			case "component":
				a.logScope.Component = kv[1]
				continue
			case "level":
				lv := strings.ToUpper(kv[1])
				switch lv {
				case "ERROR", "FATAL":
					a.logView = 2
				case "IMPORTANT", "关注":
					a.logView = 1
				}
				continue
			}
		}
		if tok == "important" || tok == "关注" {
			a.logView = 1
			continue
		}
		if tok == "error" || tok == "错误" {
			a.logView = 2
			continue
		}
		if tok == "all" || tok == "全部" {
			continue
		}
		textParts = append(textParts, tok)
	}
	a.logsText = strings.Join(textParts, " ")
	a.page = PageLogs
	a.focuses[PageLogs] = 0
	a.refreshLogs()
	a.setToast("已按命令设置日志筛选", "info")
}

// ---- overlay management ----

func (a *App) closeOverlay() {
	if a.overlay.Kind == OverlayConfirm && a.overlay.Confirm != nil && a.overlay.Confirm.Action == "export.start.raw" && a.overlay.Export != nil {
		a.overlay.Kind = OverlayExportForm
		a.overlay.Confirm = nil
		a.overlay.Scroll = 0
		return
	}
	a.overlay = overlayState{}
}

func (a *App) showHelp() {
	a.overlay = overlayState{Kind: OverlayHelp, Scroll: 0}
}

func (a *App) showDetail(title string, lines []detailLine) {
	a.overlay = overlayState{Kind: OverlayDetail, Title: title, Lines: lines, Scroll: 0}
}

func (a *App) openRunDetail() {
	r, ok := a.selectedRun()
	if !ok {
		a.setToast("没有选中的运行", "warn")
		return
	}
	a.showDetail(fmt.Sprintf("运行详情 · #%s", r.ID), runDetailLines(r))
}

func (a *App) openStepDetail() {
	st, ok, r := a.selectedStep()
	if !ok {
		a.setToast("当前运行没有步骤", "warn")
		return
	}
	a.showDetail(fmt.Sprintf("步骤详情 · Run #%s / 步骤 %d", r.ID, st.Index), stepDetailLines(r, st))
}

func (a *App) openModelDetail() {
	m, ok := a.selectedModel()
	if !ok {
		a.setToast("没有选中的模型", "warn")
		return
	}
	a.showDetail("模型详情 · "+m.Model, modelDetailLines(m, a.now()))
}

func (a *App) openFullLog() {
	ev, ok := a.selectedLog()
	if !ok {
		a.setToast("没有选中的日志", "warn")
		return
	}
	copyEv := ev
	var related []contract.LogEvent
	if ev.RunID != "" && !ev.Timestamp.IsZero() {
		since := ev.Timestamp.Add(-30 * time.Second)
		until := ev.Timestamp.Add(30 * time.Second)
		ctx, cancel := context.WithTimeout(context.Background(), 1200*time.Millisecond)
		res, err := a.be.QueryLogs(ctx, contract.LogQuery{RunID: ev.RunID, Since: &since, Until: &until, Limit: -1})
		cancel()
		if err == nil {
			for _, rel := range res.Items {
				if rel.ID == ev.ID {
					continue
				}
				related = append(related, rel)
			}
			sort.SliceStable(related, func(i, j int) bool {
				if related[i].Timestamp.Equal(related[j].Timestamp) {
					return related[i].Seq < related[j].Seq
				}
				return related[i].Timestamp.Before(related[j].Timestamp)
			})
		}
	}
	a.overlay = overlayState{Kind: OverlayFullLog, Log: &copyEv, Tab: 0, Scroll: 0, Related: related}
}

func (a *App) openActionsForContext() {
	if a.prompt.Kind != PromptNone {
		return
	}
	if a.page == PageConfig {
		a.setToast("配置随改随存，无需操作菜单：Enter 编辑或切换，u 撤销，l 审计", "info")
		return
	}
	var items []actionItem
	title := "操作"
	targetType, targetID := "", ""

	switch a.page {
	case PageExecution:
		if t, ok := a.selectedTurn(); ok {
			items = append(items, actionItem{ID: "ui.trace.detail", Label: "查看完整思考与输出", Desc: t.Role + " · 完整原文与全部工具调用", Local: true})
			items = append(items, actionItem{ID: "ui.logs", Label: "查看该智能体日志", Desc: "跳转日志页并筛选 agent=" + t.Role, Local: true})
			if r, rok := a.runForTurn(t); rok {
				title = "操作 · " + t.Role + " / Run #" + r.ID
				targetType, targetID = "run", r.ID
				items = append(items, actionItem{ID: "ui.run.detail", Label: "查看运行与步骤详情", Desc: "完整步骤清单、耗时与结果", Local: true})
				if a.snap.Capabilities.Operate {
					if r.CanCancel || r.Status == "running" || r.Status == "queued" || r.Status == "waiting" {
						items = append(items, actionItem{ID: "run.cancel", Label: "取消运行 #" + r.ID, Desc: "停止当前步骤与排队步骤", Danger: true, Confirm: true})
					}
					if r.CanRetry || r.Status == "failed" || r.Status == "cancelled" {
						items = append(items, actionItem{ID: "run.retry", Label: "重试运行 #" + r.ID, Desc: "以相同智能体与触发创建新运行", Confirm: true})
					}
				}
			}
		}
		items = append(items, actionItem{ID: "ui.export", Label: "导出诊断日志", Desc: "打开导出单", Local: true})
		items = append(items, actionItem{ID: "ui.help", Label: "查看帮助", Desc: "键位、鼠标与页面说明", Local: true})
	case PageInference:
		if m, ok := a.selectedModel(); ok {
			title = "操作 · " + m.Model
			targetType, targetID = "model", m.Model
			items = append(items, actionItem{ID: "ui.model.detail", Label: "查看模型详情", Desc: "状态、上下文、吞吐与模型文件", Local: true})
			if a.snap.Capabilities.Operate {
				switch m.State {
				case "loaded":
					items = append(items, actionItem{ID: "model.unload", Label: "卸载模型 " + m.Model, Desc: "释放显存，KV 快照保留", Danger: true, Confirm: true})
				case "idle", "error":
					items = append(items, actionItem{ID: "model.load", Label: "装载模型 " + m.Model, Desc: "加载到槽位并占用对应显存", Confirm: true})
				}
				items = append(items, actionItem{ID: "kv.release", Label: "释放全部 KV 快照", Desc: "清空 RAM/SSD 快照，下次推理重新计算", Danger: true, Confirm: true, TargetType: "kv", TargetID: "all"})
			}
		} else {
			title = "操作 · 模型槽位"
			if a.snap.Capabilities.Operate {
				items = append(items, actionItem{ID: "kv.release", Label: "释放全部 KV 快照", Desc: "清空 RAM/SSD 快照", Danger: true, Confirm: true, TargetType: "kv", TargetID: "all"})
			}
		}
	case PageLogs:
		if ev, ok := a.selectedLog(); ok {
			title = "操作 · 日志 " + fallback(ev.Code, ev.ID)
			targetType, targetID = "log", ev.ID
			items = append(items, actionItem{ID: "ui.open.full", Label: "打开全文", Desc: "结构化 / 原始 JSON 双模式", Local: true})
			if ev.RunID != "" {
				items = append(items, actionItem{ID: "ui.run.locate", Label: "定位运行 #" + ev.RunID, Desc: "进入执行页查看", Local: true, TargetType: "run", TargetID: ev.RunID})
			}
			if ev.ModelID != "" {
				items = append(items, actionItem{ID: "ui.model.locate", Label: "定位模型 " + ev.ModelID, Desc: "切换到资源页", Local: true, TargetType: "model", TargetID: ev.ModelID})
			}
			if ev.AgentID != "" {
				items = append(items, actionItem{ID: "ui.agent.locate", Label: "定位智能体 " + ev.AgentID, Desc: "进入执行页查看该智能体", Local: true, TargetType: "agent", TargetID: ev.AgentID})
			}
		}
		items = append(items, actionItem{ID: "ui.export", Label: "导出当前范围", Desc: "打开导出单：格式、范围、脱敏与 payload", Local: true})
		if a.hasLogScope() || strings.TrimSpace(a.logsText) != "" || a.logView != 0 {
			items = append(items, actionItem{ID: "ui.logs.clear", Label: "清除日志筛选范围", Desc: "恢复全部日志并回到最新", Local: true})
		}
		items = append(items, actionItem{ID: "logs.clear", Label: "清空历史日志", Desc: "删除全部已落盘分段并清空当前日志列表", Danger: true, Confirm: true, TargetType: "logs", TargetID: "all"})
	case PageNetwork:
		title = "HTTPS 共享操作"
		if a.snap.Network.Proxy.Running {
			items = append(items, actionItem{ID: "ui.proxy.stop", Label: "停止 HTTPS 代理", Desc: "断开远程终端接入入口", Local: true, Danger: true})
		} else if a.snap.Capabilities.Operate {
			items = append(items, actionItem{ID: "ui.proxy.start", Label: "启动 HTTPS 代理", Desc: fmt.Sprintf("将 localhost:%d 暴露为 %s:%d", a.proxyBackend, a.proxyIP, a.proxyPort), Local: true})
		}
		items = append(items, actionItem{ID: "ui.export", Label: "导出诊断日志", Desc: "打开导出单选择格式与脱敏选项", Local: true})
	case PageSecurity:
		title = "安全操作"
		items = append(items, actionItem{ID: "ui.desktop.unlock", Label: "输入密钥解锁桌面操作", Desc: "仅在本机控制台接受密钥输入", Local: true})
		if a.security.Unlocked {
			items = append(items, actionItem{ID: "ui.desktop.lock", Label: "锁定桌面操作", Desc: "立即拒绝琉璃的 desktop 工具调用", Local: true, Danger: true})
		}
		if a.security.Running {
			items = append(items, actionItem{ID: "ui.desktop.stop", Label: "中断桌面任务", Desc: fallback(a.security.Instruction, "当前桌面任务"), Local: true, Danger: true})
		}
		items = append(items, actionItem{ID: "ui.logs", Label: "查看安全审计日志", Desc: "跳转日志页并筛选安全操作记录", Local: true})
	case PageCreative:
		title = "创作操作"
		if task, ok := a.selectedTask(); ok {
			items = append(items, actionItem{ID: "ui.task.detail", Label: "查看完整进度详情", Desc: taskKindLabel(task.Kind) + " · " + taskTitle(task), Local: true})
			items = append(items, actionItem{ID: "ui.export", Label: "导出关联日志", Desc: "打开导出单，保留当前创作任务上下文", Local: true})
		}
		items = append(items, actionItem{ID: "ui.logs", Label: "查看全局日志", Desc: "跳转日志页，按 Esc 返回创作页", Local: true})
	case PageOverview:
		title = "总览操作"
		items = append(items, actionItem{ID: "window.open", Label: "重新打开前端群聊窗口", Desc: "前端页面被关闭时重新唤起；快捷键 w，命令 :前端", TargetType: "window", TargetID: "chat"})
		items = append(items, actionItem{ID: "ui.logs", Label: "查看全局日志", Desc: "跳转日志页", Local: true})
		items = append(items, actionItem{ID: "ui.export", Label: "导出日志", Desc: "打开导出单", Local: true})
		items = append(items, actionItem{ID: "ui.help", Label: "查看帮助", Desc: "键位、鼠标与页面边界", Local: true})
	}
	if len(items) == 0 {
		items = append(items, actionItem{ID: "ui.help", Label: "查看帮助", Desc: "当前上下文没有写操作", Local: true})
	}
	a.overlay = overlayState{
		Kind:             OverlayActions,
		Title:            title,
		Actions:          items,
		ActionSel:        0,
		ActionPage:       a.page,
		ActionTargetType: targetType,
		ActionTargetID:   targetID,
	}
}

func pageSlug(p int) string {
	switch p {
	case PageOverview:
		return "overview"
	case PageExecution:
		return "execution"
	case PageInference:
		return "resources"
	case PageLogs:
		return "logs"
	case PageConfig:
		return "config"
	case PageNetwork:
		return "network"
	case PageSecurity:
		return "security"
	case PageCreative:
		return "creative"
	default:
		return "unknown"
	}
}

func (a *App) executeSelectedOverlayAction() {
	items := a.overlay.Actions
	if len(items) == 0 {
		return
	}
	sel := clampInt(a.overlay.ActionSel, 0, len(items)-1)
	item := items[sel]
	page := a.overlay.ActionPage
	targetType, targetID := item.TargetType, item.TargetID
	if targetType == "" {
		targetType = a.overlay.ActionTargetType
	}
	if targetID == "" {
		targetID = a.overlay.ActionTargetID
	}
	if item.Local {
		a.closeOverlay()
		a.runLocalAction(item.ID, targetID)
		return
	}
	if !a.snap.Capabilities.Operate {
		a.setToast("当前会话为只读能力，不能执行该操作", "error")
		return
	}
	if item.Confirm {
		lines := a.confirmLinesForAction(item.ID, targetType, targetID)
		a.overlay = overlayState{
			Kind:       OverlayConfirm,
			ActionPage: page,
			Confirm: &confirmState{
				Title:      item.Label,
				Lines:      lines,
				Action:     item.ID,
				TargetType: targetType,
				TargetID:   targetID,
			},
		}
		return
	}
	a.closeOverlay()
	a.performBackendAction(item.ID, page, targetType, targetID, nil)
}

func (a *App) confirmLinesForAction(action, targetType, targetID string) []detailLine {
	var lines []detailLine
	switch action {
	case "run.cancel":
		lines = append(lines, detailLine{Text: fmt.Sprintf("将取消运行 #%s。正在执行的步骤会标记为已取消，排队步骤会跳过。", targetID), Tone: "warn"})
		lines = append(lines, detailLine{Text: "此操作会立即生效并写入审计日志，需要时可稍后重试。", Tone: "muted"})
	case "run.retry":
		lines = append(lines, detailLine{Text: fmt.Sprintf("将按运行 #%s 的智能体与触发创建一个新的重试运行。", targetID), Tone: ""})
		lines = append(lines, detailLine{Text: "原运行保持不变；新运行会进入调度队列并写入审计日志。", Tone: "muted"})
	case "model.load":
		lines = append(lines, detailLine{Text: fmt.Sprintf("将装载模型 %s 到对应槽位。", targetID), Tone: ""})
		lines = append(lines, detailLine{Text: "装载会占用显存并可能触发其他模型的显存守卫。", Tone: "warn"})
	case "model.unload":
		lines = append(lines, detailLine{Text: fmt.Sprintf("将卸载模型 %s。显存会释放，但 KV 快照保留。", targetID), Tone: "warn"})
		lines = append(lines, detailLine{Text: "下一次需要该模型时会重新装载，产生冷启动耗时。", Tone: "muted"})
	case "kv.release":
		lines = append(lines, detailLine{Text: "将释放全部 KV 快照（RAM 与 SSD 仓库条目清零）。", Tone: "warn"})
		lines = append(lines, detailLine{Text: "所有智能体下一次推理都将从头计算前缀，无法命中缓存。", Tone: "warn"})
	case "logs.clear":
		lines = append(lines, detailLine{Text: "将永久删除日志目录下的全部历史分段，并清空当前日志列表。", Tone: "warn"})
		lines = append(lines, detailLine{Text: "此操作不可恢复；尚未导出的历史日志请先导出。", Tone: "warn"})
	default:
		lines = append(lines, detailLine{Text: fmt.Sprintf("确认执行 %s（目标 %s:%s）？", action, targetType, targetID), Tone: "warn"})
	}
	lines = append(lines, detailLine{Text: "", Tone: ""})
	lines = append(lines, detailLine{Text: "Enter 确认执行 · Esc 取消", Tone: "muted"})
	return lines
}

func (a *App) runLocalAction(id, targetID string) {
	switch id {
	case "ui.logs":
		a.jumpLogsFromContext()
	case "ui.export":
		a.openExportForContext()
	case "ui.help":
		a.showHelp()
	case "ui.run.detail":
		a.openRunDetail()
	case "ui.trace.detail":
		a.openTraceDetail()
	case "ui.step.detail":
		a.openStepDetail()
	case "ui.model.detail":
		a.openModelDetail()
	case "ui.task.detail":
		a.openTaskDetail()
	case "ui.open.full":
		a.openFullLog()
	case "ui.logs.clear":
		a.clearLogScope()
		a.setLogView(0)
		a.refreshLogs()
		a.setToast("已清除日志范围与筛选", "info")
	case "ui.run.locate":
		a.locateRun(targetID)
	case "ui.model.locate":
		a.locateModel(targetID)
	case "ui.agent.locate":
		a.locateAgent(targetID)
	case "ui.proxy.start":
		a.startProxyAction()
	case "ui.proxy.stop":
		a.confirmProxyStop()
	case "ui.desktop.unlock":
		a.startDesktopKeyPrompt()
	case "ui.desktop.lock":
		a.confirmDesktopLock()
	case "ui.desktop.stop":
		a.confirmDesktopStop()
	}
}

func frontendWindowTarget(name string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "", "chat", "frontend", "window", "群聊", "前端", "前端群聊", "前端页面":
		return "chat", true
	case "crystal", "琉璃", "琉璃桌面":
		return "crystal", true
	case "memory", "记忆库":
		return "memory", true
	case "database", "数据库":
		return "database", true
	case "float", "desktop-pet", "pet", "悬浮窗", "桌宠", "桌面悬浮窗":
		return "float", true
	}
	return "", false
}

// openFrontendWindow 重新唤起被关闭的前端窗口；已打开时由窗口层置前。
func (a *App) openFrontendWindow(name string) {
	id, ok := frontendWindowTarget(name)
	if !ok {
		a.setToast("未知的前端窗口："+strings.TrimSpace(name)+"（可选：前端群聊 / 记忆库 / 数据库 / 琉璃 / 悬浮窗）", "error")
		return
	}
	if !a.snap.Capabilities.Operate {
		a.setToast("当前会话为只读能力，不能打开前端窗口", "error")
		return
	}
	a.performBackendAction("window.open", a.page, "window", id, nil)
}

func (a *App) performBackendAction(action string, page int, targetType, targetID string, params map[string]any) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	res, err := a.be.Action(ctx, contract.ActionRequest{
		Page: pageSlug(page), TargetType: targetType, TargetID: targetID, Action: action, Params: params,
	})
	if err != nil {
		a.setToast("操作失败："+trimErr(err), "error")
		return
	}
	if !res.OK {
		a.setToast(fallback(res.Message, "操作未执行"), "error")
		return
	}
	a.setToast(fallback(res.Message, "操作完成"), "ok")
	a.refreshAll()
}

func (a *App) confirmClearLogs() {
	if !a.snap.Capabilities.Operate {
		a.setToast("当前会话为只读能力，不能清空历史日志", "error")
		return
	}
	a.overlay = overlayState{
		Kind:       OverlayConfirm,
		ActionPage: PageLogs,
		Confirm: &confirmState{
			Title:      "清空历史日志",
			Lines:      a.confirmLinesForAction("logs.clear", "logs", "all"),
			Action:     "logs.clear",
			TargetType: "logs",
			TargetID:   "all",
		},
	}
}

func (a *App) executeConfirm() {
	cs := a.overlay.Confirm
	if cs == nil {
		return
	}
	if cs.Local {
		switch cs.Action {
		case "quit":
			a.quit = true
		case "export.start.raw":
			a.closeOverlay()
			a.startExportFromForm(true)
		}
		return
	}
	page := a.overlay.ActionPage
	a.closeOverlay()
	a.performBackendAction(cs.Action, page, cs.TargetType, cs.TargetID, cs.Params)
}

// ---- log -> page jumps ----

func (a *App) jumpLogsFromContext() {
	if a.page == PageLogs {
		return
	}
	origin := a.page
	scope := logScope{Origin: origin}
	switch a.page {
	case PageExecution:
		if t, ok := a.selectedTurn(); ok {
			scope.AgentID = t.Role
			if r, rok := a.runForTurn(t); rok {
				scope.RunID = r.ID
			}
		}
	case PageInference:
		if m, ok := a.selectedModel(); ok {
			scope.ModelID = m.Model
		}
	case PageConfig:
		scope.Component = "config"
	}
	a.logScope = scope
	a.logsText = ""
	a.logView = 0
	a.logsLimit = 200
	a.logSel = 0
	a.followLogs = true
	a.overlay = overlayState{}
	a.page = PageLogs
	a.focuses[PageLogs] = 0
	a.refreshLogs()
	a.setToast("已按当前对象筛选日志 · Esc 返回来源页", "info")
}

func (a *App) locateRun(id string) {
	if id == "" {
		return
	}
	var target *contract.Run
	for i := range a.snap.Runs {
		if a.snap.Runs[i].ID == id {
			target = &a.snap.Runs[i]
			break
		}
	}
	if target == nil {
		a.setToast("未找到运行 #"+id, "warn")
		return
	}
	a.filters[PageExecution] = ""
	a.page = PageExecution
	turns := a.filteredTurns()
	found := false
	for i := len(turns) - 1; i >= 0; i-- {
		if turns[i].ID == id || turns[i].Role == target.Agent {
			a.traceSel = i
			found = true
			break
		}
	}
	if !found {
		a.traceSel = maxInt(0, len(turns)-1)
	}
	if len(target.Steps) > 0 {
		a.stepSel = clampInt(target.CurrentStep-1, 0, len(target.Steps)-1)
	} else {
		a.stepSel = 0
	}
	a.setToast("已定位运行 #"+id+" 的执行轮次", "info")
}

func (a *App) locateModel(id string) {
	if id == "" {
		return
	}
	if !a.snapHasModel(id) {
		a.setToast("未找到模型 "+id, "warn")
		return
	}
	a.filters[PageInference] = ""
	a.page = PageInference
	a.focuses[PageInference] = 0
	models := a.filteredModels()
	for i := range models {
		if models[i].Model == id {
			a.modelSel = i
			break
		}
	}
	a.setToast("已定位模型 "+id, "info")
}

func (a *App) snapHasModel(id string) bool {
	for _, m := range a.snap.Models {
		if m.Model == id {
			return true
		}
	}
	return false
}

func (a *App) locateAgent(name string) {
	if name == "" {
		return
	}
	foundAny := false
	for _, ag := range a.snap.Agents {
		if ag.Name == name {
			foundAny = true
			break
		}
	}
	if !foundAny {
		a.setToast("未找到智能体 "+name, "warn")
		return
	}
	a.filters[PageExecution] = ""
	a.page = PageExecution
	turns := a.filteredTurns()
	found := false
	for i := len(turns) - 1; i >= 0; i-- {
		if turns[i].Role == name {
			a.traceSel = i
			found = true
			break
		}
	}
	if !found {
		a.traceSel = maxInt(0, len(turns)-1)
		a.setToast("已进入执行页；该智能体当前没有模型轮次", "info")
		return
	}
	a.setToast("已定位智能体 "+name+" 的最新轮次", "info")
}

func (a *App) jumpAttention(it attentionItem) {
	switch {
	case strings.HasPrefix(it.Target, "agent:"):
		a.locateAgent(strings.TrimPrefix(it.Target, "agent:"))
	case strings.HasPrefix(it.Target, "model:"):
		a.locateModel(strings.TrimPrefix(it.Target, "model:"))
	case strings.HasPrefix(it.Target, "run:"):
		a.locateRun(strings.TrimPrefix(it.Target, "run:"))
	case it.Target == "logs:errors":
		a.logScope = logScope{Origin: -1}
		a.logsText = ""
		a.logsLimit = 200
		a.logView = 2
		a.logSel = 0
		a.followLogs = true
		a.page = PageLogs
		a.focuses[PageLogs] = 0
		a.refreshLogs()
		a.setToast("已跳转错误日志", "info")
	case strings.HasPrefix(it.Target, "page:"):
		n, _ := strconv.Atoi(strings.TrimPrefix(it.Target, "page:"))
		a.switchPage(n)
	}
}

// ---- export flow ----

func exportFormatValue(idx int) string {
	switch idx {
	case 1:
		return "log"
	case 2:
		return "md"
	case 3:
		return "zip"
	default:
		return "jsonl"
	}
}

func (a *App) openExportForContext() {
	var q contract.LogQuery
	label := "logs"
	total := 0
	allowSelected := false
	selectedID := ""
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if a.page == PageLogs {
		q = a.currentLogQuery(0, false)
		label = a.exportScopeLabel()
		total = a.logRes.Total
		if ev, ok := a.selectedLog(); ok {
			allowSelected = true
			selectedID = ev.ID
		}
	} else {
		q = a.objectLogQuery()
		label = a.exportScopeLabelForQuery(q)
		res, err := a.be.QueryLogs(ctx, q)
		if err != nil {
			a.setToast("无法统计导出范围："+trimErr(err), "error")
			return
		}
		total = res.Total
	}
	ef := &exportForm{
		Field: 0, FormatIdx: 0, ScopeIdx: 0, RedactIdx: 0, IncludePayload: true,
		Query: q, ScopeLabel: label, SelectedID: selectedID, AllowSelected: allowSelected, Total: total,
	}
	a.overlay = overlayState{Kind: OverlayExportForm, Export: ef}
}

func (a *App) objectLogQuery() contract.LogQuery {
	q := contract.LogQuery{Limit: 0, Tail: false}
	switch a.page {
	case PageExecution:
		if t, ok := a.selectedTurn(); ok {
			q.AgentID = t.Role
			if r, rok := a.runForTurn(t); rok {
				q.RunID = r.ID
				if len(r.Steps) > 0 {
					if st, ok, _ := a.selectedStep(); ok {
						q.StepID = st.ID
					}
				}
			}
		}
	case PageInference:
		if m, ok := a.selectedModel(); ok {
			q.ModelID = m.Model
		}
	case PageConfig:
		q.Component = "config"
	}
	return q
}

func (a *App) exportScopeLabelForQuery(q contract.LogQuery) string {
	switch {
	case q.RunID != "":
		s := "run-" + q.RunID
		if q.StepID != "" {
			s += "-s" + q.StepID
		}
		return s
	case q.ModelID != "":
		return "model-" + q.ModelID
	case q.AgentID != "":
		return "agent-" + q.AgentID
	case q.Component != "":
		return "component-" + q.Component
	default:
		return "logs"
	}
}

func (a *App) cycleExportField(dir int) {
	ef := a.overlay.Export
	if ef == nil {
		return
	}
	wrap := func(v, n int) int { return ((v+dir)%n + n) % n }
	switch ef.Field {
	case 0:
		ef.FormatIdx = wrap(ef.FormatIdx, 4)
	case 1:
		if ef.AllowSelected {
			ef.ScopeIdx = wrap(ef.ScopeIdx, 2)
		} else {
			ef.ScopeIdx = 0
		}
	case 2:
		ef.RedactIdx = wrap(ef.RedactIdx, 2)
	case 3:
		ef.IncludePayload = !ef.IncludePayload
	case 4:
		// handled by caller
	}
}

func (a *App) exportFormEnter() {
	ef := a.overlay.Export
	if ef == nil {
		return
	}
	if ef.Field < 4 {
		a.cycleExportField(1)
		return
	}
	a.startExportFromForm(false)
}

func (a *App) startExportFromForm(confirmedRaw bool) {
	ef := a.overlay.Export
	if ef == nil {
		return
	}
	if ef.RedactIdx == 1 && !confirmedRaw {
		lines := []detailLine{
			{Text: "即将使用原始内容（不脱敏）导出日志。", Tone: "warn"},
			{Text: "文件中可能包含密钥、令牌、文件路径等敏感信息，仅建议在本地受信目录保存与查看。", Tone: "warn"},
			{Text: "本次导出决策会写入审计日志。", Tone: "muted"},
			{Text: "", Tone: ""},
			{Text: "Enter 确认使用原始内容 · Esc 返回导出单", Tone: "muted"},
		}
		a.overlay = overlayState{Kind: OverlayConfirm, ActionPage: a.page, Export: ef, Confirm: &confirmState{Title: "确认使用原始内容导出", Lines: lines, Action: "export.start.raw", Local: true}}
		return
	}
	q := ef.Query
	q.Limit = 0
	q.Offset = 0
	q.Tail = false
	selection := "filtered"
	if ef.ScopeIdx == 1 && ef.AllowSelected && ef.SelectedID != "" {
		selection = "selected"
		q.IDs = []string{ef.SelectedID}
		q.RunID, q.StepID, q.AgentID, q.ModelID, q.Component, q.Text, q.MinLevel, q.ImportantOnly, q.Levels = "", "", "", "", "", "", "", false, nil
		q.Since, q.Until, q.Code = nil, nil, ""
	} else {
		q.IDs = nil
	}
	redaction := "redact"
	if ef.RedactIdx == 1 {
		redaction = "raw"
	}
	spec := contract.ExportSpec{
		Query: q, Selection: selection, Format: exportFormatValue(ef.FormatIdx),
		IncludePayload: ef.IncludePayload, Redaction: redaction, ScopeLabel: ef.ScopeLabel,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	job, err := a.be.StartExport(ctx, spec)
	if err != nil {
		a.setToast("无法创建导出任务："+trimErr(err), "error")
		return
	}
	a.overlay = overlayState{}
	a.setToast("已创建导出任务 "+job.ID+" · 后台执行中", "ok")
	a.refreshJobs()
	a.overlay = overlayState{Kind: OverlayExports, Jobs: append([]contract.ExportJob(nil), a.exports...), JobSel: 0}
}

func (a *App) openExportsOverlay() {
	a.refreshJobs()
	a.overlay = overlayState{Kind: OverlayExports, Jobs: append([]contract.ExportJob(nil), a.exports...), JobSel: 0}
}

func (a *App) cancelSelectedExport() {
	jobs := a.overlay.Jobs
	if len(jobs) == 0 {
		return
	}
	sel := clampInt(a.overlay.JobSel, 0, len(jobs)-1)
	job := jobs[sel]
	if job.State != "queued" && job.State != "running" {
		a.setToast("该任务已结束，无法取消", "warn")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := a.be.CancelExport(ctx, job.ID); err != nil {
		a.setToast("取消失败："+trimErr(err), "error")
		return
	}
	a.setToast("已请求取消导出任务 "+job.ID, "info")
	a.refreshJobs()
	if a.overlay.Kind == OverlayExports {
		a.overlay.Jobs = append([]contract.ExportJob(nil), a.exports...)
		a.overlay.JobSel = clampInt(a.overlay.JobSel, 0, maxInt(0, len(a.overlay.Jobs)-1))
	}
}

// ---- config editing ----

func configBoolValue(v any) bool {
	if b, ok := v.(bool); ok {
		return b
	}
	return strings.EqualFold(contract.StringValue(v), "true")
}

func configLeafName(path string) string {
	if i := strings.LastIndex(path, "."); i >= 0 && i+1 < len(path) {
		return path[i+1:]
	}
	return path
}

func effectSaveLabel(effect string) string {
	switch effect {
	case "hot":
		return "已热生效"
	case "next":
		return "下次请求生效"
	case "restart":
		return "已写入，重启后生效"
	default:
		return effectLabel(effect)
	}
}

func shortToastValue(s string) string {
	s = strings.ReplaceAll(strings.TrimSpace(s), "\n", " ")
	r := []rune(s)
	if len(r) > 24 {
		return string(r[:24]) + "…"
	}
	return s
}

// editSelectedConfig 是配置页唯一的编辑入口：bool 一键翻转保存，enum 用 ←/→ 选择，
// 其余类型在底部输入框里按 Enter 直接保存；不再经过草稿、操作菜单或差异确认。
func (a *App) editSelectedConfig() {
	if !a.snap.Capabilities.Admin {
		a.setToast("当前会话为只读能力，不能编辑或保存配置", "error")
		return
	}
	e, ok := a.selectedConfigEntry()
	if !ok {
		return
	}
	a.focuses[PageConfig] = 1
	if e.Kind == "bool" {
		if ok, msg := a.saveConfigChange(e, !configBoolValue(e.Value)); !ok {
			a.setToast(msg, "error")
		}
		return
	}
	prefill := ""
	if !e.Secret {
		prefill = contract.StringValue(e.Value)
	}
	hint := "Enter 保存 · Esc 取消"
	switch e.Kind {
	case "enum":
		if len(e.Options) > 0 {
			hint = "←/→ 选择 · Enter 保存 · Esc 取消"
		}
	case "int", "float":
		if e.Validation != "" {
			hint = e.Validation + " · Enter 保存 · Esc 取消"
		} else if e.Min != nil && e.Max != nil {
			hint = fmt.Sprintf("%s – %s · Enter 保存 · Esc 取消", contract.StringValue(*e.Min), contract.StringValue(*e.Max))
		}
	case "list":
		hint = `JSON 数组，如 ["a","b"] · Enter 保存 · Esc 取消`
	case "secret":
		hint = "密钥不回显 · 输入新值后 Enter 保存 · 留空取消"
	}
	a.prompt = promptState{
		Kind: PromptConfigEdit, Label: "编辑 " + configLeafName(e.Path), Hint: hint,
		Value: []rune(prefill), ConfigPath: e.Path, ConfigKind: e.Kind,
		ReplaceOnType: !e.Secret && prefill != "",
	}
}

// parseConfigEditValue 在本地先拦下明显的格式/范围错误，减少无效写盘；后端校验仍会兜底。
func parseConfigEditValue(e contract.ConfigEntry, raw string) (any, error) {
	switch e.Kind {
	case "bool":
		switch strings.ToLower(strings.TrimSpace(raw)) {
		case "true", "1", "on", "yes", "是":
			return true, nil
		case "false", "0", "off", "no", "否":
			return false, nil
		default:
			return nil, fmt.Errorf("需要 true 或 false")
		}
	case "int":
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("需要整数")
		}
		if e.Min != nil && float64(n) < *e.Min {
			return nil, fmt.Errorf("不能小于 %s", contract.StringValue(*e.Min))
		}
		if e.Max != nil && float64(n) > *e.Max {
			return nil, fmt.Errorf("不能大于 %s", contract.StringValue(*e.Max))
		}
		return n, nil
	case "float":
		f, err := strconv.ParseFloat(raw, 64)
		if err != nil {
			return nil, fmt.Errorf("需要数字")
		}
		if e.Min != nil && f < *e.Min {
			return nil, fmt.Errorf("不能小于 %s", contract.StringValue(*e.Min))
		}
		if e.Max != nil && f > *e.Max {
			return nil, fmt.Errorf("不能大于 %s", contract.StringValue(*e.Max))
		}
		return f, nil
	case "enum":
		if len(e.Options) == 0 {
			if raw == "" {
				return nil, fmt.Errorf("不能为空")
			}
			return raw, nil
		}
		for _, opt := range e.Options {
			if raw == opt {
				return opt, nil
			}
		}
		return nil, fmt.Errorf("必须是以下值之一: %s", strings.Join(e.Options, ", "))
	case "list":
		var v any
		if err := json.Unmarshal([]byte(raw), &v); err != nil {
			return nil, fmt.Errorf(`需要 JSON 数组，如 ["a","b"]`)
		}
		if _, ok := v.([]any); !ok {
			return nil, fmt.Errorf(`需要 JSON 数组，如 ["a","b"]`)
		}
		return v, nil
	case "string", "secret":
		if raw == "" {
			return nil, fmt.Errorf("不能为空")
		}
		return raw, nil
	default:
		if raw == "" {
			return nil, fmt.Errorf("不能为空")
		}
		return raw, nil
	}
}

// saveConfigChange 直接提交单个配置项：校验、原子写入、回读由后端完成；
// 成功后刷新快照并记录可撤销的历史，失败时调用方保留输入框内容供用户修正。
func (a *App) saveConfigChange(e contract.ConfigEntry, v any) (bool, string) {
	if !a.snap.Capabilities.Admin {
		return false, "当前会话为只读能力，不能保存配置"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	res, err := a.be.ApplyConfig(ctx, map[string]any{e.Path: v})
	if err != nil {
		return false, "保存失败：" + trimErr(err)
	}
	if !res.Applied {
		msg := fallback(res.Message, "配置未保存")
		if len(res.Preview.Errors) > 0 && !strings.Contains(msg, res.Preview.Errors[0]) {
			msg += "：" + strings.Join(res.Preview.Errors, "；")
		}
		return false, msg
	}
	oldText := displayValue(e, e.Value)
	newText := displayValue(e, v)
	if !e.Secret {
		a.configUndo = append(a.configUndo, configUndoEntry{
			Path: e.Path, OldValue: e.Value, NewValue: v, OldText: oldText, NewText: newText, Effect: e.Effect,
		})
		if len(a.configUndo) > 30 {
			a.configUndo = append([]configUndoEntry(nil), a.configUndo[len(a.configUndo)-30:]...)
		}
	}
	if e.Effect == "restart" {
		if a.configRestart == nil {
			a.configRestart = make(map[string]bool)
		}
		a.configRestart[e.Path] = true
	}
	a.refreshAll()
	effect := effectSaveLabel(e.Effect)
	var msg string
	if e.Secret {
		msg = fmt.Sprintf("已保存 %s：密钥已更新 · %s（不可撤销）", e.Path, effect)
	} else {
		msg = fmt.Sprintf("已保存 %s：%s → %s · %s · u 撤销", e.Path, shortToastValue(oldText), shortToastValue(newText), effect)
	}
	a.setToast(msg, "ok")
	return true, ""
}

// undoConfigChange 撤销最近一次已保存的修改，把旧值写回文件；取代过去“清空全部草稿”的粗粒度动作。
func (a *App) undoConfigChange() {
	if len(a.configUndo) == 0 {
		a.setToast("没有可撤销的配置修改", "muted")
		return
	}
	if !a.snap.Capabilities.Admin {
		a.setToast("当前会话为只读能力，不能撤销配置", "error")
		return
	}
	last := a.configUndo[len(a.configUndo)-1]
	if cur, ok := a.configEntryByPath(last.Path); ok && contract.StringValue(cur.Value) != contract.StringValue(last.NewValue) {
		a.configUndo = a.configUndo[:len(a.configUndo)-1]
		a.setToast(fmt.Sprintf("撤销记录已失效：%s 当前值已被其他方式修改", last.Path), "warn")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	res, err := a.be.ApplyConfig(ctx, map[string]any{last.Path: last.OldValue})
	if err != nil {
		a.setToast("撤销失败："+trimErr(err), "error")
		return
	}
	if !res.Applied {
		msg := fallback(res.Message, "撤销失败")
		if len(res.Preview.Errors) > 0 && !strings.Contains(msg, res.Preview.Errors[0]) {
			msg += "：" + strings.Join(res.Preview.Errors, "；")
		}
		a.setToast(msg, "error")
		return
	}
	a.configUndo = a.configUndo[:len(a.configUndo)-1]
	if last.Effect == "restart" {
		stillPending := false
		for _, u := range a.configUndo {
			if u.Path == last.Path {
				stillPending = true
				break
			}
		}
		if !stillPending {
			delete(a.configRestart, last.Path)
		}
	}
	a.refreshAll()
	a.setToast(fmt.Sprintf("已撤销：%s 恢复为 %s", last.Path, shortToastValue(last.OldText)), "ok")
}

// ---- overlay key handling ----

func (a *App) handleOverlayKey(ev *tcell.EventKey) {
	key := ev.Key()
	r := ev.Rune()
	scrollKeys := func() bool {
		switch key {
		case tcell.KeyUp:
			a.overlay.Scroll = maxInt(0, a.overlay.Scroll-1)
		case tcell.KeyDown:
			a.overlay.Scroll++
		case tcell.KeyPgUp:
			a.overlay.Scroll = maxInt(0, a.overlay.Scroll-10)
		case tcell.KeyPgDn:
			a.overlay.Scroll += 10
		case tcell.KeyHome:
			a.overlay.Scroll = 0
		case tcell.KeyEnd:
			a.overlay.Scroll = 1 << 20
		default:
			if key == tcell.KeyRune {
				switch r {
				case 'k':
					a.overlay.Scroll = maxInt(0, a.overlay.Scroll-1)
				case 'j':
					a.overlay.Scroll++
				case 'g':
					a.overlay.Scroll = 0
				case 'G':
					a.overlay.Scroll = 1 << 20
				}
			}
		}
		return true
	}

	switch a.overlay.Kind {
	case OverlayHelp:
		if a.overlay.HelpSearching {
			switch key {
			case tcell.KeyEsc:
				a.overlay.HelpSearching = false
				a.overlay.HelpQuery = nil
				a.overlay.Scroll = 0
			case tcell.KeyEnter:
				a.overlay.HelpSearching = false
			case tcell.KeyBackspace, tcell.KeyBackspace2:
				if len(a.overlay.HelpQuery) > 0 {
					a.overlay.HelpQuery = a.overlay.HelpQuery[:len(a.overlay.HelpQuery)-1]
					a.overlay.Scroll = 0
				}
			case tcell.KeyCtrlU:
				a.overlay.HelpQuery = nil
				a.overlay.Scroll = 0
			case tcell.KeyRune:
				if rr := ev.Rune(); rr >= 32 && rr != 127 {
					a.overlay.HelpQuery = append(a.overlay.HelpQuery, rr)
					a.overlay.Scroll = 0
				}
			}
			return
		}
		switch {
		case key == tcell.KeyRune && r == 'q':
			a.closeOverlay()
		case key == tcell.KeyEsc:
			if len(a.overlay.HelpQuery) > 0 {
				a.overlay.HelpQuery = nil
				a.overlay.Scroll = 0
			} else {
				a.closeOverlay()
			}
		case key == tcell.KeyRune && r == '/':
			a.overlay.HelpSearching = true
			a.overlay.Scroll = 0
		default:
			scrollKeys()
		}
	case OverlayDetail:
		switch {
		case key == tcell.KeyEsc || (key == tcell.KeyRune && r == 'q'):
			a.closeOverlay()
		default:
			scrollKeys()
		}
	case OverlayFullLog:
		switch key {
		case tcell.KeyEsc:
			a.closeOverlay()
		case tcell.KeyRune:
			switch r {
			case ' ':
				a.closeOverlay()
			case '[':
				a.overlay.Tab = (a.overlay.Tab + 1) % 2
				a.overlay.Scroll = 0
			case ']':
				a.overlay.Tab = (a.overlay.Tab + 1) % 2
				a.overlay.Scroll = 0
			case 'v':
				a.fullWrap = !a.fullWrap
				a.overlay.Scroll = 0
			case 'n':
				a.jumpOverlayLog(1)
			case 'N':
				a.jumpOverlayLog(-1)
			default:
				scrollKeys()
			}
		case tcell.KeyTab, tcell.KeyRight:
			a.overlay.Tab = (a.overlay.Tab + 1) % 2
			a.overlay.Scroll = 0
		case tcell.KeyBacktab, tcell.KeyLeft:
			a.overlay.Tab = (a.overlay.Tab + 1) % 2
			a.overlay.Scroll = 0
		default:
			scrollKeys()
		}
	case OverlayActions:
		items := a.overlay.Actions
		switch key {
		case tcell.KeyEsc:
			a.closeOverlay()
		case tcell.KeyEnter:
			a.executeSelectedOverlayAction()
		case tcell.KeyUp:
			a.overlay.ActionSel = clampInt(a.overlay.ActionSel-1, 0, maxInt(0, len(items)-1))
		case tcell.KeyDown:
			a.overlay.ActionSel = clampInt(a.overlay.ActionSel+1, 0, maxInt(0, len(items)-1))
		case tcell.KeyPgUp:
			a.overlay.ActionSel = clampInt(a.overlay.ActionSel-6, 0, maxInt(0, len(items)-1))
		case tcell.KeyPgDn:
			a.overlay.ActionSel = clampInt(a.overlay.ActionSel+6, 0, maxInt(0, len(items)-1))
		case tcell.KeyRune:
			switch r {
			case 'q':
				a.closeOverlay()
			case 'k':
				a.overlay.ActionSel = clampInt(a.overlay.ActionSel-1, 0, maxInt(0, len(items)-1))
			case 'j':
				a.overlay.ActionSel = clampInt(a.overlay.ActionSel+1, 0, maxInt(0, len(items)-1))
			}
		}
	case OverlayConfirm:
		switch key {
		case tcell.KeyEsc:
			a.closeOverlay()
		case tcell.KeyEnter:
			a.executeConfirm()
		}
	case OverlayExportForm:
		ef := a.overlay.Export
		if ef == nil {
			a.closeOverlay()
			return
		}
		switch key {
		case tcell.KeyEsc:
			a.closeOverlay()
		case tcell.KeyUp:
			ef.Field = clampInt(ef.Field-1, 0, 4)
		case tcell.KeyDown, tcell.KeyTab:
			ef.Field = clampInt(ef.Field+1, 0, 4)
		case tcell.KeyBacktab:
			ef.Field = clampInt(ef.Field-1, 0, 4)
		case tcell.KeyLeft:
			if ef.Field < 4 {
				a.cycleExportField(-1)
			}
		case tcell.KeyRight:
			if ef.Field < 4 {
				a.cycleExportField(1)
			}
		case tcell.KeyEnter:
			a.exportFormEnter()
		case tcell.KeyRune:
			switch r {
			case 'k':
				ef.Field = clampInt(ef.Field-1, 0, 4)
			case 'j':
				ef.Field = clampInt(ef.Field+1, 0, 4)
			case 'h':
				if ef.Field < 4 {
					a.cycleExportField(-1)
				}
			case 'l':
				if ef.Field < 4 {
					a.cycleExportField(1)
				}
			case 'q':
				a.closeOverlay()
			case ' ':
				if ef.Field < 4 {
					a.cycleExportField(1)
				} else {
					a.startExportFromForm(false)
				}
			}
		}
	case OverlayExports:
		jobs := a.overlay.Jobs
		switch key {
		case tcell.KeyEsc:
			a.closeOverlay()
		case tcell.KeyUp:
			a.overlay.JobSel = clampInt(a.overlay.JobSel-1, 0, maxInt(0, len(jobs)-1))
		case tcell.KeyDown:
			a.overlay.JobSel = clampInt(a.overlay.JobSel+1, 0, maxInt(0, len(jobs)-1))
		case tcell.KeyRune:
			switch r {
			case 'k':
				a.overlay.JobSel = clampInt(a.overlay.JobSel-1, 0, maxInt(0, len(jobs)-1))
			case 'j':
				a.overlay.JobSel = clampInt(a.overlay.JobSel+1, 0, maxInt(0, len(jobs)-1))
			case 'q':
				a.closeOverlay()
			case 'c':
				a.cancelSelectedExport()
			case 'e':
				a.openExportForContext()
			}
		}
	}
}

func (a *App) jumpOverlayLog(dir int) {
	if a.overlay.Log == nil {
		return
	}
	items := a.logRes.Items
	if len(items) == 0 {
		return
	}
	curIdx := -1
	for i := range items {
		if items[i].ID == a.overlay.Log.ID {
			curIdx = i
			break
		}
	}
	if curIdx < 0 {
		curIdx = a.logSel
	}
	for i := curIdx + dir; i >= 0 && i < len(items); i += dir {
		ev := items[i]
		if ev.Level == contract.LevelError || ev.Level == contract.LevelFatal {
			cp := ev
			a.overlay.Log = &cp
			a.overlay.Scroll = 0
			a.logSel = i
			return
		}
	}
	a.setToast("当前已加载日志中没有更多错误", "warn")
}

// ---- mouse ----

func (a *App) handleMouse(ev *tcell.EventMouse) {
	if a.th.NoMouse {
		return
	}
	x, y := ev.Position()
	btns := ev.Buttons()
	if btns&tcell.WheelUp != 0 {
		a.handleWheel(-1)
		return
	}
	if btns&tcell.WheelDown != 0 {
		a.handleWheel(1)
		return
	}
	if ev.Modifiers()&tcell.ModShift != 0 {
		// Let the terminal keep native selection when Shift is held.
		return
	}
	if btns&tcell.Button1 != 0 {
		if a.dragScroll != "" {
			a.applyScrollDrag(y)
			return
		}
		if a.selecting {
			a.selX1, a.selY1 = x, y
			return
		}
		if h, ok := a.hitAt(x, y); ok {
			if h.Action == "scroll.drag" {
				a.dragScroll = h.Arg
				a.applyScrollDrag(y)
				return
			}
			a.handleLeftClick(x, y)
			return
		}
		// Drag on free screen text starts a selection; release copies it.
		if y >= 2 {
			a.selecting = true
			a.selX0, a.selY0, a.selX1, a.selY1 = x, y, x, y
		}
		return
	}
	if btns == tcell.ButtonNone {
		if a.dragScroll != "" {
			a.dragScroll = ""
			return
		}
		if a.selecting {
			a.finishSelection()
			return
		}
	}
	if btns&tcell.Button2 != 0 {
		a.cancelSelection()
		a.handleRightClick(x, y)
	}
}

func (a *App) applyScrollDrag(y int) {
	meta, ok := a.scrollTracks[a.dragScroll]
	if !ok || meta.height <= 1 || meta.max <= 0 {
		return
	}
	frac := float64(y-meta.top) / float64(meta.height-1)
	pos := int(frac*float64(meta.max) + 0.5)
	pos = clampInt(pos, 0, meta.max)
	if a.dragScroll == "overlay" {
		a.overlay.Scroll = pos
	}
}

func (a *App) cancelSelection() {
	a.selecting = false
	a.selX0, a.selY0, a.selX1, a.selY1 = 0, 0, 0, 0
}

func (a *App) finishSelection() {
	if !a.selecting {
		return
	}
	text := a.selectionText()
	a.cancelSelection()
	if strings.TrimSpace(text) == "" {
		return
	}
	if err := a.copyText(text); err != nil {
		a.setToast("复制失败："+trimErr(err), "error")
		return
	}
	a.setToast(fmt.Sprintf("已复制 %d 字符到剪贴板", len([]rune(text))), "ok")
}

func (a *App) selectionRange() (x0, y0, x1, y1 int, ok bool) {
	if !a.selecting || a.screen == nil {
		return 0, 0, 0, 0, false
	}
	x0, y0, x1, y1 = a.selX0, a.selY0, a.selX1, a.selY1
	if y0 > y1 || (y0 == y1 && x0 > x1) {
		x0, y0, x1, y1 = x1, y1, x0, y0
	}
	if y0 == y1 && x0 == x1 {
		return 0, 0, 0, 0, false
	}
	w, h := a.screen.Size()
	if x0 < 0 {
		x0 = 0
	}
	if x1 < 0 {
		x1 = 0
	}
	if x0 >= w {
		x0 = w - 1
	}
	if x1 >= w {
		x1 = w - 1
	}
	if y0 < 0 {
		y0 = 0
	}
	if y1 < 0 {
		y1 = 0
	}
	if y0 >= h {
		y0 = h - 1
	}
	if y1 >= h {
		y1 = h - 1
	}
	if y0 > y1 {
		return 0, 0, 0, 0, false
	}
	return x0, y0, x1, y1, true
}

func (a *App) paintSelection(s tcell.Screen) {
	x0, y0, x1, y1, ok := a.selectionRange()
	if !ok || s == nil {
		return
	}
	for y := y0; y <= y1; y++ {
		start, end := 0, a.screenWidth()-1
		if y == y0 {
			start = x0
		}
		if y == y1 {
			end = x1
		}
		for x := start; x <= end; x++ {
			r, comb, style, width := s.GetContent(x, y)
			if r == 0 {
				r = ' '
			}
			_ = width
			s.SetContent(x, y, r, comb, style.Reverse(true))
		}
	}
}

func (a *App) screenWidth() int {
	if a.screen == nil {
		return 0
	}
	w, _ := a.screen.Size()
	return w
}

func (a *App) selectionText() string {
	x0, y0, x1, y1, ok := a.selectionRange()
	if !ok || a.screen == nil {
		return ""
	}
	w, _ := a.screen.Size()
	var lines []string
	for y := y0; y <= y1; y++ {
		start, end := 0, w-1
		if y == y0 {
			start = x0
		}
		if y == y1 {
			end = x1
		}
		var b strings.Builder
		for x := start; x <= end; x++ {
			r, _, _, width := a.screen.GetContent(x, y)
			if r == 0 {
				r = ' '
			}
			if width == 0 {
				continue
			}
			if width > 1 {
				// Wide glyph occupies the next cell too; skip that placeholder.
				b.WriteRune(r)
				x += width - 1
				continue
			}
			b.WriteRune(r)
		}
		lines = append(lines, strings.TrimRight(b.String(), " "))
	}
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	return strings.Join(lines, "\n")
}

func (a *App) copyText(text string) error {
	if a.clipFn != nil {
		return a.clipFn(text)
	}
	if a.screen != nil {
		a.screen.SetClipboard([]byte(text))
	}
	return writeSystemClipboard(text)
}

func (a *App) hitAt(x, y int) (Hit, bool) {
	for i := len(a.hits) - 1; i >= 0; i-- {
		h := a.hits[i]
		if x >= h.X && x < h.X+h.W && y >= h.Y && y < h.Y+h.H {
			return h, true
		}
	}
	return Hit{}, false
}

func (a *App) handleWheel(dir int) {
	if a.prompt.Kind != PromptNone {
		return
	}
	if a.overlay.Kind != OverlayNone {
		switch a.overlay.Kind {
		case OverlayHelp, OverlayDetail:
			a.overlay.Scroll = maxInt(0, a.overlay.Scroll+dir*3)
		case OverlayFullLog:
			a.overlay.Scroll = maxInt(0, a.overlay.Scroll+dir*3)
		case OverlayActions:
			a.overlay.ActionSel = clampInt(a.overlay.ActionSel+dir, 0, maxInt(0, len(a.overlay.Actions)-1))
		case OverlayExports:
			a.overlay.JobSel = clampInt(a.overlay.JobSel+dir, 0, maxInt(0, len(a.overlay.Jobs)-1))
		case OverlayExportForm:
			if a.overlay.Export != nil {
				a.overlay.Export.Field = clampInt(a.overlay.Export.Field+dir, 0, 4)
			}
		}
		return
	}
	if a.page == PageLogs {
		a.moveLogSelection(dir)
		return
	}
	a.moveSelectionAmount(dir)
}

func (a *App) handleLeftClick(x, y int) {
	h, ok := a.hitAt(x, y)
	if !ok {
		return
	}
	now := a.now()
	key := h.Action + "|" + h.Arg
	double := a.lastClickKey == key && now.Sub(a.lastClickAt) < 450*time.Millisecond && absInt(x-a.lastClickX) <= 2 && absInt(y-a.lastClickY) <= 1
	a.lastClickAt = now
	a.lastClickKey = key
	a.lastClickX = x
	a.lastClickY = y

	switch h.Action {
	case "tab":
		idx, _ := strconv.Atoi(h.Arg)
		a.switchPage(idx)
		return
	case "footer":
		a.handleFooterAction(h.Arg)
		return
	case "chip":
		a.handleChip(h.Arg)
		return
	case "log.view":
		idx, _ := strconv.Atoi(h.Arg)
		a.setLogView(clampInt(idx, 0, 2))
		a.refreshLogs()
		return
	case "goto.run":
		a.locateRun(h.Arg)
		return
	case "overlay.fulltab.set":
		idx, _ := strconv.Atoi(h.Arg)
		a.overlay.Tab = clampInt(idx, 0, 1)
		a.overlay.Scroll = 0
		return
	case "overlay.action":
		idx, _ := strconv.Atoi(h.Arg)
		a.overlay.ActionSel = clampInt(idx, 0, maxInt(0, len(a.overlay.Actions)-1))
		if double {
			a.executeSelectedOverlayAction()
		}
		return
	case "overlay.exports.row":
		idx, _ := strconv.Atoi(h.Arg)
		a.overlay.JobSel = clampInt(idx, 0, maxInt(0, len(a.overlay.Jobs)-1))
		return
	case "overlay.export.field":
		idx, _ := strconv.Atoi(h.Arg)
		if a.overlay.Export != nil {
			a.overlay.Export.Field = clampInt(idx, 0, 4)
			if double {
				if idx == 4 {
					a.startExportFromForm(false)
				} else {
					a.cycleExportField(1)
				}
			}
		}
		return
	case "open.creative":
		a.switchPage(PageCreative)
		return
	case "overlay.action.enter", "overlay.confirm", "overlay.close", "overlay.fulltab", "overlay.wrap", "overlay.jobs.cancel", "overlay.jobs.new":
		a.handleFooterAction(h.Action)
		return
	}
	if strings.HasPrefix(h.Action, "page.row.") {
		a.selectHit(h)
		if double {
			if h.Action == "page.row.config.group" {
				a.focuses[PageConfig] = 1
				a.configSel = 0
				return
			}
			a.handleEnter()
		}
	}
}

func (a *App) selectHit(h Hit) bool {
	idx, _ := strconv.Atoi(h.Arg)
	switch h.Action {
	case "page.row.trace":
		turns := a.filteredTurns()
		if len(turns) == 0 {
			return false
		}
		a.traceSel = clampInt(idx, 0, len(turns)-1)
		a.traceScroll = [3]int{}
	case "page.row.models":
		a.modelSel = idx
	case "page.row.logs":
		items := a.logRes.Items
		if len(items) == 0 {
			return false
		}
		a.logSel = clampInt(idx, 0, len(items)-1)
		a.followLogs = a.logSel >= len(items)-1
	case "page.row.config.group":
		a.focuses[PageConfig] = 0
		idx = clampInt(idx, 0, maxInt(0, len(a.configGroups())-1))
		if idx != a.configGroupSel {
			a.configGroupSel = idx
			a.configSel = 0
		}
	case "page.row.config.entry":
		a.focuses[PageConfig] = 1
		a.configSel = idx
	case "page.row.attention":
		a.overviewSel = idx
	case "page.row.network":
		a.networkFocus = clampInt(idx, 0, 3)
	case "page.row.security":
		a.securityFocus = clampInt(idx, 0, 2)
	case "page.row.tasks":
		n := len(a.filteredTasks())
		if n == 0 {
			return false
		}
		a.taskSel = clampInt(idx, 0, n-1)
	default:
		return false
	}
	return true
}

func (a *App) handleRightClick(x, y int) {
	if a.overlay.Kind != OverlayNone || a.prompt.Kind != PromptNone {
		return
	}
	if h, ok := a.hitAt(x, y); ok && strings.HasPrefix(h.Action, "page.row.") {
		a.selectHit(h)
	}
	a.openActionsForContext()
}

func (a *App) handleChip(kind string) {
	switch kind {
	case "filter":
		a.filters[a.page] = ""
		a.resetSelectionForPage(a.page)
		a.setToast("已清除筛选", "info")
	case "scope":
		a.logScope = logScope{Origin: -1}
		a.logSel = 0
		a.followLogs = true
		a.refreshLogs()
		a.setToast("已清除日志范围", "info")
	case "logsearch":
		a.logsText = ""
		a.logSel = 0
		a.followLogs = true
		a.refreshLogs()
		a.setToast("已清除日志搜索", "info")
	}
}

func (a *App) handleFooterAction(action string) {
	switch action {
	case "open.help":
		a.showHelp()
	case "prompt.filter":
		a.startFilterPrompt()
	case "prompt.command":
		a.startCommandPrompt()
	case "enter":
		a.handleEnter()
	case "open.logs":
		a.jumpLogsFromContext()
	case "open.export":
		a.openExportForContext()
	case "open.actions":
		a.openActionsForContext()
	case "window.open":
		a.openFrontendWindow("chat")
	case "focus.cycle":
		a.cycleFocus(1)
	case "logs.important":
		if a.page == PageLogs {
			a.toggleImportantFilter()
		}
	case "logs.follow":
		if a.page == PageLogs {
			a.followLatestAction()
		}
	case "logs.full":
		if a.page == PageLogs {
			a.openFullLog()
		}
	case "logs.clear":
		if a.page == PageLogs {
			a.confirmClearLogs()
		}
	case "config.undo":
		if a.page == PageConfig {
			a.undoConfigChange()
		}
	case "network.stop":
		if a.page == PageNetwork {
			if a.snap.Network.Proxy.Running {
				a.confirmProxyStop()
			} else {
				a.setToast("HTTPS 代理尚未启动", "muted")
			}
		}
	case "security.unlock":
		if a.page == PageSecurity {
			a.startDesktopKeyPrompt()
		}
	case "security.lock":
		if a.page == PageSecurity {
			if a.security.Unlocked {
				a.confirmDesktopLock()
			} else {
				a.setToast("桌面操作已处于锁定状态", "muted")
			}
		}
	case "security.stop":
		if a.page == PageSecurity {
			if a.security.Running {
				a.confirmDesktopStop()
			} else {
				a.setToast("当前没有运行中的桌面任务", "muted")
			}
		}
	case "overlay.close":
		a.closeOverlay()
	case "overlay.fulltab":
		if a.overlay.Kind == OverlayFullLog {
			a.overlay.Tab = (a.overlay.Tab + 1) % 2
			a.overlay.Scroll = 0
		}
	case "overlay.wrap":
		if a.overlay.Kind == OverlayFullLog {
			a.fullWrap = !a.fullWrap
			a.overlay.Scroll = 0
		}
	case "overlay.action.enter":
		if a.overlay.Kind == OverlayActions {
			a.executeSelectedOverlayAction()
		}
	case "overlay.confirm":
		if a.overlay.Kind == OverlayConfirm {
			a.executeConfirm()
		}
	case "overlay.export.enter":
		if a.overlay.Kind == OverlayExportForm {
			a.exportFormEnter()
		}
	case "overlay.jobs.cancel":
		if a.overlay.Kind == OverlayExports {
			a.cancelSelectedExport()
		}
	case "overlay.jobs.new":
		if a.overlay.Kind == OverlayExports {
			a.openExportForContext()
		}
	}
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// keep backend import checked even if interface usage is indirect in future edits.
var _ backend.Backend
var _ = time.Second
