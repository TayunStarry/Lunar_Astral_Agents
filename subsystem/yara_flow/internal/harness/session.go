// Package harness 是 YaraFlow 内置的办公执行骨架：
// 会话事件、分段提示、工具注册表、待办、结构化结果、长输出落盘和交付物登记。
package harness

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Event 会话日志里的一条事件。只有 Append 会写入；读用于诊断与回放。
type Event struct {
	Seq  int64  `json:"seq"`
	At   int64  `json:"at"`
	Type string `json:"type"`
	Run  int    `json:"run,omitempty"`
	Step int    `json:"step,omitempty"`
	Data any    `json:"data,omitempty"`
}

// Session 是只追加的会话日志。
// 落盘失败不会打断任务：日志是旁路证据，不是执行前提。
type Session struct {
	mu     sync.Mutex
	path   string
	seq    int64
	run    int
	events []Event
}

// NewSession 创建会话；path 为空时只留内存。
// 已有日志时把历史事件读回内存，seq / run 都从最后一条继续，保证多次续跑不撞号。
func NewSession(path string) *Session {
	s := &Session{path: strings.TrimSpace(path)}
	if s.path != "" {
		s.Load()
	}
	return s
}

// Load 把日志里的历史事件读回内存；坏行跳过，返回读到的条数。
// 读失败不报错：会话日志是旁路证据，读不到就当没有历史。
func (s *Session) Load() int {
	if s.path == "" {
		return 0
	}
	f, err := os.Open(s.path)
	if err != nil {
		return 0
	}
	defer f.Close()

	s.mu.Lock()
	defer s.mu.Unlock()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	loaded := 0
	for sc.Scan() {
		var ev Event
		if err := json.Unmarshal(sc.Bytes(), &ev); err != nil {
			continue
		}
		s.events = append(s.events, ev)
		loaded++
		if ev.Seq > s.seq {
			s.seq = ev.Seq
		}
		if ev.Run > s.run {
			s.run = ev.Run
		}
	}
	return loaded
}

// BeginRun 标记一次新的任务段（续跑时 +1），返回段号。
func (s *Session) BeginRun() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.run++
	return s.run
}

// Append 记录一条事件并尽力落到 JSONL。
func (s *Session) Append(eventType string, data any) Event {
	return s.append(0, eventType, data)
}

// AppendStep 记录一条带步骤号的事件。
func (s *Session) AppendStep(step int, eventType string, data any) Event {
	return s.append(step, eventType, data)
}

func (s *Session) append(step int, eventType string, data any) Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seq++
	ev := Event{
		Seq:  s.seq,
		At:   time.Now().UnixMilli(),
		Type: strings.TrimSpace(eventType),
		Run:  s.run,
		Step: step,
		Data: data,
	}
	s.events = append(s.events, ev)
	s.write(ev)
	return ev
}

// Events 返回当前进程里记下的事件副本。
func (s *Session) Events() []Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Event, len(s.events))
	copy(out, s.events)
	return out
}

func (s *Session) write(ev Event) {
	if s.path == "" {
		return
	}
	if dir := filepath.Dir(s.path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return
		}
	}
	raw, err := json.Marshal(ev)
	if err != nil {
		return
	}
	f, err := os.OpenFile(s.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(append(raw, '\n'))
}

// lastEventSeq 读日志最后一条事件的 seq；坏行跳过。
func lastEventSeq(path string) int64 {
	f, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	var seq int64
	for sc.Scan() {
		var ev Event
		if err := json.Unmarshal(sc.Bytes(), &ev); err == nil && ev.Seq > seq {
			seq = ev.Seq
		}
	}
	return seq
}

// Projection 是从某一段会话事件里重建出来的交接事实。
// 只取能确定的事实（目标、结果卡、待办、交付、最近动作/失败），不重放完整消息，
// 避免把历史工具输出整段塞回上下文（那部分继续走 recall_step / spill）。
type Projection struct {
	Run          int
	Objective    string
	Verdict      string
	Summary      string
	Missing      []string
	TodosOpen    []string
	Deliverables []string
	RecentTools  []string
	Failures     []string
}

// IsZero 判断这段会话有没有可用于交接的信息。
func (p Projection) IsZero() bool {
	return strings.TrimSpace(p.Objective) == "" &&
		strings.TrimSpace(p.Summary) == "" &&
		len(p.Missing) == 0 &&
		len(p.TodosOpen) == 0 && len(p.Deliverables) == 0 &&
		len(p.RecentTools) == 0 && len(p.Failures) == 0
}

// ProjectRun 重建指定任务段（run<=0 时取最后一段）。
func (s *Session) ProjectRun(run int) Projection {
	s.mu.Lock()
	events := make([]Event, len(s.events))
	copy(events, s.events)
	s.mu.Unlock()

	if run <= 0 {
		for _, ev := range events {
			if ev.Run > run {
				run = ev.Run
			}
		}
	}
	p := Projection{Run: run}
	if run <= 0 {
		return p
	}
	for _, ev := range events {
		if ev.Run != run {
			continue
		}
		data := asMap(ev.Data)
		switch ev.Type {
		case "turn/start":
			p.Objective = asString(data["objective"])
		case "compaction/summary":
			if summary := asString(data["summary"]); summary != "" {
				p.Summary = summary
			}
		case "result/submitted", "result/forced":
			title := asString(data["title"])
			verdict := asString(data["verdict"])
			summary := asString(data["summary"])
			p.Verdict = verdict
			p.Summary = strings.TrimSpace(strings.Trim(title+"："+summary, "："))
			if missing := asStringList(data["missing"]); len(missing) > 0 {
				p.Missing = missing
			}
		case "todo/write":
			if open := asStringList(data["open"]); len(open) > 0 {
				p.TodosOpen = open
			}
		case "deliverable/presented":
			if files := filePaths(data["files"]); len(files) > 0 {
				p.Deliverables = files
			}
		case "tool/result":
			ok, _ := data["ok"].(bool)
			line := asString(data["tool"])
			out := asString(data["output"])
			if ok {
				line += "（成功）：" + firstLineOf(out)
				p.RecentTools = keepLast(p.RecentTools, line, 4)
			} else {
				line += "（失败）：" + firstLineOf(out)
				p.Failures = keepLast(p.Failures, line, 2)
			}
		}
	}
	return p
}

// ResumeNote 把重建出的事实压成一段可直接放进提示词的交接说明。
func (p Projection) ResumeNote() string {
	var parts []string
	if p.Objective != "" {
		parts = append(parts, "上次目标："+clipRunes(p.Objective, 300))
	}
	if p.Verdict != "" || p.Summary != "" {
		line := "上次结果：" + p.Verdict
		if p.Summary != "" {
			line += "（" + clipRunes(p.Summary, 300) + "）"
		}
		parts = append(parts, line)
	}
	if len(p.Missing) > 0 {
		parts = append(parts, "还欠："+clipRunes(strings.Join(p.Missing, "；"), 300))
	}
	if len(p.TodosOpen) > 0 {
		parts = append(parts, "还没做完："+clipRunes(strings.Join(p.TodosOpen, "；"), 300))
	}
	if len(p.Deliverables) > 0 {
		parts = append(parts, "已登记交付："+clipRunes(strings.Join(p.Deliverables, "、"), 200))
	}
	if len(p.Failures) > 0 {
		parts = append(parts, "最近失败："+strings.Join(p.Failures, "；"))
	}
	if len(p.RecentTools) > 0 {
		parts = append(parts, "最近动作："+strings.Join(p.RecentTools, "；"))
	}
	if len(parts) == 0 {
		return ""
	}
	return clipRunes(strings.Join(parts, "\n"), 1200)
}

func keepLast(list []string, v string, max int) []string {
	list = append(list, v)
	if len(list) > max {
		list = list[len(list)-max:]
	}
	return list
}

func firstLineOf(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		s = s[:i]
	}
	return clipRunes(strings.TrimSpace(s), 80)
}

// asMap 把事件数据统一成 map：内存里是 map[string]any，落盘再读回来可能是别的形态。
func asMap(v any) map[string]any {
	if m, ok := v.(map[string]any); ok {
		return m
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil
	}
	return m
}

func asString(v any) string {
	s, _ := v.(string)
	return strings.TrimSpace(s)
}

func asStringList(v any) []string {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	var out []string
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil
	}
	return out
}

// filePaths 从交付事件里取路径：内存里是 []PresentedFile，落盘后是 []any 对象。
func filePaths(v any) []string {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	var items []map[string]any
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil
	}
	var out []string
	for _, item := range items {
		if p, ok := item["path"].(string); ok && strings.TrimSpace(p) != "" {
			out = append(out, strings.TrimSpace(p))
		}
	}
	return out
}
