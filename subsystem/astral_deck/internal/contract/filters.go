package contract

import (
	"encoding/json"
	"strings"
	"time"
)

// LogQuery is shared by live log views, contextual log jumps and exports.
type LogQuery struct {
	Text          string     `json:"text,omitempty"`
	Levels        []string   `json:"levels,omitempty"`
	MinLevel      string     `json:"min_level,omitempty"`
	ImportantOnly bool       `json:"important_only,omitempty"`
	Since         *time.Time `json:"since,omitempty"`
	Until         *time.Time `json:"until,omitempty"`
	RunID         string     `json:"run_id,omitempty"`
	StepID        string     `json:"step_id,omitempty"`
	AgentID       string     `json:"agent_id,omitempty"`
	ModelID       string     `json:"model_id,omitempty"`
	Component     string     `json:"component,omitempty"`
	Code          string     `json:"code,omitempty"`
	IDs           []string   `json:"ids,omitempty"`
	AfterSeq      uint64     `json:"after_seq,omitempty"`
	Limit         int        `json:"limit,omitempty"`
	Offset        int        `json:"offset,omitempty"`
	Tail          bool       `json:"tail,omitempty"`
}

// LevelRank returns a comparable severity rank; unknown levels are below trace.
func LevelRank(level string) int {
	switch strings.ToUpper(level) {
	case LevelFatal:
		return 5
	case LevelError:
		return 4
	case LevelWarn:
		return 3
	case LevelInfo:
		return 2
	case LevelDebug:
		return 1
	case LevelTrace:
		return 0
	default:
		return -1
	}
}

// Matches reports whether one event satisfies the query filters (not paging).
func (q LogQuery) Matches(ev LogEvent) bool {
	if len(q.IDs) > 0 {
		found := false
		for _, id := range q.IDs {
			if ev.ID == id {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	if q.AfterSeq > 0 && ev.Seq <= q.AfterSeq {
		return false
	}
	if q.RunID != "" && ev.RunID != q.RunID {
		return false
	}
	if q.StepID != "" && ev.StepID != q.StepID {
		return false
	}
	if q.AgentID != "" && ev.AgentID != q.AgentID {
		return false
	}
	if q.ModelID != "" && ev.ModelID != q.ModelID {
		return false
	}
	if q.Component != "" && ev.Component != q.Component {
		return false
	}
	if q.Code != "" && ev.Code != q.Code {
		return false
	}
	if q.ImportantOnly && !ev.Important {
		return false
	}
	if len(q.Levels) > 0 {
		ok := false
		for _, lv := range q.Levels {
			if strings.EqualFold(lv, ev.Level) {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	if q.MinLevel != "" && LevelRank(ev.Level) < LevelRank(q.MinLevel) {
		return false
	}
	if q.Since != nil && ev.Timestamp.Before(*q.Since) {
		return false
	}
	if q.Until != nil && ev.Timestamp.After(*q.Until) {
		return false
	}
	if terms := strings.Fields(strings.ToLower(strings.TrimSpace(q.Text))); len(terms) > 0 {
		hay := strings.ToLower(ev.Message + " " + ev.Code + " " + ev.Component + " " + ev.AgentID + " " + ev.RunID + " " + ev.StepID + " " + ev.ModelID)
		if len(ev.Attrs) > 0 {
			if b, err := json.Marshal(ev.Attrs); err == nil {
				hay += " " + strings.ToLower(string(b))
			}
		}
		if ev.PayloadLines > 0 {
			hay += " " + strings.ToLower(ev.Payload)
		}
		for _, term := range terms {
			if !strings.Contains(hay, term) {
				return false
			}
		}
	}
	return true
}

// Clone returns a deep-enough copy for UI-side mutation without changing the store.
func (e LogEvent) Clone() LogEvent {
	out := e
	if e.Attrs != nil {
		out.Attrs = make(map[string]any, len(e.Attrs))
		for k, v := range e.Attrs {
			out.Attrs[k] = v
		}
	}
	return out
}

// StringValue formats a config value for display and comparison.
func StringValue(v any) string {
	if v == nil {
		return "—"
	}
	switch x := v.(type) {
	case string:
		return x
	case bool:
		if x {
			return "true"
		}
		return "false"
	case float64:
		if x == float64(int64(x)) {
			return jsonNumber(int64(x))
		}
		return jsonNumberFloat(x)
	case int:
		return jsonNumber(int64(x))
	case int64:
		return jsonNumber(x)
	default:
		if b, err := json.Marshal(x); err == nil {
			return string(b)
		}
		return "—"
	}
}

func jsonNumber(v int64) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func jsonNumberFloat(v float64) string {
	b, _ := json.Marshal(v)
	return string(b)
}
