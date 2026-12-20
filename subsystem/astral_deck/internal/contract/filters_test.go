package contract

import (
	"testing"
	"time"
)

func TestLevelRankOrder(t *testing.T) {
	order := []string{LevelFatal, LevelError, LevelWarn, LevelInfo, LevelDebug, LevelTrace}
	for i := 0; i < len(order)-1; i++ {
		if LevelRank(order[i]) <= LevelRank(order[i+1]) {
			t.Fatalf("rank(%s)=%d should exceed rank(%s)=%d", order[i], LevelRank(order[i]), order[i+1], LevelRank(order[i+1]))
		}
	}
	if LevelRank("ERROR") != LevelRank(LevelError) || LevelRank("error") != LevelRank(LevelError) {
		t.Fatalf("level comparison must be case-insensitive")
	}
	if LevelRank("verbose") >= LevelRank(LevelTrace) {
		t.Fatalf("unknown level must rank below trace")
	}
}

func sampleEvent() LogEvent {
	return LogEvent{
		ID: "evt-1", Seq: 7, Level: LevelWarn, Code: "STEP_WAIT_TIMEOUT", Component: "agent/月华",
		Message: "等待工具返回超时 1.2s", RunID: "1282", StepID: "step-4", AgentID: "月华", ModelID: "qwen-4",
		Attrs: map[string]any{"attempt": 2, "note": "SlowTool"}, Payload: "stack:\n  line=42\ntoken=hidden",
		PayloadLines: 3, Important: true, Timestamp: time.Date(2026, 12, 19, 17, 42, 0, 0, time.UTC),
	}
}

func TestLogQueryMatchesFilters(t *testing.T) {
	ev := sampleEvent()
	since := ev.Timestamp.Add(-time.Second)
	until := ev.Timestamp
	cases := []struct {
		name string
		q    LogQuery
		want bool
	}{
		{"empty", LogQuery{}, true},
		{"ids match", LogQuery{IDs: []string{"other", "evt-1"}}, true},
		{"ids miss", LogQuery{IDs: []string{"other"}}, false},
		{"run", LogQuery{RunID: "1282"}, true},
		{"run miss", LogQuery{RunID: "1281"}, false},
		{"step", LogQuery{StepID: "step-4"}, true},
		{"step miss", LogQuery{StepID: "step-5"}, false},
		{"agent", LogQuery{AgentID: "月华"}, true},
		{"agent miss", LogQuery{AgentID: "琉璃"}, false},
		{"model", LogQuery{ModelID: "qwen-4"}, true},
		{"model miss", LogQuery{ModelID: "qwen-image-2.1"}, false},
		{"component", LogQuery{Component: "agent/月华"}, true},
		{"component miss", LogQuery{Component: "runtime/model"}, false},
		{"code", LogQuery{Code: "STEP_WAIT_TIMEOUT"}, true},
		{"code miss", LogQuery{Code: "MODEL_LOAD_DONE"}, false},
		{"important", LogQuery{ImportantOnly: true}, true},
		{"levels hit", LogQuery{Levels: []string{"warn"}}, true},
		{"levels miss", LogQuery{Levels: []string{"INFO", "ERROR"}}, false},
		{"min level equal", LogQuery{MinLevel: LevelWarn}, true},
		{"min level higher", LogQuery{MinLevel: LevelError}, false},
		{"min level lower", LogQuery{MinLevel: LevelInfo}, true},
		{"since boundary inclusive", LogQuery{Since: &since}, true},
		{"until boundary inclusive", LogQuery{Until: &until}, true},
		{"since after", LogQuery{Since: timePtr(ev.Timestamp.Add(time.Second))}, false},
		{"until before", LogQuery{Until: timePtr(ev.Timestamp.Add(-time.Second))}, false},
		{"text message", LogQuery{Text: "工具返回"}, true},
		{"text code lower", LogQuery{Text: "step_wait_timeout"}, true},
		{"text component", LogQuery{Text: "月华"}, true},
		{"text attr key value", LogQuery{Text: "slowtool 2"}, true},
		{"text payload", LogQuery{Text: "line=42"}, true},
		{"text multiple terms", LogQuery{Text: "qwen-4 超时"}, true},
		{"text miss", LogQuery{Text: "qwen-4 不存在"}, false},
		{"combined pass", LogQuery{RunID: "1282", MinLevel: LevelWarn, ImportantOnly: true, Text: "attempt"}, true},
		{"combined fail", LogQuery{RunID: "1282", MinLevel: LevelError}, false},
		{"after seq before", LogQuery{AfterSeq: 6}, true},
		{"after seq equal", LogQuery{AfterSeq: 7}, false},
		{"after seq past", LogQuery{AfterSeq: 8}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.q.Matches(ev); got != tc.want {
				t.Fatalf("Matches()=%v want %v (query=%+v)", got, tc.want, tc.q)
			}
		})
	}
}

func TestMatchesImportantFalseRejected(t *testing.T) {
	ev := sampleEvent()
	ev.Important = false
	if (LogQuery{ImportantOnly: true}).Matches(ev) {
		t.Fatalf("ImportantOnly must reject non-important events")
	}
}

func timePtr(t time.Time) *time.Time { return &t }

func TestCloneDoesNotShareAttrs(t *testing.T) {
	ev := sampleEvent()
	cp := ev.Clone()
	cp.Attrs["attempt"] = 99
	if ev.Attrs["attempt"] != 2 {
		t.Fatalf("Clone shared attrs map: original mutated to %v", ev.Attrs["attempt"])
	}
	ev2 := sampleEvent()
	ev2.Attrs = nil
	if cp2 := ev2.Clone(); cp2.Attrs != nil {
		t.Fatalf("nil attrs must stay nil")
	}
}

func TestStringValue(t *testing.T) {
	cases := []struct {
		in   any
		want string
	}{
		{nil, "—"},
		{"abc", "abc"},
		{true, "true"},
		{false, "false"},
		{float64(40), "40"},
		{float64(1.5), "1.5"},
		{int(3), "3"},
		{int64(1234567890), "1234567890"},
		{[]string{"a", "b"}, `["a","b"]`},
	}
	for _, tc := range cases {
		if got := StringValue(tc.in); got != tc.want {
			t.Fatalf("StringValue(%#v)=%q want %q", tc.in, got, tc.want)
		}
	}
}
