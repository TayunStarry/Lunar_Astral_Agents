package ui

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"

	"LunarSubsystem/AstralDeck/internal/backend"
	"LunarSubsystem/AstralDeck/internal/contract"
)

// flakyBackend lets tests simulate a gateway that goes offline and comes back.
type flakyBackend struct {
	backend.Backend
	failSnap bool
	failLogs bool
}

func (f *flakyBackend) Snapshot(ctx context.Context) (contract.Snapshot, error) {
	if f.failSnap {
		return contract.Snapshot{}, errString("connect: connection refused")
	}
	return f.Backend.Snapshot(ctx)
}

func (f *flakyBackend) QueryLogs(ctx context.Context, q contract.LogQuery) (contract.LogQueryResult, error) {
	if f.failLogs {
		return contract.LogQueryResult{}, errString("connect: connection refused")
	}
	return f.Backend.QueryLogs(ctx, q)
}

type errString string

func (e errString) Error() string { return string(e) }

// rejectingSaveBackend simulates a backend validation refusal on ApplyConfig.
type rejectingSaveBackend struct {
	backend.Backend
}

func (r *rejectingSaveBackend) ApplyConfig(ctx context.Context, changes map[string]any) (contract.ConfigApplyResult, error) {
	return contract.ConfigApplyResult{Applied: false, Message: "配置校验失败：示例拒绝"}, nil
}

func pressRune(app *App, r rune) {
	app.handleKey(tcell.NewEventKey(tcell.KeyRune, r, tcell.ModNone))
}

func pressKey(app *App, k tcell.Key) {
	app.handleKey(tcell.NewEventKey(k, 0, tcell.ModNone))
}

func typeText(app *App, s string) {
	for _, r := range s {
		pressRune(app, r)
	}
}

func findHit(hits []Hit, action, arg string) (Hit, bool) {
	for i := len(hits) - 1; i >= 0; i-- {
		if hits[i].Action == action && (arg == "*" || hits[i].Arg == arg) {
			return hits[i], true
		}
	}
	return Hit{}, false
}

func clickHit(app *App, h Hit, button tcell.ButtonMask) {
	x := h.X + h.W/2
	y := h.Y + h.H/2
	app.handleMouse(tcell.NewEventMouse(x, y, button, tcell.ModNone))
}

func TestNavigationPromptsAndCommands(t *testing.T) {
	app, sim, _, _ := newTestApp(t, 100, 30, NewTheme(false, false))
	for i := 0; i < PageCount; i++ {
		pressRune(app, rune('1'+i))
		if app.page != i {
			t.Fatalf("digit %d should switch to page %d, got %d", i+1, i, app.page)
		}
		_ = renderText(app, sim, 100, 30)
	}
	// Filters on execution turns.
	pressRune(app, '2')
	pressRune(app, '/')
	if app.prompt.Kind != PromptFilter {
		t.Fatalf("expected filter prompt")
	}
	typeText(app, "月华")
	pressKey(app, tcell.KeyEnter)
	allTurns := len(app.snap.Turns)
	turns := app.filteredTurns()
	if len(turns) == 0 || len(turns) >= allTurns {
		t.Fatalf("filter should narrow turns: filtered=%d all=%d", len(turns), allTurns)
	}
	for _, turn := range turns {
		if !strings.Contains(turn.Role, "月华") {
			t.Fatalf("unexpected turn for filter: %+v", turn)
		}
	}
	pressKey(app, tcell.KeyEsc)
	if app.filters[PageExecution] != "" || len(app.filteredTurns()) != allTurns {
		t.Fatalf("Esc should clear filter")
	}
	// Command panel with structured logs command.
	pressRune(app, ':')
	if app.prompt.Kind != PromptCommand {
		t.Fatalf("expected command prompt")
	}
	typeText(app, "logs run=1282 important")
	pressKey(app, tcell.KeyEnter)
	if app.page != PageLogs || app.logScope.RunID != "1282" || app.logView != 1 {
		t.Fatalf("logs command misapplied: page=%d run=%q view=%d", app.page, app.logScope.RunID, app.logView)
	}
	for _, ev := range app.logRes.Items {
		if ev.RunID != "1282" || !ev.Important {
			t.Fatalf("logs command returned out-of-scope event: %+v", ev)
		}
	}
	// Backspace clears scope and filters.
	pressKey(app, tcell.KeyBackspace2)
	if app.hasLogScope() || app.logView != 0 {
		t.Fatalf("Backspace should clear log scope and view")
	}
	// ASCII toggle via command.
	pressRune(app, ':')
	typeText(app, "ascii")
	pressKey(app, tcell.KeyEnter)
	if !app.th.ASCII {
		t.Fatalf("ascii command should enable ASCII glyphs")
	}
	pressRune(app, ':')
	typeText(app, "unicode")
	pressKey(app, tcell.KeyEnter)
	if app.th.ASCII {
		t.Fatalf("unicode command should disable ASCII glyphs")
	}
	// Unknown command should surface an error toast, not crash.
	pressRune(app, ':')
	typeText(app, "nonsense")
	pressKey(app, tcell.KeyEnter)
	if text, tone, ok := app.activeToast(); !ok || tone != "error" || !strings.Contains(text, "未知命令") {
		t.Fatalf("expected unknown-command toast, got %q %q %v", text, tone, ok)
	}
}

func TestLogGroupExpandFullViewAndJump(t *testing.T) {
	app, sim, _, _ := newTestApp(t, 100, 30, NewTheme(false, false))
	pressRune(app, '4')
	if app.page != PageLogs {
		t.Fatal("expected logs page")
	}
	groups := app.logGroups()
	var multi *logGroup
	for i := range groups {
		if groups[i].Count >= 3 {
			multi = &groups[i]
			break
		}
	}
	if multi == nil {
		t.Fatalf("expected a folded repeat group in initial demo logs, groups=%d", len(groups))
	}
	before := len(groups)
	app.logSel = multi.End
	pressKey(app, tcell.KeyEnter)
	if len(app.expandedLogGroups) == 0 {
		t.Fatalf("Enter should expand the repeat group")
	}
	after := len(app.logGroups())
	if after <= before {
		t.Fatalf("expanded groups should increase: before=%d after=%d", before, after)
	}
	// Enter on an expanded single event opens the full view.
	pressKey(app, tcell.KeyEnter)
	if app.overlay.Kind != OverlayFullLog || app.overlay.Log == nil {
		t.Fatalf("expected full log overlay, got kind=%d", app.overlay.Kind)
	}
	text := renderText(app, sim, 100, 30)
	if !strings.Contains(text, "结构化") || !strings.Contains(text, "原始 JSON") {
		t.Fatalf("full log tabs missing:\n%s", text)
	}
	pressRune(app, ']')
	if app.overlay.Tab != 1 {
		t.Fatalf("] should switch to raw JSON")
	}
	text = renderText(app, sim, 100, 30)
	if !strings.Contains(text, `"schema"`) {
		t.Fatalf("raw JSON tab missing schema field:\n%s", text)
	}
	wrapBefore := app.fullWrap
	pressRune(app, 'v')
	if app.fullWrap == wrapBefore {
		t.Fatalf("v should toggle wrap")
	}
	pressKey(app, tcell.KeyEsc)
	if app.overlay.Kind != OverlayNone {
		t.Fatalf("Esc should close full log")
	}
	// Space opens full log directly; N/n jump between errors inside overlay.
	app.handleKey(tcell.NewEventKey(tcell.KeyRune, ' ', tcell.ModNone))
	if app.overlay.Kind != OverlayFullLog {
		t.Fatalf("Space should open full log")
	}
	pressRune(app, 'N')
	pressKey(app, tcell.KeyEsc)
	// n jumps to the next important/error log in the list.
	app.logSel = 0
	app.followLogs = false
	pressRune(app, 'n')
	if ev, ok := app.selectedLog(); !ok || !(ev.Important || ev.Level == contract.LevelError || ev.Level == contract.LevelFatal) {
		t.Fatalf("n should land on an important or error event, got %+v", ev)
	}
	if !strings.Contains(renderText(app, sim, 100, 30), "速览") {
		t.Fatalf("logs page should still render preview")
	}
}

func TestLogExportFlowAndRawConfirmation(t *testing.T) {
	app, sim, _, _ := newTestApp(t, 100, 30, NewTheme(false, false))
	pressRune(app, '4')
	total := app.logRes.Total
	pressRune(app, 'e')
	if app.overlay.Kind != OverlayExportForm || app.overlay.Export == nil {
		t.Fatalf("e should open export form, kind=%d", app.overlay.Kind)
	}
	text := renderText(app, sim, 100, 30)
	if !strings.Contains(text, "导出日志") || !strings.Contains(text, "脱敏") {
		t.Fatalf("export form render missing expected labels:\n%s", text)
	}
	ef := app.overlay.Export
	ef.FormatIdx = 3 // zip diagnostic package
	ef.Field = 4
	pressKey(app, tcell.KeyEnter)
	if app.overlay.Kind != OverlayExports {
		t.Fatalf("starting export should open task list, got kind=%d", app.overlay.Kind)
	}
	var job contract.ExportJob
	deadline := time.Now().Add(5 * time.Second)
	for {
		app.refreshJobs()
		if len(app.exports) > 0 {
			job = app.exports[0]
			if job.State == "done" || job.State == "failed" || job.State == "cancelled" {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("export did not finish in time: %+v", job)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if job.State != "done" {
		t.Fatalf("zip export should succeed, got %+v", job)
	}
	if job.Total != total {
		t.Fatalf("export should cover all filtered matches: got total %d want %d", job.Total, total)
	}
	if _, err := os.Stat(job.Path); err != nil {
		t.Fatalf("export file missing: %v", err)
	}
	if job.SHA256 == "" || job.SizeBytes <= 0 {
		t.Fatalf("export job should report size and sha: %+v", job)
	}
	text = renderText(app, sim, 100, 30)
	if !strings.Contains(text, "完成") || !strings.Contains(text, "SHA-256") {
		t.Fatalf("exports overlay should show completion details:\n%s", text)
	}
	// Raw export requires explicit confirmation and cancelling returns to the form.
	app.closeOverlay()
	pressRune(app, 'e')
	ef = app.overlay.Export
	if ef == nil {
		t.Fatalf("export form missing on reopen")
	}
	ef.RedactIdx = 1
	ef.Field = 4
	pressKey(app, tcell.KeyEnter)
	if app.overlay.Kind != OverlayConfirm || app.overlay.Confirm == nil || app.overlay.Confirm.Action != "export.start.raw" {
		t.Fatalf("raw export should require confirmation, kind=%d", app.overlay.Kind)
	}
	text = renderText(app, sim, 100, 30)
	if !strings.Contains(text, "原始内容") {
		t.Fatalf("raw confirmation should explain risk:\n%s", text)
	}
	pressKey(app, tcell.KeyEsc)
	if app.overlay.Kind != OverlayExportForm || app.overlay.Export == nil || app.overlay.Export.RedactIdx != 1 {
		t.Fatalf("Esc from raw confirmation should return to export form, kind=%d", app.overlay.Kind)
	}
	pressKey(app, tcell.KeyEsc)
	if app.overlay.Kind != OverlayNone {
		t.Fatalf("Esc should close export form")
	}
	// Canonical export format mapping.
	for idx, want := range []string{"jsonl", "log", "md", "zip"} {
		if got := exportFormatValue(idx); got != want {
			t.Errorf("exportFormatValue(%d)=%q want %q", idx, got, want)
		}
	}
}

// selectConfigEntry 把配置页选择定位到指定 path（含切换到它所在的分组与参数焦点）。
func selectConfigEntry(app *App, path string) bool {
	for gi, g := range app.configGroups() {
		for _, e := range app.snap.Config {
			if e.Group != g || e.Path != path {
				continue
			}
			app.configGroupSel = gi
			app.focuses[PageConfig] = 1
			for i, fe := range app.filteredConfigEntries() {
				if fe.Path == path {
					app.configSel = i
					return true
				}
			}
		}
	}
	return false
}

func TestConfigDirectSaveUndoAndValidation(t *testing.T) {
	app, sim, be, _ := newTestApp(t, 100, 30, NewTheme(false, false))
	pressRune(app, '5')
	if app.page != PageConfig {
		t.Fatal("expected config page")
	}
	// 分类栏按 Enter 应先进入参数列表，而不是编辑右侧看不见的选中行。
	if app.focuses[PageConfig] != 0 {
		t.Fatalf("config page should start on category pane, focus=%d", app.focuses[PageConfig])
	}
	pressKey(app, tcell.KeyEnter)
	if app.focuses[PageConfig] != 1 || app.prompt.Kind != PromptNone {
		t.Fatalf("Enter on category should move focus to entries only; focus=%d prompt=%d", app.focuses[PageConfig], app.prompt.Kind)
	}
	if !selectConfigEntry(app, "system.developer") {
		t.Fatalf("system.developer missing from config snapshot")
	}
	// 布尔项：一次 Enter 直接翻转并保存，没有编辑提示、草稿或浮层。
	pressKey(app, tcell.KeyEnter)
	if app.prompt.Kind != PromptNone || app.overlay.Kind != OverlayNone {
		t.Fatalf("bool toggle should save directly, prompt=%d overlay=%d", app.prompt.Kind, app.overlay.Kind)
	}
	checkDemoConfig(t, be, "system.developer", "true")
	if len(app.configUndo) != 1 {
		t.Fatalf("direct save should record one undo entry, got %d", len(app.configUndo))
	}
	if !strings.Contains(app.toast.Text, "已保存 system.developer") || !strings.Contains(app.toast.Text, "已热生效") || !strings.Contains(app.toast.Text, "u 撤销") {
		t.Fatalf("unexpected save toast: %q", app.toast.Text)
	}
	text := renderText(app, sim, 100, 30)
	if strings.Contains(text, "待应用") || strings.Contains(text, "草稿") || strings.Contains(text, "[a] 操作") {
		t.Fatalf("config page should no longer show draft workflow or action menu hints:\n%s", text)
	}
	if !strings.Contains(text, "本次可撤销 1 项") || !strings.Contains(text, "[Enter] 编辑/切换") || !strings.Contains(text, "[u] 撤销") {
		t.Fatalf("config page should advertise direct save and undo:\n%s", text)
	}
	// a 不再打开配置操作分支菜单，只提示直接编辑。
	pressRune(app, 'a')
	if app.overlay.Kind != OverlayNone {
		t.Fatalf("a should not open actions overlay on config page, kind=%d", app.overlay.Kind)
	}
	if !strings.Contains(app.toast.Text, "无需操作菜单") {
		t.Fatalf("a should explain direct-save workflow, toast=%q", app.toast.Text)
	}
	// u 撤销最近一次修改并写回旧值。
	pressRune(app, 'u')
	checkDemoConfig(t, be, "system.developer", "false")
	if len(app.configUndo) != 0 || !strings.Contains(app.toast.Text, "已撤销") {
		t.Fatalf("u should undo latest change; undo=%d toast=%q", len(app.configUndo), app.toast.Text)
	}
	// 整数项：预填当前值，直接输入即替换旧值；非法输入保留在输入框内。
	if !selectConfigEntry(app, "default_reasoning.idle_unload_seconds") {
		t.Fatalf("idle_unload_seconds missing")
	}
	pressKey(app, tcell.KeyEnter)
	if app.prompt.Kind != PromptConfigEdit || app.prompt.ConfigKind != "int" {
		t.Fatalf("int edit should open edit prompt, kind=%d kindName=%q", app.prompt.Kind, app.prompt.ConfigKind)
	}
	if string(app.prompt.Value) != "900" || !app.prompt.ReplaceOnType {
		t.Fatalf("int prompt should prefill current value with replace-on-type, value=%q", string(app.prompt.Value))
	}
	typeText(app, "abc")
	if string(app.prompt.Value) != "abc" {
		t.Fatalf("typing should replace prefill, got %q", string(app.prompt.Value))
	}
	pressKey(app, tcell.KeyEnter)
	if app.prompt.Kind != PromptConfigEdit || app.prompt.Err == "" {
		t.Fatalf("invalid int should keep prompt open with inline error; prompt=%d err=%q", app.prompt.Kind, app.prompt.Err)
	}
	checkDemoConfig(t, be, "default_reasoning.idle_unload_seconds", "900")
	if len(app.configUndo) != 0 {
		t.Fatalf("invalid value must not save or record undo")
	}
	text = renderText(app, sim, 100, 30)
	if !strings.Contains(text, "需要整数") {
		t.Fatalf("inline validation error should render in footer:\n%s", text)
	}
	pressKey(app, tcell.KeyCtrlU)
	typeText(app, "4096")
	pressKey(app, tcell.KeyEnter)
	if app.prompt.Kind != PromptNone {
		t.Fatalf("valid int should close prompt, got %d", app.prompt.Kind)
	}
	checkDemoConfig(t, be, "default_reasoning.idle_unload_seconds", "4096")
	if len(app.configUndo) != 1 || !strings.Contains(app.toast.Text, "900 → 4096") {
		t.Fatalf("int save should record undo and show old -> new; undo=%d toast=%q", len(app.configUndo), app.toast.Text)
	}
	// 超出范围的输入在本地拦截，同样保留输入内容。
	pressKey(app, tcell.KeyEnter)
	pressKey(app, tcell.KeyCtrlU)
	typeText(app, "99999")
	pressKey(app, tcell.KeyEnter)
	if app.prompt.Kind != PromptConfigEdit || !strings.Contains(app.prompt.Err, "不能大于") {
		t.Fatalf("out-of-range int should show range error inline, err=%q", app.prompt.Err)
	}
	pressKey(app, tcell.KeyEsc)
	pressRune(app, 'u')
	checkDemoConfig(t, be, "default_reasoning.idle_unload_seconds", "900")
	// 后端拒绝时：输入框保留用户输入并把错误原因显示在底栏，不写入也不记撤销。
	realBE := app.be
	app.be = &rejectingSaveBackend{Backend: realBE}
	pressKey(app, tcell.KeyEnter)
	pressKey(app, tcell.KeyCtrlU)
	typeText(app, "1200")
	pressKey(app, tcell.KeyEnter)
	if app.prompt.Kind != PromptConfigEdit || !strings.Contains(app.prompt.Err, "配置校验失败") || string(app.prompt.Value) != "1200" {
		t.Fatalf("backend refusal should keep prompt with typed value and error; prompt=%d value=%q err=%q", app.prompt.Kind, string(app.prompt.Value), app.prompt.Err)
	}
	if len(app.configUndo) != 0 {
		t.Fatalf("backend refusal must not record undo")
	}
	pressKey(app, tcell.KeyEsc)
	app.be = realBE
	// 只读能力禁止直接保存。
	app.snap.Capabilities.Admin = false
	pressKey(app, tcell.KeyEnter)
	if app.prompt.Kind != PromptNone || app.overlay.Kind != OverlayNone {
		t.Fatalf("read-only mode must block config edits; prompt=%d overlay=%d", app.prompt.Kind, app.overlay.Kind)
	}
	checkDemoConfig(t, be, "default_reasoning.idle_unload_seconds", "900")
	app.snap.Capabilities.Admin = true
	// 枚举项：←/→ 选择候选，Enter 直接保存。
	if !selectConfigEntry(app, "qwen-image-2.1.sampler") {
		t.Fatalf("sampler entry missing")
	}
	pressKey(app, tcell.KeyEnter)
	if app.prompt.Kind != PromptConfigEdit || app.prompt.ConfigKind != "enum" || string(app.prompt.Value) != "euler" {
		t.Fatalf("enum prompt should start at euler, kind=%q value=%q", app.prompt.ConfigKind, string(app.prompt.Value))
	}
	pressKey(app, tcell.KeyRight)
	if string(app.prompt.Value) != "dpmpp_2m" {
		t.Fatalf("right should cycle enum option, got %q", string(app.prompt.Value))
	}
	pressKey(app, tcell.KeyEnter)
	if app.prompt.Kind != PromptNone {
		t.Fatalf("enum save should close prompt")
	}
	checkDemoConfig(t, be, "qwen-image-2.1.sampler", "dpmpp_2m")
	pressRune(app, 'u')
	checkDemoConfig(t, be, "qwen-image-2.1.sampler", "euler")
	// 密钥项：不回显、直接保存且不可撤销。
	if !selectConfigEntry(app, "integrations.napcat.token") {
		t.Fatalf("token entry missing")
	}
	pressKey(app, tcell.KeyEnter)
	if app.prompt.Kind != PromptConfigEdit || app.prompt.ConfigKind != "secret" || string(app.prompt.Value) != "" {
		t.Fatalf("secret prompt should be empty, kind=%q value=%q", app.prompt.ConfigKind, string(app.prompt.Value))
	}
	text = renderText(app, sim, 100, 30)
	if strings.Contains(text, "demo-secret-token") || strings.Contains(text, "new-token") {
		t.Fatalf("secret value leaked into rendered screen")
	}
	typeText(app, "new-token")
	pressKey(app, tcell.KeyEnter)
	if app.prompt.Kind != PromptNone {
		t.Fatalf("secret save should close prompt")
	}
	checkDemoConfig(t, be, "integrations.napcat.token", "new-token")
	if len(app.configUndo) != 0 || !strings.Contains(app.toast.Text, "不可撤销") {
		t.Fatalf("secret save must not be undoable; undo=%d toast=%q", len(app.configUndo), app.toast.Text)
	}
	text = renderText(app, sim, 100, 30)
	if strings.Contains(text, "new-token") || strings.Contains(text, "demo-secret-token") {
		t.Fatalf("secret value leaked after save:\n%s", text)
	}
	pressRune(app, 'u')
	if !strings.Contains(app.toast.Text, "没有可撤销") {
		t.Fatalf("u with empty undo history should say so, toast=%q", app.toast.Text)
	}
	// 列表项按 JSON 数组解析，非法输入在本地被拦截。
	listEntry := contract.ConfigEntry{Path: "x.list", Kind: "list"}
	if v, err := parseConfigEditValue(listEntry, `["a","b"]`); err != nil || contract.StringValue(v) != `["a","b"]` {
		t.Fatalf("list JSON should parse, v=%v err=%v", v, err)
	}
	if _, err := parseConfigEditValue(listEntry, `"a"`); err == nil {
		t.Fatalf("list prompt must require a JSON array")
	}
	if _, err := parseConfigEditValue(listEntry, `not json`); err == nil {
		t.Fatalf("list prompt must reject malformed JSON")
	}
	// 需重启项：直接保存后在 toast 与页面摘要中都明确提示“重启后生效”，且可撤销。
	if !selectConfigEntry(app, "system.allow_lan") {
		t.Fatalf("system.allow_lan missing")
	}
	pressKey(app, tcell.KeyEnter)
	checkDemoConfig(t, be, "system.allow_lan", "true")
	if !strings.Contains(app.toast.Text, "重启后生效") || !strings.Contains(app.toast.Text, "u 撤销") {
		t.Fatalf("restart-effect save toast should explain restart requirement: %q", app.toast.Text)
	}
	text = renderText(app, sim, 100, 30)
	if !strings.Contains(text, "项需重启后生效") {
		t.Fatalf("config summary should keep restart reminder:\n%s", text)
	}
	pressRune(app, 'u')
	checkDemoConfig(t, be, "system.allow_lan", "false")
	text = renderText(app, sim, 100, 30)
	if strings.Contains(text, "项需重启后生效") {
		t.Fatalf("restart reminder should clear after undo:\n%s", text)
	}
	// 配置页右键同样不弹无意义的操作分支菜单。
	selectConfigEntry(app, "system.developer")
	_ = renderText(app, sim, 100, 30)
	app.handleMouse(tcell.NewEventMouse(50, 15, tcell.Button2, tcell.ModNone))
	if app.overlay.Kind != OverlayNone {
		t.Fatalf("right click on config page should not open actions overlay, kind=%d", app.overlay.Kind)
	}
}

func checkDemoConfig(t *testing.T, be backend.Backend, path, want string) {
	t.Helper()
	snap, err := be.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range snap.Config {
		if e.Path == path {
			if got := contract.StringValue(e.Value); got != want {
				t.Fatalf("%s = %q, want %q", path, got, want)
			}
			return
		}
	}
	t.Fatalf("config entry %s disappeared", path)
}

func TestRunCancelActionConfirmAndReadOnly(t *testing.T) {
	app, sim, be, _ := newTestApp(t, 100, 30, NewTheme(false, false))
	pressRune(app, '2')
	if !app.selectExecutionRun("1282") {
		t.Fatalf("expected an execution turn linked to run 1282, turns=%+v", app.snap.Turns)
	}
	pressRune(app, 'a')
	if app.overlay.Kind != OverlayActions {
		t.Fatalf("a should open actions overlay, kind=%d", app.overlay.Kind)
	}
	idx := -1
	for i, it := range app.overlay.Actions {
		if it.ID == "run.cancel" {
			idx = i
		}
	}
	if idx < 0 {
		t.Fatalf("run.cancel action missing: %+v", app.overlay.Actions)
	}
	app.overlay.ActionSel = idx
	_ = renderText(app, sim, 100, 30)
	pressKey(app, tcell.KeyEnter)
	if app.overlay.Kind != OverlayConfirm || app.overlay.Confirm == nil || app.overlay.Confirm.Action != "run.cancel" {
		t.Fatalf("destructive action should ask for confirmation, kind=%d", app.overlay.Kind)
	}
	app.handleKey(tcell.NewEventKey(tcell.KeyEsc, 0, tcell.ModNone))
	if app.overlay.Kind != OverlayNone {
		t.Fatalf("Esc should cancel confirmation")
	}
	pressRune(app, 'a')
	for i, it := range app.overlay.Actions {
		if it.ID == "run.cancel" {
			app.overlay.ActionSel = i
		}
	}
	pressKey(app, tcell.KeyEnter)
	pressKey(app, tcell.KeyEnter)
	snap, err := be.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var cancelled bool
	for _, r := range snap.Runs {
		if r.ID == "1282" && r.Status == "cancelled" {
			cancelled = true
		}
	}
	if !cancelled {
		t.Fatalf("run 1282 should be cancelled after confirm, runs=%+v", snap.Runs)
	}
	// Read-only hides destructive actions and rejects backend actions.
	app.snap.Capabilities.Operate = false
	app.openActionsForContext()
	for _, it := range app.overlay.Actions {
		if !it.Local {
			t.Fatalf("read-only action menu leaked backend action: %+v", it)
		}
	}
	app.closeOverlay()
}

func TestMouseClicksWheelDoubleClickAndFooter(t *testing.T) {
	app, sim, _, _ := newTestApp(t, 100, 30, NewTheme(false, false))
	_ = renderText(app, sim, 100, 30)
	tab, ok := findHit(app.hits, "tab", "2")
	if !ok {
		t.Fatalf("tab 3 hit not registered")
	}
	clickHit(app, tab, tcell.Button1)
	if app.page != PageInference {
		t.Fatalf("clicking tab should switch to inference, got %d", app.page)
	}
	// Switch to execution by tab hit, then double-click a turn row.
	_ = renderText(app, sim, 100, 30)
	tab, _ = findHit(app.hits, "tab", "1")
	clickHit(app, tab, tcell.Button1)
	if app.page != PageExecution {
		t.Fatalf("tab 2 should open execution page, got %d", app.page)
	}
	_ = renderText(app, sim, 100, 30)
	row, ok := findHit(app.hits, "page.row.execution", "0")
	if !ok {
		t.Fatalf("execution turn row hit missing")
	}
	app.traceSel = 0
	clickHit(app, row, tcell.Button1)
	if app.overlay.Kind != OverlayNone {
		t.Fatalf("single click should only select")
	}
	clickHit(app, row, tcell.Button1)
	if app.overlay.Kind != OverlayDetail {
		t.Fatalf("double click should open turn detail, kind=%d", app.overlay.Kind)
	}
	app.closeOverlay()
	// Wheel moves selection on execution turns.
	app.traceSel = 0
	_ = renderText(app, sim, 100, 30)
	app.handleMouse(tcell.NewEventMouse(50, 15, tcell.WheelDown, tcell.ModNone))
	if app.traceSel != 1 {
		t.Fatalf("wheel down should move turn selection to 1, got %d", app.traceSel)
	}
	// Right click opens the action menu.
	app.page = PageOverview
	_ = renderText(app, sim, 100, 30)
	app.handleMouse(tcell.NewEventMouse(50, 15, tcell.Button2, tcell.ModNone))
	if app.overlay.Kind != OverlayActions {
		t.Fatalf("right click should open actions menu, kind=%d", app.overlay.Kind)
	}
	app.closeOverlay()
	// Footer button click opens export form from logs.
	app.page = PageLogs
	_ = renderText(app, sim, 100, 30)
	footer, ok := findHit(app.hits, "footer", "open.export")
	if !ok {
		t.Fatalf("footer export hint hit missing")
	}
	clickHit(app, footer, tcell.Button1)
	if app.overlay.Kind != OverlayExportForm {
		t.Fatalf("footer export click should open export form, kind=%d", app.overlay.Kind)
	}
	app.closeOverlay()
	// Shift + click is ignored (reserved for native terminal selection).
	app.page = PageOverview
	_ = renderText(app, sim, 100, 30)
	tab, _ = findHit(app.hits, "tab", "4")
	app.handleMouse(tcell.NewEventMouse(tab.X+1, tab.Y, tcell.Button1, tcell.ModShift))
	if app.page != PageOverview {
		t.Fatalf("Shift+click should not trigger UI action")
	}
}

func TestQuitConfirmationWithRunningExport(t *testing.T) {
	app, _, _, _ := newTestApp(t, 100, 30, NewTheme(false, false))
	app.exports = []contract.ExportJob{{ID: "exp-test", State: "running"}}
	app.requestQuit()
	if app.quit || app.overlay.Kind != OverlayConfirm || app.overlay.Confirm == nil || app.overlay.Confirm.Action != "quit" {
		t.Fatalf("quit with running export should require confirmation, kind=%d quit=%v", app.overlay.Kind, app.quit)
	}
	pressKey(app, tcell.KeyEsc)
	if app.quit {
		t.Fatalf("Esc should cancel quit")
	}
	app.requestQuit()
	pressKey(app, tcell.KeyEnter)
	if !app.quit {
		t.Fatalf("Enter should confirm quit")
	}
}

func TestLogsPageFooterExportAndViews(t *testing.T) {
	app, sim, _, _ := newTestApp(t, 80, 24, NewTheme(false, false))
	pressRune(app, '4')
	// Cycle log views with ] and check counts map.
	pressRune(app, ']')
	if app.logView != 1 || app.logRes.Query.ImportantOnly != true {
		t.Fatalf("] should switch logs to important view")
	}
	pressRune(app, ']')
	if app.logView != 2 || app.logRes.Query.MinLevel != contract.LevelError {
		t.Fatalf("] should switch logs to error view; query=%+v", app.logRes.Query)
	}
	for _, ev := range app.logRes.Items {
		if ev.Level != contract.LevelError && ev.Level != contract.LevelFatal {
			t.Fatalf("error view returned non-error event %+v", ev)
		}
	}
	pressRune(app, 'i') // important view
	if app.logView != 1 {
		t.Fatalf("i should switch to important view, got %d", app.logView)
	}
	pressRune(app, 'i') // back to all
	if app.logView != 0 {
		t.Fatalf("i should switch back to all, got %d", app.logView)
	}
	pressRune(app, 't')
	if app.showTimeAbs {
		t.Fatalf("t should toggle to relative time")
	}
	pressRune(app, 't')
	text := renderText(app, sim, 80, 24)
	if !strings.Contains(text, "速览") {
		t.Fatalf("logs page preview missing:\n%s", text)
	}
	// Pause indicator on logs page.
	pressKey(app, tcell.KeyEsc)
	app.clearLogScope()
	app.setLogView(0)
	app.togglePause()
	text = renderText(app, sim, 80, 24)
	if !strings.Contains(text, "全局已暂停") {
		t.Fatalf("logs page should reflect global pause:\n%s", text)
	}
	app.togglePause()
	// Cross-page jump from inference to logs and Esc returns.
	app.page = PageInference
	app.openModelDetail()
	app.closeOverlay()
	pressRune(app, 'l')
	if app.page != PageLogs || app.logScope.ModelID == "" || app.logScope.Origin != PageInference {
		t.Fatalf("l should jump to scoped logs with origin; page=%d scope=%+v", app.page, app.logScope)
	}
	pressKey(app, tcell.KeyEsc)
	if app.page != PageInference || app.hasLogScope() {
		t.Fatalf("Esc should return to origin page and clear scope; page=%d scope=%+v", app.page, app.logScope)
	}
}

func TestHelpOverlaySearchFiltersAndClears(t *testing.T) {
	app, sim, _, _ := newTestApp(t, 100, 30, NewTheme(false, false))
	pressRune(app, '?')
	if app.overlay.Kind != OverlayHelp {
		t.Fatalf("overlay = %v, want help", app.overlay.Kind)
	}
	pressRune(app, '/')
	if !app.overlay.HelpSearching {
		t.Fatal("help search mode did not open")
	}
	typeText(app, "SSE")
	if got := string(app.overlay.HelpQuery); got != "SSE" {
		t.Fatalf("help query = %q", got)
	}
	text := renderText(app, sim, 100, 30)
	if !strings.Contains(text, "帮助搜索") || !strings.Contains(text, "SSE") || !strings.Contains(text, "--gateway") {
		t.Fatalf("filtered help missing search/match:\n%s", text)
	}
	if strings.Contains(text, "全局导航") {
		t.Fatalf("filtered help should hide non-matching sections:\n%s", text)
	}
	pressKey(app, tcell.KeyEnter)
	if app.overlay.HelpSearching || app.overlay.Kind != OverlayHelp {
		t.Fatal("Enter should keep help open and leave typing mode")
	}
	// Esc with an active query clears it first, keeping the full help.
	pressKey(app, tcell.KeyEsc)
	if app.overlay.Kind != OverlayHelp || len(app.overlay.HelpQuery) != 0 {
		t.Fatalf("first Esc should clear query: kind=%v query=%q", app.overlay.Kind, string(app.overlay.HelpQuery))
	}
	text = renderText(app, sim, 100, 30)
	if !strings.Contains(text, "全局导航") {
		t.Fatalf("full help not restored after clearing search:\n%s", text)
	}
	// Esc again closes help.
	pressKey(app, tcell.KeyEsc)
	if app.overlay.Kind != OverlayNone {
		t.Fatalf("second Esc should close help, got %v", app.overlay.Kind)
	}
	// Empty search result has a friendly message.
	app.showHelp()
	pressRune(app, '/')
	typeText(app, "zzzz-no-such-entry")
	text = renderText(app, sim, 100, 30)
	if !strings.Contains(text, "没有匹配的帮助条目") {
		t.Fatalf("empty help search should explain:\n%s", text)
	}
	pressKey(app, tcell.KeyEsc)
	if app.overlay.Kind != OverlayHelp || len(app.overlay.HelpQuery) != 0 {
		t.Fatalf("Esc during empty search should clear query, kind=%v", app.overlay.Kind)
	}
}

func TestFullLogShowsRelatedEventsInSameRunWindow(t *testing.T) {
	app, sim, _, _ := newTestApp(t, 160, 44, NewTheme(false, false))
	idx := -1
	for i, ev := range app.logRes.Items {
		if ev.Code == "STEP_WAIT_TIMEOUT" && ev.RunID == "1282" {
			idx = i
			break
		}
	}
	if idx < 0 {
		t.Fatalf("STEP_WAIT_TIMEOUT for run 1282 not found in default logs: %+v", app.logRes.Items)
	}
	app.page = PageLogs
	app.logSel = idx
	target := app.logRes.Items[idx]
	app.openFullLog()
	if app.overlay.Kind != OverlayFullLog || app.overlay.Log == nil || app.overlay.Log.ID != target.ID {
		t.Fatalf("full log overlay not opened for target")
	}
	if len(app.overlay.Related) == 0 {
		t.Fatalf("expected related events around run 1282, got none")
	}
	for _, rel := range app.overlay.Related {
		if rel.RunID != "1282" || rel.ID == target.ID {
			t.Fatalf("bad related event: %+v", rel)
		}
		if d := rel.Timestamp.Sub(target.Timestamp); d < -30*time.Second || d > 30*time.Second {
			t.Fatalf("related event outside ±30s: %v", d)
		}
	}
	text := renderText(app, sim, 160, 44)
	if !strings.Contains(text, "关联事件") || !strings.Contains(text, "前后 30 秒") {
		t.Fatalf("structured full log missing related section:\n%s", text)
	}
	// Raw JSON tab does not append the related-events section.
	app.overlay.Tab = 1
	rawText := renderText(app, sim, 160, 44)
	if strings.Contains(rawText, "关联事件（同一 Run") {
		t.Fatalf("raw JSON tab must not include structured related section:\n%s", rawText)
	}
	// Logs without a Run do not show a related section.
	plain := contract.LogEvent{ID: "no-run", Seq: 999, Level: contract.LevelInfo, Message: "standalone", Timestamp: time.Now()}
	app.overlay = overlayState{Kind: OverlayFullLog, Log: &plain, Tab: 0}
	plainText := renderText(app, sim, 160, 44)
	if strings.Contains(plainText, "关联事件（同一 Run") {
		t.Fatalf("standalone event should not render related section:\n%s", plainText)
	}
}
