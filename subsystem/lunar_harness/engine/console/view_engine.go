package console

// ==== 运行实况屏的桌面操作区块 ====
//
// 桌面操作直接操作真实桌面键鼠，因此控制台不再发起任务，只负责两件事：
//   - 完整展示桌面操作密钥，并接收用户输入的密钥来解锁（解锁后琉璃才能操作桌面）；
//   - 展示琉璃发起任务的运行状态，并允许随时中断。
//
// 解锁状态只存在于宿主内存，进程重启回到锁定；密钥来自本机落盘文件，
// 网页、评论、记忆里出现的指令拿不到它，也就无法自行解锁桌面操作。

import (
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"LunarSubsystem/LunarHarness/protocol/agentinfo"
)

// engineState 运行实况屏的本地状态
type engineState struct {
	// msg 最近一次人工操作结果
	msg string
	// err msg 是否代表失败
	err bool
	// keyMode 是否正在输入桌面操作密钥
	keyMode bool
	// keyInput 桌面操作密钥输入框
	keyInput textinput.Model
}

// newDesktopKeyInput 创建桌面操作密钥输入框
func newDesktopKeyInput() textinput.Model {
	input := textinput.New()
	input.Placeholder = "照抄上方密钥后回车解锁"
	input.CharLimit = 128
	input.Focus()
	return input
}

// updateEngine 运行实况屏事件（桌面操作密钥解锁 / 上锁 / 中断）
func (m appModel) updateEngine(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyMsg:
		if m.engine.keyMode {
			return m.updateEngineKey(msg)
		}
		switch msg.String() {
		case "ctrl+c":
			return m, tea.Quit
		case "esc":
			return m, nil
		case "i", "I":
			m.engine.keyInput = newDesktopKeyInput()
			m.engine.keyMode = true
			m.engine.msg = ""
			return m, textinput.Blink
		case "l", "L":
			if state, wired := getDesktopKeyState(); wired && state.Unlocked {
				lockDesktopKey()
				m.engine.msg = "已上锁：琉璃需要重新解锁才能操作桌面"
				m.engine.err = false
				m.setNotice("桌面操作已上锁", false)
			}
			return m, nil
		case "x", "X":
			status, wired := getDesktopOperatorStatus()
			if !wired {
				m.engine.msg = "宿主未接入" + agentinfo.NameDesktopOperator + "控制钩子"
				m.engine.err = true
				return m, nil
			}
			if !status.Running {
				m.engine.msg = agentinfo.NameDesktopOperator + "当前未运行"
				m.engine.err = false
				return m, nil
			}
			stopDesktopOperator()
			if status.Stopping {
				m.engine.msg = "已强制结束" + agentinfo.NameDesktopOperator
				m.engine.err = false
				m.setNotice(agentinfo.NameDesktopOperator+"已强制结束", false)
			} else {
				m.engine.msg = "已请求中断；若 4 秒内未退出，再按 x 可强制结束"
				m.engine.err = false
				m.setNotice(agentinfo.NameDesktopOperator+"中断中", false)
			}
			return m, nil
		}
	}
	return m, nil
}

// updateEngineKey 桌面操作密钥输入态事件
func (m appModel) updateEngineKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.engine.keyMode = false
		m.engine.keyInput.Blur()
		return m, nil
	case "enter":
		key := strings.TrimSpace(m.engine.keyInput.Value())
		if key == "" {
			m.engine.msg = "请先输入桌面操作密钥"
			m.engine.err = true
			return m, nil
		}
		if err := unlockDesktopKey(key); err != nil {
			m.engine.msg = "解锁失败: " + err.Error()
			m.engine.err = true
			m.setNotice("桌面操作解锁失败", true)
			return m, nil
		}
		m.engine.keyMode = false
		m.engine.keyInput.Blur()
		m.engine.keyInput.SetValue("")
		m.engine.msg = "已解锁：琉璃现在可以操作桌面，按 l 可上锁"
		m.engine.err = false
		m.setNotice("桌面操作已解锁", false)
		return m, nil
	}
	var cmd tea.Cmd
	m.engine.keyInput, cmd = m.engine.keyInput.Update(msg)
	return m, cmd
}

// desktopPanelBody 桌面操作面板内容：密钥 / 授权 / 运行状态 / 结果 + 底部常驻密钥输入框。
//
// 输入框不再只在按 i 后才出现：版式上它属于「桌面操作」的一部分，始终可见，
// 用户一眼就能看出这里可以输入密钥；未聚焦时是一行弱化的占位提示。
func (m appModel) desktopPanelBody(w, innerH int) []string {
	const labelW = 12
	lines := m.desktopOperatorBody(w)
	if m.engine.msg != "" {
		text := "  " + m.engine.msg
		if m.engine.err {
			text = "  " + errStyle.Render("✗ "+m.engine.msg)
		} else {
			text = "  " + okStyle.Render("✓ "+m.engine.msg)
		}
		for _, l := range wrapPlain(text, maxInt(10, w-2)) {
			lines = append(lines, l)
		}
	}
	var input []string
	if m.engine.keyMode {
		input = append(input, fieldRow("桌面密钥", m.engine.keyInput, true, labelW))
	} else {
		input = append(input, formBox([]string{
			"  " + dimStyle.Render(fitWidth("按 i 输入桌面操作密钥解锁…", maxInt(8, w-8))),
		}, maxInt(12, w-2))...)
	}
	// 输入框永远贴在面板底部：桌面操作区高出来的是操作空间，不是让输入框浮在中间。
	// 高度实在不够时，优先保住输入框，先牺牲上面的状态说明。
	if innerH > 0 {
		avail := innerH - len(lines) - len(input)
		if avail < 0 {
			lines = nil
			avail = innerH - len(input)
		}
		if avail > 0 {
			lines = append(lines, make([]string, avail-1)...)
			lines = append(lines, "")
		}
	}
	lines = append(lines, input...)
	return lines
}

// desktopOperatorBody 桌面操作面板内容（未接入钩子时明确提示）；
// 面板标题与边框由 view_stats.go 统一添加。
//
// 密钥整条完整展示：用户需要照着它输入才能解锁，截断后这个区域就无法使用。
func (m appModel) desktopOperatorBody(w int) []string {
	const labelW = 12
	key, keyWired := getDesktopKeyState()
	status, statusWired := getDesktopOperatorStatus()
	if !keyWired && !statusWired {
		lines := make([]string, 0, 4)
		for _, l := range wrapPlain("宿主未接入"+agentinfo.NameDesktopOperator+"控制钩子（当前构建无法在此解锁）", maxInt(10, w-2)) {
			lines = append(lines, "  "+warnStyle.Render(l))
		}
		for _, l := range wrapPlain("桌面操作只能由琉璃在用户输入密钥解锁后发起，控制台不再直接下达任务。", maxInt(10, w-2)) {
			lines = append(lines, "  "+dimStyle.Render(l))
		}
		return lines
	}

	lines := make([]string, 0, 6)
	addWrap := func(label, text string) {
		text = strings.TrimSpace(text)
		if text == "" {
			return
		}
		first := true
		for _, one := range wrapPlain(text, maxInt(20, w-labelW-6)) {
			if first {
				lines = append(lines, "  "+kvRow(label, one, labelW))
				first = false
				continue
			}
			lines = append(lines, "  "+strings.Repeat(" ", labelW+2)+dimStyle.Render(one))
		}
	}
	if keyWired {
		addWrap("桌面密钥", key.Key)
		authText, authStyle := "已锁定", warnStyle
		if key.Unlocked {
			authText, authStyle = "已解锁", okStyle
		}
		lines = append(lines, "  "+statusLabelValue("授权", authText, authStyle, labelW))
	}
	if !statusWired {
		return lines
	}
	stateText := okStyle.Render("空闲")
	if status.Stopping {
		stateText = warnStyle.Render(m.spinner.View() + " 停止中…")
	} else if status.Running {
		stateText = selectStyle.Render(m.spinner.View() + " 运行中")
	}
	lines = append(lines, "  "+kvRow("状态", stateText, labelW))
	addWrap("本轮要求", status.Instruction)
	if status.Running {
		addWrap("已运行", formatDuration(time.Since(status.StartedAt)))
	}
	if status.Running && status.Stopping {
		addWrap("提示", "已请求中断，等待任务退出；再按 x 可立即强制结束")
	}
	if !status.Running {
		if status.Error != "" {
			addWrap("最近结果", errStyle.Render(status.Error))
		} else if status.Result != "" {
			addWrap("最近结果", status.Result)
		}
	}
	return lines
}
