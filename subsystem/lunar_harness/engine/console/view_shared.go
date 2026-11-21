package console

// view_shared.go 「运行状态」屏里的局域共享内容（端点设置 / 运行信息 / 二维码）。
// 状态与命令在 view_proxy.go；面板标题与边框由 view_stats.go 统一添加，这里只排版。

import (
	"fmt"
	"strconv"
)

// sharedPanels 局域共享面板的候选内容，按信息完整度从高到低排列。
//
// 运行态给出三级呈现（完整二维码 / 紧凑二维码 / 纯文字地址），由调用方按面板
// 实际可用高度挑选——二维码必须先量高度再决定是否展示，否则会被面板边框裁掉半截。
func (m appModel) sharedPanels(w int) [][]string {
	switch {
	case m.proxy.running:
		return m.sharedRunningVariants(w)
	case m.proxy.stopping:
		return [][]string{{"  " + warnStyle.Render(m.spinner.View()+" 正在停止共享服务…")}}
	default:
		return [][]string{m.sharedConfigBody(w)}
	}
}

// sharedConfigBody 配置态：端点设置表单 + 绑定 IP
func (m appModel) sharedConfigBody(w int) []string {
	const keyW = 10

	ipText := dimStyle.Render("未检测到可用 IP")
	if len(m.proxy.ips) > 0 {
		ipIdx := clampInt(m.proxy.ipIdx, 0, len(m.proxy.ips)-1)
		ipText = valueStyle.Render(m.proxy.ips[ipIdx]) +
			dimStyle.Render(fmt.Sprintf(" (%d/%d)", ipIdx+1, len(m.proxy.ips)))
	}

	lines := []string{"  " + dimStyle.Render("● 未运行")}
	for _, l := range wrapPlain("手机等外部设备经 HTTPS/WSS 接入本机服务", maxInt(8, w-2)) {
		lines = append(lines, "  "+dimStyle.Render(l))
	}
	lines = append(lines,
		"",
		fieldRow("后端端口", m.proxy.inputs[0], m.proxy.focused && m.proxy.focus == 0, keyW),
		fieldRow("代理端口", m.proxy.inputs[1], m.proxy.focused && m.proxy.focus == 1, keyW),
		"  "+dimStyle.Render(fitWidth("绑定 IP", keyW))+ipText,
	)
	if m.proxy.focused {
		for _, l := range wrapPlain("↑/↓ 切换输入框与绑定 IP · Enter 启动", maxInt(10, w-2)) {
			lines = append(lines, "  "+dimStyle.Render(l))
		}
		for _, l := range wrapPlain(fmt.Sprintf("留空即用默认值（%d / %d）",
			defaultBackendPort(), defaultFrontPort()), maxInt(10, w-2)) {
			lines = append(lines, "  "+dimStyle.Render(l))
		}
	} else {
		lines = append(lines, "  "+dimStyle.Render("按 p 调整端点并启动共享"))
	}
	if m.proxy.errText != "" {
		lines = append(lines, "")
		for _, l := range wrapPlain("✗ "+m.proxy.errText, maxInt(8, w-2)) {
			lines = append(lines, "  "+errStyle.Render(l))
		}
	}
	return lines
}

// sharedRunningVariants 运行态的三级呈现：
//  1. 完整：绑定 IP / 端口 / 接入地址 / 二维码 / 停止提示；
//  2. 紧凑：单行端点 + 二维码 + 停止提示（面板高度不够完整版时）；
//  3. 纯文字：单行端点 + 接入地址，收起二维码（再挤下去就只剩文字）。
func (m appModel) sharedRunningVariants(w int) [][]string {
	info := m.proxy.info
	const keyW = 10
	access := "https://" + info.IP + ":" + strconv.Itoa(info.ProxyPort)
	addrLine := "  " + labelStyle.Render(truncTo(access, maxInt(8, w-2)))
	endpoint := info.IP + ":" + strconv.Itoa(info.ProxyPort)
	head := "  " + okStyle.Render("● 运行中") + dimStyle.Render("  ") +
		labelStyle.Render(truncTo(endpoint, maxInt(8, w-6)))
	qr := qrLines(m.proxy.qrText, w)

	full := []string{
		"  " + okStyle.Render("● 运行中"),
		"",
		"  " + kvRow("绑定 IP", info.IP, keyW),
		"  " + kvRow("端口", strconv.Itoa(info.BackendPort)+" → "+strconv.Itoa(info.ProxyPort), keyW),
		// 地址单独成行：与标签同排时窄面板会截断 URL，扫码之外的备用入口就失效了
		"  " + dimStyle.Render("接入地址"),
		addrLine,
	}
	if len(qr) > 0 {
		full = append(full, "", "  "+dimStyle.Render("扫码接入"), "")
		full = append(full, centerBlock(qr, w)...)
	}
	full = append(full, "", "  "+dimStyle.Render("按 p 聚焦后 Enter 停止共享"))

	if len(qr) == 0 {
		text := []string{head, addrLine, "", "  " + dimStyle.Render("按 p 聚焦后 Enter 停止共享")}
		return [][]string{full, text}
	}

	// 紧凑版不再留空行：二维码本身已经占满宽度，上下留白只会把整块推到面板之外。
	compact := append([]string{head}, centerBlock(qr, w)...)
	compact = append(compact, "  "+dimStyle.Render("按 p 停止共享"))

	text := []string{head, addrLine}
	for _, l := range wrapPlain("当前高度放不下二维码；按 p 可停止共享", maxInt(8, w-2)) {
		text = append(text, "  "+dimStyle.Render(l))
	}
	return [][]string{full, compact, text}
}
