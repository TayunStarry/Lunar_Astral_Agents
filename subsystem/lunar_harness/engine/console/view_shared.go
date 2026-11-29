package console

// view_shared.go 「共享与前端」分页：把扫码接入、共享端点与前端群聊状态收在一页。
//
// 排版取舍：
//   - 宽屏两栏：左栏二维码 + 端点，右栏前端状态 + 接入提示；
//   - 高终端把左栏拆成「扫码 / 端点」两块，右栏拆成「前端 / 提示」两块，
//     四块高度各自吃满，避免二维码周围留出大片空白；
//   - 矮终端退回单块二维码 + 下方紧凑提示，二维码仍优先完整显示。

import (
	"fmt"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

const (
	// accessTwoColMin 双栏所需的最小内容区宽度：再窄就上下堆叠。
	accessTwoColMin = 56
	// accessGap 两栏之间的留白列数。
	accessGap = 3
)

// sharedKeys 共享与前端页键位
func sharedKeys(m appModel) []keyHint {
	if m.proxy.focused {
		if m.proxy.running {
			return []keyHint{kh("Enter", "停止共享"), kh("Esc", "收起设置")}
		}
		if m.proxy.stopping {
			return []keyHint{kh("Esc", "收起设置")}
		}
		return []keyHint{
			kh("↑/↓ Tab", "切换输入框 / 绑定 IP"),
			kh("Enter", "启动共享"),
			kh("Esc", "收起设置"),
		}
	}
	if m.proxy.running {
		return []keyHint{
			kh("Enter", "停止共享"),
			kh("p", "调整端点"),
			kh("r", "唤起前端"),
		}
	}
	return []keyHint{
		kh("Enter", "启动共享"),
		kh("p", "调整端点"),
		kh("r", "唤起前端"),
	}
}

// sharedContext 标题栏状态：运行中给接入地址，未运行给状态。
func sharedContext(m appModel) string {
	switch {
	case m.proxy.stopping:
		return "停止中"
	case m.proxy.running:
		return "运行中"
	}
	return "未启动"
}

// updateShared 共享与前端页事件：Enter 启停、p 展开端点、r 重新唤起前端。
func (m appModel) updateShared(msg tea.Msg) (tea.Model, tea.Cmd) {
	key, ok := msg.(tea.KeyMsg)
	if !ok {
		return m, nil
	}
	if key.String() == "ctrl+c" {
		return m, tea.Quit
	}
	if m.proxy.focused {
		return m.updateSharedPanel(key)
	}
	switch key.String() {
	case "p", "P":
		return m, m.enterSharedPanel()
	case "r", "R":
		return m.frontendRelaunch()
	case "enter":
		if m.proxy.stopping {
			return m, nil
		}
		if m.proxy.running {
			return m.stopShared()
		}
		m.proxy.errText = ""
		m.setBusy("启动局域共享")
		return m, startProxyCmd(m.proxy)
	case "x", "X":
		return m, tea.Quit
	}
	return m, nil
}

// viewShared 共享与前端页渲染。
func (m appModel) viewShared() string {
	f := m.frameFor("共享与前端", sharedContext(m), sharedKeys(m))
	w, h := f.bodySize()

	body := m.accessBody(w, h)
	if len(body) < h {
		body = centerBlockV(body, w, h)
	}
	return f.render(body)
}

// accessBody 按宽度选择双栏或堆叠。
func (m appModel) accessBody(w, h int) []string {
	if w >= accessTwoColMin && h >= 12 {
		return m.accessColumns(w, h)
	}
	return m.accessStacked(w, h)
}

// accessColumns 双栏：左二维码/端点，右前端/提示。
func (m appModel) accessColumns(w, h int) []string {
	leftW := clampInt(w*40/100, 29, 44)
	rightW := w - leftW - accessGap
	if rightW < 22 {
		return m.accessStacked(w, h)
	}

	// 左栏：高终端拆成二维码 + 端点两块；矮终端只保留一张二维码面板。
	var left []string
	if h >= 26 {
		qrH := clampInt(h*55/100, 17, 22)
		infoH := h - qrH - 1
		if infoH < 6 {
			infoH = 0
		}
		left = append(left, panel("扫码接入", m.sharedQRPanelBody(leftW-4, qrH-2), leftW, qrH)...)
		if infoH > 0 {
			left = append(left, "")
			left = append(left, panel("共享端点", m.sharedEndpointBody(leftW-4, infoH-2), leftW, infoH)...)
		}
	} else {
		left = panel("扫码接入", m.sharedQRPanelBody(leftW-4, h-2), leftW, h)
	}

	// 右栏：前端状态 + 接入提示；高终端时两块按比例吃满。
	frontH := clampInt(h*33/100, 8, 12)
	if frontH > h-6 {
		frontH = h - 6
	}
	tipsH := h - frontH - 1
	var right []string
	right = append(right, panel("前端群聊", m.frontendPanelBody(rightW-4, frontH-2), rightW, frontH)...)
	if tipsH >= 4 {
		right = append(right, "")
		withPorts := h < 26 // 高终端左栏已有端点面板，提示栏不再重复
		right = append(right, panel("接入提示", m.sharedTipsBody(rightW-4, withPorts), rightW, tipsH)...)
	}
	return zipUneven(left, right, leftW, rightW, w)
}

// accessStacked 窄屏：二维码优先，剩余空间放一行前端状态与操作提示。
func (m appModel) accessStacked(w, h int) []string {
	qrH := minInt(h, 15)
	if qrH < 3 {
		return panel("扫码接入", m.sharedQRPanelBody(w-4, maxInt(1, h-2)), w, maxInt(3, h))
	}
	body := panel("扫码接入", m.sharedQRPanelBody(w-4, qrH-2), w, qrH)
	rest := h - qrH - 1
	if rest >= 4 {
		body = append(body, "")
		body = append(body, panel("前端与接入", m.sharedCompactBody(rest-2), w, rest)...)
	} else if rest > 0 {
		body = append(body, "", fitWidth(m.sharedCompactLine(w), w))
	}
	return body
}

// sharedQRBody 运行中的二维码正文：横向居中。保留给带地址的二维码渲染与测试。
func (m appModel) sharedQRBody(w int) []string {
	qr := qrLines(m.proxy.qrText, maxInt(12, w))
	if len(qr) == 0 {
		return wrapPlain("二维码生成失败；请按 p 检查端点后重启共享", maxInt(10, w-4))
	}
	return centerBlock(qr, w)
}

// sharedQRPanelBody 二维码面板内容：状态 + 居中二维码 + 一句接入说明。
// 高度不足时先让位状态与说明，保证二维码本身完整。
func (m appModel) sharedQRPanelBody(w, h int) []string {
	if m.proxy.running {
		qr := qrLines(m.proxy.qrText, maxInt(12, w))
		if len(qr) == 0 {
			return wrapPlain("二维码生成失败；请按 p 检查端点后重启共享", maxInt(10, w-2))
		}
		// 高度只够二维码时，不再插入状态行与说明。
		if h <= len(qr) {
			return centerBlock(qr, w)
		}
		lines := []string{m.sharedStatusLine(w)}
		lines = append(lines, "")
		lines = append(lines, centerBlock(qr, w)...)
		if remain := h - len(lines) - 2; remain >= 0 {
			lines = append(lines, "")
			lines = append(lines, centerBlock([]string{dimStyle.Render("手机扫码 · HTTPS / WSS")}, w)...)
		}
		if remain := h - len(lines) - 2; remain >= 0 {
			lines = append(lines, "")
			lines = append(lines, centerBlock([]string{
				dimStyle.Render(fmt.Sprintf("HTTP %d · HTTPS %d",
					m.sharedHTTPPort(), m.sharedHTTPSPort())),
			}, w)...)
		}
		return fitLines(lines, h)
	}

	title := warnStyle.Render("○ 未启动")
	if m.proxy.stopping {
		title = warnStyle.Render(m.spinner.View() + " 停止中…")
	}
	lines := []string{
		centerBlock([]string{title}, w)[0],
		"",
		centerBlock([]string{dimStyle.Render("手机与电脑连接同一 Wi-Fi")}, w)[0],
		"",
		centerBlock([]string{labelStyle.Render("Enter 启动共享")}, w)[0],
		centerBlock([]string{dimStyle.Render("p 调整端点 · r 唤起前端")}, w)[0],
	}
	if m.proxy.errText != "" {
		lines = append(lines, "")
		lines = append(lines, centerBlock([]string{errStyle.Render("✗ " + truncTo(m.proxy.errText, maxInt(10, w-2)))}, w)...)
	}
	return fitLines(centerBlockV(lines, w, h), h)
}

// sharedStatusLine 运行状态行：连接数取自代理句柄。
func (m appModel) sharedStatusLine(w int) string {
	conns := int64(0)
	if m.proxy.handle != nil {
		conns = m.proxy.handle.ActiveConnections()
	}
	left := okStyle.Render("● 运行中")
	right := dimStyle.Render(fmt.Sprintf("%d 个连接", conns))
	return newRow(maxInt(10, w), false).L(left, "  ").R(right).String()
}

// sharedHTTPPort / sharedHTTPSPort 当前（或预填）端点端口。
func (m appModel) sharedHTTPPort() int {
	if m.proxy.running && m.proxy.info.BackendPort > 0 {
		return m.proxy.info.BackendPort
	}
	return atoiOr(m.proxy.inputs[0].Value(), defaultBackendPort())
}

func (m appModel) sharedHTTPSPort() int {
	if m.proxy.running && m.proxy.info.ProxyPort > 0 {
		return m.proxy.info.ProxyPort
	}
	return atoiOr(m.proxy.inputs[1].Value(), defaultFrontPort())
}

// sharedIP 当前绑定 IP：运行中取实测地址，否则取选中项。
func (m appModel) sharedIP() string {
	if m.proxy.running && m.proxy.info.IP != "" {
		return m.proxy.info.IP
	}
	if len(m.proxy.ips) > 0 {
		return m.proxy.ips[clampInt(m.proxy.ipIdx, 0, len(m.proxy.ips)-1)]
	}
	return "未检测到可用 IP"
}

// sharedEndpointBody 端点面板：端口、连接数、绑定 IP；空间足够时再附操作与启动策略，
// 避免矮面板只露出一个「操作」标题、正文却被裁掉。
func (m appModel) sharedEndpointBody(w, h int) []string {
	if m.proxy.focused {
		return m.sharedConfigBody(maxInt(10, w))
	}
	conns := int64(0)
	if m.proxy.handle != nil {
		conns = m.proxy.handle.ActiveConnections()
	}
	lines := []string{
		sectionRule("监听端点", w),
	}
	lines = append(lines, endpointRows("本地 HTTP", fmt.Sprintf(":%d", m.sharedHTTPPort()), w)...)
	lines = append(lines, endpointRows("手机 HTTPS", fmt.Sprintf(":%d", m.sharedHTTPSPort()), w)...)
	lines = append(lines, endpointRows("连接设备", fmt.Sprintf("%d", conns), w)...)
	lines = append(lines, endpointRows("绑定 IP", m.sharedIP(), w)...)
	lines = append(lines, endpointRows("代理协议", "HTTPS / WSS", w)...)

	if h >= len(lines)+4 {
		lines = append(lines,
			"",
			sectionRule("操作", w),
			"  "+keyStyle.Render("Enter")+hintStyle.Render(" 启动 / 停止共享"),
			"  "+keyStyle.Render("p")+hintStyle.Render("     调整端点与绑定 IP"),
			"  "+keyStyle.Render("r")+hintStyle.Render("     重新唤起前端窗口"),
		)
	}
	if h >= len(lines)+3 {
		auto := "手动启动"
		if autoProxyStart {
			auto = "随主程序自动启动"
		}
		lines = append(lines,
			"",
			sectionRule("启动策略", w),
			"  "+dimStyle.Render(fitWidth("当前", 8))+labelStyle.Render(auto),
		)
	}
	return lines
}

// endpointRows 端点键值行：值过长时换行，绝不截断 IP 或端口。
func endpointRows(label, value string, w int) []string {
	const labelW = 11
	avail := maxInt(6, w-labelW-2)
	if dispWidth(value) <= avail {
		return []string{"  " + kvRow(label, value, labelW)}
	}
	out := []string{"  " + dimStyle.Render(fitWidth(label, labelW))}
	for _, l := range wrapPlain(value, maxInt(6, w-4)) {
		out = append(out, "  "+strings.Repeat(" ", labelW)+labelStyle.Render(l))
	}
	return out
}

// sharedTipsBody 接入提示：端口速览（窄栏需要时）+ 扫码步骤 + 常见问题。
func (m appModel) sharedTipsBody(w int, withPorts bool) []string {
	lines := make([]string, 0, 12)
	if withPorts {
		full := fmt.Sprintf("HTTP %d · HTTPS %d", m.sharedHTTPPort(), m.sharedHTTPSPort())
		if dispWidth(full) <= w-2 {
			lines = append(lines, "  "+dimStyle.Render(full))
		} else {
			lines = append(lines,
				"  "+dimStyle.Render(fmt.Sprintf("HTTP %d", m.sharedHTTPPort())),
				"  "+dimStyle.Render(fmt.Sprintf("HTTPS %d", m.sharedHTTPSPort())),
			)
		}
		lines = append(lines, "")
	}
	lines = append(lines, sectionRule("手机接入", w))
	for _, s := range []string{
		"① 手机与电脑连接同一 Wi-Fi",
		"② 扫码后信任自签证书",
		"③ 打开后与 TUI 共用同一套会话",
	} {
		for _, l := range wrapPlain(s, maxInt(8, w-4)) {
			lines = append(lines, "  "+l)
		}
	}
	lines = append(lines, "", sectionRule("连不上？", w))
	for _, s := range []string{
		"· 检查防火墙是否放行代理端口",
		"· 换个绑定 IP 后重启共享",
		"· 前端离线时按 r 重新唤起",
	} {
		for _, l := range wrapPlain(s, maxInt(8, w-4)) {
			lines = append(lines, "  "+dimStyle.Render(l))
		}
	}
	lines = append(lines, "", sectionRule("证书提示", w))
	for _, l := range wrapPlain("首次打开会提示自签证书不受信任；选择“继续访问”即可，不会上传数据。", maxInt(8, w-4)) {
		lines = append(lines, "  "+dimStyle.Render(l))
	}
	lines = append(lines, "", sectionRule("共享范围", w))
	for _, l := range wrapPlain("只对同一局域网开放；停止共享即断开，不向外部上传数据。", maxInt(8, w-4)) {
		lines = append(lines, "  "+dimStyle.Render(l))
	}
	return lines
}

// sharedCompactBody 窄屏堆叠时的一块紧凑面板：前端状态 + 端点 + 操作。
func (m appModel) sharedCompactBody(h int) []string {
	online, known := frontendOnline(statusChat)
	badge := statusBadge(online, known)
	lines := []string{
		"  " + badge + dimStyle.Render(fmt.Sprintf("  ·  HTTP :%d  HTTPS :%d", m.sharedHTTPPort(), m.sharedHTTPSPort())),
	}
	if m.proxy.running {
		lines = append(lines, "  "+labelStyle.Render("https://"+m.proxy.info.IP+":"+strconv.Itoa(m.proxy.info.ProxyPort)))
	} else {
		lines = append(lines, "  "+dimStyle.Render("共享未启动；Enter 启动，p 调整端点"))
	}
	lines = append(lines, "  "+dimStyle.Render("r 唤起前端 · Enter 启停共享 · p 端点"))
	return fitLines(lines, h)
}

// sharedCompactLine 剩余空间不足一块面板时的单行提示。
func (m appModel) sharedCompactLine(w int) string {
	online, known := frontendOnline(statusChat)
	text, _ := onlineBadge(online, known)
	line := "前端 " + text + dimStyle.Render(fmt.Sprintf("  ·  HTTP :%d  HTTPS :%d",
		m.sharedHTTPPort(), m.sharedHTTPSPort()))
	return fitWidth("  "+line, w)
}

// sharedConfigBody 配置态：端点设置表单 + 绑定 IP（只在本页按 p 后出现）。
func (m appModel) sharedConfigBody(w int) []string {
	const keyW = 10

	ipText := dimStyle.Render("未检测到可用 IP")
	if len(m.proxy.ips) > 0 {
		ipIdx := clampInt(m.proxy.ipIdx, 0, len(m.proxy.ips)-1)
		ipText = valueStyle.Render(m.proxy.ips[ipIdx]) +
			dimStyle.Render(fmt.Sprintf(" (%d/%d)", ipIdx+1, len(m.proxy.ips)))
	}

	lines := []string{
		"  " + dimStyle.Render("端点设置"),
		"",
		fieldRow("后端端口", m.proxy.inputs[0], m.proxy.focus == 0, keyW),
		fieldRow("代理端口", m.proxy.inputs[1], m.proxy.focus == 1, keyW),
		"  " + dimStyle.Render(fitWidth("绑定 IP", keyW)) + ipText,
		"",
		"  " + dimStyle.Render(fmt.Sprintf("留空即用默认值（%d / %d）", defaultBackendPort(), defaultFrontPort())),
	}
	if m.proxy.errText != "" {
		lines = append(lines, "")
		for _, l := range wrapPlain("✗ "+m.proxy.errText, maxInt(8, w-2)) {
			lines = append(lines, "  "+errStyle.Render(l))
		}
	}
	return lines
}
