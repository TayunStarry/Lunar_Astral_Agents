package logcore

import (
	"archive/zip"
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"LunarSubsystem/AstralDeck/internal/contract"
)

const exportSchema = "astral-export/v1"

type exportManifest struct {
	Schema         string            `json:"schema"`
	Contract       string            `json:"contract"`
	Tool           string            `json:"tool"`
	Scope          string            `json:"scope"`
	Selection      string            `json:"selection"`
	Format         string            `json:"format"`
	Redaction      string            `json:"redaction"`
	IncludePayload bool              `json:"include_payload"`
	Query          contract.LogQuery `json:"query"`
	GeneratedAt    time.Time         `json:"generated_at"`
	RecordCount    int               `json:"record_count"`
	EventsSHA256   string            `json:"events_sha256,omitempty"`
	FileSHA256     string            `json:"file_sha256,omitempty"`
	SizeBytes      int64             `json:"size_bytes,omitempty"`
}

type exportState struct {
	job    contract.ExportJob
	cancel context.CancelFunc
	done   chan struct{}
}

// ExportManager runs exports in the background, surviving the TUI session.
type ExportManager struct {
	mu       sync.Mutex
	store    *Store
	dir      string
	snapshot func() *contract.Snapshot
	now      func() time.Time
	jobs     map[string]*exportState
	order    []string
	seq      uint64
}

func NewExportManager(store *Store, dir string, snapshot func() *contract.Snapshot) *ExportManager {
	if dir == "" {
		dir = filepath.Join("local_data", "exports")
	}
	return &ExportManager{
		store:    store,
		dir:      dir,
		snapshot: snapshot,
		now:      time.Now,
		jobs:     make(map[string]*exportState),
	}
}

// Start snapshots the matching event set and launches a background export job.
func (m *ExportManager) Start(_ context.Context, spec contract.ExportSpec) (contract.ExportJob, error) {
	format := strings.ToLower(strings.TrimSpace(spec.Format))
	if format == "" {
		format = "jsonl"
	}
	switch format {
	case "jsonl", "log", "md", "zip":
	default:
		return contract.ExportJob{}, fmt.Errorf("不支持的导出格式: %s", format)
	}
	spec.Format = format
	if spec.Selection == "" {
		spec.Selection = "filtered"
	}
	if spec.Redaction == "" {
		spec.Redaction = "redact"
	}
	if spec.Redaction != "raw" && spec.Redaction != "redact" {
		return contract.ExportJob{}, fmt.Errorf("不支持的脱敏模式: %s", spec.Redaction)
	}
	q := spec.Query
	q.Limit, q.Offset, q.Tail = 0, 0, false
	events := m.store.QueryAll(q)
	spec.Query = q

	now := m.now()
	m.mu.Lock()
	m.seq++
	id := fmt.Sprintf("exp-%s-%04d", now.Format("20060102-150405"), m.seq)
	ctx, cancel := context.WithCancel(context.Background())
	st := &exportState{
		job: contract.ExportJob{
			ID:        id,
			Format:    format,
			State:     "queued",
			Total:     len(events),
			StartedAt: now,
			Scope:     spec.ScopeLabel,
			Redaction: spec.Redaction,
		},
		cancel: cancel,
		done:   make(chan struct{}),
	}
	m.jobs[id] = st
	m.order = append(m.order, id)
	job := st.job
	m.mu.Unlock()

	go m.run(ctx, id, spec, events)
	return job, nil
}

func (m *ExportManager) run(ctx context.Context, id string, spec contract.ExportSpec, events []contract.LogEvent) {
	st := m.getState(id)
	if st == nil {
		return
	}
	defer close(st.done)
	defer st.cancel()
	m.update(id, func(j *contract.ExportJob) {
		j.State = "running"
		j.StartedAt = m.now()
	})

	destDir := spec.Destination
	if strings.TrimSpace(destDir) == "" {
		destDir = m.dir
	}
	absDir, err := filepath.Abs(destDir)
	if err != nil {
		absDir = destDir
	}
	jobDir := absDir
	if err := os.MkdirAll(jobDir, 0o755); err != nil {
		m.finish(id, "", "", 0, err)
		return
	}
	scope := sanitizeScope(spec.ScopeLabel)
	short := id
	if idx := strings.LastIndex(id, "-"); idx >= 0 && idx+1 < len(id) {
		short = id[idx+1:]
	}
	ext := map[string]string{"jsonl": ".jsonl", "log": ".log", "md": ".md", "zip": ".zip"}[spec.Format]
	base := fmt.Sprintf("%s_%s_%s%s", m.now().Format("20060102-150405"), scope, short, ext)
	finalPath := filepath.Join(jobDir, base)
	progress := func(done int) {
		m.update(id, func(j *contract.ExportJob) {
			j.Processed = done
			if j.Total > 0 {
				j.Progress = float64(done) / float64(j.Total)
				if j.Progress > 1 {
					j.Progress = 1
				}
			}
		})
	}

	var sha string
	var size int64
	var err2 error
	switch spec.Format {
	case "zip":
		sha, size, err2 = m.writeZip(ctx, finalPath, spec, events, progress)
	default:
		sha, size, err2 = m.writeSingle(ctx, finalPath, spec, events, progress)
	}
	if err2 != nil {
		m.finish(id, "", "", 0, err2)
		return
	}
	m.finish(id, finalPath, sha, size, nil)
}

func (m *ExportManager) finish(id, path, sha string, size int64, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.jobs[id]
	if st == nil {
		return
	}
	st.job.FinishedAt = m.now()
	if err != nil {
		if errors.Is(err, context.Canceled) {
			st.job.State = "cancelled"
			st.job.Error = "导出已取消"
		} else {
			st.job.State = "failed"
			st.job.Error = err.Error()
		}
		return
	}
	st.job.State = "done"
	st.job.Progress = 1
	st.job.Path = path
	st.job.SHA256 = sha
	st.job.SizeBytes = size
	st.job.Error = ""
}

func (m *ExportManager) update(id string, fn func(*contract.ExportJob)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if st := m.jobs[id]; st != nil {
		fn(&st.job)
	}
}

func (m *ExportManager) getState(id string) *exportState {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.jobs[id]
}

func (m *ExportManager) List() []contract.ExportJob {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]contract.ExportJob, 0, len(m.order))
	for _, id := range m.order {
		if st := m.jobs[id]; st != nil {
			out = append(out, st.job)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].StartedAt.After(out[j].StartedAt) })
	return out
}

func (m *ExportManager) Get(id string) (contract.ExportJob, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.jobs[id]
	if st == nil {
		return contract.ExportJob{}, false
	}
	return st.job, true
}

func (m *ExportManager) Cancel(id string) error {
	m.mu.Lock()
	st := m.jobs[id]
	m.mu.Unlock()
	if st == nil {
		return fmt.Errorf("导出任务不存在: %s", id)
	}
	st.cancel()
	return nil
}

// Wait blocks until the job reaches a terminal state or ctx ends.
func (m *ExportManager) Wait(ctx context.Context, id string) (contract.ExportJob, error) {
	st := m.getState(id)
	if st == nil {
		return contract.ExportJob{}, fmt.Errorf("导出任务不存在: %s", id)
	}
	select {
	case <-st.done:
		job, ok := m.Get(id)
		if !ok {
			return contract.ExportJob{}, fmt.Errorf("导出任务不存在: %s", id)
		}
		if job.State == "failed" || job.State == "cancelled" {
			return job, errors.New(job.Error)
		}
		return job, nil
	case <-ctx.Done():
		return contract.ExportJob{}, ctx.Err()
	}
}

// Close cancels and waits for all running jobs; used by gateway shutdown/tests.
func (m *ExportManager) Close() {
	m.mu.Lock()
	states := make([]*exportState, 0, len(m.jobs))
	for _, st := range m.jobs {
		states = append(states, st)
	}
	m.mu.Unlock()
	for _, st := range states {
		st.cancel()
	}
	for _, st := range states {
		<-st.done
	}
}

func sanitizeScope(s string) string {
	s = strings.TrimSpace(strings.ToLower(s))
	if s == "" {
		return "logs"
	}
	var b strings.Builder
	lastDash := false
	for _, r := range s {
		ok := (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')
		if ok {
			b.WriteRune(r)
			lastDash = false
		} else if !lastDash && b.Len() > 0 && b.Len() < 32 {
			b.WriteByte('-')
			lastDash = true
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "logs"
	}
	if len(out) > 32 {
		out = out[:32]
	}
	return out
}

func (m *ExportManager) writeSingle(ctx context.Context, finalPath string, spec contract.ExportSpec, events []contract.LogEvent, progress func(int)) (sha string, size int64, err error) {
	tmp := finalPath + ".part"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return "", 0, err
	}
	cleanup := true
	defer func() {
		_ = f.Close()
		if cleanup {
			_ = os.Remove(tmp)
		}
	}()
	bw := bufio.NewWriterSize(f, 64*1024)
	switch spec.Format {
	case "jsonl":
		err = writeJSONLEvents(ctx, bw, spec, events, progress)
	case "log":
		err = writeTextEvents(ctx, bw, spec, events, progress)
	case "md":
		err = writeMarkdown(ctx, bw, spec, events, progress)
	default:
		err = fmt.Errorf("unknown format %q", spec.Format)
	}
	if err != nil {
		return "", 0, err
	}
	if err = bw.Flush(); err != nil {
		return "", 0, err
	}
	if err = f.Sync(); err != nil {
		return "", 0, err
	}
	if err = f.Close(); err != nil {
		return "", 0, err
	}
	sha, size, err = hashFile(tmp)
	if err != nil {
		return "", 0, err
	}
	manifest := m.makeManifest(spec, events, sha, size)
	manifestPath := finalPath + ".manifest.json"
	manifestTmp := manifestPath + ".part"
	if err := writeJSONFileAtomicPart(manifestTmp, manifest); err != nil {
		return "", 0, err
	}
	if err := os.Rename(tmp, finalPath); err != nil {
		_ = os.Remove(manifestTmp)
		return "", 0, err
	}
	if err := os.Rename(manifestTmp, manifestPath); err != nil {
		_ = os.Remove(finalPath)
		_ = os.Remove(manifestTmp)
		return "", 0, err
	}
	cleanup = false
	return sha, size, nil
}

func (m *ExportManager) makeManifest(spec contract.ExportSpec, events []contract.LogEvent, fileSHA string, size int64) exportManifest {
	return exportManifest{
		Schema:         exportSchema,
		Contract:       contract.SchemaVersion,
		Tool:           "astral",
		Scope:          spec.ScopeLabel,
		Selection:      spec.Selection,
		Format:         spec.Format,
		Redaction:      spec.Redaction,
		IncludePayload: spec.IncludePayload,
		Query:          spec.Query,
		GeneratedAt:    m.now(),
		RecordCount:    len(events),
		FileSHA256:     fileSHA,
		SizeBytes:      size,
	}
}

func writeJSONFileAtomicPart(tmp string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(b, '\n')); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func preparedEvent(ev contract.LogEvent, spec contract.ExportSpec) contract.LogEvent {
	out, _ := RedactEvent(ev, spec.Redaction)
	if !spec.IncludePayload {
		out.Payload = ""
		out.PayloadLines = 0
	}
	return out
}

func writeJSONLEvents(ctx context.Context, w io.Writer, spec contract.ExportSpec, events []contract.LogEvent, progress func(int)) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	for i, ev := range events {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := enc.Encode(preparedEvent(ev, spec)); err != nil {
			return err
		}
		progress(i + 1)
	}
	return nil
}

func writeTextEvents(ctx context.Context, w io.Writer, spec contract.ExportSpec, events []contract.LogEvent, progress func(int)) error {
	for i, ev := range events {
		if err := ctx.Err(); err != nil {
			return err
		}
		ev = preparedEvent(ev, spec)
		if _, err := fmt.Fprintf(w, "%s %-5s [%s] %s %s\n", ev.Timestamp.Format(time.RFC3339Nano), ev.Level, ev.Component, ev.Code, ev.Message); err != nil {
			return err
		}
		if ev.RunID != "" || ev.StepID != "" || ev.AgentID != "" || ev.ModelID != "" {
			ids := make([]string, 0, 4)
			if ev.RunID != "" {
				ids = append(ids, "run="+ev.RunID)
			}
			if ev.StepID != "" {
				ids = append(ids, "step="+ev.StepID)
			}
			if ev.AgentID != "" {
				ids = append(ids, "agent="+ev.AgentID)
			}
			if ev.ModelID != "" {
				ids = append(ids, "model="+ev.ModelID)
			}
			if _, err := fmt.Fprintf(w, "  %s\n", strings.Join(ids, " ")); err != nil {
				return err
			}
		}
		if ev.DurationMs > 0 {
			if _, err := fmt.Fprintf(w, "  duration_ms=%d\n", ev.DurationMs); err != nil {
				return err
			}
		}
		if ev.Important {
			if _, err := fmt.Fprintf(w, "  important=%s\n", ev.ImportantReason); err != nil {
				return err
			}
		}
		keys := make([]string, 0, len(ev.Attrs))
		for k := range ev.Attrs {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if _, err := fmt.Fprintf(w, "  %s=%s\n", k, contract.StringValue(ev.Attrs[k])); err != nil {
				return err
			}
		}
		if ev.Payload != "" {
			if _, err := fmt.Fprintf(w, "  payload |\n%s\n", indentLines(ev.Payload, "    ")); err != nil {
				return err
			}
		}
		if _, err := fmt.Fprintln(w); err != nil {
			return err
		}
		progress(i + 1)
	}
	return nil
}

func writeMarkdown(ctx context.Context, w io.Writer, spec contract.ExportSpec, events []contract.LogEvent, progress func(int)) error {
	prepared := make([]contract.LogEvent, 0, len(events))
	counts := map[string]int{}
	important := make([]contract.LogEvent, 0)
	for _, ev := range events {
		pe := preparedEvent(ev, spec)
		prepared = append(prepared, pe)
		counts[pe.Level]++
		if pe.Important {
			important = append(important, pe)
		}
	}
	if _, err := fmt.Fprintf(w, "# Astral Deck 日志导出\n\n"); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "- 范围：%s\n- 选择：%s\n- 格式：%s\n- 脱敏：%s\n- 事件总数：%d\n- 生成时间：%s\n\n", spec.ScopeLabel, spec.Selection, spec.Format, spec.Redaction, len(prepared), time.Now().Format(time.RFC3339)); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "## 级别统计\n\n| 级别 | 数量 |\n|---|---:|\n"); err != nil {
		return err
	}
	for _, lv := range []string{contract.LevelFatal, contract.LevelError, contract.LevelWarn, contract.LevelInfo, contract.LevelDebug, contract.LevelTrace} {
		if counts[lv] > 0 {
			if _, err := fmt.Fprintf(w, "| %s | %d |\n", lv, counts[lv]); err != nil {
				return err
			}
		}
	}
	if _, err := fmt.Fprintf(w, "\n## 重点事件（%d）\n\n", len(important)); err != nil {
		return err
	}
	for _, ev := range important {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, err := fmt.Fprintf(w, "### %s %s `%s`\n\n%s\n\n- 组件：%s\n- 原因：%s\n", ev.Timestamp.Format("15:04:05"), ev.Level, ev.Code, ev.Message, ev.Component, ev.ImportantReason); err != nil {
			return err
		}
		if len(ev.Attrs) > 0 {
			if b, err := json.MarshalIndent(ev.Attrs, "", "  "); err == nil {
				if _, err := fmt.Fprintf(w, "- 字段：`%s`\n", strings.ReplaceAll(string(b), "\n", " ")); err != nil {
					return err
				}
			}
		}
		if ev.Payload != "" {
			if _, err := fmt.Fprintf(w, "\n```text\n%s\n```\n", ev.Payload); err != nil {
				return err
			}
		}
		if _, err := fmt.Fprintln(w); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintf(w, "## 时间线（全部 %d 条）\n\n", len(prepared)); err != nil {
		return err
	}
	for i, ev := range prepared {
		if err := ctx.Err(); err != nil {
			return err
		}
		mark := ""
		if ev.Important {
			mark = " !"
		}
		if _, err := fmt.Fprintf(w, "- `%s` %s%s **%s** [%s] %s\n", ev.Timestamp.Format("15:04:05.000"), ev.Level, mark, ev.Code, ev.Component, ev.Message); err != nil {
			return err
		}
		progress(i + 1)
	}
	return nil
}

func (m *ExportManager) writeZip(ctx context.Context, finalPath string, spec contract.ExportSpec, events []contract.LogEvent, progress func(int)) (sha string, size int64, err error) {
	tmp := finalPath + ".part"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_RDWR, 0o644)
	if err != nil {
		return "", 0, err
	}
	cleanup := true
	defer func() {
		_ = f.Close()
		if cleanup {
			_ = os.Remove(tmp)
		}
	}()
	zw := zip.NewWriter(f)
	add := func(name string, data []byte) error {
		h := &zip.FileHeader{Name: name, Method: zip.Deflate, Modified: m.now()}
		w, err := zw.CreateHeader(h)
		if err != nil {
			return err
		}
		_, err = w.Write(data)
		return err
	}
	hasher := sha256.New()
	ew, err := zw.CreateHeader(&zip.FileHeader{Name: "events.jsonl", Method: zip.Deflate, Modified: m.now()})
	if err != nil {
		return "", 0, err
	}
	ew = io.MultiWriter(ew, hasher)
	enc := json.NewEncoder(ew)
	enc.SetEscapeHTML(false)
	for i, ev := range events {
		if err := ctx.Err(); err != nil {
			_ = zw.Close()
			return "", 0, err
		}
		if err := enc.Encode(preparedEvent(ev, spec)); err != nil {
			_ = zw.Close()
			return "", 0, err
		}
		progress(i + 1)
	}
	eventsSHA := hex.EncodeToString(hasher.Sum(nil))

	var snap contract.Snapshot
	if m.snapshot != nil {
		if s := m.snapshot(); s != nil {
			snap = *s
		}
	}
	snap.Config = RedactConfig(snap.Config, spec.Redaction)
	if snap.Schema == "" {
		snap.Schema = contract.SchemaVersion
	}
	snapJSON, _ := json.MarshalIndent(snap, "", "  ")
	if err := add("snapshot.json", append(snapJSON, '\n')); err != nil {
		_ = zw.Close()
		return "", 0, err
	}
	var cfg strings.Builder
	cfg.WriteString("# Effective configuration (redacted when redaction=redact)\n")
	for _, entry := range snap.Config {
		val := contract.StringValue(entry.Value)
		if entry.Secret {
			val = maskedValue
		}
		fmt.Fprintf(&cfg, "%s = %s   # source=%s effect=%s\n", entry.Path, val, entry.Source, entry.Effect)
	}
	if err := add("config.txt", []byte(cfg.String())); err != nil {
		_ = zw.Close()
		return "", 0, err
	}
	var metrics strings.Builder
	cw := csv.NewWriter(&metrics)
	_ = cw.Write([]string{"gpu_used_mib", "gpu_total_mib", "ram_used_mib", "ram_total_mib", "cpu_percent", "tokens_per_sec", "ttft_ms", "p95_ms", "kv_hit_rate", "error_rate", "window_errors"})
	_ = cw.Write([]string{
		strconv.Itoa(snap.Metrics.GPUUsedMiB), strconv.Itoa(snap.Metrics.GPUTotalMiB),
		strconv.Itoa(snap.Metrics.RAMUsedMiB), strconv.Itoa(snap.Metrics.RAMTotalMiB),
		strconv.FormatFloat(snap.Metrics.CPUPercent, 'f', 1, 64),
		strconv.FormatFloat(snap.Metrics.TokensPerSec, 'f', 1, 64),
		strconv.FormatFloat(snap.Metrics.TTFTMs, 'f', 1, 64),
		strconv.FormatFloat(snap.Metrics.P95Ms, 'f', 1, 64),
		strconv.FormatFloat(snap.Metrics.KVHitRate, 'f', 3, 64),
		strconv.FormatFloat(snap.Metrics.ErrorRate, 'f', 3, 64),
		strconv.Itoa(snap.Metrics.WindowErrors),
	})
	cw.Flush()
	if err := add("metrics.csv", []byte(metrics.String())); err != nil {
		_ = zw.Close()
		return "", 0, err
	}
	readme := "Astral Deck diagnostic bundle\n\n" +
		"events.jsonl  : complete filtered events (canonical)\n" +
		"snapshot.json : runtime snapshot (secrets masked when redaction=redact)\n" +
		"config.txt    : effective configuration\n" +
		"metrics.csv   : headline metrics\n" +
		"manifest.json : scope, counts and checksums\n"
	if err := add("README.txt", []byte(readme)); err != nil {
		_ = zw.Close()
		return "", 0, err
	}
	manifest := m.makeManifest(spec, events, "", 0)
	manifest.EventsSHA256 = eventsSHA
	manifest.FileSHA256 = ""
	mb, _ := json.MarshalIndent(manifest, "", "  ")
	if err := add("manifest.json", append(mb, '\n')); err != nil {
		_ = zw.Close()
		return "", 0, err
	}
	if err := zw.Close(); err != nil {
		return "", 0, err
	}
	if err := f.Sync(); err != nil {
		return "", 0, err
	}
	if err := f.Close(); err != nil {
		return "", 0, err
	}
	sha, size, err = hashFile(tmp)
	if err != nil {
		return "", 0, err
	}
	if err := os.Rename(tmp, finalPath); err != nil {
		return "", 0, err
	}
	cleanup = false
	return sha, size, nil
}

func hashFile(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

func indentLines(s, prefix string) string {
	lines := strings.Split(s, "\n")
	for i := range lines {
		lines[i] = prefix + lines[i]
	}
	return strings.Join(lines, "\n")
}
