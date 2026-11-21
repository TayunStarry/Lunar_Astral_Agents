package eventlog

import (
	"context"
	"testing"
)

// recLog 只把事件收进内存，供契约测试断言。
type recLog struct {
	events []Event
}

func (r *recLog) Append(_ context.Context, e Event) (int64, error) {
	e.Seq = int64(len(r.events) + 1)
	r.events = append(r.events, e)
	return e.Seq, nil
}

func (r *recLog) Since(context.Context, string, int64, int) ([]Event, error) { return nil, nil }
func (r *recLog) Tail(context.Context, string, int) ([]Event, error)         { return nil, nil }
func (r *recLog) Sessions(context.Context, int) ([]SessionSummary, error)    { return nil, nil }

func TestTurnStepEventsRecordAndProject(t *testing.T) {
	rec := &recLog{}
	prev := Default()
	SetDefault(rec)
	t.Cleanup(func() { SetDefault(prev) })

	TurnStart("office:123", "office:123#run-1")
	StepStart("office:123", "office:123#run-1", 1)
	StepEnd("office:123", "office:123#run-1", 1)
	TurnEnd("office:123", "office:123#run-1", "completed")

	if len(rec.events) != 4 {
		t.Fatalf("应写入 4 条事件，实际 %d", len(rec.events))
	}
	want := []string{"turn_start", "step_start", "step_end", "turn_end"}
	for i, typ := range want {
		if rec.events[i].Type != typ {
			t.Fatalf("第 %d 条应为 %s，实际 %s", i+1, typ, rec.events[i].Type)
		}
	}

	conv := ProjectConversation("office:123", rec.events)
	if len(conv.Turns) != 1 {
		t.Fatalf("应投影出 1 个回合，实际 %d", len(conv.Turns))
	}
	turn := conv.Turns[0]
	if turn.TurnID != "office:123#run-1" || turn.EndReason != "completed" {
		t.Fatalf("回合边界不对: %+v", turn)
	}
	if len(turn.Steps) != 1 || turn.Steps[0].Step != 1 {
		t.Fatalf("步骤投影不对: %+v", turn.Steps)
	}
}

func TestTurnEventEmptySessionIgnored(t *testing.T) {
	rec := &recLog{}
	prev := Default()
	SetDefault(rec)
	t.Cleanup(func() { SetDefault(prev) })

	TurnStart("", "t1")
	StepStart("", "t1", 1)
	if len(rec.events) != 0 {
		t.Fatalf("空 session 不应写事件，实际 %d", len(rec.events))
	}
}
