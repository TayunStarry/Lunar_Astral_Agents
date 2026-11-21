package harness

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Result 是 submit_result 的固定 schema。
// 这里只管结构与最小校验；业务侧再按自己的字段长度/路径规则清洗。
type Result struct {
	Title        string   `json:"title"`
	Summary      string   `json:"summary"`
	KeyPoints    []string `json:"key_points"`
	Feeling      string   `json:"feeling,omitempty"`
	Verdict      string   `json:"verdict"`
	Missing      []string `json:"missing,omitempty"`
	NextHint     string   `json:"next_hint,omitempty"`
	Artifacts    []string `json:"artifacts,omitempty"`
	Deliverables []string `json:"deliverables,omitempty"`
	Draft        string   `json:"draft,omitempty"`
	TargetGroup  string   `json:"target_group,omitempty"`
}

// ParseResult 解析并校验 submit_result 参数。
// 只有 title/summary/verdict 合格才算提交成功；不合格返回给模型重试。
func ParseResult(raw string) (*Result, error) {
	raw = normalizeResultRaw(raw)
	var out Result
	if err := json.Unmarshal([]byte(strings.TrimSpace(raw)), &out); err != nil {
		return nil, fmt.Errorf("参数不是合法 JSON：%v", err)
	}
	out.Title = clipRunes(strings.TrimSpace(out.Title), 30)
	out.Summary = clipRunes(strings.TrimSpace(out.Summary), 300)
	out.Feeling = clipRunes(strings.TrimSpace(out.Feeling), 60)
	out.NextHint = clipRunes(strings.TrimSpace(out.NextHint), 100)
	out.Draft = clipRunes(strings.TrimSpace(out.Draft), 300)
	out.TargetGroup = clipRunes(strings.TrimSpace(out.TargetGroup), 30)
	out.Verdict = normalizeVerdict(out.Verdict)
	// 说 done 又报缺项是自相矛盾：以 done 为准，别把"还欠什么"带进结果卡。
	if out.Verdict == "done" {
		out.Missing = nil
		out.NextHint = ""
	} else {
		out.Missing = clipList(out.Missing, 6, 120)
	}
	out.KeyPoints = clipList(out.KeyPoints, 4, 80)
	out.Artifacts = clipList(out.Artifacts, 8, 120)
	out.Deliverables = clipList(out.Deliverables, 3, 120)
	// 只有"什么结论都没给"才拒收；title / verdict 能补就补，不因为漏字段把整次提交退回去。
	if out.Summary == "" {
		out.Summary = out.Title
	}
	if out.Summary == "" {
		return nil, fmt.Errorf("summary 不能为空：说结果和产物，或说清楚卡在哪")
	}
	if out.Title == "" {
		out.Title = clipRunes(out.Summary, 30)
	}
	switch out.Verdict {
	case "done", "partial", "failed", "blocked":
	default:
		// 没给或写错完成判断时按"部分完成"记，交给后续验收补判；不能因此拒收整张结果卡。
		out.Verdict = "partial"
	}
	return &out, nil
}

// normalizeResultRaw 处理小模型常见的两类偏差：
//  1. 该给数组却给字符串（"a、b"）；
//  2. 驼峰字段名（keyPoints / nextHint / targetGroup）。
func normalizeResultRaw(raw string) string {
	var m map[string]json.RawMessage
	if err := json.Unmarshal([]byte(strings.TrimSpace(raw)), &m); err != nil {
		return raw
	}
	rename := func(from, to string) {
		if v, ok := m[from]; ok {
			if _, exists := m[to]; !exists {
				m[to] = v
			}
			delete(m, from)
		}
	}
	rename("keyPoints", "key_points")
	rename("nextHint", "next_hint")
	rename("targetGroup", "target_group")
	// 小模型常把产物写成 files / outputs，把"要交的文件"写成单数 deliverable。
	rename("files", "artifacts")
	rename("outputs", "artifacts")
	if v, ok := m["deliverable"]; ok {
		if _, exists := m["deliverables"]; !exists {
			m["deliverables"] = v
		}
		delete(m, "deliverable")
	}

	listKeys := []string{"key_points", "missing", "artifacts", "deliverables"}
	for _, key := range listKeys {
		v, ok := m[key]
		if !ok {
			continue
		}
		var s string
		if err := json.Unmarshal(v, &s); err != nil {
			continue
		}
		parts := splitList(s)
		b, err := json.Marshal(parts)
		if err != nil {
			continue
		}
		m[key] = b
	}
	b, err := json.Marshal(m)
	if err != nil {
		return raw
	}
	return string(b)
}

func normalizeVerdict(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "done", "success", "succeeded", "ok", "completed", "complete", "完成", "做完了":
		return "done"
	case "partial", "part", "in_progress", "doing", "部分", "做了一半":
		return "partial"
	case "failed", "fail", "error", "失败", "没做成":
		return "failed"
	case "blocked", "block", "waiting", "卡住", "缺资料", "等待":
		return "blocked"
	default:
		return strings.ToLower(strings.TrimSpace(s))
	}
}

func clipList(list []string, maxItems, maxRunes int) []string {
	var out []string
	for _, item := range list {
		item = clipRunes(strings.TrimSpace(item), maxRunes)
		if item == "" {
			continue
		}
		out = append(out, item)
		if len(out) >= maxItems {
			break
		}
	}
	return out
}

func splitList(raw string) []string {
	var out []string
	for _, p := range strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == '，' || r == '、' || r == ';' || r == '；' || r == '|' || r == '\n'
	}) {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}
