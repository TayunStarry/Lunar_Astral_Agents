package logcore

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"LunarSubsystem/AstralDeck/internal/contract"
)

const (
	segmentPrefix        = "events-"
	segmentSuffix        = ".jsonl"
	defaultSegmentBytes  = 4 << 20
	defaultMaxBytes      = 64 << 20
	defaultRetentionDays = 7
	// retentionSweepInterval 运行期按天保留的巡检间隔（启动时另有一次立即清理）。
	retentionSweepInterval = time.Minute
)

// PersistOptions configures the optional disk layer behind a Store.
// RetentionDays <= 0 disables age-based retention; MaxBytes < 0 disables the
// total-size cap. Zero values choose production defaults.
type PersistOptions struct {
	Dir           string
	SegmentBytes  int64
	RetentionDays int
	MaxBytes      int64
	Now           func() time.Time
}

// PersistenceInfo is a read-only snapshot of the disk layer for health/status.
type PersistenceInfo struct {
	Enabled         bool   `json:"enabled"`
	Dir             string `json:"dir,omitempty"`
	SegmentBytes    int64  `json:"segment_bytes,omitempty"`
	RetentionDays   int    `json:"retention_days,omitempty"`
	MaxBytes        int64  `json:"max_bytes,omitempty"`
	Segments        int    `json:"segments"`
	Bytes           int64  `json:"bytes"`
	EarliestSeq     uint64 `json:"earliest_seq,omitempty"`
	LatestSeq       uint64 `json:"latest_seq,omitempty"`
	DroppedSegments int    `json:"dropped_segments,omitempty"`
	DroppedEvents   int    `json:"dropped_events,omitempty"`
	CorruptLines    int    `json:"corrupt_lines,omitempty"`
	LastError       string `json:"last_error,omitempty"`
	ActiveFile      string `json:"active_file,omitempty"`
}

type diskSegment struct {
	path     string
	name     string
	created  time.Time
	size     int64
	firstSeq uint64
	lastSeq  uint64
	count    int
	events   []contract.LogEvent
	corrupt  int
}

type diskPersistence struct {
	dir           string
	segmentBytes  int64
	retentionDays int
	maxBytes      int64
	now           func() time.Time

	segments        []*diskSegment
	file            *os.File
	curSize         int64
	totalBytes      int64
	earliestSeq     uint64
	droppedSegments int
	droppedEvents   int
	pendingSegments int
	pendingEvents   int
	pendingEarliest uint64
	corruptLines    int
	lastError       string
}

// NewPersistentStore opens (or creates) a segmented JSONL log directory,
// replays retained events with their original seq values, applies retention,
// and returns a Store whose future appends are persisted and fsynced.
func NewPersistentStore(opts PersistOptions) (*Store, error) {
	dir := strings.TrimSpace(opts.Dir)
	if dir == "" {
		return nil, errors.New("日志持久化目录不能为空")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("创建日志持久化目录失败: %w", err)
	}
	if opts.SegmentBytes <= 0 {
		opts.SegmentBytes = defaultSegmentBytes
	}
	if opts.MaxBytes == 0 {
		opts.MaxBytes = defaultMaxBytes
	}
	if opts.RetentionDays == 0 {
		opts.RetentionDays = defaultRetentionDays
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	p := &diskPersistence{
		dir:           dir,
		segmentBytes:  opts.SegmentBytes,
		retentionDays: opts.RetentionDays,
		maxBytes:      opts.MaxBytes,
		now:           opts.Now,
	}

	segs, err := scanSegments(dir)
	if err != nil {
		return nil, err
	}
	var maxSeqSeen uint64
	for _, seg := range segs {
		if seg.lastSeq > maxSeqSeen {
			maxSeqSeen = seg.lastSeq
		}
		p.corruptLines += scanCorruptLines(seg)
	}
	kept := p.pruneSegments(segs, maxSeqSeen)
	p.segments = kept
	var loaded []contract.LogEvent
	for _, seg := range kept {
		p.totalBytes += seg.size
		if p.earliestSeq == 0 && seg.firstSeq > 0 {
			p.earliestSeq = seg.firstSeq
		}
		loaded = append(loaded, seg.events...)
	}
	sort.SliceStable(loaded, func(i, j int) bool { return loaded[i].Seq < loaded[j].Seq })

	s := NewStore()
	s.restoreLocked(loaded, maxSeqSeen)
	s.disk = p
	s.stopLoop = make(chan struct{})
	s.loopDone = make(chan struct{})
	go s.retentionLoop()

	if p.droppedSegments > 0 || p.droppedEvents > 0 {
		first := p.earliestSeq
		msg := fmt.Sprintf("历史日志已按保留策略清理：%d 段 / %d 条事件不再可用", p.droppedSegments, p.droppedEvents)
		if first > 0 {
			msg += fmt.Sprintf("，当前最早可用 seq #%d", first)
		}
		msg += fmt.Sprintf("，新事件从 #%d 继续递增", s.LatestSeq()+1)
		s.Append(contract.LogEvent{
			Level:           contract.LevelWarn,
			Kind:            "state",
			Code:            "LOG_GAP_DETECTED",
			Component:       "logcore/disk",
			Message:         msg,
			Outcome:         "degraded",
			Important:       true,
			ImportantReason: "历史日志缺口",
			Attrs: map[string]any{
				"dropped_segments": p.droppedSegments,
				"dropped_events":   p.droppedEvents,
				"earliest_seq":     first,
				"retention_days":   p.retentionDays,
				"max_bytes":        p.maxBytes,
				"dir":              p.dir,
			},
		})
	}
	if p.corruptLines > 0 {
		s.Append(contract.LogEvent{
			Level:           contract.LevelWarn,
			Kind:            "state",
			Code:            "LOG_CORRUPT_SKIPPED",
			Component:       "logcore/disk",
			Message:         fmt.Sprintf("日志回放跳过 %d 行损坏记录（非完整 JSON 行）", p.corruptLines),
			Outcome:         "degraded",
			Important:       true,
			ImportantReason: "日志数据损坏",
			Attrs:           map[string]any{"corrupt_lines": p.corruptLines, "dir": p.dir},
		})
	}
	return s, nil
}

func scanSegments(dir string) ([]*diskSegment, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("读取日志持久化目录失败: %w", err)
	}
	var names []string
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		name := ent.Name()
		if strings.HasPrefix(name, segmentPrefix) && strings.HasSuffix(name, segmentSuffix) {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	out := make([]*diskSegment, 0, len(names))
	for _, name := range names {
		path := filepath.Join(dir, name)
		seg, err := readSegment(path, name)
		if err != nil {
			return nil, err
		}
		out = append(out, seg)
	}
	return out, nil
}

func readSegment(path, name string) (*diskSegment, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("读取日志分段元信息失败 (%s): %w", name, err)
	}
	seg := &diskSegment{
		path:    path,
		name:    name,
		created: segmentCreatedTime(name, info.ModTime()),
		size:    info.Size(),
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("打开日志分段失败 (%s): %w", name, err)
	}
	defer f.Close()
	scan := bufio.NewScanner(f)
	scan.Buffer(make([]byte, 64*1024), 8<<20)
	for scan.Scan() {
		line := strings.TrimSpace(scan.Text())
		if line == "" {
			continue
		}
		var ev contract.LogEvent
		if json.Unmarshal([]byte(line), &ev) != nil || ev.Seq == 0 {
			continue
		}
		if ev.Schema == "" {
			ev.Schema = "log/v1"
		}
		if ev.Level == "" {
			ev.Level = contract.LevelInfo
		}
		if ev.Payload != "" && ev.PayloadLines == 0 {
			ev.PayloadLines = strings.Count(ev.Payload, "\n") + 1
		}
		seg.events = append(seg.events, ev)
		seg.count++
		if seg.firstSeq == 0 || ev.Seq < seg.firstSeq {
			seg.firstSeq = ev.Seq
		}
		if ev.Seq > seg.lastSeq {
			seg.lastSeq = ev.Seq
		}
	}
	if err := scan.Err(); err != nil {
		seg.corrupt = -1
	}
	return seg, nil
}

func scanCorruptLines(seg *diskSegment) int {
	// readSegment stored only valid events; count the physical non-empty lines
	// that failed decoding by re-reading the file.
	if seg.corrupt < 0 {
		return 1
	}
	f, err := os.Open(seg.path)
	if err != nil {
		return 0
	}
	defer f.Close()
	scan := bufio.NewScanner(f)
	scan.Buffer(make([]byte, 64*1024), 8<<20)
	bad := 0
	for scan.Scan() {
		line := strings.TrimSpace(scan.Text())
		if line == "" {
			continue
		}
		var ev contract.LogEvent
		if json.Unmarshal([]byte(line), &ev) != nil || ev.Seq == 0 {
			bad++
		}
	}
	if bad == 0 && seg.count == 0 {
		return 0
	}
	return bad
}

func segmentCreatedTime(name string, fallback time.Time) time.Time {
	// events-<unixnano:20>-<startSeq:12>.jsonl
	rest := strings.TrimPrefix(name, segmentPrefix)
	rest = strings.TrimSuffix(rest, segmentSuffix)
	parts := strings.Split(rest, "-")
	if len(parts) >= 1 {
		if ns, err := parseInt64(parts[0]); err == nil && ns > 0 {
			return time.Unix(0, ns)
		}
	}
	return fallback
}

func parseInt64(s string) (int64, error) {
	var n int64
	if s == "" {
		return 0, errors.New("empty")
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0, errors.New("not a number")
		}
		n = n*10 + int64(r-'0')
	}
	return n, nil
}

func (p *diskPersistence) pruneSegments(segs []*diskSegment, maxSeqSeen uint64) []*diskSegment {
	now := p.now()
	cutoff := now.Add(-time.Duration(p.retentionDays) * 24 * time.Hour)
	kept := make([]*diskSegment, 0, len(segs))
	for _, seg := range segs {
		drop := false
		if p.retentionDays > 0 {
			ageAt := segmentCreatedTime(seg.name, seg.created)
			for _, ev := range seg.events {
				if ev.Timestamp.After(ageAt) {
					ageAt = ev.Timestamp
				}
			}
			if ageAt.Before(cutoff) {
				drop = true
			}
		}
		if drop {
			p.dropSegment(seg)
			continue
		}
		kept = append(kept, seg)
	}
	var total int64
	for _, seg := range kept {
		total += seg.size
	}
	for p.maxBytes > 0 && total > p.maxBytes && len(kept) > 1 {
		oldest := kept[0]
		kept = kept[1:]
		total -= oldest.size
		p.dropSegment(oldest)
	}
	p.totalBytes = 0
	return kept
}

// pruneExpiredLocked 按保留天数清理过期历史分段。正在写入的活动段始终保留；
// 被清理的段记入 dropped 计数并进入 pendingGap，由下一次 Store.Append/Sweep
// 落一条 LOG_GAP_DETECTED 告知缺口。
func (p *diskPersistence) pruneExpiredLocked(now time.Time) {
	if p.retentionDays <= 0 || len(p.segments) <= 1 {
		return
	}
	cutoff := now.Add(-time.Duration(p.retentionDays) * 24 * time.Hour)
	active := p.segments[len(p.segments)-1]
	kept := make([]*diskSegment, 0, len(p.segments))
	for _, seg := range p.segments {
		if seg == active {
			kept = append(kept, seg)
			continue
		}
		ageAt := segmentCreatedTime(seg.name, seg.created)
		for _, ev := range seg.events {
			if ev.Timestamp.After(ageAt) {
				ageAt = ev.Timestamp
			}
		}
		if ageAt.Before(cutoff) {
			p.totalBytes -= seg.size
			p.pendingSegments++
			p.pendingEvents += seg.count
			p.dropSegment(seg)
			continue
		}
		kept = append(kept, seg)
	}
	if len(kept) == len(p.segments) {
		return
	}
	p.segments = kept
	if len(kept) > 0 {
		p.earliestSeq = kept[0].firstSeq
		p.pendingEarliest = kept[0].firstSeq
	} else {
		p.earliestSeq = 0
		p.pendingEarliest = 0
	}
}

func (p *diskPersistence) dropSegment(seg *diskSegment) {
	p.droppedSegments++
	p.droppedEvents += seg.count
	_ = os.Remove(seg.path)
}

func segmentFileName(created time.Time, startSeq uint64) string {
	return fmt.Sprintf("%s%020d-%012d%s", segmentPrefix, created.UnixNano(), startSeq, segmentSuffix)
}

func (p *diskPersistence) rotateLocked(now time.Time, startSeq uint64) error {
	if p.file != nil {
		_ = p.file.Sync()
		_ = p.file.Close()
		p.file = nil
		p.curSize = 0
	}
	created := now
	for {
		name := segmentFileName(created, startSeq)
		path := filepath.Join(p.dir, name)
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err == nil {
			p.file = f
			p.curSize = 0
			seg := &diskSegment{path: path, name: name, created: created, firstSeq: startSeq, lastSeq: startSeq}
			p.segments = append(p.segments, seg)
			if p.earliestSeq == 0 {
				p.earliestSeq = startSeq
			}
			return nil
		}
		if os.IsExist(err) {
			created = created.Add(time.Nanosecond)
			continue
		}
		return err
	}
}

func (p *diskPersistence) appendLocked(ev contract.LogEvent, now time.Time) {
	line, err := json.Marshal(ev)
	if err != nil {
		p.lastError = "序列化日志事件失败: " + err.Error()
		return
	}
	line = append(line, '\n')
	if p.file == nil || (p.curSize > 0 && p.curSize+int64(len(line)) > p.segmentBytes) {
		if err := p.rotateLocked(now, ev.Seq); err != nil {
			p.lastError = "创建日志分段失败: " + err.Error()
			return
		}
	}
	n, err := p.file.Write(line)
	if err == nil {
		err = p.file.Sync()
	}
	if err != nil {
		p.lastError = "写入日志分段失败: " + err.Error()
		p.curSize += int64(n)
		p.totalBytes += int64(n)
		if seg := p.activeSegment(); seg != nil {
			seg.size += int64(n)
		}
		return
	}
	p.lastError = ""
	p.curSize += int64(len(line))
	p.totalBytes += int64(len(line))
	if seg := p.activeSegment(); seg != nil {
		seg.size += int64(len(line))
		seg.lastSeq = ev.Seq
		seg.count++
	}
	p.enforceMaxBytesLocked()
}

func (p *diskPersistence) activeSegment() *diskSegment {
	if len(p.segments) == 0 {
		return nil
	}
	return p.segments[len(p.segments)-1]
}

func (p *diskPersistence) enforceMaxBytesLocked() {
	if p.maxBytes <= 0 {
		return
	}
	for p.totalBytes > p.maxBytes && len(p.segments) > 1 {
		oldest := p.segments[0]
		p.segments = p.segments[1:]
		p.totalBytes -= oldest.size
		p.dropSegment(oldest)
		p.pendingSegments++
		p.pendingEvents += oldest.count
		if len(p.segments) > 0 {
			p.earliestSeq = p.segments[0].firstSeq
			p.pendingEarliest = p.segments[0].firstSeq
		} else {
			p.earliestSeq = 0
			p.pendingEarliest = 0
		}
	}
}

func (p *diskPersistence) takePendingGap() (segments, events int, earliest uint64) {
	segments, events, earliest = p.pendingSegments, p.pendingEvents, p.pendingEarliest
	p.pendingSegments, p.pendingEvents, p.pendingEarliest = 0, 0, 0
	return segments, events, earliest
}

func (p *diskPersistence) closeLocked() error {
	if p.file == nil {
		return nil
	}
	errSync := p.file.Sync()
	errClose := p.file.Close()
	p.file = nil
	p.curSize = 0
	if errClose != nil {
		return errClose
	}
	return errSync
}

func (p *diskPersistence) infoLocked() PersistenceInfo {
	info := PersistenceInfo{
		Enabled:         true,
		Dir:             p.dir,
		SegmentBytes:    p.segmentBytes,
		RetentionDays:   p.retentionDays,
		MaxBytes:        p.maxBytes,
		Segments:        len(p.segments),
		Bytes:           p.totalBytes,
		EarliestSeq:     p.earliestSeq,
		DroppedSegments: p.droppedSegments,
		DroppedEvents:   p.droppedEvents,
		CorruptLines:    p.corruptLines,
		LastError:       p.lastError,
	}
	if p.file != nil {
		info.ActiveFile = p.file.Name()
	}
	return info
}

// Persistence returns disk-layer status. Disabled for in-memory stores.
func (s *Store) Persistence() PersistenceInfo {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.disk == nil {
		return PersistenceInfo{Enabled: false, LatestSeq: s.seq}
	}
	info := s.disk.infoLocked()
	info.LatestSeq = s.seq
	return info
}

// Clear 清空内存中的全部日志事件，并删除已落盘的全部日志分段。
// 序号继续保持单调递增，避免已经按 seq 增量拉取的客户端漏掉清空后的新事件。
func (s *Store) Clear() (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	removed := len(s.events)
	s.events = nil
	s.byID = make(map[string]int)
	if s.disk == nil {
		return removed, nil
	}
	p := s.disk
	err := p.closeLocked()
	entries, readErr := os.ReadDir(p.dir)
	if readErr != nil && err == nil {
		err = readErr
	}
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		name := ent.Name()
		if !strings.HasPrefix(name, segmentPrefix) || !strings.HasSuffix(name, segmentSuffix) {
			continue
		}
		if rmErr := os.Remove(filepath.Join(p.dir, name)); rmErr != nil && !os.IsNotExist(rmErr) && err == nil {
			err = rmErr
		}
	}
	p.segments = nil
	p.curSize = 0
	p.totalBytes = 0
	p.earliestSeq = 0
	p.droppedSegments = 0
	p.droppedEvents = 0
	p.pendingSegments = 0
	p.pendingEvents = 0
	p.pendingEarliest = 0
	p.corruptLines = 0
	p.lastError = ""
	return removed, err
}

// Close syncs and closes the active segment (no-op for memory-only stores).
func (s *Store) Close() error {
	s.mu.Lock()
	var err error
	if s.disk != nil {
		err = s.disk.closeLocked()
	}
	s.mu.Unlock()
	if s.stopLoop != nil {
		s.stopOnce.Do(func() { close(s.stopLoop) })
		<-s.loopDone
	}
	return err
}

// restoreLocked loads persisted events while keeping their original seq/id.
// baseSeq carries the highest sequence ever seen (including pruned segments),
// so gaps remain visible and new events stay monotonic.
func (s *Store) restoreLocked(events []contract.LogEvent, baseSeq uint64) {
	seen := make(map[uint64]bool, len(events))
	maxSeq := baseSeq
	for _, ev := range events {
		if ev.Seq == 0 || seen[ev.Seq] {
			continue
		}
		if ev.Schema == "" {
			ev.Schema = "log/v1"
		}
		if ev.Level == "" {
			ev.Level = contract.LevelInfo
		}
		if ev.Payload != "" && ev.PayloadLines == 0 {
			ev.PayloadLines = strings.Count(ev.Payload, "\n") + 1
		}
		ev = ev.Clone()
		s.byID[ev.ID] = len(s.events)
		s.events = append(s.events, ev)
		seen[ev.Seq] = true
		if ev.Seq > maxSeq {
			maxSeq = ev.Seq
		}
		s.idSeq++
	}
	s.seq = maxSeq
}
