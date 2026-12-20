package hostdeck

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"LunarSubsystem/AstralDeck/internal/contract"
)

type fakeRuntime struct {
	mu          sync.Mutex
	fail        bool
	gpuLoaded   bool
	gpuModel    string
	kvEntries   []kvEntry
	lastLoad    string
	lastUnload  string
	lastKVAll   bool
	loadCalls   int
	unloadCalls int
}

func newFakeRuntime() *fakeRuntime {
	return &fakeRuntime{
		gpuLoaded: true,
		gpuModel:  "qwen-4",
		kvEntries: []kvEntry{
			{ID: "cache-1", CoveredTokens: 1024, Messages: 4, Hits: 2, UpdatedAt: "2026-12-19T10:00:00+08:00"},
			{ID: "cache-2", CoveredTokens: 2048, Messages: 8, Hits: 5, UpdatedAt: "2026-12-19T10:01:00+08:00"},
		},
	}
}

func (f *fakeRuntime) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/agent/status", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.fail {
			http.Error(w, `{"error":{"message":"engine offline"}}`, http.StatusInternalServerError)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"enabled":       true,
			"image_enabled": true,
			"backend": map[string]any{
				"selected": "cuda", "gpu": true,
				"cuda": map[string]any{"available": true, "count": 1, "devices": []map[string]any{
					{"name": "CUDA0", "memory_free_mib": 3000, "memory_total_mib": 8000},
				}},
			},
			"slots": f.slotsLocked(),
		})
	})
	mux.HandleFunc("/agent/models", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"object": "list",
			"data": []map[string]any{
				{"id": "qwen-4", "kind": "llm", "slot": "gpu_generate", "backend": "cuda", "model": "D:/models/Qwen4-Q4.gguf"},
				{"id": "tool-router", "kind": "tool", "slot": "cpu_tool", "backend": "cpu", "model": "D:/models/router.gguf"},
				{"id": "qwen-tts-3", "kind": "tts", "slot": "tts", "backend": "cuda", "model": "D:/models/tts3"},
			},
			"slots": f.slotsLocked(),
		})
	})
	mux.HandleFunc("/agent/kv/caches", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.Method == http.MethodPost {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if all, _ := body["all"].(bool); all {
				f.lastKVAll = true
				f.kvEntries = nil
				_ = json.NewEncoder(w).Encode(map[string]any{"released": "all"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"released": false})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"max_entries": 64, "ttl_seconds": 600, "entries": f.kvEntries})
	})
	mux.HandleFunc("/agent/models/load", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		var body struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.loadCalls++
		f.lastLoad = body.Model
		if body.Model == "busy" {
			http.Error(w, `{"error":"slot busy"}`, http.StatusConflict)
			return
		}
		f.gpuLoaded = true
		f.gpuModel = body.Model
		_ = json.NewEncoder(w).Encode(map[string]any{"model": body.Model, "loaded": true})
	})
	mux.HandleFunc("/agent/models/unload", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		var body struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.unloadCalls++
		f.lastUnload = body.Model
		if body.Model != f.gpuModel {
			_ = json.NewEncoder(w).Encode(map[string]any{"model": body.Model, "unloaded": false})
			return
		}
		f.gpuLoaded = false
		f.gpuModel = ""
		_ = json.NewEncoder(w).Encode(map[string]any{"model": body.Model, "unloaded": true})
	})
	return mux
}

func (f *fakeRuntime) slotsLocked() []map[string]any {
	model := f.gpuModel
	if !f.gpuLoaded {
		model = ""
	}
	return []map[string]any{
		{"slot": "gpu_generate", "model": model, "loaded": f.gpuLoaded, "loaded_at": "2026-12-19T09:00:00+08:00", "last_used": "2026-12-19T09:30:00+08:00"},
		{"slot": "cpu_tool", "model": "", "loaded": false},
		{"slot": "tts", "model": "", "loaded": false},
		{"slot": "cpu_align", "model": "", "loaded": false},
	}
}

func newTestAdapter(t *testing.T, f *fakeRuntime, readonly bool) (*Adapter, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(f.handler())
	adapter := New(Options{BaseURL: srv.URL + "/", ExportDir: t.TempDir(), ReadOnly: readonly, Client: srv.Client()})
	t.Cleanup(func() {
		_ = adapter.Close()
		srv.Close()
	})
	return adapter, srv
}

func TestAdapterSnapshotMapsRealRuntime(t *testing.T) {
	f := newFakeRuntime()
	a, _ := newTestAdapter(t, f, false)
	snap, err := a.Snapshot(context.Background())
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if snap.Schema != contract.SchemaVersion {
		t.Fatalf("schema = %q", snap.Schema)
	}
	if !snap.Capabilities.Observe || !snap.Capabilities.Operate || snap.Capabilities.Admin {
		t.Fatalf("capabilities = %+v", snap.Capabilities)
	}
	if !snap.Health.Online || snap.Health.Version != "selenode-runtime" || snap.Health.Endpoint == "" {
		t.Fatalf("health = %+v", snap.Health)
	}
	if !strings.Contains(snap.Health.Note, "真实宿主上游") {
		t.Fatalf("health note = %q", snap.Health.Note)
	}
	if snap.Metrics.GPUTotalMiB != 8000 || snap.Metrics.GPUUsedMiB != 5000 {
		t.Fatalf("metrics = %+v", snap.Metrics)
	}
	if len(snap.Models) != 4 {
		t.Fatalf("models len = %d: %+v", len(snap.Models), snap.Models)
	}
	var gpu contract.ModelSlot
	for _, m := range snap.Models {
		if m.Slot == "gpu_generate" {
			gpu = m
		}
	}
	if gpu.State != "loaded" || gpu.Model != "qwen-4" || gpu.Kind != "llm" || gpu.File != "D:/models/Qwen4-Q4.gguf" || gpu.Sampling != "后端 cuda" {
		t.Fatalf("gpu slot = %+v", gpu)
	}
	if gpu.LastUsed.IsZero() {
		t.Fatalf("gpu last used not parsed: %+v", gpu)
	}
	if snap.KV.Entries != 2 || len(snap.KV.Owners) != 1 || snap.KV.Owners[0].Count != 2 {
		t.Fatalf("kv = %+v", snap.KV)
	}
	if len(snap.Runs) != 0 || len(snap.Agents) != 0 || len(snap.Config) != 0 {
		t.Fatalf("unsupported surfaces must stay empty: runs=%d agents=%d config=%d", len(snap.Runs), len(snap.Agents), len(snap.Config))
	}
	logs, err := a.QueryLogs(context.Background(), contract.LogQuery{Limit: -1})
	if err != nil || logs.Total != 1 || logs.Items[0].Code != "HOST_ADAPTER_READY" {
		t.Fatalf("initial logs = %+v err=%v", logs, err)
	}
	if snap.Seq != a.store.LatestSeq() {
		t.Fatalf("snap seq = %d latest = %d", snap.Seq, a.store.LatestSeq())
	}
	if snap.Revision != 1 {
		t.Fatalf("revision = %d", snap.Revision)
	}
	snap2, err := a.Snapshot(context.Background())
	if err != nil || snap2.Revision != 2 {
		t.Fatalf("second snapshot rev = %d err=%v", snap2.Revision, err)
	}
}

func TestAdapterOutageAndRecoveryAreLoggedOncePerTransition(t *testing.T) {
	f := newFakeRuntime()
	a, _ := newTestAdapter(t, f, false)
	if _, err := a.Snapshot(context.Background()); err != nil {
		t.Fatalf("initial snapshot: %v", err)
	}
	f.mu.Lock()
	f.fail = true
	f.mu.Unlock()
	for i := 0; i < 2; i++ {
		if _, err := a.Snapshot(context.Background()); err == nil {
			t.Fatal("expected snapshot error during outage")
		}
	}
	logs := a.store.QueryAll(contract.LogQuery{Code: "HOST_UPSTREAM_UNREACHABLE", Limit: -1})
	if len(logs) != 1 {
		t.Fatalf("outage logs = %d, want 1", len(logs))
	}
	if !logs[0].Important || logs[0].Level != contract.LevelError {
		t.Fatalf("outage log = %+v", logs[0])
	}
	f.mu.Lock()
	f.fail = false
	f.mu.Unlock()
	if _, err := a.Snapshot(context.Background()); err != nil {
		t.Fatalf("recovery snapshot: %v", err)
	}
	if _, err := a.Snapshot(context.Background()); err != nil {
		t.Fatalf("post recovery snapshot: %v", err)
	}
	recovered := a.store.QueryAll(contract.LogQuery{Code: "HOST_UPSTREAM_RECOVERED", Limit: -1})
	if len(recovered) != 1 {
		t.Fatalf("recovered logs = %d, want 1", len(recovered))
	}
}

func TestAdapterActionsForwardAndAudit(t *testing.T) {
	f := newFakeRuntime()
	a, _ := newTestAdapter(t, f, false)
	ctx := context.Background()

	res, err := a.Action(ctx, contract.ActionRequest{Action: "model.unload", TargetID: "qwen-4"})
	if err != nil || !res.OK || !strings.Contains(res.Message, "卸载") {
		t.Fatalf("unload res=%+v err=%v", res, err)
	}
	f.mu.Lock()
	if f.unloadCalls != 1 || f.lastUnload != "qwen-4" || f.gpuLoaded {
		t.Fatalf("fake unload not applied: %+v", f)
	}
	f.mu.Unlock()

	res, err = a.Action(ctx, contract.ActionRequest{Action: "model.load", TargetID: "qwen-4"})
	if err != nil || !res.OK || !strings.Contains(res.Message, "就绪") {
		t.Fatalf("load res=%+v err=%v", res, err)
	}
	f.mu.Lock()
	if f.loadCalls != 1 || f.lastLoad != "qwen-4" || !f.gpuLoaded || f.gpuModel != "qwen-4" {
		t.Fatalf("fake load not applied: %+v", f)
	}
	f.mu.Unlock()

	res, err = a.Action(ctx, contract.ActionRequest{Action: "model.load", TargetID: "busy"})
	if err != nil || res.OK || !strings.Contains(res.Message, "409") {
		t.Fatalf("busy load res=%+v err=%v", res, err)
	}

	res, err = a.Action(ctx, contract.ActionRequest{Action: "kv.release", TargetID: "all"})
	if err != nil || !res.OK {
		t.Fatalf("kv release res=%+v err=%v", res, err)
	}
	f.mu.Lock()
	if !f.lastKVAll {
		t.Fatal("kv release did not post all=true")
	}
	f.mu.Unlock()

	res, err = a.Action(ctx, contract.ActionRequest{Action: "run.cancel", TargetID: "1282"})
	if err != nil || res.OK || !strings.Contains(res.Message, "不支持") {
		t.Fatalf("unsupported action res=%+v err=%v", res, err)
	}
	audits := a.store.QueryAll(contract.LogQuery{Code: "HOST_MODEL_ACTION", Limit: -1})
	if len(audits) != 2 || !audits[0].Important || audits[0].Kind != "audit" {
		t.Fatalf("audit logs = %+v", audits)
	}
	failed := a.store.QueryAll(contract.LogQuery{Code: "HOST_MODEL_ACTION_FAILED", Limit: -1})
	if len(failed) != 1 || !failed[0].Important {
		t.Fatalf("failed audit logs = %+v", failed)
	}
}

func TestAdapterReadOnlyAndUnsupportedConfig(t *testing.T) {
	f := newFakeRuntime()
	a, _ := newTestAdapter(t, f, true)
	res, err := a.Action(context.Background(), contract.ActionRequest{Action: "model.unload", TargetID: "qwen-4"})
	if err != nil || res.OK || !strings.Contains(res.Message, "只读") {
		t.Fatalf("readonly action res=%+v err=%v", res, err)
	}
	f.mu.Lock()
	if f.unloadCalls != 0 {
		t.Fatal("readonly adapter must not touch upstream")
	}
	f.mu.Unlock()
	snap, err := a.Snapshot(context.Background())
	if err != nil || snap.Capabilities.Operate || !snap.Capabilities.Observe {
		t.Fatalf("readonly caps = %+v err=%v", snap.Capabilities, err)
	}
	preview, err := a.PreviewConfig(context.Background(), nil)
	if err != nil || preview.Valid || len(preview.Errors) == 0 {
		t.Fatalf("preview = %+v err=%v", preview, err)
	}
	applied, err := a.ApplyConfig(context.Background(), nil)
	if err != nil || applied.Applied || !strings.Contains(applied.Message, "未应用") {
		t.Fatalf("apply = %+v err=%v", applied, err)
	}
}

func TestAdapterExportAndClose(t *testing.T) {
	f := newFakeRuntime()
	a, _ := newTestAdapter(t, f, false)
	if _, err := a.Snapshot(context.Background()); err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	job, err := a.StartExport(context.Background(), contract.ExportSpec{
		Selection: "filtered", Format: "jsonl", Redaction: "redact", ScopeLabel: "host-test",
	})
	if err != nil {
		t.Fatalf("StartExport: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		jobs, err := a.ListExports(context.Background())
		if err != nil {
			t.Fatalf("ListExports: %v", err)
		}
		for _, j := range jobs {
			if j.ID == job.ID && (j.State == "done" || j.State == "failed") {
				if j.State != "done" {
					t.Fatalf("export failed: %+v", j)
				}
				if _, err := os.Stat(j.Path); err != nil {
					t.Fatalf("export path missing: %v", err)
				}
				if err := a.Close(); err != nil {
					t.Fatalf("Close: %v", err)
				}
				if _, err := a.Snapshot(context.Background()); err == nil {
					t.Fatal("Snapshot after close must fail")
				}
				if err := a.CancelExport(context.Background(), "x"); err == nil {
					t.Fatal("CancelExport after close must fail")
				}
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("export did not finish: %+v", job)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestAdapterPersistentLogDirSurvivesRestart(t *testing.T) {
	f := newFakeRuntime()
	srv := httptest.NewServer(f.handler())
	defer srv.Close()
	root := t.TempDir()
	opts := Options{
		BaseURL: srv.URL, Client: srv.Client(), ExportDir: filepath.Join(root, "exports"),
		LogDir: filepath.Join(root, "logs"), LogSegmentBytes: 1 << 20, LogRetentionDays: 30, LogMaxBytes: 1 << 20,
	}
	a1 := New(opts)
	snap, err := a1.Snapshot(context.Background())
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if snap.LogStorage == nil || snap.LogStorage.Persistence != "disk" || !strings.Contains(snap.Health.Note, "适配器日志落盘") {
		t.Fatalf("host LogStorage/health not disk-aware: storage=%+v note=%q", snap.LogStorage, snap.Health.Note)
	}
	res, err := a1.Action(context.Background(), contract.ActionRequest{Action: "kv.release", TargetID: "all"})
	if err != nil || !res.OK {
		t.Fatalf("kv release: %+v err=%v", res, err)
	}
	if err := a1.Close(); err != nil {
		t.Fatalf("close a1: %v", err)
	}

	a2 := New(opts)
	defer a2.Close()
	logs, err := a2.QueryLogs(context.Background(), contract.LogQuery{Limit: -1})
	if err != nil {
		t.Fatalf("QueryLogs: %v", err)
	}
	if logs.Total != 3 {
		t.Fatalf("restarted adapter log total = %d, want 3 (ready, kv audit, ready)", logs.Total)
	}
	want := []string{"HOST_ADAPTER_READY", "HOST_KV_RELEASE", "HOST_ADAPTER_READY"}
	for i, ev := range logs.Items {
		if ev.Code != want[i] || ev.Seq != uint64(i+1) {
			t.Fatalf("event %d = seq %d code %s, want seq %d code %s", i, ev.Seq, ev.Code, i+1, want[i])
		}
	}
	snap2, err := a2.Snapshot(context.Background())
	if err != nil {
		t.Fatalf("Snapshot a2: %v", err)
	}
	// The restarted adapter still handles real actions after replaying logs.
	res2, err := a2.Action(context.Background(), contract.ActionRequest{Action: "model.unload", TargetID: "qwen-4"})
	if err != nil || !res2.OK {
		t.Fatalf("post-restart unload: %+v err=%v", res2, err)
	}
	if snap2.Seq < 3 {
		t.Fatalf("seq went backwards after restart: %d", snap2.Seq)
	}
}
