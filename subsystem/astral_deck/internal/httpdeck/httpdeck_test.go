package httpdeck

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"LunarSubsystem/AstralDeck/internal/backend"
	"LunarSubsystem/AstralDeck/internal/contract"
)

func newServer(t *testing.T, readOnly bool) (*httptest.Server, *backend.Demo, string) {
	t.Helper()
	dir := t.TempDir()
	d := backend.NewDemo(backend.DemoOptions{ExportDir: dir, ReadOnly: readOnly})
	srv := httptest.NewServer(NewServer(d))
	t.Cleanup(func() {
		srv.Close()
		_ = d.Close()
	})
	return srv, d, dir
}

func TestHTTPClientRoundTrip(t *testing.T) {
	srv, _, dir := newServer(t, false)
	ctx := context.Background()
	c := NewHTTP(srv.URL + "/")
	if err := c.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	snap, err := c.Snapshot(ctx)
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if snap.Schema != contract.SchemaVersion || len(snap.Models) != 4 || len(snap.Config) != 12 || snap.Seq != 16 {
		t.Fatalf("snapshot over HTTP unexpected: schema=%s models=%d config=%d seq=%d", snap.Schema, len(snap.Models), len(snap.Config), snap.Seq)
	}
	seq, err := c.LatestSeq(ctx)
	if err != nil || seq != 16 {
		t.Fatalf("LatestSeq=%d err=%v", seq, err)
	}
	logs, err := c.QueryLogs(ctx, contract.LogQuery{ImportantOnly: true, Limit: -1})
	if err != nil {
		t.Fatalf("QueryLogs: %v", err)
	}
	if logs.Total != 8 || len(logs.Items) != 8 {
		t.Fatalf("logs over HTTP total=%d items=%d want 8", logs.Total, len(logs.Items))
	}
	if len(logs.Buckets) != 24 {
		t.Fatalf("buckets over HTTP lost: %d", len(logs.Buckets))
	}

	// Export: start, list, fetch one, cancel unknown.
	job, err := c.StartExport(ctx, contract.ExportSpec{Query: contract.LogQuery{RunID: "1282"}, Format: "jsonl", IncludePayload: true, Redaction: "redact", ScopeLabel: "run-1282"})
	if err != nil {
		t.Fatalf("StartExport: %v", err)
	}
	if job.ID == "" || job.State == "" {
		t.Fatalf("started job empty: %+v", job)
	}
	deadline := time.Now().Add(5 * time.Second)
	var done contract.ExportJob
	for {
		list, err := c.ListExports(ctx)
		if err != nil {
			t.Fatalf("ListExports: %v", err)
		}
		done = contract.ExportJob{}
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
	if done.State != "done" || done.Path == "" || !strings.HasPrefix(done.Path, dir) {
		t.Fatalf("export over HTTP incomplete: %+v", done)
	}
	if _, err := os.Stat(done.Path); err != nil {
		t.Fatalf("export file missing: %v", err)
	}
	// Direct fetch single export endpoint.
	resp, err := http.Get(srv.URL + "/deck/v1/exports/" + job.ID)
	if err != nil {
		t.Fatalf("GET export: %v", err)
	}
	var one contract.ExportJob
	_ = json.NewDecoder(resp.Body).Decode(&one)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || one.ID != job.ID || one.State != "done" {
		t.Fatalf("single export fetch: status=%d job=%+v", resp.StatusCode, one)
	}
	if err := c.CancelExport(ctx, "missing"); err == nil || !strings.Contains(err.Error(), "gateway 400") {
		t.Fatalf("cancel missing export error=%v", err)
	}

	// Config preview/apply over HTTP.
	preview, err := c.PreviewConfig(ctx, map[string]any{"default_reasoning.idle_unload_seconds": float64(2048)})
	if err != nil || !preview.Valid || len(preview.Changes) != 1 || contract.StringValue(preview.Changes[0].NewValue) != "2048" {
		t.Fatalf("PreviewConfig over HTTP: preview=%+v err=%v", preview, err)
	}
	applied, err := c.ApplyConfig(ctx, map[string]any{"default_reasoning.idle_unload_seconds": float64(2048)})
	if err != nil || !applied.Applied {
		t.Fatalf("ApplyConfig over HTTP: applied=%+v err=%v", applied, err)
	}
	after, _ := c.Snapshot(ctx)
	valueOK := false
	for _, e := range after.Config {
		if e.Path == "default_reasoning.idle_unload_seconds" && contract.StringValue(e.Value) == "2048" {
			valueOK = true
		}
	}
	if !valueOK {
		t.Fatalf("config change not visible in snapshot after HTTP apply")
	}

	// Actions.
	act, err := c.Action(ctx, contract.ActionRequest{Page: "inference", TargetType: "model", TargetID: "qwen-image-2.1", Action: "model.load"})
	if err != nil || !act.OK {
		t.Fatalf("Action over HTTP: res=%+v err=%v", act, err)
	}
	if seq2, _ := c.LatestSeq(ctx); seq2 <= seq {
		t.Fatalf("seq should advance after actions: before=%d after=%d", seq, seq2)
	}
}

func TestHTTPReadOnlyGateway(t *testing.T) {
	srv, _, _ := newServer(t, true)
	ctx := context.Background()
	c := NewHTTP(srv.URL)
	snap, err := c.Snapshot(ctx)
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if snap.Capabilities.Operate || snap.Capabilities.Admin || !snap.Capabilities.Observe {
		t.Fatalf("readonly capabilities over HTTP wrong: %+v", snap.Capabilities)
	}
	res, err := c.Action(ctx, contract.ActionRequest{Action: "model.unload", TargetID: "qwen-4"})
	if err != nil {
		t.Fatalf("Action error: %v", err)
	}
	if res.OK || !strings.Contains(res.Message, "只读") {
		t.Fatalf("readonly gateway must reject actions: %+v", res)
	}
	applied, err := c.ApplyConfig(ctx, map[string]any{"system.auto_https_proxy": false})
	if err != nil || applied.Applied {
		t.Fatalf("readonly gateway must reject apply: %+v err=%v", applied, err)
	}
}

func TestHTTPRawStatusCodes(t *testing.T) {
	srv, _, _ := newServer(t, false)
	base := srv.URL
	get := func(path string) *http.Response {
		resp, err := http.Get(base + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		return resp
	}
	do := func(method, path, body string) *http.Response {
		req, err := http.NewRequest(method, base+path, bytes.NewBufferString(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		return resp
	}
	readBody := func(resp *http.Response) string {
		defer resp.Body.Close()
		var buf bytes.Buffer
		_, _ = buf.ReadFrom(resp.Body)
		return buf.String()
	}

	resp := get("/healthz")
	body := readBody(resp)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, `"ok":true`) || !strings.Contains(body, contract.SchemaVersion) {
		t.Fatalf("healthz: status=%d body=%s", resp.StatusCode, body)
	}
	if resp.Header.Get("Content-Type") != "application/json; charset=utf-8" {
		t.Fatalf("healthz content-type=%q", resp.Header.Get("Content-Type"))
	}

	cases := []struct {
		method, path, body string
		want               int
	}{
		{"GET", "/healthz", "", 200},
		{"POST", "/healthz", "", 405},
		{"POST", "/deck/v1/snapshot", "", 405},
		{"POST", "/deck/v1/seq", "", 405},
		{"GET", "/deck/v1/logs", "", 405},
		{"POST", "/deck/v1/logs", "{bad json", 400},
		{"PUT", "/deck/v1/exports", "", 405},
		{"POST", "/deck/v1/exports", "{bad", 400},
		{"POST", "/deck/v1/exports", `{"format":"pdf"}`, 400},
		{"GET", "/deck/v1/exports/does-not-exist", "", 404},
		{"GET", "/deck/v1/exports/", "", 404},
		{"DELETE", "/deck/v1/exports/nope/cancel", "", 400},
		{"GET", "/deck/v1/exports/nope/cancel", "", 405},
		{"GET", "/deck/v1/actions", "", 405},
		{"POST", "/deck/v1/actions", "not-json", 400},
		{"POST", "/deck/v1/actions", `{"action":"run.cancel","target_id":"nope"}`, 200},
		{"GET", "/deck/v1/config/preview", "", 405},
		{"POST", "/deck/v1/config/preview", "{", 400},
		{"GET", "/deck/v1/config/apply", "", 405},
		{"POST", "/deck/v1/config/apply", "[]", 400},
	}
	for _, tc := range cases {
		resp := do(tc.method, tc.path, tc.body)
		_ = readBody(resp)
		if resp.StatusCode != tc.want {
			t.Fatalf("%s %s status=%d want %d", tc.method, tc.path, resp.StatusCode, tc.want)
		}
	}

	// Error responses must be JSON with ok=false and error text.
	resp = do("GET", "/deck/v1/exports/missing", "")
	body = readBody(resp)
	if resp.StatusCode != 404 || !strings.Contains(body, `"ok":false`) || !strings.Contains(body, "export not found") {
		t.Fatalf("404 shape: %d %s", resp.StatusCode, body)
	}
}

func TestHTTPBackendErrorMapping(t *testing.T) {
	srv, d, _ := newServer(t, false)
	if err := d.Close(); err != nil {
		t.Fatalf("Close demo: %v", err)
	}
	c := NewHTTP(srv.URL)
	ctx := context.Background()
	if _, err := c.Snapshot(ctx); err == nil || !strings.Contains(err.Error(), "gateway 503") {
		t.Fatalf("Snapshot after backend closed error=%v", err)
	}
	if _, err := c.LatestSeq(ctx); err == nil || !strings.Contains(err.Error(), "gateway 503") {
		t.Fatalf("LatestSeq after backend closed error=%v", err)
	}
	if _, err := c.QueryLogs(ctx, contract.LogQuery{}); err == nil || !strings.Contains(err.Error(), "gateway 500") {
		t.Fatalf("QueryLogs after backend closed error=%v", err)
	}
	// A gateway that is down surfaces transport errors without panicking.
	dead := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	deadURL := dead.URL
	dead.Close()
	if _, err := NewHTTP(deadURL).Snapshot(context.Background()); err == nil {
		t.Fatalf("Snapshot against closed gateway must fail")
	}
}

func TestSSEStreamFromCursorAndFollow(t *testing.T) {
	srv, d, _ := newServer(t, false)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/deck/v1/stream?from=15", nil)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	resp, err := (&http.Client{}).Do(req)
	if err != nil {
		t.Fatalf("stream request: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("stream status = %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("content-type = %q", ct)
	}
	scan := bufio.NewScanner(resp.Body)
	scan.Buffer(make([]byte, 64*1024), 4<<20)
	readNext := func() contract.LogEvent {
		t.Helper()
		for scan.Scan() {
			line := scan.Text()
			if !strings.HasPrefix(line, "data:") {
				continue
			}
			var ev contract.LogEvent
			if err := json.Unmarshal([]byte(strings.TrimSpace(strings.TrimPrefix(line, "data:"))), &ev); err != nil {
				t.Fatalf("decode SSE data: %v line=%q", err, line)
			}
			return ev
		}
		t.Fatalf("stream ended before expected event: %v", scan.Err())
		return contract.LogEvent{}
	}
	ev := readNext()
	if ev.Seq != 15 {
		t.Fatalf("first streamed seq = %d, want 15", ev.Seq)
	}
	ev = readNext()
	if ev.Seq != 16 {
		t.Fatalf("second streamed seq = %d, want 16", ev.Seq)
	}
	// New events written after the stream started arrive without reconnecting.
	res, err := d.Action(context.Background(), contract.ActionRequest{Page: "live", TargetType: "run", TargetID: "1282", Action: "run.cancel"})
	if err != nil || !res.OK {
		t.Fatalf("cancel run: res=%+v err=%v", res, err)
	}
	ev = readNext()
	if ev.Seq <= 16 || ev.Code != "RUN_CANCELLED" {
		t.Fatalf("followed event = seq %d code %q", ev.Seq, ev.Code)
	}
}

func TestSSEStreamRejectsBadCursorAndMethod(t *testing.T) {
	srv, _, _ := newServer(t, false)
	resp, err := http.Get(srv.URL + "/deck/v1/stream?from=abc")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	data, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	body := string(data)
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(body, "from") {
		t.Fatalf("bad cursor status=%d body=%s", resp.StatusCode, body)
	}
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/deck/v1/stream", nil)
	resp2, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	_, _ = io.ReadAll(resp2.Body)
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("POST stream status = %d", resp2.StatusCode)
	}
}

func TestHTTPClientStreamReceivesIncrementalEvents(t *testing.T) {
	srv, d, _ := newServer(t, false)
	c := NewHTTP(srv.URL)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	seqCh := make(chan uint64, 64)
	errCh := make(chan error, 1)
	go func() {
		errCh <- c.Stream(ctx, 1, func(ev contract.LogEvent) { seqCh <- ev.Seq })
	}()
	deadline := time.After(4 * time.Second)
	seenInitial := 0
	for seenInitial < 16 {
		select {
		case <-seqCh:
			seenInitial++
		case <-deadline:
			t.Fatalf("only received %d initial events over SSE", seenInitial)
		}
	}
	if _, err := d.Action(context.Background(), contract.ActionRequest{Page: "live", TargetType: "run", TargetID: "1282", Action: "run.cancel"}); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	var sawNew bool
	for !sawNew {
		select {
		case seq := <-seqCh:
			if seq >= 17 {
				sawNew = true
			}
		case <-deadline:
			t.Fatal("did not receive followed event over SSE")
		}
	}
	cancel()
	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("Stream returned error after cancel: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Stream did not exit after context cancel")
	}
}
