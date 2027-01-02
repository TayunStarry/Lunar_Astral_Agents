package ui

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/gdamore/tcell/v2"

	"LunarSubsystem/AstralDeck/internal/backend"
	"LunarSubsystem/AstralDeck/internal/contract"
)

const (
	PageOverview = iota
	PageExecution
	PageInference
	PageLogs
	PageConfig
	PageNetwork
	PageSecurity
	PageCreative
	PageCount
)

var pageNames = []string{"总览", "执行", "资源", "日志", "配置", "网络", "安全", "创作"}
var pageShortNames = []string{"总览", "执行", "资源", "日志", "配置", "网络", "安全", "创作"}

// desktopSecurityProvider 由本机宿主后端实现；远端 HTTP/SSE 后端不暴露桌面密钥。
type desktopSecurityProvider interface {
	DesktopSecurity(ctx context.Context) (contract.DesktopSecurity, error)
}

const (
	ConnLive = iota
	ConnPaused
	ConnReconnecting
	ConnUnavailable
)

// Hit is a clickable region recorded during rendering.
type Hit struct {
	X, Y, W, H int
	Action     string
	Arg        string
}

type detailLine struct {
	Text string
	Tone string
}

type promptKind int

const (
	PromptNone promptKind = iota
	PromptFilter
	PromptCommand
	PromptConfigEdit
	PromptProxyPort
	PromptDesktopKey
)

type promptState struct {
	Kind       promptKind
	Label      string
	Hint       string
	Err        string
	Value      []rune
	ConfigPath string
	ConfigKind string
	// ReplaceOnType 让带预填值的编辑框在首次输入时整段替换旧值，
	// 避免用户为改一个数字还要先 Ctrl+U 清空；退格仍从尾部逐字修改。
	ReplaceOnType bool
}

type toastState struct {
	Text  string
	Tone  string
	Until time.Time
}

type overlayKind int

const (
	OverlayNone overlayKind = iota
	OverlayHelp
	OverlayDetail
	OverlayFullLog
	OverlayActions
	OverlayConfirm
	OverlayExportForm
	OverlayExports
)

// configUndoEntry 记录一次已保存的配置修改，用于定向撤销回旧值。
type configUndoEntry struct {
	Path     string
	OldValue any
	NewValue any
	OldText  string
	NewText  string
	Effect   string
}

type actionItem struct {
	ID         string
	Label      string
	Desc       string
	Danger     bool
	Confirm    bool
	Local      bool
	TargetType string
	TargetID   string
	ParamKey   string
	ParamValue any
}

type confirmState struct {
	Title      string
	Lines      []detailLine
	Action     string
	TargetType string
	TargetID   string
	Params     map[string]any
	Local      bool
}

type exportForm struct {
	Field          int
	FormatIdx      int
	ScopeIdx       int
	RedactIdx      int
	IncludePayload bool
	Query          contract.LogQuery
	ScopeLabel     string
	SelectedID     string
	AllowSelected  bool
	Total          int
}

type overlayState struct {
	Kind             overlayKind
	Title            string
	Lines            []detailLine
	Scroll           int
	Log              *contract.LogEvent
	Tab              int
	Actions          []actionItem
	ActionSel        int
	ActionPage       int
	ActionTargetType string
	ActionTargetID   string
	Confirm          *confirmState
	Export           *exportForm
	Jobs             []contract.ExportJob
	JobSel           int
	Related          []contract.LogEvent
	HelpQuery        []rune
	HelpSearching    bool
}

type logScope struct {
	RunID     string
	StepID    string
	AgentID   string
	ModelID   string
	Component string
	Origin    int // -1 when no contextual origin
}

type attentionItem struct {
	Text   string
	Detail string
	Tone   string
	Target string
}

// App is the complete UI state. Render is a pure function of this state.
type App struct {
	be      backend.Backend
	th      Theme
	screen  tcell.Screen
	nowFn   func() time.Time
	exportD string

	snap        contract.Snapshot
	haveSnap    bool
	lastUpdated time.Time
	logRes      contract.LogQueryResult
	exports     []contract.ExportJob

	connMode       int
	connErr        string
	reconnectCount int
	pausedAtSeq    uint64
	buffered       int

	page        int
	focuses     [PageCount]int
	filters     [PageCount]string
	stepSel     int
	traceSel    int
	tracePane   int
	traceScroll [3]int
	modelSel    int
	taskSel     int
	logScope    logScope
	logView     int
	logsText    string
	logsLimit   int
	followLogs  bool
	logSel      int
	showTimeAbs bool
	fullWrap    bool

	configGroupSel    int
	configSel         int
	configUndo        []configUndoEntry
	configRestart     map[string]bool
	expandedLogGroups map[string]bool

	overviewSel int

	networkFocus   int
	proxyFormInit  bool
	proxyBackend   int
	proxyPort      int
	proxyIP        string
	security       contract.DesktopSecurity
	securityLoaded bool
	securityErr    string
	securityFocus  int

	overlay overlayState
	prompt  promptState
	toast   toastState

	hits         []Hit
	scrollTracks map[string]scrollTrack
	dragScroll   string
	selecting    bool
	selX0        int
	selY0        int
	selX1        int
	selY1        int
	clipFn       func(string) error
	lastClickAt  time.Time
	lastClickKey string
	lastClickX   int
	lastClickY   int
	pendingG     bool
	quit         bool
}

type scrollTrack struct {
	top    int
	height int
	max    int
}

func NewApp(be backend.Backend, th Theme, exportDir string) *App {
	return &App{
		be:                be,
		th:                th,
		nowFn:             time.Now,
		exportD:           exportDir,
		logScope:          logScope{Origin: -1},
		logsLimit:         200,
		followLogs:        true,
		showTimeAbs:       true,
		configRestart:     make(map[string]bool),
		expandedLogGroups: make(map[string]bool),
		fullWrap:          true,
		connMode:          ConnUnavailable,
		logRes:            contract.LogQueryResult{},
	}
}

func (a *App) now() time.Time {
	if a.nowFn != nil {
		return a.nowFn()
	}
	return time.Now()
}

func (a *App) setToast(text, tone string) {
	until := a.now().Add(4 * time.Second)
	if tone == "error" {
		until = a.now().Add(10 * time.Second)
	}
	a.toast = toastState{Text: text, Tone: tone, Until: until}
}

func (a *App) activeToast() (string, string, bool) {
	if a.toast.Text == "" {
		return "", "", false
	}
	if !a.now().Before(a.toast.Until) {
		a.toast = toastState{}
		return "", "", false
	}
	return a.toast.Text, a.toast.Tone, true
}

func (a *App) connectionLabel() string {
	now := a.now()
	pausedGlyph := a.th.Glyph("‖", "||")
	switch a.connMode {
	case ConnPaused:
		return fmt.Sprintf("%s 已暂停（缓存 %d 条）", pausedGlyph, a.buffered)
	case ConnReconnecting:
		return fmt.Sprintf("%s 重连中 #%d", a.th.Glyph("◐", "~"), a.reconnectCount)
	case ConnUnavailable:
		if a.haveSnap {
			return a.th.Glyph("×", "x") + " 服务不可用"
		}
		return a.th.Glyph("…", "...") + " 连接中"
	default:
		if !a.haveSnap {
			return a.th.Glyph("…", "...") + " 连接中"
		}
		if !a.lastUpdated.IsZero() && now.Sub(a.lastUpdated) > 4*time.Second {
			return "! 数据滞后"
		}
		return a.th.Glyph("●", "*") + " LIVE"
	}
}

func (a *App) connectionTone() string {
	switch a.connMode {
	case ConnPaused:
		return "warn"
	case ConnReconnecting:
		return "warn"
	case ConnUnavailable:
		return "error"
	default:
		if !a.haveSnap {
			return "muted"
		}
		if !a.lastUpdated.IsZero() && a.now().Sub(a.lastUpdated) > 4*time.Second {
			return "warn"
		}
		return "live"
	}
}

func (a *App) healthGlyph() string {
	switch a.connMode {
	case ConnPaused:
		return "‖"
	case ConnUnavailable:
		return "×"
	case ConnReconnecting:
		return "◐"
	default:
		return "●"
	}
}

func (a *App) filterFor(page int) string {
	return strings.ToLower(strings.TrimSpace(a.filters[page]))
}

func containsFold(parts []string, needle string) bool {
	if needle == "" {
		return true
	}
	h := strings.ToLower(strings.Join(parts, " "))
	for _, term := range strings.Fields(needle) {
		if !strings.Contains(h, term) {
			return false
		}
	}
	return true
}

// runForTurn 把模型轮次映射到宿主运行记录：优先同 ID，否则取同智能体的最近运行。
func (a *App) runForTurn(t contract.TurnTrace) (contract.Run, bool) {
	if t.ID != "" {
		for _, r := range a.snap.Runs {
			if r.ID == t.ID {
				return r, true
			}
		}
	}
	for i := len(a.snap.Runs) - 1; i >= 0; i-- {
		if a.snap.Runs[i].Agent == t.Role {
			return a.snap.Runs[i], true
		}
	}
	return contract.Run{}, false
}

func (a *App) selectedRun() (contract.Run, bool) {
	t, ok := a.selectedTurn()
	if !ok {
		return contract.Run{}, false
	}
	return a.runForTurn(t)
}

func (a *App) selectedStep() (contract.Step, bool, contract.Run) {
	r, ok := a.selectedRun()
	if !ok || len(r.Steps) == 0 {
		return contract.Step{}, false, contract.Run{}
	}
	idx := clampInt(a.stepSel, 0, len(r.Steps)-1)
	return r.Steps[idx], true, r
}

func (a *App) filteredModels() []contract.ModelSlot {
	needle := a.filterFor(PageInference)
	out := make([]contract.ModelSlot, 0, len(a.snap.Models))
	for _, m := range a.snap.Models {
		if containsFold([]string{m.Model, m.Slot, m.Kind, m.State, m.Quant}, needle) {
			out = append(out, m)
		}
	}
	return out
}

func (a *App) selectedModel() (contract.ModelSlot, bool) {
	models := a.filteredModels()
	if len(models) == 0 {
		return contract.ModelSlot{}, false
	}
	return models[clampInt(a.modelSel, 0, len(models)-1)], true
}

func (a *App) configGroups() []string {
	seen := map[string]bool{}
	var groups []string
	for _, e := range a.snap.Config {
		if e.Group == "" {
			continue
		}
		if !seen[e.Group] {
			seen[e.Group] = true
			groups = append(groups, e.Group)
		}
	}
	return groups
}

func (a *App) filteredConfigEntries() []contract.ConfigEntry {
	groups := a.configGroups()
	if len(groups) == 0 {
		return nil
	}
	gi := clampInt(a.configGroupSel, 0, len(groups)-1)
	group := groups[gi]
	needle := a.filterFor(PageConfig)
	out := make([]contract.ConfigEntry, 0)
	for _, e := range a.snap.Config {
		if e.Group != group {
			continue
		}
		if containsFold([]string{e.Path, e.Description, e.Source, e.Effect, e.Kind}, needle) {
			out = append(out, e)
		}
	}
	return out
}

func (a *App) selectedConfigEntry() (contract.ConfigEntry, bool) {
	entries := a.filteredConfigEntries()
	if len(entries) == 0 {
		return contract.ConfigEntry{}, false
	}
	return entries[clampInt(a.configSel, 0, len(entries)-1)], true
}

func (a *App) selectedLog() (contract.LogEvent, bool) {
	if len(a.logRes.Items) == 0 {
		return contract.LogEvent{}, false
	}
	return a.logRes.Items[clampInt(a.logSel, 0, len(a.logRes.Items)-1)], true
}

func (a *App) currentLogQuery(limit int, tail bool) contract.LogQuery {
	q := contract.LogQuery{
		Text:      strings.TrimSpace(a.logsText),
		RunID:     a.logScope.RunID,
		StepID:    a.logScope.StepID,
		AgentID:   a.logScope.AgentID,
		ModelID:   a.logScope.ModelID,
		Component: a.logScope.Component,
		Limit:     limit,
		Tail:      tail,
	}
	switch a.logView {
	case 1:
		q.ImportantOnly = true
	case 2:
		q.MinLevel = contract.LevelError
	}
	return q
}

func (a *App) hasLogScope() bool {
	return a.logScope.RunID != "" || a.logScope.StepID != "" || a.logScope.AgentID != "" || a.logScope.ModelID != "" || a.logScope.Component != ""
}

func (a *App) logScopeText() string {
	var parts []string
	if a.logScope.RunID != "" {
		parts = append(parts, "run=#"+a.logScope.RunID)
	}
	if a.logScope.StepID != "" {
		parts = append(parts, "step="+a.logScope.StepID)
	}
	if a.logScope.AgentID != "" {
		parts = append(parts, "agent="+a.logScope.AgentID)
	}
	if a.logScope.ModelID != "" {
		parts = append(parts, "model="+a.logScope.ModelID)
	}
	if a.logScope.Component != "" {
		parts = append(parts, "component="+a.logScope.Component)
	}
	if len(parts) == 0 {
		return "全部日志"
	}
	return strings.Join(parts, " ")
}

func (a *App) exportScopeLabel() string {
	switch {
	case a.logScope.RunID != "":
		s := "run-" + a.logScope.RunID
		if a.logScope.StepID != "" {
			s += "-" + a.logScope.StepID
		}
		return s
	case a.logScope.ModelID != "":
		return "model-" + a.logScope.ModelID
	case a.logScope.AgentID != "":
		return "agent-" + a.logScope.AgentID
	case a.logScope.Component != "":
		return "component-" + a.logScope.Component
	default:
		return "logs"
	}
}

func (a *App) attentionItems() []attentionItem {
	var items []attentionItem
	for _, ag := range a.snap.Agents {
		if ag.Status == "error" {
			msg := ag.Error
			if msg == "" {
				msg = "运行异常"
			}
			items = append(items, attentionItem{Text: "智能体 " + ag.Name + " 异常：" + msg, Tone: "error", Target: "agent:" + ag.Name, Detail: "进入执行页查看该智能体"})
		}
	}
	for _, m := range a.snap.Models {
		if m.State == "error" {
			items = append(items, attentionItem{Text: "模型 " + m.Model + " 状态异常", Tone: "error", Target: "model:" + m.Model, Detail: "进入资源页查看"})
		}
	}
	if a.snap.Metrics.WindowErrors > 0 {
		items = append(items, attentionItem{
			Text: fmt.Sprintf("近 15 分钟错误 %d 条 · 查看日志", a.snap.Metrics.WindowErrors),
			Tone: "error", Target: "logs:errors", Detail: "进入日志页并筛选错误",
		})
	}
	for _, r := range a.snap.Runs {
		if r.Status == "queued" {
			reason := r.QueueReason
			if reason == "" {
				reason = "等待调度"
			}
			items = append(items, attentionItem{Text: fmt.Sprintf("Run #%s 排队：%s", r.ID, reason), Tone: "warn", Target: "run:" + r.ID, Detail: "查看执行记录与步骤"})
		} else if r.Status == "running" {
			for _, st := range r.Steps {
				if st.Status == "running" && st.Retries > 0 {
					items = append(items, attentionItem{Text: fmt.Sprintf("Run #%s 步骤 %d 已重试 %d 次", r.ID, st.Index, st.Retries), Tone: "warn", Target: "run:" + r.ID})
					break
				}
			}
		}
	}
	if a.snap.KV.RAMTotalMiB > 0 && a.snap.KV.RAMUsedMiB > int(float64(a.snap.KV.RAMTotalMiB)*.85) {
		items = append(items, attentionItem{Text: fmt.Sprintf("KV 内存占用偏高：%s / %s", mibStr(a.snap.KV.RAMUsedMiB), mibStr(a.snap.KV.RAMTotalMiB)), Tone: "warn", Target: fmt.Sprintf("page:%d", PageInference)})
	}
	for _, task := range a.snap.Tasks {
		if task.Status == "failed" {
			detail := "进入创作页查看失败原因"
			label := taskTitle(task)
			items = append(items, attentionItem{
				Text: fmt.Sprintf("%s失败：%s", taskKindLabel(task.Kind), label),
				Tone: "error", Target: fmt.Sprintf("page:%d", PageCreative), Detail: detail,
			})
		}
	}
	// stable severity ordering: error before warn, preserve generation order otherwise
	sort.SliceStable(items, func(i, j int) bool {
		return severityOrder(items[i].Tone) < severityOrder(items[j].Tone)
	})
	return items
}

func severityOrder(tone string) int {
	switch tone {
	case "error":
		return 0
	case "warn":
		return 1
	default:
		return 2
	}
}

func (a *App) logViewCounts() (all, important, errors int) {
	all = a.logRes.Total
	important = a.logRes.Counts["important"]
	errors = a.logRes.Counts[contract.LevelError] + a.logRes.Counts[contract.LevelFatal]
	return
}

func (a *App) currentLogViewLabel() string {
	switch a.logView {
	case 1:
		return "关注"
	case 2:
		return "错误"
	default:
		return "全部"
	}
}

func (a *App) currentTimeLabel() string {
	return a.now().Format("15:04:05")
}

// configEntryByPath 返回快照里最新的配置项，用于编辑提交、撤销校验与错误回显。
func (a *App) configEntryByPath(path string) (contract.ConfigEntry, bool) {
	for _, e := range a.snap.Config {
		if e.Path == path {
			return e, true
		}
	}
	return contract.ConfigEntry{}, false
}

func (a *App) selectedOverviewAttention() (attentionItem, bool) {
	items := a.attentionItems()
	if len(items) == 0 {
		return attentionItem{}, false
	}
	return items[clampInt(a.overviewSel, 0, len(items)-1)], true
}

func (a *App) uptimeLabel() string {
	s := a.snap.Health.UptimeSeconds
	if s <= 0 {
		return "—"
	}
	h := s / 3600
	m := (s % 3600) / 60
	return fmt.Sprintf("%dh%02dm", h, m)
}

func (a *App) gpuRatio() float64 {
	if a.snap.Metrics.GPUTotalMiB <= 0 {
		return 0
	}
	return math.Min(1, float64(a.snap.Metrics.GPUUsedMiB)/float64(a.snap.Metrics.GPUTotalMiB))
}

func (a *App) kvRAMRatio() float64 {
	if a.snap.KV.RAMTotalMiB <= 0 {
		return 0
	}
	return math.Min(1, float64(a.snap.KV.RAMUsedMiB)/float64(a.snap.KV.RAMTotalMiB))
}

// pendingRestartCount 统计已保存在盘、但必须重启服务才生效的修改项。
func (a *App) pendingRestartCount() int {
	paths := make(map[string]bool, len(a.configRestart))
	for p := range a.configRestart {
		paths[p] = true
	}
	for _, e := range a.snap.Config {
		if e.Effect == "restart" && e.Modified && e.Default != nil &&
			contract.StringValue(e.Value) != contract.StringValue(e.Default) {
			paths[e.Path] = true
		}
	}
	return len(paths)
}
