package harness

import (
	"sort"
	"strings"
)

// Tools 是当前步骤真正下发给模型的一小份工具表。
// 提示词分段按它决定是否出现，避免教模型用这次没给的工具。
type Tools map[string]bool

// HasAny 判断这一组工具里是否至少有一个可见。
func (t Tools) HasAny(names ...string) bool {
	for _, n := range names {
		if t[n] {
			return true
		}
	}
	return false
}

// Section 一段系统提示词；When 为空表示总是出现。
type Section struct {
	Name  string
	Order int
	Text  string
	When  func(Tools) bool
}

// Prompt 按顺序拼接非空分段，空段直接消失。
type Prompt struct {
	sections []Section
}

// Add 追加一段；相同名字的段会替换旧的，避免重复输出。
func (p *Prompt) Add(sec Section) {
	for i := range p.sections {
		if p.sections[i].Name == sec.Name {
			p.sections[i] = sec
			return
		}
	}
	p.sections = append(p.sections, sec)
}

// AddText 是 Add 的简写；text 为空时仍然登记，渲染时会被自然跳过。
func (p *Prompt) AddText(name string, order int, text string, when func(Tools) bool) {
	p.Add(Section{Name: name, Order: order, Text: text, When: when})
}

// Render 按 Order 升序、同序按名字拼出系统提示词。
func (p *Prompt) Render(tools Tools) string {
	secs := make([]Section, len(p.sections))
	copy(secs, p.sections)
	sort.SliceStable(secs, func(i, j int) bool {
		if secs[i].Order != secs[j].Order {
			return secs[i].Order < secs[j].Order
		}
		return secs[i].Name < secs[j].Name
	})
	var parts []string
	for _, sec := range secs {
		if sec.When != nil && !sec.When(tools) {
			continue
		}
		text := strings.TrimSpace(sec.Text)
		if text == "" {
			continue
		}
		parts = append(parts, text)
	}
	return strings.Join(parts, "\n\n")
}
