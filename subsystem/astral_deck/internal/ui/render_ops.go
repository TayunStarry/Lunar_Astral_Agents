package ui

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/gdamore/tcell/v2"
	"github.com/mattn/go-runewidth"
	"github.com/skip2/go-qrcode"
)

// ---- 网络 / HTTPS 共享页 ----

func (a *App) drawNetwork(c Canvas) {
	c.Fill(a.th.Base())
	p := a.snap.Network.Proxy
	stateVal, stateTone := "未启动", "muted"
	if p.Running {
		stateVal, stateTone = "运行中", "live"
	}
	listenPort := a.proxyPort
	backendPort := a.proxyBackend
	if p.Running {
		listenPort = p.ProxyPort
		backendPort = p.BackendPort
	}
	kpis := []kpiItem{
		{"HTTPS 代理", stateVal, stateTone},
		{"活动连接", fmt.Sprintf("%d", p.ActiveConnections), toneFromCount(int(p.ActiveConnections), "info", "muted")},
		{"代理端口", fmt.Sprintf("%d", listenPort), "accent"},
		{"后端端口", fmt.Sprintf("localhost:%d", backendPort), "base"},
	}
	cols := 4
	if c.w < 64 {
		cols = 2
	}
	used := a.drawKPIs(c, 0, kpis, cols)
	rem := c.h - used
	if rem < 4 {
		return
	}
	body := c.Sub(0, used, c.w, rem)
	// 二维码文本块含静区为 29 列 × 15 行；左右分栏至少需要 34 列二维码 + 1 列间隔 + 29 列代理面板。
	// 达到 64 列即并排展示，避免 80 列附近误落入上下堆叠后高度不足。
	if body.w >= 64 {
		qrW := clampInt(body.w*42/100, 34, 44)
		leftW := body.w - qrW - 1
		a.drawProxyPanel(body.Sub(0, 0, leftW, body.h))
		a.drawProxyQR(body.Sub(leftW+1, 0, qrW, body.h))
		return
	}
	if body.h >= 15 {
		qrH := minInt(17, body.h)
		panelH := body.h - qrH - 1
		top := 0
		if panelH < 6 {
			qrH = minInt(15, body.h)
			a.drawProxyQR(body.Sub(0, 0, body.w, qrH))
			return
		}
		a.drawProxyPanel(body.Sub(0, top, body.w, panelH))
		a.drawProxyQR(body.Sub(0, top+panelH+1, body.w, qrH))
		return
	}
	a.drawProxyPanel(body.Sub(0, 0, body.w, maxInt(1, body.h-1)))
	if body.h >= 2 {
		hint := fmt.Sprintf("二维码需至少 66×20（码面 29×15）；当前 %d×%d，请放大窗口", c.w, c.h+3)
		c.TextClip(0, body.h-1, body.w, a.th.Tone("warn"), hint)
	}
}

func (a *App) drawProxyPanel(area Canvas) {
	p := a.snap.Network.Proxy
	box := area.Box(0, 0, area.w, area.h, "HTTPS 共享代理", "focus")
	if box.w <= 0 || box.h <= 0 {
		return
	}
	y := 0
	if p.Running {
		glyph := a.th.StatusGlyph("running")
		box.Text(0, y, a.th.Tone("live"), glyph)
		box.TextClip(2, y, box.w-2, a.th.FocusStyle(), "运行中")
		url := fallback(p.URL, fmt.Sprintf("https://%s:%d", fallback(p.IP, "127.0.0.1"), p.ProxyPort))
		box.RightAlign(0, y, box.w, a.th.AccentStyle(), url)
		y++
		if y < box.h {
			target := fmt.Sprintf("→ localhost:%d · IP %s · %d 连接", p.BackendPort, fallback(p.IP, "—"), p.ActiveConnections)
			box.TextClip(0, y, box.w, a.th.MutedStyle(), target)
			y++
		}
	} else {
		glyph := a.th.StatusGlyph("idle")
		box.Text(0, y, a.th.MutedStyle(), glyph)
		box.TextClip(2, y, box.w-2, a.th.FocusStyle(), "未启动")
		if p.AutoStart {
			box.RightAlign(0, y, box.w, a.th.MutedStyle(), "已启用自动启动")
		}
		y++
		if y < box.h {
			box.TextClip(0, y, box.w, a.th.MutedStyle(), "配置手机等终端通过 HTTPS 安全接入本机 Web 服务")
			y++
		}
	}
	if y < box.h {
		box.HLine(y, a.th.BorderStyle(), a.th.Glyph("─", "-"))
		y++
	}
	formTop := y
	focused := func(row int) bool { return a.networkFocus == row }
	drawFormRow := func(row int, label, value, hint string) {
		if row >= box.h {
			return
		}
		mark := "  "
		st := a.th.MutedStyle()
		vst := a.th.FocusStyle()
		if focused(row) {
			mark = a.th.Glyph("▸ ", "> ")
			st = a.th.FocusStyle()
			vst = a.th.SelectedStyle()
		}
		fillRect(box, 0, row, box.w, 1, a.th.PanelStyle())
		markStyle := st
		if focused(row) {
			markStyle = a.th.AccentStyle()
		}
		box.Text(0, row, markStyle, mark)
		box.TextClip(2, row, 10, st, label)
		valStyle := vst
		if focused(row) {
			fillRect(box, 12, row, 15, 1, a.th.SelectedStyle())
		}
		box.TextClip(12, row, 15, valStyle, " "+value+" ")
		hw := runewidth.StringWidth(hint)
		if box.w > 12+15+2+hw {
			box.RightAlign(12, row, box.w-12, a.th.MutedStyle(), hint)
		}
		box.AddHit(0, row, box.w, 1, "page.row.network", strconv.Itoa(row))
	}
	ipsHint := "←/→ 切换 IP"
	drawFormRow(formTop, "后端端口", strconv.Itoa(a.proxyBackend), "Enter 编辑")
	drawFormRow(formTop+1, "代理端口", strconv.Itoa(a.proxyPort), "Enter 编辑")
	drawFormRow(formTop+2, "绑定 IP", fallback(a.proxyIP, "127.0.0.1"), ipsHint)
	actionRow := formTop + 3
	if actionRow < box.h {
		tone := "ok"
		button := "启动 HTTPS 代理"
		if p.Running {
			button = "停止 HTTPS 代理"
			tone = "warn"
		}
		if focused(3) {
			fillRect(box, 0, actionRow, box.w, 1, a.th.SelectedStyle())
			box.Text(0, actionRow, a.th.SelectedStyle(), fmt.Sprintf("  [ Enter ]  %s  ", button))
		} else {
			box.Text(2, actionRow, a.th.Tone(tone), "[ Enter ]")
			box.TextClip(12, actionRow, box.w-12, a.th.Tone(tone), button)
		}
		box.AddHit(0, actionRow, box.w, 1, "page.row.network", "3")
	}
	noteRow := actionRow + 2
	if p.Error != "" && noteRow < box.h {
		box.TextClip(0, noteRow, box.w, a.th.Tone("error"), a.th.Glyph("× ", "x ")+p.Error)
		noteRow++
	}
	if noteRow < box.h {
		note := "本机服务监听 127.0.0.1，代理绑定到所选地址。"
		if p.AllowLAN {
			note = "已允许局域网访问（allow_lan = true）。"
		}
		box.TextClip(0, noteRow, box.w, a.th.MutedStyle(), note)
	}
}

// qrBlockLines 生成用于黑白终端显示的二维码文本块：深色模块为前景半块字符、
// 浅色模块为空白，整块绘制在强制白色背景上，并保留 2 模块白色静区，
// 避免主题深色底、反色或缺少留白导致扫码失败。
// 注意：二维码文本块使用半块字符（U+2580/U+2584/U+2588），这些字符在东亚宽字符
// 模式下会被 runewidth 判为 2 列，但终端实际仍按 1 列绘制。这里必须按 rune 数
// 计算列宽，避免在 EastAsianWidth=true 的环境中误判“二维码放不下”。
func qrBlockLines(url string, maxW, maxH int) []string {
	if strings.TrimSpace(url) == "" {
		return nil
	}
	qr, err := qrcode.New(url, qrcode.Low)
	if err != nil {
		return nil
	}
	qr.DisableBorder = true
	// inverseColor=true：深色模块绘制为 █/▀/▄ 前景块，浅色模块留空；
	// 配合下方白底黑字画布，即得到可扫描的黑白二维码。
	raw := strings.TrimRight(qr.ToSmallString(true), "\n")
	if raw == "" {
		return nil
	}
	base := strings.Split(raw, "\n")
	if len(base) == 0 {
		return nil
	}
	// 水平保留 2 列白边；垂直因每行承载上下两个模块，只增加 1 行白边（等效上下各 2 模块，
	// 加上字符自身高度共 2 模块静区），保证 80×24 下仍能完整显示二维码。
	const marginX = 2
	const marginY = 1
	width := 0
	for _, line := range base {
		if w := len([]rune(line)); w > width {
			width = w
		}
	}
	pad := strings.Repeat(" ", marginX)
	blank := strings.Repeat(" ", width+marginX*2)
	lines := make([]string, 0, len(base)+marginY*2)
	for i := 0; i < marginY; i++ {
		lines = append(lines, blank)
	}
	for _, line := range base {
		if w := len([]rune(line)); w < width {
			line += strings.Repeat(" ", width-w)
		}
		lines = append(lines, pad+line+pad)
	}
	for i := 0; i < marginY; i++ {
		lines = append(lines, blank)
	}
	if maxH > 0 && len(lines) > maxH {
		return nil
	}
	if maxW > 0 && width+marginX*2 > maxW {
		return nil
	}
	return lines
}

func (a *App) drawQRBlock(box Canvas, lines []string, top int) {
	// 强制黑字白底，不随主题/NoColor/终端背景改变对比度。
	qrStyle := tcell.StyleDefault.Foreground(tcell.ColorBlack).Background(tcell.ColorWhite)
	maxW := 0
	for _, line := range lines {
		if w := len([]rune(line)); w > maxW {
			maxW = w
		}
	}
	x0 := maxInt(0, (box.w-maxW)/2)
	for i, line := range lines {
		y := top + i
		if y < 0 || y >= box.h {
			continue
		}
		runes := []rune(line)
		for dx := 0; dx < maxW; dx++ {
			r := ' '
			if dx < len(runes) {
				r = runes[dx]
			}
			box.SetRune(x0+dx, y, r, qrStyle)
		}
	}
}

func (a *App) drawProxyQR(area Canvas) {
	p := a.snap.Network.Proxy
	url := fallback(p.URL, "")
	if p.Running && url != "" && area.h < 17 {
		// 低高度：省去标题边框，把完整二维码块直接铺在可用区域内（15 行 × 29 列）。
		lines := qrBlockLines(url, area.w, area.h)
		if lines == nil {
			lines = qrBlockLines(url, area.w, area.h-2)
		}
		if lines != nil {
			top := maxInt(0, (area.h-len(lines))/2)
			a.drawQRBlock(area, lines, top)
			return
		}
	}
	box := area.Box(0, 0, area.w, area.h, "扫码接入", "")
	if box.w <= 0 || box.h <= 0 {
		return
	}
	if !p.Running || url == "" {
		mid := box.h / 2
		if mid > 0 {
			box.RightAlign(0, mid-1, box.w, a.th.MutedStyle(), "代理未启动")
			box.RightAlign(0, mid, box.w, a.th.MutedStyle(), "启动后在此显示接入二维码")
		}
		if box.h > 4 {
			target := fmt.Sprintf("https://%s:%d", fallback(a.proxyIP, "127.0.0.1"), a.proxyPort)
			box.RightAlign(0, box.h-1, box.w, a.th.Tone("accent"), target)
		}
		return
	}
	urlLines := wrapText(url, box.w)
	if len(urlLines) > 2 {
		urlLines = urlLines[:2]
	}
	// 优先为二维码留出底部地址行；空间不足时省去面板底部地址（左侧代理面板已显示 URL），
	// 保证 80×24 的最小终端也能直接呈现完整二维码。
	compact := false
	lines := qrBlockLines(url, box.w, box.h-len(urlLines)-1)
	if lines == nil {
		lines = qrBlockLines(url, box.w, box.h)
		compact = true
	}
	if lines == nil {
		box.TextClip(0, 0, box.w, a.th.FocusStyle(), "扫码地址")
		for i, line := range urlLines {
			if i+1 < box.h {
				box.TextClip(0, 1+i, box.w, a.th.AccentStyle(), line)
			}
		}
		if len(urlLines)+1 < box.h {
			box.TextClip(0, len(urlLines)+1, box.w, a.th.MutedStyle(),
				fmt.Sprintf("当前区域 %d×%d，二维码需至少 29×15（建议终端 66×22）", box.w, box.h))
		}
		return
	}
	availH := box.h
	if !compact {
		availH = box.h - len(urlLines) - 1
	}
	top := 0
	if availH > len(lines) {
		top = (availH - len(lines)) / 2
	}
	a.drawQRBlock(box, lines, top)
	if compact {
		return
	}
	for i, line := range urlLines {
		y := box.h - len(urlLines) + i
		if y < 0 {
			continue
		}
		box.RightAlign(0, y, box.w, a.th.AccentStyle(), line)
	}
}

// ---- 安全 / 桌面操作页 ----

func (a *App) drawSecurity(c Canvas) {
	c.Fill(a.th.Base())
	sec := a.desktopSecurityState()
	authVal, authTone := "已锁定", "warn"
	if sec.Unlocked {
		authVal, authTone = "已解锁", "ok"
	}
	taskVal, taskTone := "空闲", "muted"
	if sec.Running {
		taskVal, taskTone = "运行中", "live"
		if sec.Stopping {
			taskVal, taskTone = "停止中", "warn"
		}
	}
	keyVal, keyTone := "已载入", "accent"
	if !sec.Available {
		keyVal, keyTone = "远端不可见", "muted"
	}
	providerVal := "仅本机"
	if sec.Available {
		providerVal = "本机控制台"
	}
	kpis := []kpiItem{
		{"桌面授权", authVal, authTone},
		{"桌面任务", taskVal, taskTone},
		{"密钥", keyVal, keyTone},
		{"可见范围", providerVal, "base"},
	}
	cols := 4
	if c.w < 76 {
		cols = 2
	}
	used := a.drawKPIs(c, 0, kpis, cols)
	rem := c.h - used
	if rem < 4 {
		return
	}
	body := c.Sub(0, used, c.w, rem)
	if body.w >= 96 {
		leftW := int(float64(body.w) * 0.56)
		a.drawSecurityAuth(body.Sub(0, 0, leftW, body.h))
		a.drawDesktopRun(body.Sub(leftW+1, 0, body.w-leftW-1, body.h))
		return
	}
	authH := minInt(body.h, 14)
	if body.h > 10 {
		authH = clampInt(body.h/2+1, 8, 14)
	}
	a.drawSecurityAuth(body.Sub(0, 0, body.w, authH))
	if body.h-authH-1 >= 4 {
		a.drawDesktopRun(body.Sub(0, authH+1, body.w, body.h-authH-1))
	}
}

func groupKey(key string) string {
	key = strings.TrimSpace(key)
	if len(key) <= 8 {
		return key
	}
	var parts []string
	for len(key) > 8 {
		parts = append(parts, key[:8])
		key = key[8:]
	}
	if key != "" {
		parts = append(parts, key)
	}
	return strings.Join(parts, " ")
}

func (a *App) drawSecurityAuth(area Canvas) {
	sec := a.desktopSecurityState()
	box := area.Box(0, 0, area.w, area.h, "桌面操作授权", "focus")
	if box.w <= 0 || box.h <= 0 {
		return
	}
	y := 0
	if a.securityErr != "" {
		for i, line := range wrapText(a.securityErr, box.w) {
			if i >= box.h {
				break
			}
			box.TextClip(0, i, box.w, a.th.Tone("warn"), line)
		}
		if box.h > len(wrapText(a.securityErr, box.w))+1 {
			box.TextClip(0, len(wrapText(a.securityErr, box.w))+1, box.w, a.th.MutedStyle(),
				"桌面操作密钥只在本机进程中读取，不经 HTTP / SSE 广播。")
		}
		return
	}
	statusLine := "已锁定：琉璃的 desktop 工具会被拒绝执行"
	statusTone := "warn"
	glyph := a.th.StatusGlyph("waiting")
	if sec.Unlocked {
		statusLine = "已解锁：本机已授权桌面操作，可随时重新锁定"
		statusTone = "ok"
		glyph = a.th.StatusGlyph("live")
	}
	if y < box.h {
		box.Text(0, y, a.th.Tone(statusTone), glyph)
		box.TextClip(2, y, box.w-2, a.th.Tone(statusTone), statusLine)
		y++
	}
	y++
	if y < box.h {
		box.TextClip(0, y, box.w, a.th.MutedStyle(), "本机密钥（照抄后按 Enter / u 输入即可解锁）")
		y++
	}
	keyLines := wrapText(groupKey(sec.Key), maxInt(8, box.w-2))
	for _, line := range keyLines {
		if y >= box.h-4 {
			break
		}
		fillRect(box, 0, y, box.w, 1, a.th.RaisedStyle())
		box.TextClip(2, y, box.w-4, a.th.AccentStyle(), line)
		y++
	}
	if y < box.h {
		y++
	}
	actions := []struct {
		label string
		desc  string
		tone  string
		on    bool
	}{
		{"输入密钥并解锁", "u / Enter", "ok", true},
		{"锁定桌面操作", "s", "warn", sec.Unlocked},
		{"中断桌面任务", "x", "error", sec.Running},
	}
	base := y
	for i, act := range actions {
		row := base + i
		if row >= box.h {
			break
		}
		focused := a.securityFocus == i
		enabled := act.on
		if focused {
			fillRect(box, 0, row, box.w, 1, a.th.SelectedStyle())
			prefix := "▸ "
			if i == 0 {
				prefix = "▸ [ Enter ] "
			}
			box.Text(1, row, a.th.SelectedStyle(), prefix+act.label)
			if box.w > runewidth.StringWidth(prefix+act.label)+runewidth.StringWidth(act.desc)+6 {
				box.RightAlign(2, row, box.w-4, a.th.SelectedStyle(), "["+act.desc+"]")
			}
		} else {
			st := a.th.Tone(act.tone)
			if !enabled {
				st = a.th.MutedStyle()
			}
			label := "  " + act.label
			if i == 0 {
				label = "  [ Enter ] " + act.label
			}
			box.TextClip(1, row, box.w-2, st, label)
		}
		box.AddHit(0, row, box.w, 1, "page.row.security", strconv.Itoa(i))
	}
	if base+len(actions)+1 < box.h {
		note := "解锁状态仅保存在内存中，退出或重启控制台后自动恢复锁定。"
		box.TextClip(0, base+len(actions)+1, box.w, a.th.MutedStyle(), note)
	}
}

func (a *App) drawDesktopRun(area Canvas) {
	sec := a.desktopSecurityState()
	box := area.Box(0, 0, area.w, area.h, "桌面任务状态", "")
	if box.w <= 0 || box.h <= 0 {
		return
	}
	y := 0
	if !sec.Running && sec.StartedAt.IsZero() {
		box.TextClip(0, y, box.w, a.th.MutedStyle(), "当前没有桌面任务")
		if box.h > 2 {
			box.TextClip(0, y+2, box.w, a.th.MutedStyle(), "当琉璃调用 desktop 工具时，此处显示执行状态、指令与结果。")
			box.TextClip(0, y+3, box.w, a.th.MutedStyle(), "若尚未解锁，任务会在启动前被拒绝并记录到日志。")
		}
		return
	}
	status := "已结束"
	statusTone := "muted"
	if sec.Running {
		status = "运行中"
		statusTone = "live"
		if sec.Stopping {
			status = "正在停止"
			statusTone = "warn"
		}
	} else if sec.Error != "" {
		status = "异常结束"
		statusTone = "error"
	}
	if y < box.h {
		box.Text(0, y, a.th.Tone(statusTone), a.th.StatusGlyph(map[bool]string{true: "running", false: "done"}[sec.Running]))
		box.TextClip(2, y, box.w-2, a.th.Tone(statusTone), status)
		y++
	}
	if y < box.h && !sec.StartedAt.IsZero() {
		line := "开始 " + fmtTime(sec.StartedAt)
		if sec.Running {
			line += " · 已运行 " + manualDuration(int64(a.now().Sub(sec.StartedAt).Milliseconds()))
		} else if !sec.FinishedAt.IsZero() {
			line += " · 结束 " + fmtTime(sec.FinishedAt)
		}
		box.TextClip(0, y, box.w, a.th.MutedStyle(), line)
		y++
	}
	if y < box.h {
		y++
	}
	if sec.Instruction != "" && y < box.h {
		box.TextClip(0, y, box.w, a.th.FocusStyle(), "指令")
		y++
		for _, line := range wrapText(sec.Instruction, box.w) {
			if y >= box.h {
				break
			}
			box.TextClip(0, y, box.w, a.th.Base(), line)
			y++
		}
	}
	if sec.Error != "" && y < box.h {
		y++
		box.TextClip(0, y, box.w, a.th.Tone("error"), a.th.Glyph("× 失败：", "x 失败：")+sec.Error)
		y++
	}
	if sec.Result != "" && y < box.h {
		y++
		box.TextClip(0, y, box.w, a.th.MutedStyle(), "结果")
		y++
		for _, line := range wrapText(sec.Result, box.w) {
			if y >= box.h {
				break
			}
			box.TextClip(0, y, box.w, a.th.Base(), line)
			y++
		}
	}
}
