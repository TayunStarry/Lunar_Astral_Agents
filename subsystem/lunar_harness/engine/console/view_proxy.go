package console

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"LunarSubsystem/LunarHarness/engine/console/logger"
	"LunarSubsystem/LunarHarness/engine/console/proxy"
)

// proxyState 局域共享状态（配置 → 运行 两阶段；渲染在「运行状态」屏的右栏）
type proxyState struct {
	activated bool // 首次聚焦时已初始化
	focused   bool // 设置面板是否聚焦：聚焦时字符进入端口输入，Esc 只收起面板
	inputs    [2]textinput.Model
	focus     int
	ips       []string
	ipIdx     int

	running  bool
	stopping bool // 已发出停止指令、等待服务收尾（期间禁止再次启动）
	handle   *proxy.Handle
	info     proxy.Info
	errText  string
	qrText   string
}

// proxyPortDefaults 局域共享的端口提示与校验基准（宿主注入真实配置）。
//
// 教训（实测故障）：这里原先把**代理端口**的提示写成写死的 "36790"——那正是
// ModelPort（BasicPort+1）即**模型服务端口**。用户照着提示填 36790，代理就把模型服务的
// 端口接管了：程序自身发往模型服务的请求打到 TLS 代理上，于是出现
// `client sent an HTTP request to an HTTPS server`、连接被重置、嵌入请求 unexpected EOF、
// 记忆库查询失败。提示值必须来自真实配置，且必须拦住与自身服务撞车的端口。
type proxyPortDefaults struct {
	BackendHint string // 后端端口（Web 服务）
	FrontHint   string // 代理端口
	Reserved    map[int]string
}

var proxyDefaults = proxyPortDefaults{
	BackendHint: "36789",
	FrontHint:   "36794",
	Reserved:    map[int]string{},
}

// SetProxyDefaults 注入局域共享端点默认值（预填充 + 留空即采用）与保留端口（宿主启动时调用）
func SetProxyDefaults(backendPort, proxyPort int, reserved map[int]string) {
	if backendPort > 0 {
		proxyDefaults.BackendHint = strconv.Itoa(backendPort)
	}
	if proxyPort > 0 {
		// 默认值本身不得落在自身服务端口上，否则"直接回车"也会撞车
		if owner := reserved[proxyPort]; owner != "" {
			proxyDefaults.FrontHint = strconv.Itoa(firstFreePort(proxyPort, reserved))
		} else {
			proxyDefaults.FrontHint = strconv.Itoa(proxyPort)
		}
	}
	if reserved != nil {
		proxyDefaults.Reserved = reserved
		proxy.SetReservedPorts(reserved)
	}
}

// SetAutoProxyStart 设置启动时是否自动用默认参数启动 HTTPS 代理（宿主按 system.auto_https_proxy 注入）
func SetAutoProxyStart(enabled bool) {
	autoProxyStart = enabled
}

// firstFreePort 从 from 起找一个未被保留端口占用的端口（默认值兜底）
func firstFreePort(from int, reserved map[int]string) int {
	for p := from + 1; p < from+100 && p <= 65535; p++ {
		if _, taken := reserved[p]; !taken {
			return p
		}
	}
	return from + 1
}

// defaultBackendPort / defaultFrontPort 取当前默认端口（数值，解析失败时回退内置值）
func defaultBackendPort() int { return atoiOr(proxyDefaults.BackendHint, 36789) }
func defaultFrontPort() int   { return atoiOr(proxyDefaults.FrontHint, 36794) }

func atoiOr(s string, def int) int {
	if v, err := strconv.Atoi(strings.TrimSpace(s)); err == nil && v > 0 && v <= 65535 {
		return v
	}
	return def
}

// resolveProxyPort 解析端口输入：**留空即采用默认值**，否则按输入解析。
// 抽成纯函数便于单测——这条"直接回车即可用"的路径必须稳定。
func resolveProxyPort(input, def string) (int, error) {
	v := strings.TrimSpace(input)
	if v == "" {
		v = strings.TrimSpace(def)
	}
	if v == "" {
		return 0, errInvalidPort
	}
	p, err := strconv.Atoi(v)
	if err != nil || p < 1 || p > 65535 {
		return 0, errInvalidPort
	}
	return p, nil
}

// newProxyState 构建局域共享状态：端口**预填充**为默认值，用户可直接回车启动，
// 也可以清空（留空同样采用默认值）或改成别的端口。
func newProxyState() proxyState {
	s := proxyState{}
	s.inputs[0] = textinput.New()
	s.inputs[0].Placeholder = proxyDefaults.BackendHint
	s.inputs[0].SetValue(proxyDefaults.BackendHint)
	s.inputs[0].Width = 8
	s.inputs[1] = textinput.New()
	s.inputs[1].Placeholder = proxyDefaults.FrontHint
	s.inputs[1].SetValue(proxyDefaults.FrontHint)
	s.inputs[1].Width = 8
	return s
}

// validateProxyPorts 代理端口校验：范围、前后不同、且不得占用自身服务的端口。
// 抽成纯函数便于单测——这类误配的代价是整机功能异常，必须被测试钉住。
func validateProxyPorts(backend, front int) error {
	if backend < 1 || backend > 65535 || front < 1 || front > 65535 {
		return errInvalidPort
	}
	if front == backend {
		return errInvalidPort
	}
	if owner := proxy.ReservedPortOwner(front); owner != "" {
		return fmt.Errorf("代理端口 %d 是本程序「%s」的端口，会与它抢端口；请改用其它端口（如 %s）",
			front, owner, proxyDefaults.FrontHint)
	}
	return nil
}

// ensureSharedIPs 枚举本机可绑定 IP（只在首次需要时执行一次）。
// 放在进入「运行状态」屏时做：端点表单即使未聚焦也要显示真实 IP，
// 否则用户看到「未检测到可用 IP」会误判网络异常。
func (m *appModel) ensureSharedIPs() {
	if m.proxy.activated {
		return
	}
	m.proxy.activated = true
	m.proxy.ips = proxy.LocalIPs()
	m.proxy.ipIdx = 0
}

// enterSharedPanel 聚焦局域共享设置：枚举本机 IP，并聚焦当前输入框
func (m *appModel) enterSharedPanel() tea.Cmd {
	m.proxy.focused = true
	m.ensureSharedIPs()
	m.applyProxyFocus(m.proxy.focus)
	return textinput.Blink
}

// leaveSharedPanel 收起设置面板：失焦但保留已填内容
func (m *appModel) leaveSharedPanel() {
	m.proxy.focused = false
	for i := range m.proxy.inputs {
		m.proxy.inputs[i].Blur()
	}
}

// applyProxyFocus 设置局域共享设置面板的焦点输入框
func (m *appModel) applyProxyFocus(idx int) {
	m.proxy.focus = idx
	for i := range m.proxy.inputs {
		if i == idx {
			m.proxy.inputs[i].Focus()
		} else {
			m.proxy.inputs[i].Blur()
		}
	}
}

// updateSharedPanel 局域共享设置面板聚焦时的按键处理
func (m appModel) updateSharedPanel(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	switch key {
	case "ctrl+c":
		return m, tea.Quit
	case "esc":
		m.leaveSharedPanel()
		return m, nil
	case "x", "X":
		// x 不是端口字符：与其它屏一致，未运行桌面操纵时按 x 就是退出
		if m.xQuitsOnStats() {
			return m, tea.Quit
		}
		return m, nil
	case "enter":
		if m.proxy.stopping {
			// 上一次服务尚未完全停止，避免端口冲突，等待停止完成后重试
			return m, nil
		}
		if m.proxy.running {
			return m.stopShared()
		}
		m.proxy.errText = ""
		m.setBusy("启动局域共享")
		return m, startProxyCmd(m.proxy)
	}

	if m.proxy.running {
		return m, nil
	}

	switch key {
	case "up", "left":
		if m.proxy.focus == 0 {
			// 已在最上：切换绑定 IP
			if len(m.proxy.ips) > 0 {
				m.proxy.ipIdx = (m.proxy.ipIdx + len(m.proxy.ips) - 1) % len(m.proxy.ips)
			}
		} else {
			m.applyProxyFocus(m.proxy.focus - 1)
			return m, textinput.Blink
		}
	case "down", "right", "tab":
		if m.proxy.focus == 1 {
			if len(m.proxy.ips) > 0 {
				m.proxy.ipIdx = (m.proxy.ipIdx + 1) % len(m.proxy.ips)
			}
		} else {
			m.applyProxyFocus(m.proxy.focus + 1)
			return m, textinput.Blink
		}
	}

	// 端口只接受数字：字母混进输入框只会变成非法端口，x / [ / ] 一类
	// 全局键在设置态也不应生效（它们在这份上下文里没有意义）。
	switch key {
	case "backspace", "delete", "ctrl+u", "ctrl+w":
	default:
		if r := []rune(key); len(r) != 1 || r[0] < '0' || r[0] > '9' {
			return m, nil
		}
	}

	var cmd tea.Cmd
	m.proxy.inputs[m.proxy.focus], cmd = m.proxy.inputs[m.proxy.focus].Update(msg)
	return m, cmd
}

// stopShared 后台停止共享服务；停止期间保持界面可响应
func (m appModel) stopShared() (tea.Model, tea.Cmd) {
	handle := m.proxy.handle
	m.proxy.running = false
	m.proxy.stopping = true
	m.proxy.handle = nil
	m.proxy.qrText = ""
	m.leaveSharedPanel()
	return m, stopProxyCmd(handle)
}

// startProxyCmd 后台启动代理服务
func startProxyCmd(s proxyState) tea.Cmd {
	return func() tea.Msg {
		backend, berr := resolveProxyPort(s.inputs[0].Value(), proxyDefaults.BackendHint)
		if berr != nil {
			return proxyFailMsg{err: berr}
		}
		front, ferr := resolveProxyPort(s.inputs[1].Value(), proxyDefaults.FrontHint)
		if ferr != nil {
			return proxyFailMsg{err: ferr}
		}
		if verr := validateProxyPorts(backend, front); verr != nil {
			return proxyFailMsg{err: verr}
		}
		ip := "127.0.0.1"
		if len(s.ips) > 0 {
			ip = s.ips[s.ipIdx]
		}
		handle, info, err := proxy.Start(backend, front, ip)
		if err != nil {
			return proxyFailMsg{err: err}
		}
		return proxyReadyMsg{info: info, token: handle}
	}
}

// autoStartProxyCmd 按配置自动启动代理；失败时写日志，避免错误只藏在未聚焦的局域共享区块里
func autoStartProxyCmd(s proxyState) tea.Cmd {
	start := startProxyCmd(s)
	return func() tea.Msg {
		msg := start()
		if fail, ok := msg.(proxyFailMsg); ok {
			logger.Error("LunarHarness", "HTTPS 代理自动启动失败: %v", fail.err)
		}
		return msg
	}
}

// stopProxyCmd 后台停止代理服务（异步执行，避免阻塞 TUI 事件循环）
func stopProxyCmd(handle *proxy.Handle) tea.Cmd {
	return func() tea.Msg {
		if handle != nil {
			_ = handle.Stop()
		}
		return proxyStoppedMsg{}
	}
}

// errInvalidPort 端口输入无效
var errInvalidPort = errPortInvalid{}

type errPortInvalid struct{}

func (errPortInvalid) Error() string {
	return "端口无效（1-65535，且前后端口不能相同）"
}
