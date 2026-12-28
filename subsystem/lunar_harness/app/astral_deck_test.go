package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"LunarSubsystem/AstralDeck/embedded"
	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/devmode"
	"LunarSubsystem/LunarHarness/engine/logbuf"
)

func newTestHostBackend(t *testing.T, readOnly bool) *HostDeckBackend {
	t.Helper()
	be, err := NewHostDeckBackend(AstralDeckOptions{
		ExportDir: t.TempDir(), LogDir: t.TempDir(),
		LogSegmentSize: 1 << 20, LogRetention: 7, LogMaxBytes: 16 << 20,
		ReadOnly: readOnly,
	})
	if err != nil {
		t.Fatalf("NewHostDeckBackend: %v", err)
	}
	t.Cleanup(func() { _ = be.Close() })
	return be
}

func TestNormalizeAstralDeckOptionsDefaultsExportToLogs(t *testing.T) {
	opts := normalizeAstralDeckOptions(AstralDeckOptions{})
	if filepath.Base(opts.ExportDir) != "logs" || !strings.HasSuffix(filepath.ToSlash(opts.ExportDir), "/logs") {
		t.Fatalf("默认导出目录应位于日志目录 local_data/logs，实际 %q", opts.ExportDir)
	}
	if filepath.Base(opts.LogDir) != "logs" || !strings.HasSuffix(filepath.ToSlash(opts.LogDir), "/logs") {
		t.Fatalf("默认日志目录应扁平落在 local_data/logs，实际 %q", opts.LogDir)
	}
	if opts.LogDir != opts.ExportDir {
		t.Fatalf("日志与导出应共用同一扁平目录: log=%q export=%q", opts.LogDir, opts.ExportDir)
	}
	custom := normalizeAstralDeckOptions(AstralDeckOptions{ExportDir: "/tmp/custom", LogDir: "/tmp/logs"})
	if custom.ExportDir != "/tmp/custom" || custom.LogDir != "/tmp/logs" {
		t.Fatalf("显式目录不应被覆盖: %+v", custom)
	}
}

func TestHostDeckContextExportByTurnContainsLogs(t *testing.T) {
	prevLogDir := logbuf.LogDir()
	logbuf.SetLogDir(t.TempDir())
	t.Cleanup(func() { logbuf.SetLogDir(prevLogDir) })
	logbuf.ResetTurns()
	t.Cleanup(logbuf.ResetTurns)
	logbuf.ClearLogs(logbuf.SourceRaw)
	defer logbuf.ClearLogs(logbuf.SourceRaw)
	be := newTestHostBackend(t, false)

	logbuf.StreamBegin("月华人格")
	time.Sleep(10 * time.Millisecond)
	logbuf.PushTaskLog("[INFO] 模型推理阶段 alpha-run")
	time.Sleep(10 * time.Millisecond)
	logbuf.StreamTool("月华人格", "watch", `{"handle":["@V.185"]}`)
	time.Sleep(10 * time.Millisecond)
	logbuf.PushTaskLog("[INFO] 工具执行阶段 beta-run")
	be.syncTelemetryLogs()
	logbuf.StreamEnd("月华人格")

	ctx := context.Background()
	modelLogs, err := be.QueryLogs(ctx, embedded.LogQuery{RunID: "turn-1", StepID: "turn-1-1", AgentID: "月华人格", Limit: -1})
	if err != nil {
		t.Fatalf("QueryLogs: %v", err)
	}
	if !hasLogMessage(modelLogs.Items, "alpha-run") {
		t.Fatalf("按轮次/步骤/智能体导出应包含模型阶段日志，实际 %d 条: %+v", len(modelLogs.Items), modelLogs.Items)
	}
	toolLogs, err := be.QueryLogs(ctx, embedded.LogQuery{RunID: "turn-1", StepID: "turn-1-2", AgentID: "月华人格", Limit: -1})
	if err != nil {
		t.Fatalf("QueryLogs tool step: %v", err)
	}
	if !hasLogMessage(toolLogs.Items, "beta-run") {
		t.Fatalf("工具步骤导出应包含工具阶段日志，实际 %d 条", len(toolLogs.Items))
	}
}

func hasLogMessage(items []embedded.LogEvent, needle string) bool {
	for _, ev := range items {
		if strings.Contains(ev.Message, needle) {
			return true
		}
	}
	return false
}

func TestBuildTurnTracesKeepsFullThinkingOutputAndTools(t *testing.T) {
	long := strings.Repeat("完整思考", 400)
	turn := &logbuf.AgentTurn{
		Role: "月华", Model: "qwen-4", Phase: "等待工具", Active: true,
		StartedAt: time.Now().Add(-2 * time.Second),
		Thinking:  long, Content: "完整输出",
		Calls: []logbuf.ToolCall{
			{Name: "read_file", Args: `{"path":"output/notes.md"}`, Result: "已生效 read_file：ok", State: "done", At: time.Now()},
			{Name: "list_dir", Args: `{"path":"output"}`, State: "running", At: time.Now()},
		},
	}
	traces, meta := buildTurnTraces([]*logbuf.AgentTurn{turn}, logbuf.TurnStoreInfo{HistoryCap: 120, HistoryLen: 1, TextCap: 48 * 1024})
	if !meta.Available || len(traces) != 1 {
		t.Fatalf("unexpected traces/meta: %#v %#v", traces, meta)
	}
	tr := traces[0]
	if tr.Thinking != long || tr.Content != "完整输出" {
		t.Fatalf("thinking/output should not be clipped by host projection: len=%d content=%q", len(tr.Thinking), tr.Content)
	}
	if len(tr.Tools) != 2 || tr.Tools[0].Args != `{"path":"output/notes.md"}` || tr.Tools[0].Result == "" || tr.Tools[0].State != "done" {
		t.Fatalf("structured tool call missing: %#v", tr.Tools)
	}
	if tr.Tools[1].Name != "list_dir" || tr.Tools[1].State != "running" {
		t.Fatalf("running tool state wrong: %#v", tr.Tools[1])
	}
}

func TestHostDeckSnapshotAndLogPipeline(t *testing.T) {
	prevLogDir := logbuf.LogDir()
	logbuf.SetLogDir(t.TempDir())
	t.Cleanup(func() { logbuf.SetLogDir(prevLogDir) })
	logbuf.ClearLogs(logbuf.SourceRaw)
	defer logbuf.ClearLogs(logbuf.SourceRaw)
	be := newTestHostBackend(t, false)
	logbuf.PushTaskLog("[WARN] 星月测试告警 alpha-42")
	be.syncTelemetryLogs()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	snap, err := be.Snapshot(ctx)
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if snap.Schema != "deck/v1" {
		t.Fatalf("schema = %q", snap.Schema)
	}
	if !snap.Capabilities.Observe || !snap.Capabilities.Operate || !snap.Capabilities.Admin {
		t.Fatalf("capabilities = %+v", snap.Capabilities)
	}
	if !snap.Health.Online || !strings.HasPrefix(snap.Health.Endpoint, "http://127.0.0.1:") {
		t.Fatalf("health = %+v", snap.Health)
	}
	if snap.LogStorage == nil || snap.LogStorage.Persistence != "disk" {
		t.Fatalf("log storage = %+v", snap.LogStorage)
	}
	if snap.Seq == 0 || snap.Revision == 0 {
		t.Fatalf("seq=%d rev=%d", snap.Seq, snap.Revision)
	}

	res, err := be.QueryLogs(ctx, embedded.LogQuery{Limit: -1})
	if err != nil {
		t.Fatalf("QueryLogs: %v", err)
	}
	found := false
	for _, ev := range res.Items {
		if strings.Contains(ev.Message, "alpha-42") {
			found = true
			if !ev.Important || ev.Level != embedded.LevelWarn {
				t.Fatalf("log event not marked important WARN: %+v", ev)
			}
		}
	}
	if !found {
		t.Fatalf("console log was not projected into deck logs: %d events", len(res.Items))
	}

	// 导出当前日志并等待后台任务完成。
	job, err := be.StartExport(ctx, embedded.ExportSpec{
		Format: "jsonl", Selection: "filtered", Query: embedded.LogQuery{Limit: -1},
	})
	if err != nil {
		t.Fatalf("StartExport: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	var done embedded.ExportJob
	for time.Now().Before(deadline) {
		jobs, _ := be.ListExports(ctx)
		for _, j := range jobs {
			if j.ID == job.ID {
				done = j
			}
		}
		if done.State == "done" || done.State == "failed" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if done.State != "done" {
		t.Fatalf("export job state = %q err=%q", done.State, done.Error)
	}
	if _, err := os.Stat(done.Path); err != nil {
		t.Fatalf("export path missing: %v", err)
	}
	if _, err := be.Action(ctx, embedded.ActionRequest{Action: "export.cancel", TargetID: "missing"}); err == nil {
		// 不存在任务返回错误属于正常；至少不能 panic。
	}
	if _, err := be.Action(ctx, embedded.ActionRequest{Action: "run.cancel", TargetID: "turn-1"}); err != nil {
		t.Fatalf("run.cancel transport error: %v", err)
	}
}

func TestHostDesktopSecurityUnlockAndLock(t *testing.T) {
	be := newTestHostBackend(t, false)
	ctx := context.Background()
	sec, err := be.DesktopSecurity(ctx)
	if err != nil {
		t.Fatalf("DesktopSecurity: %v", err)
	}
	if !sec.Available || sec.Key == "" {
		t.Fatalf("security status unexpected: %+v", sec)
	}
	t.Cleanup(func() {
		_, _ = be.Action(ctx, embedded.ActionRequest{Action: "desktop.lock"})
	})
	bad, err := be.Action(ctx, embedded.ActionRequest{Action: "desktop.unlock", Params: map[string]any{"key": "wrong-key"}})
	if err != nil {
		t.Fatal(err)
	}
	if bad.OK {
		t.Fatalf("wrong key must be rejected")
	}
	ok, err := be.Action(ctx, embedded.ActionRequest{Action: "desktop.unlock", Params: map[string]any{"key": sec.Key}})
	if err != nil {
		t.Fatal(err)
	}
	if !ok.OK {
		t.Fatalf("unlock failed: %+v", ok)
	}
	if sec, _ = be.DesktopSecurity(ctx); !sec.Unlocked {
		t.Fatalf("expected unlocked")
	}
	lock, err := be.Action(ctx, embedded.ActionRequest{Action: "desktop.lock"})
	if err != nil || !lock.OK {
		t.Fatalf("lock failed: %+v err=%v", lock, err)
	}
	if sec, _ = be.DesktopSecurity(ctx); sec.Unlocked {
		t.Fatalf("expected locked")
	}
}

func TestHostNetworkSnapshotAndProxyValidation(t *testing.T) {
	be := newTestHostBackend(t, false)
	ctx := context.Background()
	snap, err := be.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if snap.Network.Proxy.DefaultBackendPort == 0 || snap.Network.Proxy.DefaultProxyPort == 0 {
		t.Fatalf("proxy defaults missing: %+v", snap.Network.Proxy)
	}
	res, err := be.Action(ctx, embedded.ActionRequest{
		Action: "proxy.start",
		Params: map[string]any{"backend_port": 36789, "proxy_port": 36789, "ip": "127.0.0.1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.OK {
		t.Fatalf("same backend/proxy port must be rejected")
	}
	stop, err := be.Action(ctx, embedded.ActionRequest{Action: "proxy.stop"})
	if err != nil || !stop.OK {
		t.Fatalf("idle proxy.stop = %+v err=%v", stop, err)
	}
}

func TestHostDeckReadOnlyBlocksWrites(t *testing.T) {
	be := newTestHostBackend(t, true)
	ctx := context.Background()
	snap, err := be.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if snap.Capabilities.Operate || snap.Capabilities.Admin {
		t.Fatalf("readOnly capabilities leaking: %+v", snap.Capabilities)
	}
	if _, err := be.Action(ctx, embedded.ActionRequest{Action: "model.load", TargetID: "x"}); err == nil {
		t.Fatalf("read-only model.load should fail")
	}
	if _, err := be.ApplyConfig(ctx, map[string]any{"general.system.developer": true}); err == nil {
		t.Fatalf("read-only config apply should fail")
	}
}

func TestHostConfigPreviewApplyWithBackup(t *testing.T) {
	oldLocal := config.LocalDir
	config.LocalDir = t.TempDir()
	t.Cleanup(func() { config.LocalDir = oldLocal })
	cfgDir := config.ConfigDir()
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "appearance.yaml"), []byte("background: \"preset:old\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	be := newTestHostBackend(t, false)
	ctx := context.Background()

	snap, err := be.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range snap.Config {
		if e.Path == "appearance.background" {
			found = true
			if e.Value != "preset:old" || e.Group != "appearance" {
				t.Fatalf("config entry = %+v", e)
			}
		}
	}
	if !found {
		t.Fatalf("appearance.background missing from %d entries", len(snap.Config))
	}

	preview, err := be.PreviewConfig(ctx, map[string]any{"appearance.background": "preset:new"})
	if err != nil {
		t.Fatal(err)
	}
	if !preview.Valid || len(preview.Changes) != 1 || preview.Changes[0].OldValue != "preset:old" {
		t.Fatalf("preview = %+v", preview)
	}
	if bad, _ := be.PreviewConfig(ctx, map[string]any{"general.not_a_field": 1}); bad.Valid {
		t.Fatalf("invalid config preview should be rejected: %+v", bad)
	}

	res, err := be.ApplyConfig(ctx, map[string]any{"appearance.background": "preset:new"})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Applied {
		t.Fatalf("apply result = %+v", res)
	}
	raw, err := os.ReadFile(filepath.Join(cfgDir, "appearance.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "preset:new") {
		t.Fatalf("appearance.yaml not updated: %s", raw)
	}
	backups, err := filepath.Glob(filepath.Join(cfgDir, "backups", "appearance-*.yaml"))
	if err != nil || len(backups) == 0 {
		t.Fatalf("expected config backup, got %v err=%v", backups, err)
	}
	backupRaw, _ := os.ReadFile(backups[0])
	if !strings.Contains(string(backupRaw), "preset:old") {
		t.Fatalf("backup does not hold original content: %s", backupRaw)
	}
}

func TestBuildRunsAndAgentsFromTurns(t *testing.T) {
	now := time.Now()
	turns := []*logbuf.AgentTurn{
		{Role: "对话者", Model: "qwen-4", Content: "历史回答", Phase: "已结束",
			StartedAt: now.Add(-10 * time.Second), FinishedAt: now.Add(-8 * time.Second)},
		{Role: "对话者", Model: "qwen-4", Thinking: "推理中", Content: "新内容",
			Tools:  []string{"web_search(query: 星月)", "file_read(path: a.go)"},
			Active: true, Phase: "等待工具", StartedAt: now.Add(-2 * time.Second)},
	}
	runs, agents := buildRunsAndAgents(turns, now)
	if len(runs) != 2 {
		t.Fatalf("runs = %d", len(runs))
	}
	if runs[1].Status != "waiting" || len(runs[1].Steps) != 3 || !runs[1].CanCancel {
		t.Fatalf("active run not projected correctly: %+v", runs[1])
	}
	if runs[1].Steps[1].Kind != "tool" || runs[1].Steps[1].Name != "web_search" {
		t.Fatalf("tool step = %+v", runs[1].Steps[1])
	}
	if len(agents) != 1 || agents[0].Status != "waiting" || agents[0].ToolCount != 2 {
		t.Fatalf("agent = %+v", agents)
	}
}

func TestHostPathHelpers(t *testing.T) {
	doc := map[string]any{"system": map[string]any{"developer": false}}
	next, err := hostSetPath(doc, "system.developer", true)
	if err != nil {
		t.Fatal(err)
	}
	v, ok := hostGetPath(next, "system.developer")
	if !ok || v != true {
		t.Fatalf("get = %v ok=%v", v, ok)
	}
	if _, err := hostSetPath("not-map", "a.b", 1); err == nil {
		t.Fatalf("expected error for non-map root")
	}
	if hostValueKind(int64(3)) != "int" || hostValueKind([]any{}) != "list" || !hostSecretKey("api_key") {
		t.Fatalf("kind/secret helpers unexpected")
	}
}

func TestConfigPathNeedsRestart(t *testing.T) {
	for _, p := range []string{"system.auto_https_proxy", "system.allow_lan", "server.basic_port", "deck.proxy_port"} {
		if !configPathNeedsRestart(p) {
			t.Fatalf("%s 应标为重启生效", p)
		}
	}
	for _, p := range []string{"system.developer", "system.loop_similarity", "web_search.max_pages", "agent.disable_thinking", "appearance.background"} {
		if configPathNeedsRestart(p) {
			t.Fatalf("%s 不应标为重启生效", p)
		}
	}
}

// system.developer 是热开关：配置页写入后无需重启即同步运行时门控。
func TestDeveloperConfigHotApply(t *testing.T) {
	oldLocal := config.LocalDir
	oldDeveloper := config.Developer
	config.LocalDir = t.TempDir()
	t.Cleanup(func() {
		config.LocalDir = oldLocal
		ApplyDeveloperMode(false)
		config.Developer = oldDeveloper
	})
	cfgDir := config.ConfigDir()
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "general.yaml"), []byte("system:\n  developer: false\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	be := newTestHostBackend(t, false)
	ctx := context.Background()

	res, err := be.ApplyConfig(ctx, map[string]any{"general.system.developer": true})
	if err != nil || !res.Applied {
		t.Fatalf("apply developer=true: res=%+v err=%v", res, err)
	}
	if !devmode.Enabled() || !config.Developer {
		t.Fatalf("开发者模式应即时开启: devmode=%v config=%v", devmode.Enabled(), config.Developer)
	}

	res, err = be.ApplyConfig(ctx, map[string]any{"general.system.developer": false})
	if err != nil || !res.Applied {
		t.Fatalf("apply developer=false: res=%+v err=%v", res, err)
	}
	if devmode.Enabled() || config.Developer {
		t.Fatalf("开发者模式应即时关闭: devmode=%v config=%v", devmode.Enabled(), config.Developer)
	}
}
