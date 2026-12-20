package ui

import (
	"strconv"

	"LunarSubsystem/AstralDeck/internal/contract"
)

// ---- 网络 / HTTPS 共享页交互 ----

func (a *App) startProxyPortPrompt(which, prefill string) {
	label := "代理端口"
	if which == "backend" {
		label = "后端端口"
	}
	a.startPrompt(PromptProxyPort, label, "1–65535 · Enter 确认 · Esc 取消", prefill)
	a.prompt.ConfigPath = which
}

func (a *App) cycleProxyIP(dir int) {
	ips := a.snap.Network.Proxy.LocalIPs
	if len(ips) == 0 {
		a.setToast("未检测到可用本机 IP", "warn")
		return
	}
	cur := 0
	for i, ip := range ips {
		if ip == a.proxyIP {
			cur = i
			break
		}
	}
	cur = ((cur+dir)%len(ips) + len(ips)) % len(ips)
	a.proxyIP = ips[cur]
	a.setToast("绑定 IP："+a.proxyIP, "info")
}

func (a *App) startProxyAction() {
	if a.snap.Network.Proxy.Running {
		a.confirmProxyStop()
		return
	}
	params := map[string]any{
		"backend_port": a.proxyBackend,
		"proxy_port":   a.proxyPort,
		"ip":           a.proxyIP,
	}
	a.performBackendAction("proxy.start", PageNetwork, "proxy", "", params)
}

func (a *App) confirmProxyStop() {
	a.overlay = overlayState{
		Kind: OverlayConfirm,
		Confirm: &confirmState{
			Title: "停止 HTTPS 共享代理",
			Lines: []detailLine{
				{Text: "停止后手机等远程终端将无法通过 HTTPS 地址接入本机界面。", Tone: "warn"},
				{Text: "确认停止代理服务？", Tone: ""},
			},
			Action: "proxy.stop", TargetType: "proxy",
		},
		ActionPage: PageNetwork,
	}
}

func (a *App) networkActivate() {
	switch a.networkFocus {
	case 0:
		a.startProxyPortPrompt("backend", strconv.Itoa(a.proxyBackend))
	case 1:
		a.startProxyPortPrompt("proxy", strconv.Itoa(a.proxyPort))
	case 2:
		a.cycleProxyIP(1)
	case 3:
		a.startProxyAction()
	}
}

// ---- 安全 / 桌面操作页交互 ----

func (a *App) startDesktopKeyPrompt() {
	if !a.securityLoaded || a.securityErr != "" {
		a.setToast(fallback(a.securityErr, "本机安全状态不可用"), "warn")
		return
	}
	a.startPrompt(PromptDesktopKey, "桌面操作密钥", "输入上方显示的密钥 · Enter 解锁 · Esc 取消", "")
}

func (a *App) moveSecurityFocus(dir int) {
	a.securityFocus = ((a.securityFocus+dir)%3 + 3) % 3
}

func (a *App) confirmDesktopLock() {
	a.overlay = overlayState{
		Kind: OverlayConfirm,
		Confirm: &confirmState{
			Title: "锁定桌面操作",
			Lines: []detailLine{
				{Text: "锁定后琉璃的 desktop 工具会立即被拒绝，直到再次输入密钥解锁。", Tone: "warn"},
				{Text: "确认锁定？", Tone: ""},
			},
			Action: "desktop.lock", TargetType: "desktop-key",
		},
		ActionPage: PageSecurity,
	}
}

func (a *App) confirmDesktopStop() {
	instr := fallback(a.security.Instruction, "未记录指令")
	a.overlay = overlayState{
		Kind: OverlayConfirm,
		Confirm: &confirmState{
			Title: "中断桌面任务",
			Lines: []detailLine{
				{Text: "当前任务：" + instr, Tone: "warn"},
				{Text: "将请求取消桌面操作编排，确认中断？", Tone: ""},
			},
			Action: "desktop.stop", TargetType: "desktop-run",
		},
		ActionPage: PageSecurity,
	}
}

func (a *App) securityActivate() {
	switch a.securityFocus {
	case 0:
		a.startDesktopKeyPrompt()
	case 1:
		if !a.security.Unlocked {
			a.setToast("当前已处于锁定状态", "muted")
			return
		}
		a.confirmDesktopLock()
	case 2:
		if !a.security.Running {
			a.setToast("当前没有运行中的桌面任务", "muted")
			return
		}
		a.confirmDesktopStop()
	}
}

func (a *App) desktopSecurityState() contract.DesktopSecurity {
	return a.security
}
