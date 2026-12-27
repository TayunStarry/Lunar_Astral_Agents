package ui

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/mattn/go-runewidth"

	"LunarSubsystem/AstralDeck/internal/contract"
)

func (a *App) layoutLines(lines []detailLine, width int, wrap bool) []detailLine {
	if !wrap || width <= 0 {
		return lines
	}
	out := make([]detailLine, 0, len(lines))
	for _, ln := range lines {
		for _, part := range wrapText(ln.Text, width) {
			out = append(out, detailLine{Text: part, Tone: ln.Tone})
		}
	}
	return out
}

func (a *App) drawWrappedLines(c Canvas, lines []detailLine, wrap bool, scroll *int, top int) {
	if top >= c.h || c.w <= 0 {
		return
	}
	laid := a.layoutLines(lines, c.w, wrap)
	height := c.h - top
	maxScroll := len(laid) - height
	textW := c.w
	if maxScroll > 0 && c.w > 2 {
		// Reserve the rightmost column for the scrollbar and re-wrap once.
		textW = c.w - 1
		laid = a.layoutLines(lines, textW, wrap)
		maxScroll = len(laid) - height
	}
	if maxScroll < 0 {
		maxScroll = 0
	}
	if *scroll > maxScroll {
		*scroll = maxScroll
	}
	if *scroll < 0 {
		*scroll = 0
	}
	for i := 0; i < height; i++ {
		idx := *scroll + i
		if idx >= len(laid) {
			break
		}
		ln := laid[idx]
		style := a.th.Base()
		if ln.Tone != "" {
			style = a.th.Tone(ln.Tone)
		}
		c.TextClip(0, top+i, textW, style, ln.Text)
	}
	if maxScroll > 0 {
		a.drawOverlayScrollbar(c, top, height, maxScroll, *scroll)
	}
}

func (a *App) drawOverlayScrollbar(c Canvas, top, height, maxScroll, scroll int) {
	if height <= 1 || c.w <= 0 || maxScroll <= 0 {
		return
	}
	x := c.w - 1
	trackRune, _ := firstRune(a.th.Glyph("│", "|"))
	thumbRune, _ := firstRune(a.th.Glyph("█", "#"))
	for i := 0; i < height; i++ {
		c.SetRune(x, top+i, trackRune, a.th.BorderStyle())
	}
	thumbH := height * height / (maxScroll + height)
	if thumbH < 1 {
		thumbH = 1
	}
	if thumbH > height {
		thumbH = height
	}
	thumbPos := 0
	if maxScroll > 0 && height > thumbH {
		thumbPos = scroll * (height - thumbH) / maxScroll
	}
	thumbPos = clampInt(thumbPos, 0, height-thumbH)
	for i := 0; i < thumbH; i++ {
		c.SetRune(x, top+thumbPos+i, thumbRune, a.th.FocusStyle())
	}
	c.AddHit(x, top, 1, height, "scroll.drag", "overlay")
	if a.scrollTracks != nil {
		a.scrollTracks["overlay"] = scrollTrack{top: c.y + top, height: height, max: maxScroll}
	}
}

func (a *App) dialogBox(c Canvas, wantW, wantH int, title string) Canvas {
	w := minInt(c.w-4, wantW)
	if w < 24 {
		w = c.w
	}
	h := minInt(c.h-2, wantH)
	if h < 5 {
		h = minInt(c.h, 12)
	}
	if h < 2 {
		h = c.h
	}
	x := (c.w - w) / 2
	y := (c.h - h) / 2
	if x < 0 {
		x = 0
	}
	if y < 0 {
		y = 0
	}
	fillRect(c, x, y, w, h, a.th.Base())
	return c.Box(x, y, w, h, title, "focus")
}

func (a *App) drawOverlay(c Canvas) {
	switch a.overlay.Kind {
	case OverlayHelp:
		box := a.dialogBox(c, 88, c.h-2, "帮助 · Astral Deck")
		lines := a.filteredHelpLines()
		top := 0
		if a.overlay.HelpSearching || len(a.overlay.HelpQuery) > 0 {
			prompt := "/" + string(a.overlay.HelpQuery)
			if a.overlay.HelpSearching {
				prompt += "_"
			}
			hint := "Enter 保留筛选 · Esc 清除"
			if len(lines) == 1 && lines[0].Text == "（没有匹配的帮助条目）" {
				hint = "Esc 清除 · 换个关键词试试"
			}
			box.TextClip(0, 0, box.w, a.th.Tone("warn"), "帮助搜索  "+prompt)
			box.RightAlign(0, 0, box.w, a.th.MutedStyle(), hint)
			top = 2
			if box.h < 4 {
				top = 1
			}
		}
		a.drawWrappedLines(box, lines, true, &a.overlay.Scroll, top)
	case OverlayDetail, OverlayConfigDiff:
		if a.overlay.Kind == OverlayConfigDiff {
			box := a.dialogBox(c, 92, c.h-2, a.overlay.Title)
			a.drawConfigDiff(box)
			return
		}
		// 详情浮层按内容高度自适应，避免内容集中在上方留下大块空白。
		w := minInt(c.w-4, 92)
		if w < 24 {
			w = c.w
		}
		innerW := maxInt(w-2, 1)
		laid := a.layoutLines(a.overlay.Lines, innerW, true)
		wantH := len(laid) + 2
		box := a.dialogBox(c, 92, wantH, a.overlay.Title)
		a.drawWrappedLines(box, a.overlay.Lines, true, &a.overlay.Scroll, 0)
	case OverlayFullLog:
		a.drawFullLog(c)
	case OverlayActions:
		a.drawActions(c)
	case OverlayConfirm:
		a.drawConfirm(c)
	case OverlayExportForm:
		a.drawExportForm(c)
	case OverlayExports:
		a.drawExports(c)
	}
}

func (a *App) helpLines() []detailLine {
	section := func(s string) detailLine { return detailLine{Text: s, Tone: "focus"} }
	item := func(k, v string) detailLine { return detailLine{Text: fmt.Sprintf("  %-14s %s", k, v), Tone: ""} }
	muted := func(s string) detailLine { return detailLine{Text: s, Tone: "muted"} }
	return []detailLine{
		section("全局导航"),
		item("1–8", "总览 / 执行 / 资源 / 日志 / 配置 / 网络 / 安全 / 创作"),
		item("[ / ]", "切换当前页子视图（执行：思考/输出/工具；日志：全部/关注/错误）"),
		item("Tab / Shift+Tab", "在页面内的主从区域间切换焦点（执行：三个内容栏；配置：分类→参数；网络：表单字段）"),
		item("↑↓ / j k", "移动选择；←→ 在配置页切换焦点；PgUp/PgDn 翻页"),
		item("Home / End / g G", "跳到列表开头 / 结尾（连续按两次 g 回顶部）"),
		item("Enter / Space", "打开详情；日志页 Enter 展开重复组，Space 打开全文"),
		item("Esc", "关闭浮层；在日志页返回来源页面并保留筛选范围"),
		item("/   :   ?", "筛选当前页 / 命令面板 / 帮助（帮助浮层内按 / 搜索条目，Enter 保留筛选，Esc 清除或关闭）"),
		item("p   f   r   w", "全局暂停或恢复实时数据 / 恢复跟随最新 / 立即刷新 / 重新打开前端群聊窗口（已打开时置前）"),
		item("m", "切换纯服务器模式（总览运行模式条可点击；开启后暂停人格 Tick、前端/桌宠与人格消息交互，仅保留模型、任务与资源库）"),
		item(":前端 [目标]", "重新唤起被关闭的前端窗口；目标可省略（前端群聊）或填 记忆库 / 数据库 / 琉璃 / 悬浮窗"),
		item("l   e   a", "从当前对象跳转日志 / 打开导出单 / 打开当前对象操作菜单"),
		item("q / Ctrl+C", "退出（有草稿或运行中的导出任务时会要求确认）"),

		muted(""),
		section("鼠标（与键盘动作同权）"),
		item("单击", "页签、行、底部按钮、上下文筛选芯片"),
		item("双击", "等价于 Enter：打开详情或执行按钮"),
		item("滚轮", "移动选择或滚动浮层"),
		item("滚动条", "浮层右侧滚动条支持拖动定位（也可用 PgUp/PgDn/Home/End）"),
		item("拖选复制", "在内容区自由拖动选择文本，松开后复制到系统剪贴板"),
		item("右键", "打开当前页面/对象的操作菜单"),
		item("Shift+拖动", "保留终端原生文本选择；--no-mouse 可完全关闭鼠标捕获"),

		muted(""),
		section("页面信息边界"),
		item("1 总览", "服务是否正常、当前活动、需要关注事项、资源与容量摘要；无大段日志"),
		item("2 执行", "统一承载每个智能体的模型轮次：思考过程、模型输出、工具调用（名称/参数/结果）与关联运行步骤；a 可查看运行详情、取消/重试与步骤证据"),
		item("3 资源", "GPU/显存/吞吐/首字/P95/KV 命中；模型槽位表（槽位完整显示、装载前后实测 VRAM）、KV 容量与最近变更"),
		item("4 日志", "筛选器与计数、时间直方图、关键信息速览、双模式全文、导出与后台任务"),
		item("5 配置", "分组、参数生效值/来源/生效方式、说明与草稿差异；写操作需预览确认"),
		item("6 网络", "HTTPS 共享代理启停、后端/代理端口、绑定 IP、接入地址与二维码、活动连接"),
		item("7 安全", "桌面操作密钥、解锁/锁定、桌面任务实时状态与中断入口；密钥仅本机可见"),
		item("8 创作", "绘画、音乐与故事/文件创作的实时阶段、百分比、耗时与失败原因；总览顶部同时显示进行中的创作进度摘要"),

		muted(""),
		section("执行页"),
		item("↑↓ / j k", "切换智能体轮次；左侧实时显示角色、阶段、模型、耗时与工具次数"),
		item("Tab / ←→ / [ ]", "切换焦点栏目：思考过程 / 模型输出 / 工具调用"),
		item("Enter / Space", "打开当前轮次的完整可滚动全文：不截断思考与输出，并列出每次工具调用参数与结果"),
		item("f", "回到最新一轮模型调用"),

		muted(""),
		section("日志页"),
		item("i", "只看重点（重要性与级别解耦；重复事件只折叠预览，计数/导出不变）"),
		item("n / N", "跳到下一条 / 上一条重点或错误日志"),
		item("f   t   v", "回到最新并恢复跟随 / 切换绝对与相对时间 / 全文换行"),
		item("c", "一键清空历史日志（需确认；删除全部已落盘分段并清空当前列表）；自动清理按保留天数与大小上限在启动及运行期定期执行"),
		item("Backspace", "清除日志范围（run/step/agent/model/component 与搜索词）"),
		item("重复组", "连续相同的日志在速览折叠为 [重复×N]；Enter 就地展开/折叠；Space 查看全文"),
		item("全文双模式", "[ / ] 切换结构化与原始 JSON；结构化视图包含字段、关联、耗时、结果、完整 payload 与同 Run ±30 秒关联事件；v 切换换行"),
		item("导出", "e 打开导出单（任意页面均可按 E 查看导出任务记录）；范围始终是当前筛选的全部匹配（或仅选中事件），默认脱敏，后台流式写入，失败不留最终文件；zip 为诊断包，含 manifest，完成项直接展示输出路径与 SHA-256"),

		muted(""),
		section("配置页"),
		item("Enter", "编辑选中参数；布尔项直接暂存，其余项在底栏输入；secret 不回显"),
		item("a / d", "操作菜单 / 差异预览；预览展示旧值→新值、生效方式和校验结果"),
		item("Enter（差异中）", "确认并应用；先校验与备份，再原子写入并回读；结果记审计日志"),
		item("u", "丢弃所有未保存草稿；需重启项由后端声明，绝不自动重启"),
		item("来源优先级", "内置默认 → 配置文件 → 环境变量 → 启动参数 → 运行时覆盖"),

		muted(""),
		section("网络 / 安全页"),
		item("网络 Enter", "在字段行编辑端口，在 IP 行切换绑定地址，在操作行启动代理"),
		item("网络 Tab / ←→ / s", "切换字段 / 切换本机 IP / 停止运行中的 HTTPS 代理"),
		item("安全 Enter / u", "打开密钥输入框并解锁桌面操作；密钥仅由本机后端提供，远端网关不可见"),
		item("安全 s / x", "重新锁定桌面操作 / 中断正在运行的桌面任务"),
		item("安全说明", "解锁状态只保存在内存；退出控制台或重启后自动恢复锁定，desktop 工具将拒绝执行"),

		muted(""),
		section("创作页"),
		item("↑↓ / j k", "切换创作任务；进行中优先，其次失败，再是最近完成"),
		item("Enter / Space", "打开完整详情：阶段、耗时、失败原因与任务标识"),
		item("/", "按作品名、类型、阶段或状态筛选（例如「绘画」「失败」）"),
		item("总览进度条", "进行中的创作任务会显示在总览顶部；点击 [8 查看全部] 或按 8 进入创作页"),

		muted(""),
		section("外观与无障碍"),
		item("--no-color", "关闭颜色，仅用粗体/反显/字形表达状态"),
		item("--ascii", "切换 ASCII 边框与状态字形（●○◐✓!×‖ → *o~+!x||）"),
		item("--no-mouse", "关闭鼠标捕获（仍可用键盘完成全部操作）"),
		item("--reduced-motion", "将刷新节拍从 400ms 降到 1 秒，减少动态重绘；宿主模式对应 --astral-reduced-motion"),
		item("--demo / --gateway", "使用内置演示数据源，或连接 astral-gateway 的 deck/v1 端点（网关模式自动接入 SSE 增量日志）"),
	}
}

func (a *App) filteredHelpLines() []detailLine {
	all := a.helpLines()
	terms := strings.Fields(strings.ToLower(strings.TrimSpace(string(a.overlay.HelpQuery))))
	if len(terms) == 0 {
		return all
	}
	var out []detailLine
	for _, ln := range all {
		if strings.TrimSpace(ln.Text) == "" {
			continue
		}
		hay := strings.ToLower(ln.Text)
		ok := true
		for _, term := range terms {
			if !strings.Contains(hay, term) {
				ok = false
				break
			}
		}
		if ok {
			out = append(out, ln)
		}
	}
	if len(out) == 0 {
		return []detailLine{{Text: "（没有匹配的帮助条目）", Tone: "muted"}}
	}
	return out
}

func (a *App) drawActions(c Canvas) {
	items := a.overlay.Actions
	title := a.overlay.Title
	if title == "" {
		title = "操作"
	}
	box := a.dialogBox(c, 74, len(items)+5, title)
	if box.w <= 0 || box.h <= 0 {
		return
	}
	box.TextClip(0, 0, box.w, a.th.MutedStyle(), "选择操作后按 Enter；右键菜单与此处等价")
	if len(items) == 0 {
		box.TextClip(0, 1, box.w, a.th.MutedStyle(), "当前上下文没有可执行的操作")
		return
	}
	sel := clampInt(a.overlay.ActionSel, 0, len(items)-1)
	capH := box.h - 1
	start := windowStart(sel, len(items), capH)
	for row := 0; row < capH; row++ {
		idx := start + row
		if idx >= len(items) {
			break
		}
		it := items[idx]
		y := 1 + row
		selected := idx == sel
		base := a.th.Base()
		muted := a.th.MutedStyle()
		if selected {
			fillRect(box, 0, y, box.w, 1, a.th.SelectedStyle())
			base, muted = a.th.SelectedStyle(), a.th.SelectedStyle()
		}
		marker := a.th.Glyph("▸", ">")
		if selected {
			box.Text(0, y, base, marker)
		}
		labelStyle := base
		if it.Danger {
			labelStyle = a.th.Tone("error")
		} else if !selected {
			labelStyle = a.th.FocusStyle()
		}
		if selected {
			labelStyle = base
		}
		lw := box.TextClip(2, y, minInt(28, box.w-4), labelStyle, it.Label)
		if lw+4 < box.w {
			desc := it.Desc
			if it.Confirm && !strings.Contains(desc, "确认") {
				desc += "（需确认）"
			}
			box.TextClip(2+lw+2, y, box.w-(2+lw+2), muted, desc)
		}
		box.AddHit(0, y, box.w, 1, "overlay.action", strconv.Itoa(idx))
	}
}

func (a *App) drawConfirm(c Canvas) {
	cs := a.overlay.Confirm
	if cs == nil {
		return
	}
	box := a.dialogBox(c, 72, len(cs.Lines)+7, cs.Title)
	if box.w <= 0 || box.h <= 0 {
		return
	}
	a.drawWrappedLines(box, cs.Lines, true, &a.overlay.Scroll, 0)
	if box.h >= 2 {
		box.TextClip(0, box.h-1, box.w, a.th.MutedStyle(), "Enter 确认执行 · Esc 取消（Esc 不会产生任何变更）")
	}
}

func (a *App) drawExportForm(c Canvas) {
	ef := a.overlay.Export
	if ef == nil {
		return
	}
	box := a.dialogBox(c, 80, 17, "导出日志")
	if box.w <= 0 || box.h <= 0 {
		return
	}
	scopeTotal := ef.Total
	if ef.ScopeIdx == 1 {
		scopeTotal = 1
	}
	mode := "全部匹配结果（不是屏幕可见行）"
	if ef.ScopeIdx == 1 {
		mode = "仅当前选中的单条事件"
	}
	head := fmt.Sprintf("将导出 %d 条记录 · %s · 后台流式写入，失败不留最终文件", scopeTotal, mode)
	box.TextClip(0, 0, box.w, a.th.MutedStyle(), head)

	formatNames := []string{"jsonl（每行一条完整事件）", "log（人类可读文本）", "md（重点摘要）", "zip（诊断包：日志+快照+配置+指标+manifest）"}
	redactNames := []string{"脱敏（推荐）· 敏感字段替换为 ••••", "原始内容（仅本地）· 将记入审计日志"}
	scopeNames := []string{"当前筛选的全部匹配结果", "仅选中事件"}
	if !ef.AllowSelected {
		scopeNames[1] = "仅选中事件（当前页不可用）"
	}
	payload := "包含完整 payload"
	if !ef.IncludePayload {
		payload = "不包含 payload（仅摘要与字段）"
	}
	fields := []struct {
		Label string
		Value string
	}{
		{"格式", fmt.Sprintf("%s %s %s", a.th.Glyph("‹", "<"), formatNames[clampInt(ef.FormatIdx, 0, len(formatNames)-1)], a.th.Glyph("›", ">"))},
		{"范围", fmt.Sprintf("%s %s %s", a.th.Glyph("‹", "<"), scopeNames[clampInt(ef.ScopeIdx, 0, 1)], a.th.Glyph("›", ">"))},
		{"脱敏", fmt.Sprintf("%s %s %s", a.th.Glyph("‹", "<"), redactNames[clampInt(ef.RedactIdx, 0, 1)], a.th.Glyph("›", ">"))},
		{"正文", fmt.Sprintf("%s %s %s", a.th.Glyph("‹", "<"), payload, a.th.Glyph("›", ">"))},
	}
	for i, f := range fields {
		y := 2 + i
		if y >= box.h {
			return
		}
		selected := ef.Field == i
		st := a.th.Base()
		if selected {
			fillRect(box, 0, y, box.w, 1, a.th.SelectedStyle())
			st = a.th.SelectedStyle()
		}
		box.TextClip(0, y, 6, st, f.Label)
		box.TextClip(7, y, box.w-7, st, f.Value)
		box.AddHit(0, y, box.w, 1, "overlay.export.field", strconv.Itoa(i))
	}
	startY := 7
	if startY < box.h {
		selected := ef.Field == 4
		st := a.th.FocusStyle()
		if selected {
			fillRect(box, 0, startY, box.w, 1, a.th.SelectedStyle())
			st = a.th.SelectedStyle()
		}
		label := " 开始导出 "
		if selected {
			label = a.th.Glyph("▸", ">") + label
		}
		box.TextClip(0, startY, box.w, st, label)
		box.AddHit(0, startY, box.w, 1, "overlay.export.field", "4")
	}
	if box.h > startY+3 {
		box.TextClip(0, startY+2, box.w, a.th.MutedStyle(), "导出目录 "+a.exportD)
	}
	if box.h > startY+4 {
		box.TextClip(0, startY+3, box.w, a.th.MutedStyle(), "jsonl / log / md 附带 sidecar manifest；zip 内嵌 manifest；完成后可查看路径、大小与 SHA-256")
	}
	if box.h > startY+5 {
		box.TextClip(0, startY+4, box.w, a.th.MutedStyle(), "Up/Down 选择字段 · Left/Right 或 Space 修改 · Enter 在“开始导出”或字段上执行")
	}
}

func (a *App) drawExports(c Canvas) {
	box := a.dialogBox(c, 96, c.h-2, "导出任务")
	if box.w <= 0 || box.h <= 0 {
		return
	}
	box.TextClip(0, 0, box.w, a.th.MutedStyle(), "后台任务 · 失败自动清理临时文件 · c 取消选中任务 · e 新建导出 · Esc 关闭")
	top := 1
	jobs := a.overlay.Jobs
	if len(jobs) == 0 {
		box.TextClip(0, top+1, box.w, a.th.MutedStyle(), "还没有导出任务。在日志页或任意对象上按 e 打开导出单。")
		return
	}
	capRows := maxInt(1, (box.h-top)/3)
	sel := clampInt(a.overlay.JobSel, 0, len(jobs)-1)
	start := windowStart(sel, len(jobs), capRows)
	for i := start; i < len(jobs) && i-start < capRows; i++ {
		j := jobs[i]
		y := top + (i-start)*3
		if y+2 >= box.h {
			break
		}
		selected := i == sel
		base := a.th.Base()
		muted := a.th.MutedStyle()
		gs := a.th.Tone(statusTone(j.State))
		if selected {
			fillRect(box, 0, y, box.w, 3, a.th.SelectedStyle())
			base, muted, gs = a.th.SelectedStyle(), a.th.SelectedStyle(), a.th.SelectedStyle()
		}
		glyph := a.th.StatusGlyph(j.State)
		box.Text(0, y, gs, glyph)
		state := statusLabel(j.State)
		sw := runewidth.StringWidth(state)
		box.TextClip(box.w-sw, y, sw, gs, state)
		scope := fallback(j.Scope, "—")
		line := fmt.Sprintf("%s %s · %d/%d 条 · %s", strings.ToUpper(fallback(j.Format, "?")), scope, j.Processed, j.Total, percentStr(clampFloat(j.Progress, 0, 1)))
		if j.Total == 0 {
			line = fmt.Sprintf("%s %s · %s", strings.ToUpper(fallback(j.Format, "?")), scope, percentStr(clampFloat(j.Progress, 0, 1)))
		}
		box.TextClip(2, y, box.w-2-sw-1, base, line)
		var detail, extra string
		switch j.State {
		case "done":
			detail = fmt.Sprintf("大小 %.1f KiB · SHA-256 %s · 任务 %s", float64(j.SizeBytes)/1024, shortHash(j.SHA256), j.ID)
			extra = "路径 " + j.Path
			if j.Redaction == "raw" {
				detail += " · 原始内容（已记审计）"
			}
		case "failed":
			detail = "失败: " + fallback(j.Error, "未知错误")
			extra = "未生成最终文件（临时文件已清理）· 任务 " + j.ID
		case "cancelled":
			detail = "已取消，未生成最终文件"
			extra = "任务 " + j.ID
		default:
			detail = fmt.Sprintf("写入中 · 已处理 %d 条 · 任务 %s", j.Processed, j.ID)
			if j.Redaction == "raw" {
				detail += " · 原始内容（已记审计）"
			}
			extra = "流式写入中 · 按 c 取消选中任务"
		}
		style := muted
		if j.State == "failed" && !selected {
			style = a.th.Tone("error")
		}
		box.TextClip(2, y+1, box.w-2, style, detail)
		extraStyle := muted
		if j.State == "done" {
			extraStyle = base
		}
		box.TextClip(2, y+2, box.w-2, extraStyle, extra)
		box.AddHit(0, y, box.w, 3, "overlay.exports.row", strconv.Itoa(i))
	}
}

func shortHash(h string) string {
	if len(h) > 16 {
		return h[:16] + "…"
	}
	if h == "" {
		return "—"
	}
	return h
}

func (a *App) drawConfigDiff(box Canvas) {
	if a.overlay.Preview == nil {
		box.TextClip(0, 0, box.w, a.th.MutedStyle(), "没有可预览的修改")
		return
	}
	a.drawWrappedLines(box, a.overlay.Lines, true, &a.overlay.Scroll, 0)
}

func (a *App) drawFullLog(c Canvas) {
	ev := a.overlay.Log
	if ev == nil {
		return
	}
	fillRect(c, 0, 0, c.w, c.h, a.th.Base())
	title := "日志全文 · " + fallback(ev.Code, ev.ID)
	box := c.Box(0, 0, c.w, c.h, title, "focus")
	if box.w <= 0 || box.h <= 0 {
		return
	}
	tabs := []string{"结构化", "原始 JSON"}
	x := 0
	for i, tab := range tabs {
		label := " " + tab + " "
		st := a.th.Base()
		if i == a.overlay.Tab {
			st = a.th.SelectedStyle()
		}
		lw := runewidth.StringWidth(label)
		box.Text(x, 0, st, label)
		box.AddHit(x, 0, lw, 1, "overlay.fulltab.set", strconv.Itoa(i))
		x += lw + 1
	}
	wrapTextLabel := "换行 开（v 切换）"
	if !a.fullWrap {
		wrapTextLabel = "换行 关（v 切换）"
	}
	box.RightAlign(0, 0, box.w, a.th.MutedStyle(), wrapTextLabel)
	lines := a.fullLogLines(*ev)
	top := 2
	if box.h < 3 {
		top = 1
	}
	a.drawWrappedLines(box, lines, a.fullWrap, &a.overlay.Scroll, top)
}

func (a *App) fullLogLines(ev contract.LogEvent) []detailLine {
	if a.overlay.Tab == 1 {
		data, err := json.MarshalIndent(ev, "", "  ")
		if err != nil {
			return []detailLine{{Text: "无法序列化原始 JSON: " + err.Error(), Tone: "error"}}
		}
		var out []detailLine
		for ln := range strings.SplitSeq(string(data), "\n") {
			out = append(out, detailLine{Text: ln, Tone: "base"})
		}
		return out
	}
	var lines []detailLine
	headTone := a.th.LevelTone(ev.Level)
	if ev.Level == "" {
		headTone = "info"
	}
	imp := ""
	if ev.Important {
		imp = " · 重点"
		if ev.ImportantReason != "" {
			imp += "（" + ev.ImportantReason + "）"
		}
	}
	lines = append(lines, detailLine{Text: fmt.Sprintf("%s %s · %s · %s%s", a.th.LevelGlyph(ev.Level), fallback(ev.Level, "INFO"), fallback(ev.Kind, "event"), fallback(ev.Code, "—"), imp), Tone: headTone})
	lines = append(lines, detailLine{Text: fallback(ev.Message, "（无消息）"), Tone: "focus"})
	lines = append(lines, detailLine{Text: "", Tone: ""})
	lines = append(lines, detailLine{Text: "时间    " + fmtDateTime(ev.Timestamp) + "   序号 #" + strconv.FormatUint(ev.Seq, 10), Tone: "muted"})
	lines = append(lines, detailLine{Text: fmt.Sprintf("组件    %s   级别 %s   类型 %s   脱敏 %v", fallback(ev.Component, "—"), fallback(ev.Level, "—"), fallback(ev.Kind, "—"), ev.Redacted), Tone: "muted"})
	assoc := fmt.Sprintf("关联    run=#%s · step=%s · agent=%s · model=%s · parent=%s", fallback(ev.RunID, "—"), fallback(ev.StepID, "—"), fallback(ev.AgentID, "—"), fallback(ev.ModelID, "—"), fallback(ev.ParentID, "—"))
	lines = append(lines, detailLine{Text: assoc, Tone: "muted"})
	lines = append(lines, detailLine{Text: fmt.Sprintf("耗时    %dms   结果 %s", ev.DurationMs, fallback(ev.Outcome, "—")), Tone: "muted"})
	lines = append(lines, detailLine{Text: "", Tone: ""})
	if len(ev.Attrs) > 0 {
		lines = append(lines, detailLine{Text: "字段", Tone: "focus"})
		keys := make([]string, 0, len(ev.Attrs))
		for k := range ev.Attrs {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			lines = append(lines, detailLine{Text: fmt.Sprintf("  %s = %s", k, contract.StringValue(ev.Attrs[k])), Tone: "base"})
		}
		lines = append(lines, detailLine{Text: "", Tone: ""})
	}
	if ev.ImportantReason != "" {
		lines = append(lines, detailLine{Text: "重点原因", Tone: "focus"})
		lines = append(lines, detailLine{Text: "  " + ev.ImportantReason, Tone: "warn"})
		lines = append(lines, detailLine{Text: "", Tone: ""})
	}
	payloadHeader := fmt.Sprintf("正文 payload（%d 行）", ev.PayloadLines)
	if ev.PayloadLines == 0 && ev.Payload != "" {
		payloadHeader = fmt.Sprintf("正文 payload（%d 字符）", len(ev.Payload))
	}
	lines = append(lines, detailLine{Text: payloadHeader, Tone: "focus"})
	if ev.Payload == "" {
		if ev.PayloadLines > 0 {
			lines = append(lines, detailLine{Text: "  （payload 未随事件返回；真实宿主可按 payload_ref 懒加载）", Tone: "muted"})
		} else {
			lines = append(lines, detailLine{Text: "  （无附加正文）", Tone: "muted"})
		}
	} else {
		payload := strings.ReplaceAll(ev.Payload, "\r\n", "\n")
		payload = strings.ReplaceAll(payload, "\t", "  ")
		for _, pl := range strings.Split(payload, "\n") {
			lines = append(lines, detailLine{Text: pl, Tone: "base"})
		}
	}
	if ev.RunID != "" {
		lines = append(lines, detailLine{Text: "", Tone: ""})
		lines = append(lines, detailLine{Text: fmt.Sprintf("关联事件（同一 Run #%s，前后 30 秒，%d 条）", ev.RunID, len(a.overlay.Related)), Tone: "focus"})
		if len(a.overlay.Related) == 0 {
			lines = append(lines, detailLine{Text: "  （该时间窗内没有其他事件）", Tone: "muted"})
		} else {
			for _, rel := range a.overlay.Related {
				tone := a.th.LevelTone(rel.Level)
				if rel.Level == "" {
					tone = "info"
				}
				lines = append(lines, detailLine{Text: fmt.Sprintf("  %s #%d %s · %s · %s", a.th.LevelGlyph(rel.Level), rel.Seq, fmtTime(rel.Timestamp), fallback(rel.Code, "—"), fallback(rel.Message, "（无消息）")), Tone: tone})
			}
		}
	}
	if ev.Important || ev.Level == "ERROR" || ev.Level == "FATAL" {
		// A short reminder of the available evidence path.
		lines = append(lines, detailLine{Text: "", Tone: ""})
		lines = append(lines, detailLine{Text: "提示：Enter/Space 打开全文，e 按当前筛选导出，a 打开操作菜单，Esc 返回速览。", Tone: "muted"})
	}
	return lines
}

// ---- detail content builders ----

func runDetailLines(r contract.Run) []detailLine {
	var lines []detailLine
	lines = append(lines, detailLine{Text: fmt.Sprintf("Run #%s · %s", r.ID, r.Title), Tone: "focus"})
	lines = append(lines, detailLine{Text: fmt.Sprintf("状态 %s · Agent %s · 类型 %s · 触发 %s", statusLabel(r.Status), fallback(r.Agent, "—"), fallback(r.Kind, "—"), fallback(r.Trigger, "—")), Tone: "base"})
	lines = append(lines, detailLine{Text: fmt.Sprintf("开始 %s · 结束 %s · 总耗时 %s · 重试 %d 次", fmtDateTime(r.StartedAt), fmtDateTime(r.FinishedAt), manualDuration(r.DurationMs), r.RetryCount), Tone: "muted"})
	if r.QueueReason != "" {
		lines = append(lines, detailLine{Text: "排队原因：" + r.QueueReason, Tone: "warn"})
	}
	if r.Error != "" {
		lines = append(lines, detailLine{Text: "错误：" + r.Error, Tone: "error"})
	}
	if r.LastEvidence != "" {
		lines = append(lines, detailLine{Text: "最新证据：" + r.LastEvidence, Tone: ""})
	}
	lines = append(lines, detailLine{Text: "", Tone: ""})
	lines = append(lines, detailLine{Text: "步骤清单", Tone: "focus"})
	for _, st := range r.Steps {
		tone := statusTone(st.Status)
		line := fmt.Sprintf("  %s %d %s %s · %s %s", statusGlyphPlain(st.Status), st.Index, kindIcon(st.Kind), st.Name, statusLabel(st.Status), manualDuration(st.DurationMs))
		if st.Error != "" {
			line += " · " + st.Error
		} else if st.Summary != "" {
			line += " · " + st.Summary
		}
		lines = append(lines, detailLine{Text: line, Tone: tone})
	}
	lines = append(lines, detailLine{Text: "", Tone: ""})
	lines = append(lines, detailLine{Text: "Esc 关闭后按 Tab 进入步骤列表；Enter 查看选中步骤；l 查看该运行日志；e 导出该范围。", Tone: "muted"})
	return lines
}

func statusGlyphPlain(status string) string {
	switch status {
	case "done":
		return "✓"
	case "failed":
		return "×"
	case "running":
		return "●"
	case "waiting", "loading", "unloading":
		return "◐"
	case "queued":
		return "○"
	default:
		return "·"
	}
}

func stepDetailLines(r contract.Run, st contract.Step) []detailLine {
	tone := statusTone(st.Status)
	var lines []detailLine
	lines = append(lines, detailLine{Text: fmt.Sprintf("步骤 %d · %s", st.Index, st.Name), Tone: "focus"})
	lines = append(lines, detailLine{Text: fmt.Sprintf("状态 %s · 类型 %s · 所属 Run #%s (%s)", statusLabel(st.Status), fallback(st.Kind, "—"), r.ID, r.Title), Tone: tone})
	lines = append(lines, detailLine{Text: fmt.Sprintf("开始 %s · 耗时 %dms · 重试 %d 次", fmtDateTime(st.Start), st.DurationMs, st.Retries), Tone: "muted"})
	lines = append(lines, detailLine{Text: "", Tone: ""})
	lines = append(lines, detailLine{Text: "摘要", Tone: "focus"})
	lines = append(lines, detailLine{Text: "  " + fallback(st.Summary, "—"), Tone: ""})
	if st.Detail != "" {
		lines = append(lines, detailLine{Text: "", Tone: ""})
		lines = append(lines, detailLine{Text: "详情", Tone: "focus"})
		lines = append(lines, detailLine{Text: "  " + st.Detail, Tone: ""})
	}
	if st.WaitingOn != "" {
		lines = append(lines, detailLine{Text: "等待中：" + st.WaitingOn, Tone: "warn"})
	}
	if st.Error != "" {
		lines = append(lines, detailLine{Text: "错误：" + st.Error, Tone: "error"})
	}
	if st.Kind == "model" || st.TTFTMs > 0 || st.InputTokens > 0 || st.OutputTokens > 0 {
		lines = append(lines, detailLine{Text: "", Tone: ""})
		lines = append(lines, detailLine{Text: "模型数据", Tone: "focus"})
		lines = append(lines, detailLine{Text: fmt.Sprintf("  首字 %.2fs · 输入 %s tokens · 输出 %s tokens", st.TTFTMs/1000, shortTokens(st.InputTokens), shortTokens(st.OutputTokens)), Tone: "base"})
	}
	lines = append(lines, detailLine{Text: "", Tone: ""})
	lines = append(lines, detailLine{Text: "l 查看该步骤日志 · e 导出该范围 · Esc 关闭", Tone: "muted"})
	return lines
}

func splitModelPath(p string) (dir, base string) {
	i := strings.LastIndexAny(p, `/\`)
	if i < 0 {
		return "", p
	}
	return p[:i], p[i+1:]
}

func modelDetailLines(m contract.ModelSlot, now time.Time) []detailLine {
	// 两列键值排版：只展示该模型自身的数据，未知值显示 — 而不是 0。
	field := func(label, value, tone string) detailLine {
		const labelW = 10
		pad := labelW - runewidth.StringWidth(label)
		if pad < 1 {
			pad = 1
		}
		return detailLine{Text: "  " + label + strings.Repeat(" ", pad) + value, Tone: tone}
	}
	section := func(title string) detailLine { return detailLine{Text: title, Tone: "focus"} }

	var lines []detailLine
	lines = append(lines, section("运行状态"))
	state := statusLabel(fallback(m.State, "idle"))
	lines = append(lines, field("状态", state, statusTone(m.State)))
	lines = append(lines, field("槽位", fallback(m.Slot, "—"), "base"))
	if m.Kind != "" {
		lines = append(lines, field("类型", m.Kind, "base"))
	}
	lastUsed := "未记录"
	if !m.LastUsed.IsZero() {
		lastUsed = fmt.Sprintf("%s（%s）", m.LastUsed.Local().Format("2006-01-02 15:04:05"), fmtAgo(now, m.LastUsed))
	}
	lines = append(lines, field("最近使用", lastUsed, "muted"))

	lines = append(lines, detailLine{Text: "", Tone: ""})
	lines = append(lines, section("性能与上下文"))
	ctxPart := "—"
	if m.ContextMax > 0 {
		ctxPart = fmt.Sprintf("%s / %s (%s)", shortTokens(m.ContextUsed), shortTokens(m.ContextMax), percentStr(float64(m.ContextUsed)/float64(m.ContextMax)))
	} else if m.ContextUsed > 0 {
		ctxPart = fmt.Sprintf("%s / —", shortTokens(m.ContextUsed))
	}
	lines = append(lines, field("上下文", ctxPart, "base"))
	tps := "—"
	if m.TokensPerSec > 0 {
		tps = fmt.Sprintf("%.1f tok/s", m.TokensPerSec)
	}
	lines = append(lines, field("吞吐", tps, "base"))
	ttft := "—"
	if m.TTFTMs > 0 {
		if m.TTFTMs >= 1000 {
			ttft = fmt.Sprintf("%.2fs", m.TTFTMs/1000)
		} else {
			ttft = fmt.Sprintf("%.0fms", m.TTFTMs)
		}
	}
	lines = append(lines, field("首字延迟", ttft, "base"))
	vram := "—"
	switch {
	case m.CPUOnly:
		vram = "CPU（不占显存）"
	case m.State == "loaded" || m.VRAMMiB > 0:
		vram = fmt.Sprintf("%d MiB", m.VRAMMiB)
	case m.State == "idle":
		vram = "未占用"
	}
	lines = append(lines, field("显存", vram, "base"))

	var info []detailLine
	if file := strings.TrimSpace(m.File); file != "" {
		dir, base := splitModelPath(file)
		info = append(info, field("文件", base, "muted"))
		if dir != "" {
			info = append(info, field("路径", dir, "muted"))
		}
	}
	if q := strings.TrimSpace(m.Quant); q != "" {
		info = append(info, field("量化", q, "base"))
	}
	if s := strings.TrimSpace(m.Sampling); s != "" {
		info = append(info, field("采样参数", s, "base"))
	}
	if n := strings.TrimSpace(m.Note); n != "" {
		info = append(info, field("备注", n, "muted"))
	}
	if len(info) > 0 {
		lines = append(lines, detailLine{Text: "", Tone: ""})
		lines = append(lines, section("模型信息"))
		lines = append(lines, info...)
	}

	lines = append(lines, detailLine{Text: "", Tone: ""})
	lines = append(lines, detailLine{Text: "a 操作（装载 / 卸载 / 释放 KV）· l 模型日志 · e 导出 · Esc 关闭", Tone: "muted"})
	return lines
}

func agentDetailLines(ag contract.AgentState, now time.Time) []detailLine {
	tone := statusTone(ag.Status)
	var lines []detailLine
	lines = append(lines, detailLine{Text: fmt.Sprintf("%s · %s", ag.Name, agentKindLabel(ag.Kind)), Tone: "focus"})
	lines = append(lines, detailLine{Text: fmt.Sprintf("状态 %s · 模型 %s", statusLabel(ag.Status), fallback(ag.Model, "—")), Tone: tone})
	if ag.Error != "" {
		lines = append(lines, detailLine{Text: "错误：" + ag.Error, Tone: "error"})
	}
	runPart := "当前无运行"
	if ag.CurrentRunID != "" {
		runPart = fmt.Sprintf("当前 Run #%s · 步骤 %d/%d", ag.CurrentRunID, ag.CurrentStep, ag.CurrentTotal)
	}
	lines = append(lines, detailLine{Text: runPart, Tone: "base"})
	ratio := ag.ContextPct
	if ag.ContextMax > 0 {
		ratio = float64(ag.ContextUsed) / float64(ag.ContextMax)
	}
	lines = append(lines, detailLine{Text: fmt.Sprintf("上下文 %s / %s (%s)", shortTokens(ag.ContextUsed), shortTokens(ag.ContextMax), percentStr(ratio)), Tone: "base"})
	lines = append(lines, detailLine{Text: fmt.Sprintf("工具 %d 个 · 最近调用 %s（成功 %v，%s）", ag.ToolCount, fallback(ag.LastTool, "—"), ag.LastToolOK, manualDuration(ag.LastToolMs)), Tone: "muted"})
	lines = append(lines, detailLine{Text: fmt.Sprintf("记忆写入 %d 条 · 最近写入 %s (%s)", ag.MemoryWrites, fmtTime(ag.MemoryLastAt), fmtAgo(now, ag.MemoryLastAt)), Tone: "muted"})
	lines = append(lines, detailLine{Text: fmt.Sprintf("最近活动 %s (%s)", fmtTime(ag.LastActive), fmtAgo(now, ag.LastActive)), Tone: "muted"})
	if ag.MemorySummary != "" {
		lines = append(lines, detailLine{Text: "记忆摘要：" + ag.MemorySummary, Tone: ""})
	}
	if ag.Description != "" {
		lines = append(lines, detailLine{Text: "", Tone: ""})
		lines = append(lines, detailLine{Text: "说明", Tone: "focus"})
		lines = append(lines, detailLine{Text: "  " + ag.Description, Tone: ""})
	}
	lines = append(lines, detailLine{Text: "", Tone: ""})
	lines = append(lines, detailLine{Text: "l 查看该智能体日志 · a 操作 · e 导出日志 · Esc 关闭", Tone: "muted"})
	return lines
}

func configDiffLines(preview contract.ConfigPreview, entries []contract.ConfigEntry) []detailLine {
	var lines []detailLine
	if !preview.Valid {
		lines = append(lines, detailLine{Text: "校验未通过，无法应用", Tone: "error"})
		for _, e := range preview.Errors {
			lines = append(lines, detailLine{Text: "  × " + e, Tone: "error"})
		}
		lines = append(lines, detailLine{Text: "", Tone: ""})
	}
	if len(preview.Changes) == 0 {
		lines = append(lines, detailLine{Text: "草稿与当前生效值没有差异。", Tone: "muted"})
	}
	byPath := map[string]contract.ConfigEntry{}
	for _, e := range entries {
		byPath[e.Path] = e
	}
	for _, ch := range preview.Changes {
		entry := byPath[ch.Path]
		lines = append(lines, detailLine{Text: fmt.Sprintf("● %s", ch.Path), Tone: "focus"})
		oldText, newText := ch.OldText, ch.NewText
		if entry.Secret {
			oldText, newText = "••••••", "••••••（已修改）"
		}
		lines = append(lines, detailLine{Text: fmt.Sprintf("  %s → %s", fallback(oldText, "—"), fallback(newText, "—")), Tone: "base"})
		lines = append(lines, detailLine{Text: fmt.Sprintf("  分组 %s · 来源 %s · 生效方式 %s", fallback(entry.Group, "—"), fallback(ch.Source, "—"), effectLabel(ch.Effect)), Tone: "muted"})
		if entry.Description != "" {
			lines = append(lines, detailLine{Text: "  说明 " + entry.Description, Tone: "muted"})
		}
		if entry.Validation != "" {
			lines = append(lines, detailLine{Text: "  校验 " + entry.Validation, Tone: "muted"})
		}
		lines = append(lines, detailLine{Text: "", Tone: ""})
	}
	if len(preview.Warnings) > 0 {
		lines = append(lines, detailLine{Text: "警告", Tone: "focus"})
		for _, w := range preview.Warnings {
			lines = append(lines, detailLine{Text: "  ! " + w, Tone: "warn"})
		}
		lines = append(lines, detailLine{Text: "", Tone: ""})
	}
	if len(preview.Errors) > 0 && preview.Valid {
		lines = append(lines, detailLine{Text: "校验提示", Tone: "focus"})
		for _, e := range preview.Errors {
			lines = append(lines, detailLine{Text: "  ! " + e, Tone: "warn"})
		}
		lines = append(lines, detailLine{Text: "", Tone: ""})
	}
	if preview.NeedsRestart {
		lines = append(lines, detailLine{Text: "本次修改包含需重启项：应用后写入磁盘并回读校验，但不会自动重启服务；重启由你手动决定。", Tone: "warn"})
	} else {
		lines = append(lines, detailLine{Text: "本次修改均可按声明的方式生效（热生效 / 下次请求）；不会自动重启服务。", Tone: "muted"})
	}
	lines = append(lines, detailLine{Text: "", Tone: ""})
	if preview.Valid {
		lines = append(lines, detailLine{Text: "Enter 确认并应用（写入前备份，原子落盘并回读，结果记审计日志） · Esc 取消 · Up/Down 滚动", Tone: "muted"})
	} else {
		lines = append(lines, detailLine{Text: "Esc 返回修改 · Up/Down 滚动", Tone: "muted"})
	}
	return lines
}

// ensure tcell is referenced in this file for style helpers if needed.
var _ = tcell.StyleDefault
