package console

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"LunarSubsystem/LunarHarness/engine/console/portrelease"
)

// 「共享与前端」页的前端区块：只负责前端窗口在线状态、访问地址与唤起结果；
// 扫码、端点和接入步骤由 view_shared.go 统一排版，避免两页重复。

// ==== 前端群聊区块 ====

// frontendState 前端窗口状态
type frontendState struct {
	busyChat bool
	msg      string
}

// frontendOnline 读取宿主注入的在线探针（未注入视为未知）
func frontendOnline(probe func() bool) (online bool, known bool) {
	if probe == nil {
		return false, false
	}
	return probe(), true
}

// frontendRelaunch 唤起前端群聊（忙碌中忽略重复请求）
func (m appModel) frontendRelaunch() (tea.Model, tea.Cmd) {
	if m.frontend.busyChat {
		return m, nil
	}
	m.frontend.busyChat = true
	m.frontend.msg = ""
	m.setBusy("唤起前端窗口")
	return m, relaunchFrontendCmd()
}

// relaunchFrontendCmd 后台唤起前端群聊
func relaunchFrontendCmd() tea.Cmd {
	return tea.Cmd(func() tea.Msg {
		frontendStatusMu.RLock()
		fn := relaunchChat
		frontendStatusMu.RUnlock()

		if fn == nil {
			return frontendDoneMsg{err: errNotWired}
		}
		return frontendDoneMsg{err: fn()}
	})
}

// onlineBadge 在线状态的文案与语义色（绿=在线 / 红=离线 / 灰=未知）
func onlineBadge(online, known bool) (string, lipgloss.Style) {
	if !known {
		return "？ 未知", dimStyle
	}
	if online {
		return "● 在线", okStyle
	}
	return "○ 离线", errStyle
}

// statusBadge 前端在线状态徽标
func statusBadge(online, known bool) string {
	text, style := onlineBadge(online, known)
	return style.Render(text)
}

// frontendPanelBody 前端状态面板内容：badge / 地址 / 唤起结果 / 说明。
// 高度不足时先保留 badge 与地址，说明最后才让位。
func (m appModel) frontendPanelBody(w, h int) []string {
	online, known := frontendOnline(statusChat)
	badge := statusBadge(online, known)
	if m.frontend.busyChat {
		badge = warnStyle.Render(m.spinner.View() + " 唤起中")
	}
	lines := []string{"  " + badge}
	if m.proxy.running {
		url := "https://" + m.proxy.info.IP + ":" + strconv.Itoa(m.proxy.info.ProxyPort)
		if dispWidth(url) <= maxInt(8, w-2) {
			lines = append(lines, "  "+labelStyle.Render(url))
		} else {
			// 窄栏不把 URL 从中间折断：拆成「HTTPS 端口 + IP」两行更易读。
			lines = append(lines,
				"  "+labelStyle.Render(fmt.Sprintf("HTTPS :%d", m.proxy.info.ProxyPort)),
				"  "+dimStyle.Render("IP "+m.proxy.info.IP),
			)
		}
	} else {
		lines = append(lines, "  "+dimStyle.Render("共享未启动；扫码接入后可用"))
	}
	if h >= 5 {
		lines = append(lines, "  "+dimStyle.Render("按 r 重新唤起前端窗口"))
	}
	if m.frontend.msg != "" {
		lines = append(lines, "  "+fitWidth(m.frontend.msg, maxInt(8, w-2)))
	}
	if h >= 8 {
		lines = append(lines, "", "  "+dimStyle.Render("网页前端与 TUI 共用同一套会话。"))
	}
	if h >= 11 {
		for _, l := range wrapPlain("窗口关闭后按 r 重新打开，聊天记录仍保留。", maxInt(8, w-2)) {
			lines = append(lines, "  "+dimStyle.Render(l))
		}
	}
	return fitLines(lines, h)
}

// ==== 端口释放屏 ====

// portsState 端口释放屏状态
type portsState struct {
	inputs    [2]textinput.Model // 起始端口 / 结束端口
	focus     int
	activated bool // 首次进入时已初始化
	running   bool
	err       error
	doneMsg   string
}

// newPortsState 构建端口释放屏（默认范围 30000-30010）
func newPortsState() portsState {
	var s portsState
	s.inputs[0] = newPortInput("30000")
	s.inputs[1] = newPortInput("30010")
	return s
}

// newPortInput 创建端口输入框
func newPortInput(placeholder string) textinput.Model {
	ti := textinput.New()
	ti.Placeholder = placeholder
	ti.Width = 8
	ti.CharLimit = 5
	return ti
}

// applyPortsFocus 设置端口释放屏的焦点输入框
func (m *appModel) applyPortsFocus(idx int) {
	m.ports.focus = idx
	for i := range m.ports.inputs {
		if i == idx {
			m.ports.inputs[i].Focus()
		} else {
			m.ports.inputs[i].Blur()
		}
	}
}

// portsKeys 端口释放屏键位
func portsKeys() []keyHint {
	return []keyHint{
		kh("↑/↓ Tab", "切换输入框"),
		kh("Enter", "开始扫描并释放"),
	}
}

// updatePorts 端口释放屏事件
func (m appModel) updatePorts(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case portsDoneMsg:
		return m.updatePortsDone(msg.err)
	case tea.KeyMsg:
		switch msg.String() {
		case "ctrl+c":
			return m, tea.Quit
		case "esc":
			if m.ports.running {
				return m, nil // 运行中不允许退出屏（后台任务继续）
			}
			return m, nil
		case "up", "left", "down", "right", "tab":
			m.applyPortsFocus((m.ports.focus + 1) % 2)
			return m, textinput.Blink
		case "enter":
			if !m.ports.running {
				m.ports.running = true
				m.ports.err = nil
				m.ports.doneMsg = ""
				m.setBusy("扫描并释放端口")
				return m, runPortsCmd(m.ports.inputs[0].Value(), m.ports.inputs[1].Value())
			}
		}
		// 其余按键交给焦点输入框
		var cmd tea.Cmd
		m.ports.inputs[m.ports.focus], cmd = m.ports.inputs[m.ports.focus].Update(msg)
		return m, cmd
	}
	return m, nil
}

// runPortsCmd 后台执行端口释放
func runPortsCmd(startRaw, endRaw string) tea.Cmd {
	return func() tea.Msg {
		start, end, perr := parsePortRange(startRaw, endRaw)
		if perr != nil {
			return portsDoneMsg{err: perr}
		}
		return portsDoneMsg{err: portrelease.Execute(start, end)}
	}
}

// portsDoneMsg 端口释放完成
type portsDoneMsg struct{ err error }

// updatePortsDone 完成分支处理
func (m appModel) updatePortsDone(err error) (tea.Model, tea.Cmd) {
	m.ports.running = false
	if err != nil {
		m.ports.err = err
		m.setNotice("端口释放失败", true)
	} else {
		m.ports.err = nil
		m.ports.doneMsg = "端口范围释放完成"
		m.setNotice("端口范围释放完成", false)
	}
	return m, nil
}

// parsePortRange 解析起止端口输入（容错：仅填起始时按单端口处理）
func parsePortRange(startRaw, endRaw string) (int, int, error) {
	start, err := strconv.Atoi(strings.TrimSpace(startRaw))
	if err != nil || start < 1 || start > 65535 {
		return 0, 0, fmt.Errorf("起始端口无效: %q", startRaw)
	}
	endRaw = strings.TrimSpace(endRaw)
	if endRaw == "" {
		return start, start, nil
	}
	end, err := strconv.Atoi(endRaw)
	if err != nil || end < 1 || end > 65535 || end < start {
		return 0, 0, fmt.Errorf("结束端口无效: %q", endRaw)
	}
	return start, end, nil
}

// viewPorts 端口释放屏渲染
func (m appModel) viewPorts() string {
	f := m.frameFor("端口释放", "", portsKeys())
	w, h := f.bodySize()

	keyW := 10
	boxW := minInt(w, 60)
	form := []string{
		fieldRow("起始端口", m.ports.inputs[0], m.ports.focus == 0, keyW),
		fieldRow("结束端口", m.ports.inputs[1], m.ports.focus == 1, keyW),
	}

	body := []string{
		dimStyle.Render("  扫描并终止占用指定端口范围的进程（PowerShell + taskkill）"),
		"",
	}
	body = append(body, formBox(form, boxW)...)
	body = append(body, "")

	switch {
	case m.ports.running:
		body = append(body, "  "+selectStyle.Render(m.spinner.View())+" "+valueStyle.Render("正在扫描与释放端口…"))
	case m.ports.err != nil:
		body = append(body, "  "+errStyle.Render("✗ 释放失败: "+m.ports.err.Error()),
			"  "+dimStyle.Render("详细过程见「原始日志」"))
	case m.ports.doneMsg != "":
		body = append(body, "  "+okStyle.Render("✓ "+m.ports.doneMsg),
			"  "+dimStyle.Render("详细过程见「原始日志」"))
	default:
		body = append(body, "  "+dimStyle.Render("回车开始释放；只填起始端口即按单端口处理"))
	}
	return f.render(fitLines(body, h))
}
