package ui

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gdamore/tcell/v2"
	"github.com/mattn/go-runewidth"
)

// Theme holds semantic tokens and degrades cleanly to monochrome/ASCII.
type Theme struct {
	NoColor       bool
	ASCII         bool
	NoMouse       bool
	ReducedMotion bool
	Fg            tcell.Color
	Muted         tcell.Color
	Border        tcell.Color
	Focus         tcell.Color
	Surface       tcell.Color
	Live          tcell.Color
	OK            tcell.Color
	Warn          tcell.Color
	Err           tcell.Color
	Info          tcell.Color
	Purple        tcell.Color
	Bg            tcell.Color
	Panel         tcell.Color
	Raised        tcell.Color
	HeaderBg      tcell.Color
	FooterBg      tcell.Color
	Accent        tcell.Color
	AccentInk     tcell.Color
	BorderFocus   tcell.Color
	SelectionBg   tcell.Color
}

// NewTheme 采用深海蓝黑底 + 青蓝强调色的高对比现代终端配色；
// NoColor 时全部退回默认前景，仅用 VT 属性表达层次。
func NewTheme(noColor, ascii bool) Theme {
	t := Theme{
		NoColor: noColor, ASCII: ascii,
		Fg:          tcell.GetColor("#DCE8F5"),
		Muted:       tcell.GetColor("#8195AE"),
		Border:      tcell.GetColor("#263A50"),
		Focus:       tcell.GetColor("#F1F8FF"),
		Surface:     tcell.GetColor("#1A2C3F"),
		Live:        tcell.GetColor("#5AD7E6"),
		OK:          tcell.GetColor("#63D29A"),
		Warn:        tcell.GetColor("#F0B75A"),
		Err:         tcell.GetColor("#F07178"),
		Info:        tcell.GetColor("#79A8FF"),
		Purple:      tcell.GetColor("#C49BE8"),
		Bg:          tcell.GetColor("#0A1119"),
		Panel:       tcell.GetColor("#101B27"),
		Raised:      tcell.GetColor("#162637"),
		HeaderBg:    tcell.GetColor("#0D1722"),
		FooterBg:    tcell.GetColor("#0D1722"),
		Accent:      tcell.GetColor("#5CC8FF"),
		AccentInk:   tcell.GetColor("#07131E"),
		BorderFocus: tcell.GetColor("#4FA8DB"),
		SelectionBg: tcell.GetColor("#1D4666"),
	}
	if noColor {
		t.Fg, t.Muted, t.Border, t.Focus, t.Surface = tcell.ColorDefault, tcell.ColorDefault, tcell.ColorDefault, tcell.ColorDefault, tcell.ColorDefault
		t.Live, t.OK, t.Warn, t.Err, t.Info, t.Purple = tcell.ColorDefault, tcell.ColorDefault, tcell.ColorDefault, tcell.ColorDefault, tcell.ColorDefault, tcell.ColorDefault
		t.Bg, t.Panel, t.Raised, t.HeaderBg, t.FooterBg = tcell.ColorDefault, tcell.ColorDefault, tcell.ColorDefault, tcell.ColorDefault, tcell.ColorDefault
		t.Accent, t.AccentInk, t.BorderFocus, t.SelectionBg = tcell.ColorDefault, tcell.ColorDefault, tcell.ColorDefault, tcell.ColorDefault
	}
	return t
}

func (t Theme) Base() tcell.Style {
	st := tcell.StyleDefault.Foreground(t.Fg)
	if !t.NoColor {
		st = st.Background(t.Bg)
	}
	return st
}

// PanelStyle 面板内容区底色。
func (t Theme) PanelStyle() tcell.Style {
	st := tcell.StyleDefault.Foreground(t.Fg)
	if !t.NoColor {
		st = st.Background(t.Panel)
	}
	return st
}

func (t Theme) RaisedStyle() tcell.Style {
	st := tcell.StyleDefault.Foreground(t.Fg)
	if !t.NoColor {
		st = st.Background(t.Raised)
	}
	return st
}

func (t Theme) HeaderStyle() tcell.Style {
	st := tcell.StyleDefault.Foreground(t.Fg)
	if !t.NoColor {
		st = st.Background(t.HeaderBg)
	}
	return st
}

func (t Theme) FooterStyle() tcell.Style {
	st := tcell.StyleDefault.Foreground(t.Fg)
	if !t.NoColor {
		st = st.Background(t.FooterBg)
	}
	return st
}

func (t Theme) MutedStyle() tcell.Style {
	st := tcell.StyleDefault.Foreground(t.Muted)
	if t.NoColor {
		st = st.Attributes(tcell.AttrDim)
	}
	return st
}

func (t Theme) BorderStyle() tcell.Style {
	st := tcell.StyleDefault.Foreground(t.Border)
	if t.NoColor {
		st = st.Attributes(tcell.AttrDim)
	}
	return st
}

func (t Theme) FocusStyle() tcell.Style {
	return tcell.StyleDefault.Foreground(t.Focus).Bold(true)
}

func (t Theme) AccentStyle() tcell.Style {
	st := tcell.StyleDefault.Foreground(t.Accent).Bold(true)
	if t.NoColor {
		return t.FocusStyle()
	}
	return st
}

func (t Theme) TabActiveStyle() tcell.Style {
	if t.NoColor {
		return tcell.StyleDefault.Foreground(tcell.ColorDefault).Reverse(true).Bold(true)
	}
	return tcell.StyleDefault.Foreground(t.AccentInk).Background(t.Accent).Bold(true)
}

func (t Theme) SelectedStyle() tcell.Style {
	if t.NoColor {
		return tcell.StyleDefault.Foreground(tcell.ColorDefault).Reverse(true)
	}
	return tcell.StyleDefault.Foreground(t.Focus).Background(t.SelectionBg).Bold(true)
}

func (t Theme) BorderFocusStyle() tcell.Style {
	st := tcell.StyleDefault.Foreground(t.BorderFocus)
	if t.NoColor {
		return st.Bold(true)
	}
	return st
}

func (t Theme) Tone(tone string) tcell.Style {
	c := t.Fg
	switch tone {
	case "muted":
		return t.MutedStyle()
	case "focus":
		return t.FocusStyle()
	case "accent":
		return t.AccentStyle()
	case "live":
		c = t.Live
	case "ok":
		c = t.OK
	case "warn":
		c = t.Warn
	case "error":
		c = t.Err
	case "info":
		c = t.Info
	case "purple":
		c = t.Purple
	}
	if t.NoColor {
		st := tcell.StyleDefault.Foreground(tcell.ColorDefault)
		if tone == "error" || tone == "warn" || tone == "ok" || tone == "live" || tone == "focus" {
			st = st.Bold(true)
		}
		return st
	}
	return tcell.StyleDefault.Foreground(c)
}

func (t Theme) Glyph(unicode, ascii string) string {
	if t.ASCII {
		return ascii
	}
	return unicode
}

func (t Theme) LevelTone(level string) string {
	switch strings.ToUpper(level) {
	case "ERROR", "FATAL":
		return "error"
	case "WARN":
		return "warn"
	case "DEBUG", "TRACE":
		return "muted"
	default:
		return "info"
	}
}

func (t Theme) LevelGlyph(level string) string {
	switch strings.ToUpper(level) {
	case "ERROR", "FATAL":
		return t.Glyph("×", "x")
	case "WARN":
		return t.Glyph("!", "!")
	case "DEBUG", "TRACE":
		return t.Glyph("·", ".")
	default:
		return t.Glyph("●", "*")
	}
}

func (t Theme) StatusGlyph(state string) string {
	switch state {
	case "running", "live", "loaded":
		return t.Glyph("●", "*")
	case "queued", "idle":
		return t.Glyph("○", "o")
	case "loading", "unloading", "reconnecting":
		return t.Glyph("◐", "~")
	case "done":
		return t.Glyph("✓", "+")
	case "waiting":
		return t.Glyph("◌", "~")
	case "failed", "error", "unavailable":
		return t.Glyph("×", "x")
	case "cancelled", "disabled", "skipped":
		return t.Glyph("-", "-")
	default:
		return t.Glyph("·", ".")
	}
}

// Canvas is a clipping-aware drawing surface over a tcell screen.
type Canvas struct {
	s    tcell.Screen
	x    int
	y    int
	w    int
	h    int
	th   *Theme
	hits *[]Hit
	bg   *tcell.Color
}

func bgPtr(c tcell.Color) *tcell.Color {
	v := c
	return &v
}

func (c Canvas) ownBg() *tcell.Color {
	if c.bg == nil {
		return bgPtr(tcell.ColorDefault)
	}
	return bgPtr(*c.bg)
}

func styleBg(style tcell.Style) tcell.Color {
	_, bg, _ := style.Decompose()
	return bg
}

func (c Canvas) paint(style tcell.Style) tcell.Style {
	if c.bg != nil && *c.bg != tcell.ColorDefault && styleBg(style) == tcell.ColorDefault {
		return style.Background(*c.bg)
	}
	return style
}

func (c Canvas) Sub(x, y, w, h int) Canvas {
	// x/y are relative to the parent canvas origin.
	cx, cy := c.x+x, c.y+y
	if cx < c.x {
		w -= c.x - cx
		cx = c.x
	}
	if cy < c.y {
		h -= c.y - cy
		cy = c.y
	}
	if cx+w > c.x+c.w {
		w = c.x + c.w - cx
	}
	if cy+h > c.y+c.h {
		h = c.y + c.h - cy
	}
	if w < 0 {
		w = 0
	}
	if h < 0 {
		h = 0
	}
	return Canvas{s: c.s, x: cx, y: cy, w: w, h: h, th: c.th, hits: c.hits, bg: c.ownBg()}
}

func (c Canvas) Fill(style tcell.Style) {
	if c.bg != nil {
		*c.bg = styleBg(style)
	}
	fill := c.paint(style)
	for yy := 0; yy < c.h; yy++ {
		for xx := 0; xx < c.w; xx++ {
			c.s.SetContent(c.x+xx, c.y+yy, ' ', nil, fill)
		}
	}
}

// Text draws plain text at a relative coordinate, clipped to the canvas.
func (c Canvas) Text(x, y int, style tcell.Style, text string) int {
	if y < 0 || y >= c.h {
		return 0
	}
	cx := x
	if x < 0 {
		// negative x is not used for now
		return 0
	}
	style = c.paint(style)
	for _, r := range text {
		rw := runewidth.RuneWidth(r)
		if rw == 0 {
			continue
		}
		if cx+rw > c.w {
			break
		}
		c.s.SetContent(c.x+cx, c.y+y, r, nil, style)
		cx += rw
	}
	return cx - x
}

// TextClip draws text clipped to maxW, adding an ellipsis when shortened.
func (c Canvas) TextClip(x, y, maxW int, style tcell.Style, text string) int {
	if maxW <= 0 || y < 0 || y >= c.h || x >= c.w {
		return 0
	}
	if x < 0 {
		maxW += x
		x = 0
	}
	if x+maxW > c.w {
		maxW = c.w - x
	}
	if maxW <= 0 {
		return 0
	}
	clipped := clipText(text, maxW, c.th.ASCII)
	return c.Text(x, y, style, clipped) + 0
}

func (c Canvas) RightAlign(x, y, maxW int, style tcell.Style, text string) int {
	w := runewidth.StringWidth(text)
	if w > maxW {
		return c.TextClip(x, y, maxW, style, text)
	}
	c.Text(x+maxW-w, y, style, text)
	return w
}

func (c Canvas) HLine(y int, style tcell.Style, glyph string) {
	if y < 0 || y >= c.h {
		return
	}
	r, _ := utf8.DecodeRuneInString(glyph)
	painted := c.paint(style)
	for x := 0; x < c.w; x++ {
		c.s.SetContent(c.x+x, c.y+y, r, nil, painted)
	}
}

func (c Canvas) Box(x, y, w, h int, title string, tone string) Canvas {
	if w < 2 || h < 2 {
		return c.Sub(x, y, maxInt(w, 0), maxInt(h, 0))
	}
	style := c.th.BorderStyle()
	if tone == "focus" {
		style = c.th.BorderFocusStyle()
	}
	tl, tr, bl, br, hz, vt := "╭", "╮", "╰", "╯", "─", "│"
	if c.th.ASCII {
		tl, tr, bl, br, hz, vt = "+", "+", "+", "+", "-", "|"
	}
	hr, _ := utf8.DecodeRuneInString(hz)
	vr, _ := utf8.DecodeRuneInString(vt)
	child := c.Sub(x+1, y+1, w-2, h-2)
	child.Fill(c.th.PanelStyle())
	border := c.paint(style)
	for xx := 1; xx < w-1; xx++ {
		c.s.SetContent(c.x+x+xx, c.y+y, hr, nil, border)
		c.s.SetContent(c.x+x+xx, c.y+y+h-1, hr, nil, border)
	}
	for yy := 1; yy < h-1; yy++ {
		c.s.SetContent(c.x+x, c.y+y+yy, vr, nil, border)
		c.s.SetContent(c.x+x+w-1, c.y+y+yy, vr, nil, border)
	}
	c.s.SetContent(c.x+x, c.y+y, []rune(tl)[0], nil, border)
	c.s.SetContent(c.x+x+w-1, c.y+y, []rune(tr)[0], nil, border)
	c.s.SetContent(c.x+x, c.y+y+h-1, []rune(bl)[0], nil, border)
	c.s.SetContent(c.x+x+w-1, c.y+y+h-1, []rune(br)[0], nil, border)
	if title != "" {
		tStyle := c.th.AccentStyle()
		if tone != "focus" {
			tStyle = tcell.StyleDefault.Foreground(c.th.Focus).Bold(true)
		}
		label := " " + title + " "
		// 标题清空其所在边框片段后绘制，避免边框横线穿过文字。
		for i := 0; i < runewidth.StringWidth(label) && 1+i < w-1; i++ {
			c.s.SetContent(c.x+x+1+i, c.y+y, ' ', nil, border)
		}
		c.Sub(x+1, y, w-2, 1).TextClip(0, 0, w-2, tStyle, label)
	}
	return child
}

func (c Canvas) SetRune(x, y int, r rune, style tcell.Style) {
	if x < 0 || y < 0 || x >= c.w || y >= c.h {
		return
	}
	c.s.SetContent(c.x+x, c.y+y, r, nil, c.paint(style))
}

// AddHit registers a clickable region in absolute screen coordinates.
func (c Canvas) AddHit(x, y, w, h int, action, arg string) {
	if c.hits == nil || w <= 0 || h <= 0 {
		return
	}
	*c.hits = append(*c.hits, Hit{X: c.x + x, Y: c.y + y, W: w, H: h, Action: action, Arg: arg})
}

func clipText(s string, width int, ascii bool) string {
	if width <= 0 || s == "" {
		return ""
	}
	if runewidth.StringWidth(s) <= width {
		return s
	}
	ellipsis := "…"
	ew := 1
	if ascii {
		ellipsis = ".."
		ew = 2
	}
	if width <= ew {
		if ascii {
			return ".."[:width]
		}
		return "…"
	}
	limit := width - ew
	var b strings.Builder
	used := 0
	for _, r := range s {
		rw := runewidth.RuneWidth(r)
		if rw == 0 {
			continue
		}
		if used+rw > limit {
			break
		}
		b.WriteRune(r)
		used += rw
	}
	b.WriteString(ellipsis)
	return b.String()
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func clampInt(v, lo, hi int) int {
	if hi < lo {
		return lo
	}
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func wrapText(s string, width int) []string {
	if width <= 0 {
		return []string{s}
	}
	var out []string
	for _, para := range strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
		if para == "" {
			out = append(out, "")
			continue
		}
		var b strings.Builder
		used := 0
		for _, r := range para {
			rw := runewidth.RuneWidth(r)
			if rw == 0 {
				continue
			}
			if used+rw > width {
				out = append(out, b.String())
				b.Reset()
				used = 0
			}
			b.WriteRune(r)
			used += rw
		}
		out = append(out, b.String())
	}
	if len(out) == 0 {
		out = []string{""}
	}
	return out
}

// Display helpers.

func manualDuration(ms int64) string {
	if ms < 1000 {
		return fmt.Sprintf("%dms", ms)
	}
	if ms < 60_000 {
		return fmt.Sprintf("%.1fs", float64(ms)/1000)
	}
	return fmt.Sprintf("%dm%02ds", ms/60000, (ms%60000)/1000)
}

func signedDelta(f float64, unit string) string {
	if f > 0 {
		return fmt.Sprintf("+%.1f%s", f, unit)
	}
	return fmt.Sprintf("%.1f%s", f, unit)
}

func fmtTime(t time.Time) string {
	if t.IsZero() {
		return "—"
	}
	return t.Local().Format("15:04:05")
}

func fmtDateTime(t time.Time) string {
	if t.IsZero() {
		return "—"
	}
	return t.Local().Format("2006-01-02 15:04:05.000")
}

func fmtAgo(now, t time.Time) string {
	if t.IsZero() {
		return "—"
	}
	d := now.Sub(t)
	if d < 0 {
		d = 0
	}
	if d < time.Minute {
		return fmt.Sprintf("%ds 前", int(d.Seconds()))
	}
	if d < time.Hour {
		return fmt.Sprintf("%d 分钟前", int(d.Minutes()))
	}
	return fmt.Sprintf("%d 小时前", int(d.Hours()))
}

func fmtAge(now, t time.Time) string {
	if t.IsZero() {
		return "—"
	}
	d := now.Sub(t)
	if d < 0 {
		d = 0
	}
	if d < time.Second {
		return "刚刚"
	}
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}
	return fmt.Sprintf("%dh", int(d.Hours()))
}

func statusLabel(status string) string {
	switch status {
	case "running":
		return "运行中"
	case "queued":
		return "排队"
	case "waiting":
		return "等待"
	case "done":
		return "完成"
	case "failed":
		return "失败"
	case "cancelled":
		return "已取消"
	case "skipped":
		return "跳过"
	case "loaded":
		return "在位"
	case "idle":
		return "空闲"
	case "loading":
		return "装载中"
	case "unloading":
		return "卸载中"
	case "error":
		return "异常"
	case "disabled":
		return "停用"
	default:
		return status
	}
}

func statusTone(status string) string {
	switch status {
	case "running", "loaded":
		return "live"
	case "done":
		return "ok"
	case "failed", "error":
		return "error"
	case "cancelled", "disabled", "skipped":
		return "muted"
	case "waiting", "queued", "loading", "unloading":
		return "warn"
	default:
		return "muted"
	}
}

func effectLabel(effect string) string {
	switch effect {
	case "hot":
		return "热生效"
	case "next":
		return "下次请求"
	case "restart":
		return "需重启"
	default:
		return effect
	}
}

func kindIcon(kind string) string {
	switch kind {
	case "model":
		return "M"
	case "tool":
		return "T"
	case "memory":
		return "K"
	case "message":
		return "C"
	case "media":
		return "P"
	default:
		return "·"
	}
}

func percentStr(v float64) string {
	return fmt.Sprintf("%.0f%%", v*100)
}

func percent1(v float64) string {
	return fmt.Sprintf("%.1f%%", v*100)
}

func mibStr(mib int) string {
	if mib >= 1024 {
		return fmt.Sprintf("%.1fG", float64(mib)/1024)
	}
	return fmt.Sprintf("%dM", mib)
}
