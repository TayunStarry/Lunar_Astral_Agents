package console

// view_shared.go 「运行状态」屏里的局域共享内容（端点设置 / 运行信息 / 二维码）。
// 状态与命令在 view_proxy.go；面板标题与边框由 view_stats.go 统一添加，这里只排版。

import (
	"fmt"
	"strconv"
)

// sharedControlBody 「局域共享」整块内容：左侧接入信息，右侧二维码。
// 二维码必须完整显示；页面高度不够时由运行状态屏整体滚动，绝不裁掉二维码。
func (m appModel) sharedControlBody(w int) []string {
	if !m.proxy.running {
		return withFront(m.sharedConfigBody(w), m.frontendStrip(w))
	}

	info := m.proxy.info
	httpURL := "http://" + info.IP + ":" + strconv.Itoa(info.BackendPort)
	httpsURL := "https://" + info.IP + ":" + strconv.Itoa(info.ProxyPort)
	conns := int64(0)
	if m.proxy.handle != nil {
		conns = m.proxy.handle.ActiveConnections()
	}

	qr := qrLines(m.proxy.qrText, maxInt(12, w-4))
	qrW := 0
	if len(qr) > 0 {
		qrW = dispWidth(qr[0])
	}
	if qrW == 0 {
		return withFront(m.sharedTextBody(w, conns, httpURL, httpsURL), m.frontendStrip(w))
	}

	// 文本在左、二维码在右：两栏直接并排，不再套二级边框，省下的列宽
	// 正好保证 https 地址能整行显示。二维码右对齐、宽度固定，绝不被文字挤压。
	leftW := w - qrW - 1
	if leftW > 40 {
		leftW = 40
	}
	if leftW < 26 {
		leftW = 26
	}
	rightW := w - leftW - 1
	if rightW < qrW {
		rightW = qrW
		leftW = w - rightW - 1
	}
	if leftW < 24 {
		return withFront(m.sharedTextBody(w, conns, httpURL, httpsURL), m.frontendStrip(w))
	}

	textBody := m.sharedTextBody(leftW, conns, httpURL, httpsURL)
	textBody = append(textBody, "")
	textBody = append(textBody, m.frontendStrip(leftW)...)
	qrBody := centerBlock(qr, rightW)
	return zipUneven(textBody, qrBody, leftW, rightW, w)
}

// sharedTextBody 运行态左侧信息：状态 / 目标 HTTP / 接入 HTTPS / 连接数 / 停止提示。
func (m appModel) sharedTextBody(w int, conns int64, httpURL, httpsURL string) []string {
	body := []string{okStyle.Render("● 运行中")}
	body = append(body, dimStyle.Render("目标 HTTP"))
	for _, l := range wrapPlain(httpURL, maxInt(8, w)) {
		body = append(body, labelStyle.Render(l))
	}
	body = append(body, dimStyle.Render("接入 HTTPS"))
	for _, l := range wrapPlain(httpsURL, maxInt(8, w)) {
		body = append(body, labelStyle.Render(l))
	}
	body = append(body,
		dimStyle.Render("连接数")+" "+valueStyle.Render(strconv.FormatInt(conns, 10)),
		dimStyle.Render("按 p 停止共享"),
	)
	return body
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

// withFront 把内容与底部「前端群聊」状态条拼在一起，中间留一空行。
func withFront(body, front []string) []string {
	out := append([]string{}, body...)
	out = append(out, "")
	return append(out, front...)
}
