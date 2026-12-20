package logcore

import (
	"archive/zip"
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"LunarSubsystem/AstralDeck/internal/contract"
)

func makeEvents(n int, base time.Time) []contract.LogEvent {
	out := make([]contract.LogEvent, 0, n)
	for i := 0; i < n; i++ {
		level := contract.LevelInfo
		switch i % 5 {
		case 1:
			level = contract.LevelWarn
		case 3:
			level = contract.LevelError
		}
		out = append(out, contract.LogEvent{
			ID:        "seed-" + itoa(i),
			Timestamp: base.Add(time.Duration(i) * time.Second),
			Level:     level,
			Code:      "TEST_EVENT",
			Component: "unit/test",
			Message:   "event " + itoa(i),
			RunID:     "1282",
			Important: i%4 == 0,
		})
	}
	return out
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

func TestStoreAppendAndLookup(t *testing.T) {
	s := NewStore()
	ts := time.Date(2026, 12, 19, 17, 0, 0, 0, time.UTC)
	first := s.Append(contract.LogEvent{Timestamp: ts, Message: "hello", Payload: "a\nb\nc"})
	if first.Schema != "log/v1" || first.ID == "" || first.Seq != 1 || first.Level != contract.LevelInfo || first.PayloadLines != 3 {
		t.Fatalf("unexpected normalized event: %+v", first)
	}
	second := s.Append(contract.LogEvent{ID: "custom", Timestamp: ts.Add(time.Second), Level: contract.LevelError, Message: "boom"})
	if second.ID != "custom" || second.Seq != 2 {
		t.Fatalf("explicit id must be kept: %+v", second)
	}
	if s.LatestSeq() != 2 || s.Count() != 2 {
		t.Fatalf("seq/count mismatch: %d/%d", s.LatestSeq(), s.Count())
	}
	got, ok := s.Get("custom")
	if !ok || got.Message != "boom" {
		t.Fatalf("Get(custom) = %+v, %v", got, ok)
	}
	if _, ok := s.Get("missing"); ok {
		t.Fatalf("missing id must not be found")
	}

	// Mutating returned copies must not affect the store.
	attrs := map[string]any{"k": "v"}
	ev := s.Append(contract.LogEvent{Timestamp: ts, Message: "attrs", Attrs: attrs})
	attrs["k"] = "mutated"
	ev.Attrs["k"] = "also-mutated"
	got, _ = s.Get(ev.ID)
	if got.Attrs["k"] != "v" {
		t.Fatalf("store leaked mutable attrs: %v", got.Attrs["k"])
	}
}

func TestStoreLoadAssignsMonotonicSeq(t *testing.T) {
	s := NewStore()
	events := makeEvents(4, time.Date(2026, 12, 19, 17, 0, 0, 0, time.UTC))
	for i := range events {
		events[i].Seq = 999
	}
	s.Load(events)
	all := s.QueryAll(contract.LogQuery{})
	if len(all) != 4 {
		t.Fatalf("QueryAll len=%d want 4", len(all))
	}
	for i, ev := range all {
		if ev.Seq != uint64(i+1) {
			t.Fatalf("event %d seq=%d want %d", i, ev.Seq, i+1)
		}
	}
}

func TestStoreQueryPagingCountsAndHistogram(t *testing.T) {
	s := NewStore()
	base := time.Date(2026, 12, 19, 17, 0, 0, 0, time.UTC)
	s.Load(makeEvents(12, base))

	res := s.Query(contract.LogQuery{})
	if res.Total != 12 || res.Loaded != 12 || res.HasMore || len(res.Items) != 12 {
		t.Fatalf("default query: total=%d loaded=%d hasMore=%v items=%d", res.Total, res.Loaded, res.HasMore, len(res.Items))
	}
	if res.Counts[contract.LevelInfo] != 7 || res.Counts[contract.LevelWarn] != 3 || res.Counts[contract.LevelError] != 2 || res.Counts["important"] != 3 {
		t.Fatalf("unexpected counts: %v", res.Counts)
	}
	if len(res.Buckets) != 24 {
		t.Fatalf("histogram buckets=%d want 24", len(res.Buckets))
	}
	bt, bw, be, bi := 0, 0, 0, 0
	for _, b := range res.Buckets {
		bt += b.Total
		bw += b.Warn
		be += b.Error
		bi += b.Important
	}
	if bt != 12 || bw != 3 || be != 2 || bi != 3 {
		t.Fatalf("histogram totals total=%d warn=%d error=%d important=%d", bt, bw, be, bi)
	}

	page := s.Query(contract.LogQuery{Limit: 5, Offset: 2})
	if page.Total != 12 || page.Loaded != 5 || !page.HasMore || len(page.Items) != 5 {
		t.Fatalf("page: total=%d loaded=%d hasMore=%v", page.Total, page.Loaded, page.HasMore)
	}
	if page.Items[0].Seq != 3 || page.Items[4].Seq != 7 {
		t.Fatalf("page items seq range = %d..%d want 3..7", page.Items[0].Seq, page.Items[4].Seq)
	}
	// Counts always cover all matches, not just the page.
	if page.Counts[contract.LevelError] != 2 {
		t.Fatalf("page counts must cover all matches: %v", page.Counts)
	}

	last := s.Query(contract.LogQuery{Limit: -1})
	if last.Loaded != 12 || last.HasMore {
		t.Fatalf("limit=-1 should load all: %+v", last)
	}

	tail := s.Query(contract.LogQuery{Limit: 3, Tail: true})
	if tail.Loaded != 3 || !tail.HasMore || tail.Items[0].Seq != 10 || tail.Items[2].Seq != 12 {
		t.Fatalf("tail query unexpected: loaded=%d hasMore=%v first=%d last=%d", tail.Loaded, tail.HasMore, tail.Items[0].Seq, tail.Items[len(tail.Items)-1].Seq)
	}
	tailOffset := s.Query(contract.LogQuery{Limit: 2, Tail: true, Offset: 2})
	if tailOffset.Items[0].Seq != 9 || tailOffset.Items[1].Seq != 10 {
		t.Fatalf("tail offset seq=%d,%d want 9,10", tailOffset.Items[0].Seq, tailOffset.Items[1].Seq)
	}

	filtered := s.Query(contract.LogQuery{MinLevel: contract.LevelWarn, Limit: 2})
	if filtered.Total != 5 || filtered.Loaded != 2 || !filtered.HasMore {
		t.Fatalf("filtered query: total=%d loaded=%d hasMore=%v", filtered.Total, filtered.Loaded, filtered.HasMore)
	}
	for _, ev := range filtered.Items {
		if contract.LevelRank(ev.Level) < contract.LevelRank(contract.LevelWarn) {
			t.Fatalf("filter leaked level %s", ev.Level)
		}
	}

	nothing := s.Query(contract.LogQuery{Text: "no-such-text"})
	if nothing.Total != 0 || nothing.Loaded != 0 || nothing.Items == nil || len(nothing.Buckets) != 0 {
		t.Fatalf("empty result shape unexpected: %+v", nothing)
	}
}

func TestStoreQueryAllIgnoresPaging(t *testing.T) {
	s := NewStore()
	s.Load(makeEvents(6, time.Date(2026, 12, 19, 17, 0, 0, 0, time.UTC)))
	all := s.QueryAll(contract.LogQuery{Limit: 2, Offset: 3, Tail: true})
	if len(all) != 6 || all[0].Seq != 1 || all[5].Seq != 6 {
		t.Fatalf("QueryAll must ignore paging: len=%d", len(all))
	}
}

func TestStoreConcurrentAppendQuery(t *testing.T) {
	s := NewStore()
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				s.Append(contract.LogEvent{Message: "concurrent", RunID: "r", Attrs: map[string]any{"g": g, "i": i}})
				_ = s.Query(contract.LogQuery{Limit: 10, Tail: true})
				_ = s.LatestSeq()
			}
		}(g)
	}
	wg.Wait()
	if s.Count() != 800 || s.LatestSeq() != 800 {
		t.Fatalf("count=%d seq=%d want 800", s.Count(), s.LatestSeq())
	}
}

func TestRedactEvent(t *testing.T) {
	ev := contract.LogEvent{
		Message: "Authorization: Bearer supersecret-token token=abc123",
		Payload: "Cookie: session=deadbeef\npassword=hunter2\nsafe line",
		Attrs: map[string]any{
			"api_key": "sk-live-123",
			"note":    "bearer xyz.abc",
			"count":   3,
		},
	}
	out, changed := RedactEvent(ev, "redact")
	if !changed || !out.Redacted {
		t.Fatalf("expected redaction to be reported")
	}
	if strings.Contains(out.Message, "supersecret") || strings.Contains(out.Message, "abc123") {
		t.Fatalf("message leaked secret: %q", out.Message)
	}
	if strings.Contains(out.Payload, "deadbeef") || strings.Contains(out.Payload, "hunter2") || !strings.Contains(out.Payload, "safe line") {
		t.Fatalf("payload redaction wrong: %q", out.Payload)
	}
	if out.Attrs["api_key"] != maskedValue {
		t.Fatalf("secret attr not masked: %v", out.Attrs["api_key"])
	}
	if strings.Contains(out.Attrs["note"].(string), "xyz") {
		t.Fatalf("bearer inside attr not masked: %v", out.Attrs["note"])
	}
	if out.Attrs["count"] != 3 {
		t.Fatalf("non-string attr should be preserved")
	}
	if ev.Attrs["api_key"] != "sk-live-123" || !strings.Contains(ev.Message, "supersecret") {
		t.Fatalf("RedactEvent mutated the input event")
	}

	raw, changed := RedactEvent(ev, "raw")
	if changed || raw.Redacted || raw.Message != ev.Message || raw.Payload != ev.Payload || raw.Attrs["api_key"] != "sk-live-123" {
		t.Fatalf("raw mode must preserve content: %+v", raw)
	}
	raw.Attrs["api_key"] = "changed"
	if ev.Attrs["api_key"] == "changed" {
		t.Fatalf("raw mode must still clone attrs")
	}

	clean := contract.LogEvent{Message: "nothing secret", Attrs: map[string]any{"k": "v"}}
	cleanOut, changed := RedactEvent(clean, "redact")
	if changed || cleanOut.Redacted {
		t.Fatalf("clean event must not be marked redacted")
	}
}

func TestRedactConfig(t *testing.T) {
	entries := []contract.ConfigEntry{
		{Path: "integrations.napcat.token", Secret: true, Value: "napcat-secret"},
		{Path: "note", Value: "token=abc"},
		{Path: "plain", Value: "hello"},
	}
	red := RedactConfig(entries, "redact")
	if red[0].Value != maskedValue || strings.Contains(red[1].Value.(string), "abc") || red[2].Value != "hello" {
		t.Fatalf("unexpected redacted config: %+v", red)
	}
	if entries[0].Value != "napcat-secret" {
		t.Fatalf("RedactConfig mutated input")
	}
	raw := RedactConfig(entries, "raw")
	if raw[0].Value != "napcat-secret" || raw[1].Value != "token=abc" {
		t.Fatalf("raw config must be preserved: %+v", raw)
	}
}

func fixtureStore(t *testing.T) (*Store, time.Time) {
	t.Helper()
	s := NewStore()
	ts := time.Date(2026, 12, 19, 17, 0, 0, 0, time.UTC)
	s.Append(contract.LogEvent{
		Timestamp: ts, Level: contract.LevelInfo, Code: "RUN_START", Component: "chain/run", RunID: "1282", StepID: "step-4",
		Message: "run started with Authorization: Bearer secret-token", Important: true, ImportantReason: "关键状态变化",
		Attrs: map[string]any{"token": "tok-abc", "run": "1282", "attempt": 1}, Payload: "line1\nline2\nline3",
	})
	s.Append(contract.LogEvent{
		Timestamp: ts.Add(2 * time.Second), Level: contract.LevelWarn, Code: "STEP_WAIT_TIMEOUT", Component: "agent/月华",
		RunID: "1282", StepID: "step-4", AgentID: "月华", Message: "等待工具返回超时 1.2s", Important: true, ImportantReason: "等待超时",
		Attrs: map[string]any{"attempt": 2, "api_key": "sk-secret"}, Payload: "trace A\ntrace B",
	})
	s.Append(contract.LogEvent{
		Timestamp: ts.Add(4 * time.Second), Level: contract.LevelError, Code: "TOOL_FAILED", Component: "tool/read_file",
		RunID: "1279", AgentID: "月华", Message: "path not found: password=hunter2", DurationMs: 15,
		Attrs: map[string]any{"path": "output/missing/notes.md"},
	})
	return s, ts
}

func waitJob(t *testing.T, m *ExportManager, id string) contract.ExportJob {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	job, err := m.Wait(ctx, id)
	if err != nil {
		t.Fatalf("Wait(%s) error=%v job=%+v", id, err, job)
	}
	return job
}

func fileSHA(t *testing.T, path string) string {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		t.Fatalf("hash %s: %v", path, err)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func TestExportSingleFormats(t *testing.T) {
	store, _ := fixtureStore(t)
	for _, format := range []string{"jsonl", "log", "md"} {
		t.Run(format, func(t *testing.T) {
			dir := t.TempDir()
			m := NewExportManager(store, dir, nil)
			defer m.Close()
			job, err := m.Start(context.Background(), contract.ExportSpec{
				Query: contract.LogQuery{}, Format: format, ScopeLabel: "run-1282", IncludePayload: false, Redaction: "redact",
			})
			if err != nil {
				t.Fatalf("Start: %v", err)
			}
			job = waitJob(t, m, job.ID)
			if job.State != "done" || job.Progress != 1 || job.Processed != 3 || job.Total != 3 {
				t.Fatalf("job not complete: %+v", job)
			}
			if job.Path == "" || !strings.HasSuffix(job.Path, "."+format) {
				t.Fatalf("unexpected output path: %q", job.Path)
			}
			info, err := os.Stat(job.Path)
			if err != nil || info.IsDir() || info.Size() == 0 || info.Size() != job.SizeBytes {
				t.Fatalf("output file stat mismatch: info=%+v err=%v job=%+v", info, err, job)
			}
			if job.SHA256 != fileSHA(t, job.Path) {
				t.Fatalf("job sha mismatch")
			}
			if _, err := os.Stat(job.Path + ".part"); !os.IsNotExist(err) {
				t.Fatalf(".part file must not remain")
			}
			manifestPath := job.Path + ".manifest.json"
			mb, err := os.ReadFile(manifestPath)
			if err != nil {
				t.Fatalf("read manifest: %v", err)
			}
			var man exportManifest
			if err := json.Unmarshal(mb, &man); err != nil {
				t.Fatalf("parse manifest: %v", err)
			}
			if man.Schema != exportSchema || man.Contract != contract.SchemaVersion || man.RecordCount != 3 || man.Format != format || man.Redaction != "redact" || man.Scope != "run-1282" || man.FileSHA256 != job.SHA256 || man.SizeBytes != job.SizeBytes || man.Selection != "filtered" {
				t.Fatalf("manifest fields wrong: %+v", man)
			}
			data, _ := os.ReadFile(job.Path)
			text := string(data)
			if strings.Contains(text, "secret-token") || strings.Contains(text, "tok-abc") || strings.Contains(text, "sk-secret") || strings.Contains(text, "hunter2") {
				t.Fatalf("export leaked secrets: %s", text)
			}
			if strings.Contains(text, "line1") || strings.Contains(text, "trace A") {
				t.Fatalf("payload should be omitted when IncludePayload=false: %s", text)
			}
			switch format {
			case "jsonl":
				lines := splitNonEmptyLines(text)
				if len(lines) != 3 {
					t.Fatalf("jsonl lines=%d want 3", len(lines))
				}
				var ev contract.LogEvent
				if err := json.Unmarshal([]byte(lines[0]), &ev); err != nil {
					t.Fatalf("jsonl invalid: %v", err)
				}
				if ev.Attrs["token"] != maskedValue || !ev.Redacted || ev.Payload != "" || ev.PayloadLines != 0 {
					t.Fatalf("jsonl redaction/payload wrong: %+v", ev)
				}
			case "log":
				if !strings.Contains(text, "RUN_START") || !strings.Contains(text, "important=关键状态变化") || !strings.Contains(text, "duration_ms=15") || !strings.Contains(text, "run=1282") {
					t.Fatalf("log output missing expected fields: %s", text)
				}
			case "md":
				for _, want := range []string{"# Astral Deck 日志导出", "| ERROR | 1 |", "| WARN | 1 |", "## 重点事件（2）", "## 时间线（全部 3 条）", "STEP_WAIT_TIMEOUT"} {
					if !strings.Contains(text, want) {
						t.Fatalf("markdown missing %q: %s", want, text)
					}
				}
			}
		})
	}
}

func splitNonEmptyLines(s string) []string {
	var out []string
	sc := bufio.NewScanner(strings.NewReader(s))
	sc.Buffer(make([]byte, 1024), 1<<20)
	for sc.Scan() {
		if strings.TrimSpace(sc.Text()) != "" {
			out = append(out, sc.Text())
		}
	}
	return out
}

func TestExportJSONLIncludePayloadAndRaw(t *testing.T) {
	store, _ := fixtureStore(t)
	dir := t.TempDir()
	m := NewExportManager(store, dir, nil)
	defer m.Close()
	job, err := m.Start(context.Background(), contract.ExportSpec{
		Query: contract.LogQuery{RunID: "1282"}, Format: "jsonl", IncludePayload: true, Redaction: "raw", ScopeLabel: "run-1282",
	})
	if err != nil {
		t.Fatalf("Start raw: %v", err)
	}
	job = waitJob(t, m, job.ID)
	if job.Redaction != "raw" {
		t.Fatalf("job redaction=%q", job.Redaction)
	}
	data, _ := os.ReadFile(job.Path)
	lines := splitNonEmptyLines(string(data))
	if len(lines) != 2 {
		t.Fatalf("run=1282 should export exactly 2 events, got %d", len(lines))
	}
	var ev contract.LogEvent
	if err := json.Unmarshal([]byte(lines[0]), &ev); err != nil {
		t.Fatalf("parse event: %v", err)
	}
	if ev.Attrs["token"] != "tok-abc" || ev.Payload != "line1\nline2\nline3" || ev.PayloadLines != 3 || ev.Redacted {
		t.Fatalf("raw+payload event wrong: %+v", ev)
	}
	if !strings.Contains(ev.Message, "secret-token") {
		t.Fatalf("raw export should keep original message: %q", ev.Message)
	}
	// Filtered export must include all matching events, not a screen page.
	specLimit := contract.LogQuery{RunID: "1282", Limit: 1, Offset: 1, Tail: true}
	job2, err := m.Start(context.Background(), contract.ExportSpec{Query: specLimit, Format: "log", Redaction: "redact"})
	if err != nil {
		t.Fatalf("Start with paging query: %v", err)
	}
	job2 = waitJob(t, m, job2.ID)
	if job2.Total != 2 || job2.Processed != 2 {
		t.Fatalf("export must clear paging and write all matches: %+v", job2)
	}
}

func TestExportSelectedIDs(t *testing.T) {
	store, _ := fixtureStore(t)
	all := store.QueryAll(contract.LogQuery{})
	dir := t.TempDir()
	m := NewExportManager(store, dir, nil)
	defer m.Close()
	job, err := m.Start(context.Background(), contract.ExportSpec{
		Query: contract.LogQuery{IDs: []string{all[2].ID}}, Format: "jsonl", Redaction: "redact", Selection: "selected",
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	job = waitJob(t, m, job.ID)
	if job.Total != 1 || job.Processed != 1 {
		t.Fatalf("selected export total=%d processed=%d want 1", job.Total, job.Processed)
	}
	data, _ := os.ReadFile(job.Path)
	if !strings.Contains(string(data), all[2].Code) || strings.Contains(string(data), "RUN_START") {
		t.Fatalf("selected export content wrong: %s", string(data))
	}
}

func TestExportZipDiagnosticBundle(t *testing.T) {
	store, _ := fixtureStore(t)
	snap := contract.Snapshot{
		Schema: contract.SchemaVersion,
		Config: []contract.ConfigEntry{
			{Path: "integrations.napcat.token", Secret: true, Value: "cfg-secret", Source: "文件", Effect: "next"},
			{Path: "system.developer", Value: false, Source: "默认", Effect: "restart"},
		},
		Metrics: contract.Metrics{GPUUsedMiB: 100, GPUTotalMiB: 200, TokensPerSec: 63.2, P95Ms: 4800, KVHitRate: .81},
	}
	dir := t.TempDir()
	m := NewExportManager(store, dir, func() *contract.Snapshot { return &snap })
	defer m.Close()
	job, err := m.Start(context.Background(), contract.ExportSpec{
		Query: contract.LogQuery{}, Format: "zip", IncludePayload: true, Redaction: "redact", ScopeLabel: "诊断包 17:00",
	})
	if err != nil {
		t.Fatalf("Start zip: %v", err)
	}
	job = waitJob(t, m, job.ID)
	if job.State != "done" || job.Total != 3 || job.Processed != 3 {
		t.Fatalf("zip job: %+v", job)
	}
	if job.SHA256 != fileSHA(t, job.Path) || job.SizeBytes == 0 {
		t.Fatalf("zip sha/size mismatch: %+v", job)
	}
	if _, err := os.Stat(job.Path + ".part"); !os.IsNotExist(err) {
		t.Fatalf("zip .part left behind")
	}
	zr, err := zip.OpenReader(job.Path)
	if err != nil {
		t.Fatalf("open zip: %v", err)
	}
	defer zr.Close()
	files := map[string][]byte{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatalf("open member %s: %v", f.Name, err)
		}
		data, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			t.Fatalf("read member %s: %v", f.Name, err)
		}
		files[f.Name] = data
	}
	for _, name := range []string{"manifest.json", "events.jsonl", "snapshot.json", "config.txt", "metrics.csv", "README.txt"} {
		if _, ok := files[name]; !ok {
			t.Fatalf("zip missing %s; have %v", name, keysOf(files))
		}
	}
	eventsData := string(files["events.jsonl"])
	if len(splitNonEmptyLines(eventsData)) != 3 {
		t.Fatalf("zip events count wrong: %q", eventsData)
	}
	if strings.Contains(eventsData, "secret-token") || strings.Contains(eventsData, "sk-secret") || strings.Contains(eventsData, "hunter2") {
		t.Fatalf("zip events leaked secrets: %s", eventsData)
	}
	if !strings.Contains(eventsData, "line1") {
		t.Fatalf("zip events should include payload when requested")
	}
	eventsSum := sha256.Sum256(files["events.jsonl"])
	var man exportManifest
	if err := json.Unmarshal(files["manifest.json"], &man); err != nil {
		t.Fatalf("zip manifest invalid: %v", err)
	}
	if man.EventsSHA256 != hex.EncodeToString(eventsSum[:]) || man.RecordCount != 3 || man.Format != "zip" || man.IncludePayload != true || man.Scope != "诊断包 17:00" {
		t.Fatalf("zip manifest wrong: %+v", man)
	}
	if strings.Contains(string(files["snapshot.json"]), "cfg-secret") || strings.Contains(string(files["config.txt"]), "cfg-secret") {
		t.Fatalf("zip bundle leaked config secret")
	}
	if !strings.Contains(string(files["config.txt"]), maskedValue) {
		t.Fatalf("config.txt should mark masked secret")
	}
	if !strings.Contains(string(files["metrics.csv"]), "gpu_used_mib") || !strings.Contains(string(files["metrics.csv"]), "100,200") {
		t.Fatalf("metrics.csv wrong: %s", string(files["metrics.csv"]))
	}
	if !strings.Contains(string(files["README.txt"]), "manifest.json") {
		t.Fatalf("README.txt incomplete")
	}
}

func keysOf(m map[string][]byte) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestExportSanitizesFilenameAndRejectsBadSpec(t *testing.T) {
	store, _ := fixtureStore(t)
	dir := t.TempDir()
	m := NewExportManager(store, dir, nil)
	defer m.Close()
	if _, err := m.Start(context.Background(), contract.ExportSpec{Format: "pdf"}); err == nil {
		t.Fatalf("unsupported format must error")
	}
	if _, err := m.Start(context.Background(), contract.ExportSpec{Format: "jsonl", Redaction: "partial"}); err == nil {
		t.Fatalf("unsupported redaction must error")
	}
	job, err := m.Start(context.Background(), contract.ExportSpec{Format: "jsonl", ScopeLabel: "Run #1282 / 月华 ../../../etc"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	job = waitJob(t, m, job.ID)
	base := filepath.Base(job.Path)
	if strings.ContainsAny(base, " /\\") || strings.Contains(base, "月") || strings.Contains(base, "..") && !strings.HasSuffix(base, ".jsonl") {
		t.Fatalf("unsafe filename: %q", base)
	}
	if !strings.HasPrefix(base, "run-1282") && !strings.Contains(base, "run") {
		t.Fatalf("sanitized scope missing in filename: %q", base)
	}
	if filepath.Dir(job.Path) != dir {
		t.Fatalf("export escaped destination dir: %q", job.Path)
	}
	if got := sanitizeScope(""); got != "logs" {
		t.Fatalf("sanitizeScope(empty)=%q", got)
	}
	if got := sanitizeScope("Run #1282 / 月华"); got != "run-1282" {
		t.Fatalf("sanitizeScope=%q want run-1282", got)
	}
}

func TestExportFailureLeavesNoArtifact(t *testing.T) {
	store, _ := fixtureStore(t)
	root := t.TempDir()
	blocker := filepath.Join(root, "not-a-dir")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	m := NewExportManager(store, root, nil)
	defer m.Close()
	job, err := m.Start(context.Background(), contract.ExportSpec{Format: "jsonl", Destination: blocker})
	if err != nil {
		t.Fatalf("Start should accept job and fail in background: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	done, err := m.Wait(ctx, job.ID)
	if err == nil || done.State != "failed" || done.Path != "" || done.Error == "" {
		t.Fatalf("expected failed job without artifact: job=%+v err=%v", done, err)
	}
	entries, _ := os.ReadDir(root)
	if len(entries) != 1 || entries[0].Name() != "not-a-dir" {
		t.Fatalf("failed export left files: %v", entries)
	}
}

func TestExportCancelCleansUp(t *testing.T) {
	store := NewStore()
	base := time.Date(2026, 12, 19, 17, 0, 0, 0, time.UTC)
	payload := strings.Repeat("0123456789abcdef", 256) // 4 KiB per event
	for i := 0; i < 12000; i++ {
		store.Append(contract.LogEvent{Timestamp: base.Add(time.Duration(i) * time.Millisecond), Level: contract.LevelInfo, Message: "bulk", Payload: payload})
	}
	dir := t.TempDir()
	m := NewExportManager(store, dir, nil)
	defer m.Close()
	job, err := m.Start(context.Background(), contract.ExportSpec{Format: "jsonl", IncludePayload: true})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if err := m.Cancel(job.ID); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	done, err := m.Wait(ctx, job.ID)
	if err == nil || done.State != "cancelled" {
		t.Fatalf("cancelled job unexpected: state=%s err=%v", done.State, err)
	}
	if done.Path != "" {
		t.Fatalf("cancelled job must not publish path: %q", done.Path)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 0 {
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Fatalf("cancelled export left files: %v", names)
	}
	if err := m.Cancel("exp-does-not-exist"); err == nil {
		t.Fatalf("Cancel unknown id must error")
	}
	if _, ok := m.Get("missing"); ok {
		t.Fatalf("Get missing must be false")
	}
}

func TestExportManagerConcurrentJobs(t *testing.T) {
	store, _ := fixtureStore(t)
	dir := t.TempDir()
	m := NewExportManager(store, dir, nil)
	defer m.Close()
	formats := []string{"jsonl", "log", "md", "zip"}
	ids := make([]string, len(formats))
	for i, f := range formats {
		job, err := m.Start(context.Background(), contract.ExportSpec{Format: f, IncludePayload: true, Redaction: "redact"})
		if err != nil {
			t.Fatalf("Start %s: %v", f, err)
		}
		ids[i] = job.ID
	}
	for _, id := range ids {
		job := waitJob(t, m, id)
		if job.State != "done" {
			t.Fatalf("job %s state=%s", id, job.State)
		}
	}
	list := m.List()
	if len(list) != len(formats) {
		t.Fatalf("List len=%d want %d", len(list), len(formats))
	}
	seen := map[string]bool{}
	for _, j := range list {
		if seen[j.ID] {
			t.Fatalf("duplicate job id in list: %s", j.ID)
		}
		seen[j.ID] = true
		if j.State != "done" {
			t.Fatalf("listed job not done: %+v", j)
		}
	}
	for _, j := range list {
		if _, ok := m.Get(j.ID); !ok {
			t.Fatalf("Get(%s) missing", j.ID)
		}
	}
}
