package backend

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"LunarSubsystem/AstralDeck/internal/contract"
)

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{t: time.Date(2026, 12, 19, 17, 42, 10, 0, time.UTC)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func newDemo(t *testing.T, readOnly bool) (*Demo, *fakeClock, string) {
	t.Helper()
	clk := newFakeClock()
	dir := t.TempDir()
	d := NewDemo(DemoOptions{ExportDir: dir, ReadOnly: readOnly, Now: clk.Now})
	t.Cleanup(func() { _ = d.Close() })
	return d, clk, dir
}

func TestDemoSnapshotInitialState(t *testing.T) {
	d, _, _ := newDemo(t, false)
	snap, err := d.Snapshot(context.Background())
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if snap.Schema != contract.SchemaVersion || snap.Revision != 1 || snap.Seq != 16 {
		t.Fatalf("header unexpected: schema=%s rev=%d seq=%d", snap.Schema, snap.Revision, snap.Seq)
	}
	if !snap.Capabilities.Observe || !snap.Capabilities.Operate || !snap.Capabilities.Admin {
		t.Fatalf("full demo must grant all capabilities: %+v", snap.Capabilities)
	}
	if !snap.Health.Online || !snap.Health.Demo || snap.Health.Version == "" {
		t.Fatalf("health unexpected: %+v", snap.Health)
	}
	if len(snap.Models) != 4 || len(snap.Agents) != 6 || len(snap.Config) != 12 || len(snap.Runs) != 4 {
		t.Fatalf("collection sizes: models=%d agents=%d config=%d runs=%d", len(snap.Models), len(snap.Agents), len(snap.Config), len(snap.Runs))
	}
	if snap.Runs[0].ID != "1282" || snap.Runs[0].Status != "running" || snap.Runs[0].CurrentStep != 4 || len(snap.Runs[0].Steps) != 7 {
		t.Fatalf("active run must be first and on step 4/7: %+v", snap.Runs[0])
	}
	stepStates := []string{}
	for _, s := range snap.Runs[0].Steps {
		stepStates = append(stepStates, s.Status)
	}
	if got := strings.Join(stepStates, ","); got != "done,done,done,running,queued,queued,queued" {
		t.Fatalf("active step states = %s", got)
	}
	queuedFound := false
	for _, r := range snap.Runs {
		if r.ID == "1281" && r.Status == "queued" && r.QueueReason != "" {
			queuedFound = true
		}
	}
	if !queuedFound {
		t.Fatalf("queued run #1281 missing queue reason")
	}
	if snap.KV.Entries != 18 || len(snap.KV.Owners) != 4 {
		t.Fatalf("KV initial state wrong: %+v", snap.KV)
	}
	// Snapshot returns copies: mutating must not affect the demo.
	snap.Models[0].Model = "mutated"
	snap.KV.Owners[0].Name = "mutated"
	snap.Runs[0].Steps[0].Status = "mutated"
	snap.Config[0].Value = "mutated"
	snap2, _ := d.Snapshot(context.Background())
	if snap2.Revision != 2 {
		t.Fatalf("revision should increment per snapshot: %d", snap2.Revision)
	}
	if snap2.Models[0].Model != "qwen-4" || snap2.KV.Owners[0].Name != "对话" || snap2.Runs[0].Steps[0].Status != "done" || snap2.Config[0].Value != false {
		t.Fatalf("snapshot copies share state with demo")
	}
}

func TestDemoReadOnlyCapabilities(t *testing.T) {
	d, _, _ := newDemo(t, true)
	snap, err := d.Snapshot(context.Background())
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if !snap.Capabilities.Observe || snap.Capabilities.Operate || snap.Capabilities.Admin {
		t.Fatalf("readonly capabilities wrong: %+v", snap.Capabilities)
	}
	res, err := d.Action(context.Background(), contract.ActionRequest{Action: "run.cancel", TargetID: "1282"})
	if err != nil {
		t.Fatalf("Action err: %v", err)
	}
	if res.OK || !strings.Contains(res.Message, "只读") {
		t.Fatalf("readonly must reject operate actions: %+v", res)
	}
	applied, err := d.ApplyConfig(context.Background(), map[string]any{"system.auto_https_proxy": false})
	if err != nil {
		t.Fatalf("ApplyConfig err: %v", err)
	}
	if applied.Applied || !strings.Contains(applied.Message, "只读") {
		t.Fatalf("readonly must reject config writes: %+v", applied)
	}
	// Preview and queries remain available.
	preview, err := d.PreviewConfig(context.Background(), map[string]any{"system.auto_https_proxy": false})
	if err != nil || !preview.Valid || len(preview.Changes) != 1 {
		t.Fatalf("readonly preview should work: preview=%+v err=%v", preview, err)
	}
	after, _ := d.Snapshot(context.Background())
	if after.Runs[0].Status == "cancelled" {
		t.Fatalf("readonly changed run state")
	}
}

func TestDemoLogsAndQueryFilters(t *testing.T) {
	d, _, _ := newDemo(t, false)
	ctx := context.Background()
	all, err := d.QueryLogs(ctx, contract.LogQuery{})
	if err != nil {
		t.Fatalf("QueryLogs: %v", err)
	}
	if all.Total != 16 || all.Loaded != 16 {
		t.Fatalf("initial logs total=%d loaded=%d want 16", all.Total, all.Loaded)
	}
	if all.Counts[contract.LevelError] != 3 || all.Counts[contract.LevelWarn] != 4 || all.Counts["important"] != 8 {
		t.Fatalf("initial log counts unexpected: %v", all.Counts)
	}
	important, _ := d.QueryLogs(ctx, contract.LogQuery{ImportantOnly: true, Limit: -1})
	if important.Total != 8 {
		t.Fatalf("important total=%d want 8", important.Total)
	}
	for _, ev := range important.Items {
		if !ev.Important {
			t.Fatalf("non-important event leaked into important filter: %+v", ev)
		}
	}
	runLogs, _ := d.QueryLogs(ctx, contract.LogQuery{RunID: "1282", Limit: -1})
	if runLogs.Total == 0 {
		t.Fatalf("expected logs for run 1282")
	}
	for _, ev := range runLogs.Items {
		if ev.RunID != "1282" {
			t.Fatalf("run filter leaked %+v", ev)
		}
	}
	text, _ := d.QueryLogs(ctx, contract.LogQuery{Text: "read_file", Limit: -1})
	if text.Total == 0 {
		t.Fatalf("text search returned nothing")
	}
	tail, _ := d.QueryLogs(ctx, contract.LogQuery{Limit: 3, Tail: true})
	if tail.Loaded != 3 || tail.Total != 16 || tail.Items[2].Seq != 16 {
		t.Fatalf("tail query unexpected: loaded=%d total=%d lastSeq=%d", tail.Loaded, tail.Total, tail.Items[len(tail.Items)-1].Seq)
	}
}

func TestDemoActionRunCancelAndRetry(t *testing.T) {
	d, _, _ := newDemo(t, false)
	ctx := context.Background()
	bad, err := d.Action(ctx, contract.ActionRequest{Action: "shell.exec", TargetID: "x"})
	if err != nil || bad.OK || !strings.Contains(bad.Message, "不支持") {
		t.Fatalf("unsupported action should fail cleanly: res=%+v err=%v", bad, err)
	}
	res, err := d.Action(ctx, contract.ActionRequest{Page: "live", TargetType: "run", TargetID: "1282", Action: "run.cancel"})
	if err != nil || !res.OK {
		t.Fatalf("run.cancel: res=%+v err=%v", res, err)
	}
	snap, _ := d.Snapshot(ctx)
	var cancelled *contract.Run
	for i := range snap.Runs {
		if snap.Runs[i].ID == "1282" {
			cancelled = &snap.Runs[i]
		}
	}
	if cancelled == nil || cancelled.Status != "cancelled" || !cancelled.CanRetry || cancelled.CanCancel {
		t.Fatalf("run 1282 not cancelled properly: %+v", cancelled)
	}
	for _, s := range cancelled.Steps {
		if s.Status == "running" || s.Status == "queued" {
			t.Fatalf("cancelled run still has active step %+v", s)
		}
	}
	again, _ := d.Action(ctx, contract.ActionRequest{Action: "run.cancel", TargetID: "1282"})
	if again.OK {
		t.Fatalf("second cancel must fail")
	}
	logs, _ := d.QueryLogs(ctx, contract.LogQuery{Code: "RUN_CANCELLED", Limit: -1})
	if logs.Total != 1 || !strings.Contains(logs.Items[0].Message, "1282") || logs.Items[0].Kind != "audit" {
		t.Fatalf("cancel audit event missing: %+v", logs.Items)
	}

	retry, err := d.Action(ctx, contract.ActionRequest{Action: "run.retry", TargetID: "1282"})
	if err != nil || !retry.OK || !strings.Contains(retry.Message, "1283") {
		t.Fatalf("run.retry: res=%+v err=%v", retry, err)
	}
	// Retrying a running run is rejected.
	runningRetry, _ := d.Action(ctx, contract.ActionRequest{Action: "run.retry", TargetID: "1281"})
	if runningRetry.OK {
		t.Fatalf("retrying queued run must fail")
	}
	missing, _ := d.Action(ctx, contract.ActionRequest{Action: "run.retry", TargetID: "9999"})
	if missing.OK {
		t.Fatalf("retrying missing run must fail")
	}
	snap, _ = d.Snapshot(ctx)
	foundRetry := false
	for _, r := range snap.Runs {
		if r.ID == "1283" {
			foundRetry = r.Status == "queued" && r.Agent == cancelled.Agent && r.Kind == cancelled.Kind
		}
	}
	if !foundRetry {
		t.Fatalf("retry run 1283 not created with copied metadata")
	}
}

func TestDemoModelAndKVManagement(t *testing.T) {
	d, _, _ := newDemo(t, false)
	ctx := context.Background()
	res, err := d.Action(ctx, contract.ActionRequest{Action: "model.load", TargetID: "qwen-image-2.1"})
	if err != nil || !res.OK {
		t.Fatalf("model.load: %+v %v", res, err)
	}
	model := func(id string) contract.ModelSlot {
		snap, _ := d.Snapshot(ctx)
		for _, m := range snap.Models {
			if m.Model == id {
				return m
			}
		}
		return contract.ModelSlot{}
	}
	if m := model("qwen-image-2.1"); m.State != "loaded" || m.VRAMMiB != 8192 {
		t.Fatalf("image model not loaded: %+v", m)
	}
	// Loading an already-loaded model is idempotent.
	if res, _ := d.Action(ctx, contract.ActionRequest{Action: "model.load", TargetID: "qwen-image-2.1"}); !res.OK {
		t.Fatalf("idempotent load should succeed: %+v", res)
	}
	if res, _ := d.Action(ctx, contract.ActionRequest{Action: "model.unload", TargetID: "qwen-image-2.1"}); !res.OK {
		t.Fatalf("model.unload: %+v", res)
	}
	if m := model("qwen-image-2.1"); m.State != "idle" || m.VRAMMiB != 0 {
		t.Fatalf("image model not unloaded: %+v", m)
	}
	if res, _ := d.Action(ctx, contract.ActionRequest{Action: "model.unload", TargetID: "qwen-image-2.1"}); !res.OK {
		t.Fatalf("unload idle model should be idempotent: %+v", res)
	}
	if res, _ := d.Action(ctx, contract.ActionRequest{Action: "model.load", TargetID: "nope"}); res.OK {
		t.Fatalf("loading unknown model must fail")
	}
	if res, _ := d.Action(ctx, contract.ActionRequest{Action: "kv.release", TargetType: "kv", TargetID: "all"}); !res.OK {
		t.Fatalf("kv.release: %+v", res)
	}
	snap, _ := d.Snapshot(ctx)
	if snap.KV.Entries != 0 || snap.KV.RAMUsedMiB != 0 || snap.KV.SSDUsedMiB != 0 || len(snap.KV.Owners) != 0 {
		t.Fatalf("KV not released: %+v", snap.KV)
	}
	for _, m := range snap.Models {
		if m.Model == "qwen-4" && m.ContextUsed != 0 {
			t.Fatalf("qwen-4 context should reset after KV release: %+v", m)
		}
	}
	logs, _ := d.QueryLogs(ctx, contract.LogQuery{Code: "KV_RELEASED", Limit: -1})
	if logs.Total != 1 || !strings.Contains(logs.Items[0].Message, "18") {
		t.Fatalf("KV release audit log wrong: %+v", logs.Items)
	}
}

func TestDemoConfigPreviewApplyAndValidation(t *testing.T) {
	d, _, _ := newDemo(t, false)
	ctx := context.Background()
	cfgValue := func(path string) contract.ConfigEntry {
		snap, _ := d.Snapshot(ctx)
		for _, e := range snap.Config {
			if e.Path == path {
				return e
			}
		}
		return contract.ConfigEntry{}
	}

	bad := map[string]any{
		"default_reasoning.idle_unload_seconds": 99999,
		"system.developer":                      "yes",
		"nope.unknown":                          true,
		"qwen-image-2.1.sampler":                "dpm_fast",
	}
	prev, err := d.PreviewConfig(ctx, bad)
	if err != nil {
		t.Fatalf("PreviewConfig: %v", err)
	}
	if prev.Valid || len(prev.Errors) != 4 || len(prev.Changes) != 0 {
		t.Fatalf("invalid preview wrong: %+v", prev)
	}
	failed, _ := d.ApplyConfig(ctx, bad)
	if failed.Applied || failed.Message == "" {
		t.Fatalf("invalid apply should be rejected: %+v", failed)
	}
	if cfgValue("system.developer").Value != false {
		t.Fatalf("invalid apply must not write")
	}

	// Secret masked placeholder and same value produce no changes.
	noop, _ := d.PreviewConfig(ctx, map[string]any{
		"integrations.napcat.token":             "••••",
		"default_reasoning.idle_unload_seconds": 900,
	})
	if !noop.Valid || len(noop.Changes) != 0 || noop.NeedsRestart {
		t.Fatalf("masked/same values must be no-op: %+v", noop)
	}

	drafts := map[string]any{
		"default_reasoning.idle_unload_seconds": float64(2048),
		"system.allow_lan":                      true,
		"integrations.napcat.token":             "new-napcat-secret",
	}
	prev, err = d.PreviewConfig(ctx, drafts)
	if err != nil {
		t.Fatalf("PreviewConfig valid: %v", err)
	}
	if !prev.Valid || len(prev.Changes) != 3 || !prev.NeedsRestart || len(prev.Warnings) == 0 {
		t.Fatalf("valid preview wrong: %+v", prev)
	}
	changes := map[string]contract.ConfigChange{}
	for _, ch := range prev.Changes {
		changes[ch.Path] = ch
	}
	if changes["default_reasoning.idle_unload_seconds"].NewValue != int64(2048) || changes["system.allow_lan"].NewValue != true {
		t.Fatalf("normalized values wrong: %+v", changes)
	}
	if cfgValue("system.developer").Effect != "hot" {
		t.Fatalf("system.developer 应为热项（无需重启）: %+v", cfgValue("system.developer"))
	}
	if strings.Contains(changes["integrations.napcat.token"].OldText, "secret") || strings.Contains(changes["integrations.napcat.token"].NewText, "secret") {
		t.Fatalf("secret change text must not leak values: %+v", changes["integrations.napcat.token"])
	}
	beforeLogs := len(d.store.QueryAll(contract.LogQuery{}))
	result, err := d.ApplyConfig(ctx, drafts)
	if err != nil || !result.Applied || !result.NeedsRestart || !strings.Contains(result.Message, "重启") {
		t.Fatalf("ApplyConfig: result=%+v err=%v", result, err)
	}
	e := cfgValue("default_reasoning.idle_unload_seconds")
	if e.Value != int64(2048) || e.Source != "本地修改" || !e.Modified {
		t.Fatalf("applied config entry wrong: %+v", e)
	}
	if cfgValue("system.allow_lan").Value != true || cfgValue("integrations.napcat.token").Value != "new-napcat-secret" {
		t.Fatalf("all drafts should be applied")
	}
	audit, _ := d.QueryLogs(ctx, contract.LogQuery{Code: "CONFIG_APPLIED", Limit: -1})
	if len(d.store.QueryAll(contract.LogQuery{})) != beforeLogs+1 || audit.Total != 2 {
		t.Fatalf("apply must append audit log: before=%d after=%d audit=%d", beforeLogs, len(d.store.QueryAll(contract.LogQuery{})), audit.Total)
	}
	// Re-applying identical drafts is a no-op.
	repeat, _ := d.ApplyConfig(ctx, map[string]any{"system.allow_lan": true})
	if repeat.Applied || !strings.Contains(repeat.Message, "没有待应用") {
		t.Fatalf("repeat apply should be no-op: %+v", repeat)
	}
}

func TestDemoConfigAtomicWriteBackupAndAuditFailure(t *testing.T) {
	d, clk, _ := newDemo(t, false)
	ctx := context.Background()
	dir := filepath.Join(d.stateDir, "config")
	effective := filepath.Join(dir, "effective.json")

	res, err := d.ApplyConfig(ctx, map[string]any{"default_reasoning.idle_unload_seconds": float64(2048)})
	if err != nil || !res.Applied {
		t.Fatalf("first apply: res=%+v err=%v", res, err)
	}
	raw, err := os.ReadFile(effective)
	if err != nil {
		t.Fatalf("effective config not written: %v", err)
	}
	if !strings.Contains(string(raw), `"astral-demo-config/v1"`) || !strings.Contains(string(raw), "2048") || !strings.Contains(string(raw), "本地修改") {
		t.Fatalf("effective config file missing expected content: %s", raw)
	}
	if _, err := os.Stat(effective + ".part"); !os.IsNotExist(err) {
		t.Fatalf("config .part file left behind")
	}
	backups, _ := filepath.Glob(filepath.Join(dir, "backups", "*.json"))
	if len(backups) != 0 {
		t.Fatalf("first write must not create a backup of a non-existent file: %v", backups)
	}

	clk.Advance(time.Second)
	res, err = d.ApplyConfig(ctx, map[string]any{"default_reasoning.idle_unload_seconds": 4096})
	if err != nil || !res.Applied {
		t.Fatalf("second apply: res=%+v err=%v", res, err)
	}
	backups, _ = filepath.Glob(filepath.Join(dir, "backups", "*.json"))
	if len(backups) != 1 {
		t.Fatalf("second write should keep one backup, got %v", backups)
	}
	prev, _ := os.ReadFile(backups[0])
	var prevFile demoConfigFile
	if err := json.Unmarshal(prev, &prevFile); err != nil {
		t.Fatalf("parse backup: %v", err)
	}
	if got := configFileValue(t, prevFile, "default_reasoning.idle_unload_seconds"); got != "2048" {
		t.Fatalf("backup value=%s want 2048", got)
	}
	cur, _ := os.ReadFile(effective)
	var curFile demoConfigFile
	if err := json.Unmarshal(cur, &curFile); err != nil {
		t.Fatalf("parse effective: %v", err)
	}
	if got := configFileValue(t, curFile, "default_reasoning.idle_unload_seconds"); got != "4096" {
		t.Fatalf("effective value=%s want 4096", got)
	}
	for _, e := range d.config {
		if e.Path == "default_reasoning.idle_unload_seconds" && contract.StringValue(e.Value) != "4096" {
			t.Fatalf("in-memory config not updated after read-back: %+v", e)
		}
	}

	// Failure before write: stateDir points at a file, so apply must fail without
	// touching in-memory config or appending an audit event.
	blocker := filepath.Join(t.TempDir(), "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	beforeLogs := len(d.store.QueryAll(contract.LogQuery{}))
	d.stateDir = blocker
	failed, err := d.ApplyConfig(ctx, map[string]any{"default_reasoning.idle_unload_seconds": 8192})
	if err != nil {
		t.Fatalf("ApplyConfig should report write failure as a result, not an error: %v", err)
	}
	if failed.Applied || !strings.Contains(failed.Message, "写入失败") || failed.Preview.Valid == false {
		t.Fatalf("write failure should be explicit and preserve preview: %+v", failed)
	}
	if len(d.store.QueryAll(contract.LogQuery{})) != beforeLogs {
		t.Fatalf("failed write must not append audit logs")
	}
	snap, _ := d.Snapshot(ctx)
	for _, e := range snap.Config {
		if e.Path == "default_reasoning.idle_unload_seconds" && contract.StringValue(e.Value) != "4096" {
			t.Fatalf("failed write mutated in-memory config: %+v", e)
		}
	}
}

func configFileValue(t *testing.T, f demoConfigFile, path string) string {
	t.Helper()
	for _, e := range f.Entries {
		if e.Path == path {
			return contract.StringValue(e.Value)
		}
	}
	t.Fatalf("config file missing %s", path)
	return ""
}

func TestDemoTimeAdvanceAndLogsGrow(t *testing.T) {
	d, clk, _ := newDemo(t, false)
	ctx := context.Background()
	first, _ := d.Snapshot(ctx)
	if first.Seq != 16 {
		t.Fatalf("initial seq=%d", first.Seq)
	}
	sawProgress := false
	for i := 0; i < 80; i++ {
		clk.Advance(600 * time.Millisecond)
		snap, err := d.Snapshot(ctx)
		if err != nil {
			t.Fatalf("Snapshot after advance: %v", err)
		}
		if snap.Seq > first.Seq {
			sawProgress = true
		}
		for _, r := range snap.Runs {
			if r.ID == "1282" && (r.CurrentStep > 4 || r.Status != "running") {
				sawProgress = true
			}
		}
		if sawProgress && snap.Seq > first.Seq+5 {
			break
		}
	}
	if !sawProgress {
		t.Fatalf("demo did not advance after simulated time")
	}
	snap, _ := d.Snapshot(ctx)
	if snap.Metrics.TokensPerSec <= 0 || snap.Metrics.GPUUsedMiB <= 0 {
		t.Fatalf("metrics degraded after advance: %+v", snap.Metrics)
	}
	for _, r := range snap.Runs {
		if r.ID == "1282" && r.Status == "running" {
			started := false
			for _, s := range r.Steps {
				if s.Status == "running" {
					started = true
				}
			}
			if !started {
				t.Fatalf("running run has no running step: %+v", r)
			}
		}
	}
	if got, _ := d.LatestSeq(ctx); got == 16 {
		t.Fatalf("expected newest seq after time advance, still %d", got)
	}
}

func TestDemoExportsLifecycle(t *testing.T) {
	d, _, dir := newDemo(t, false)
	ctx := context.Background()
	if list, err := d.ListExports(ctx); err != nil || len(list) != 0 {
		t.Fatalf("initial exports: list=%v err=%v", list, err)
	}
	if err := d.CancelExport(ctx, "missing"); err == nil {
		t.Fatalf("cancelling missing export must error")
	}
	job, err := d.StartExport(ctx, contract.ExportSpec{Query: contract.LogQuery{RunID: "1282"}, Format: "zip", IncludePayload: true, Redaction: "redact", ScopeLabel: "run-1282"})
	if err != nil {
		t.Fatalf("StartExport: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	var done contract.ExportJob
	for {
		list, err := d.ListExports(ctx)
		if err != nil {
			t.Fatalf("ListExports: %v", err)
		}
		for _, j := range list {
			if j.ID == job.ID {
				done = j
			}
		}
		if done.State == "done" || done.State == "failed" || done.State == "cancelled" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("export did not finish: %+v", done)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if done.State != "done" || done.Total == 0 || done.Processed != done.Total || done.Path == "" || done.SHA256 == "" {
		t.Fatalf("export job incomplete: %+v", done)
	}
	if _, err := os.Stat(done.Path); err != nil {
		t.Fatalf("export file missing: %v", err)
	}
	if !strings.HasPrefix(done.Path, dir) {
		t.Fatalf("export path %q not under configured dir %q", done.Path, dir)
	}
	// Cancelling through the action endpoint wraps export cancellation.
	res, err := d.Action(ctx, contract.ActionRequest{Action: "export.cancel", TargetID: "no-such-job"})
	if err != nil || res.OK {
		t.Fatalf("export.cancel unknown should fail cleanly: %+v %v", res, err)
	}
	res, err = d.Action(ctx, contract.ActionRequest{Action: "export.cancel", Params: map[string]any{"job_id": job.ID}})
	if err != nil || !res.OK {
		t.Fatalf("export.cancel known job: %+v %v", res, err)
	}
	if _, err := d.StartExport(ctx, contract.ExportSpec{Format: "pdf"}); err == nil {
		t.Fatalf("unsupported export format must error")
	}
}

func TestDemoCloseAndHelpers(t *testing.T) {
	d, _, _ := newDemo(t, false)
	ctx := context.Background()
	if err := d.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := d.Close(); err != nil {
		t.Fatalf("second Close should be idempotent: %v", err)
	}
	if _, err := d.Snapshot(ctx); err == nil {
		t.Fatalf("Snapshot after Close must error")
	}
	t.Setenv("ASTRAL_EXPORT_DIR", "")
	if dir := DefaultExportDir(); !strings.Contains(dir, "exports") {
		t.Fatalf("DefaultExportDir unexpected: %q", dir)
	}
	t.Setenv("ASTRAL_EXPORT_DIR", "/tmp/custom-exports")
	if dir := DefaultExportDir(); dir != "/tmp/custom-exports" {
		t.Fatalf("ASTRAL_EXPORT_DIR override ignored: %q", dir)
	}
}

func TestDemoPersistentLogDirReplaysAcrossRestart(t *testing.T) {
	root := t.TempDir()
	logDir := filepath.Join(root, "logs")
	clk := newFakeClock()
	opts := DemoOptions{
		ExportDir: filepath.Join(root, "exports"), Now: clk.Now, LogDir: logDir,
		LogSegmentBytes: 1 << 20, LogRetentionDays: 30, LogMaxBytes: 1 << 20,
	}
	d := NewDemo(opts)
	snap, err := d.Snapshot(context.Background())
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if snap.LogStorage == nil || snap.LogStorage.Persistence != "disk" || snap.LogStorage.Dir != logDir {
		t.Fatalf("LogStorage = %+v", snap.LogStorage)
	}
	if !strings.Contains(snap.Health.Note, "日志落盘") {
		t.Fatalf("health note missing persistence info: %q", snap.Health.Note)
	}
	res, err := d.Action(context.Background(), contract.ActionRequest{Page: "live", TargetType: "run", TargetID: "1282", Action: "run.cancel"})
	if err != nil || !res.OK {
		t.Fatalf("cancel: %+v err=%v", res, err)
	}
	if err := d.Close(); err != nil {
		t.Fatalf("close first demo: %v", err)
	}

	d2 := NewDemo(opts)
	defer d2.Close()
	logs, err := d2.QueryLogs(context.Background(), contract.LogQuery{Limit: -1})
	if err != nil {
		t.Fatalf("QueryLogs: %v", err)
	}
	if logs.Total != 17 {
		t.Fatalf("restarted demo log total = %d, want 17 (16 seed + 1 audit, no reseed)", logs.Total)
	}
	if logs.Items[0].Seq != 1 || logs.Items[len(logs.Items)-1].Seq != 17 {
		t.Fatalf("seq range after restart = %d..%d", logs.Items[0].Seq, logs.Items[len(logs.Items)-1].Seq)
	}
	cancelled := 0
	seeded := 0
	for _, ev := range logs.Items {
		if ev.Code == "RUN_CANCELLED" {
			cancelled++
		}
		if ev.Code == "MODEL_LOAD_DONE" {
			seeded++
		}
	}
	if cancelled != 1 || seeded != 1 {
		t.Fatalf("replayed logs duplicated or lost: cancelled=%d seeded=%d", cancelled, seeded)
	}
	next, err := d2.Action(context.Background(), contract.ActionRequest{Page: "live", TargetType: "run", TargetID: "1281", Action: "run.cancel"})
	if err != nil || !next.OK {
		t.Fatalf("post-restart action: %+v err=%v", next, err)
	}
	logs2, _ := d2.QueryLogs(context.Background(), contract.LogQuery{Code: "RUN_CANCELLED", Limit: -1})
	if logs2.Total != 2 || logs2.Items[1].Seq != 18 {
		t.Fatalf("post-restart seq should continue at 18: %+v", logs2)
	}
}

func TestDemoLogPersistenceInitFailureFallsBackToMemory(t *testing.T) {
	root := t.TempDir()
	notDir := filepath.Join(root, "not-a-dir")
	if err := os.WriteFile(notDir, []byte("x"), 0o644); err != nil {
		t.Fatalf("fixture: %v", err)
	}
	d := NewDemo(DemoOptions{ExportDir: filepath.Join(root, "exports"), LogDir: notDir})
	defer d.Close()
	snap, err := d.Snapshot(context.Background())
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if snap.LogStorage == nil || snap.LogStorage.Persistence != "memory" {
		t.Fatalf("fallback LogStorage = %+v", snap.LogStorage)
	}
	logs, _ := d.QueryLogs(context.Background(), contract.LogQuery{Code: "LOG_PERSIST_FAILED", Limit: -1})
	if logs.Total != 1 || !logs.Items[0].Important || logs.Items[0].Level != contract.LevelError {
		t.Fatalf("expected LOG_PERSIST_FAILED error event, got %+v", logs)
	}
}
