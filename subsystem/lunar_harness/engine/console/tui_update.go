package console

// tui_update.go 控制台 TUI 的事件分发、全局输入处理与屏间切换。

import (
	"fmt"

	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
)

// applyLiveDraw 把采样旁路快照同步到进度条。
//
// 界面线程自己读取，采样线程不再向事件循环投递消息——采样不该等重绘。
func (m *appModel) applyLiveDraw() {
	step, total, ok := liveDrawProgress()
	if !ok || total <= 0 {
		return
	}
	m.draw = drawProgress{
		Found:   true,
		Step:    step,
		Total:   total,
		Percent: clampPercent(step * 100 / total),
	}
}

// Update 事件分发
func (m appModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		// 首帧尺寸自检写入原始日志：远端报「界面一直向上滚 / 显示混乱」时，
		// 这一行直接说明「程序以为终端多大、打算画几行」——是判断尺寸失配还是字形宽度失配的关键。
		if !m.sizeLogged {
			m.sizeLogged = true
			pushScrubbedLog(SourceRaw, "RAW", "TUI", "", fmt.Sprintf(
				"首帧尺寸自检: 终端报 %d×%d，框体渲染 %d 行（≤%d 列，末列留空）",
				msg.Width, msg.Height, msg.Height, maxInt(1, msg.Width-1)))
			// 首帧已经进入渲染循环：通知宿主控制台界面就绪。
			markScreenReady()
		}

	case spinner.TickMsg:
		var cmd tea.Cmd
		m.spinner, cmd = m.spinner.Update(msg)
		return m, cmd

	case notifyMsg, streamEvtMsg, taskLogMsg:
		// 日志到达：刷新当前屏的滚动度量（View 时直接取缓存内容），仅触发重绘
		m.applyLiveDraw()
		m.syncViewMetrics()
		return m, nil

	case statsTickMsg:
		m.stats.snap = GetSnapshot()
		m.syncViewMetrics()
		return m, tickStats()

	case progressMsg:
		return m, nil

	case drawStepMsg:
		// 原生绘图进度：只驱动进度条，不产生日志行
		if msg.total > 0 {
			m.draw = drawProgress{
				Found:   true,
				Step:    msg.step,
				Total:   msg.total,
				Percent: clampPercent(msg.step * 100 / msg.total),
			}
		}
		return m, nil

	case frontendDoneMsg:
		m.frontend.busyChat = false
		if msg.err != nil {
			m.frontend.msg = errStyle.Render("✗ 唤起失败: " + msg.err.Error())
			m.setNotice("前端唤起失败", true)
		} else {
			m.frontend.msg = okStyle.Render("✓ 已发出唤起请求，等待窗口接入")
			m.setNotice("已请求唤起前端窗口", false)
		}

	case proxyReadyMsg:
		m.proxy.running = true
		m.proxy.stopping = false
		m.proxy.handle = msg.token
		m.proxy.info = msg.info
		m.proxy.qrText = generateQRText(msg.info.QRText)
		m.proxy.errText = ""
		m.setNotice("局域共享已启动", false)

	case proxyFailMsg:
		m.proxy.errText = msg.err.Error()
		m.setNotice("局域共享启动失败", true)

	case proxyStoppedMsg:
		m.proxy.stopping = false
		m.proxy.focused = false
		m.setNotice("局域共享已停止", false)
		return m, nil
	}

	// 刷新滚动度量（窗口尺寸变化、切屏、内容变化后按键才拿得到真实行数）
	m.syncViewMetrics()

	// 全局键位（帮助页为模态层，吞掉其余按键，避免误触发底层屏幕）
	if key, ok := msg.(tea.KeyMsg); ok {
		if handled, cmd := m.handleGlobalKey(key); handled {
			return m, cmd
		}
	}

	switch m.screen {
	case screenAgent:
		return m.updateAgent(msg)
	case screenStats:
		return m.updateStats(msg)
	case screenShared:
		return m.updateShared(msg)
	case screenLogs:
		return m.updateLogs(msg)
	case screenPorts:
		return m.updatePorts(msg)
	case screenDump:
		return m.updateDump(msg)
	case screenTools:
		return m.updateTools(msg)
	}
	return m, nil
}

// handleGlobalKey 全局键位：退出、帮助开关与屏间切换；返回是否已消费该键
func (m *appModel) handleGlobalKey(key tea.KeyMsg) (bool, tea.Cmd) {
	k := key.String()
	if k == "ctrl+c" {
		return true, tea.Quit
	}
	if m.help {
		switch k {
		case "?", "esc":
			m.help = false
		}
		return true, nil // 模态：其余按键一律吞掉
	}
	// 输入框聚焦时 ? 属于正文字符，不触发帮助
	if k == "?" && !m.inputFocused() {
		m.help = true
		return true, nil
	}
	// 数字键全局直达分页：主菜单层已删除，左侧目录就是唯一目录。
	// 正在输入桌面密钥、端口号或导出编号时让位，避免把正文数字当成切屏。
	if !m.numericEntryActive() && len(k) == 1 && k[0] >= '0' && k[0] <= '9' {
		if idx := menuHotkeyIndex(k); idx >= 0 {
			item := menuItems[idx]
			if item.screen == screenMenu {
				return true, tea.Quit
			}
			return true, m.enterScreen(item.screen)
		}
	}
	// x/X 退出（界面显示 X）：除「运行实况」屏外全部在全局处理，避免每个屏各写一份。
	// 输入框正在接收字符时让位（x 是合法正文）；「运行实况」屏在桌面操纵
	// 运行时把 x 留给「中断 / 强制结束」，由 updateStats 判断是否退出。
	if (k == "x" || k == "X") && !m.textEntryActive() && m.screen != screenStats {
		return true, tea.Quit
	}
	// 屏间顺序切换：任何屏都可用，不必记住数字或先跳目录。
	// 文本框聚焦时让位（[ ] 也是合法正文），其余屏一律接管。
	if (k == "[" || k == "]") && !m.inputFocused() {
		delta := 1
		if k == "[" {
			delta = -1
		}
		return true, m.switchScreen(delta)
	}
	// PgUp/PgDn 作为「快速换页」：按侧栏顺序切上一屏/下一屏，无需先跳回目录。
	// 屏内翻页改由 Ctrl+U / Ctrl+D 承担（见 list.go 的 scrollKey / listNavKey）。
	if (k == "pgup" || k == "pgdown") && !m.inputFocused() {
		delta := 1
		if k == "pgup" {
			delta = -1
		}
		return true, m.switchScreen(delta)
	}
	return false, nil
}

// inputFocused 当前屏是否存在正在接收字符的输入框：
// 此时快捷键让位于文本输入，避免「打字即触发功能」。
// 端口一类受控输入（数字、长度受限）不在此列——那里的 ? 更可能是想开帮助，
// 而不是往端口号里塞一个非法字符。
func (m appModel) inputFocused() bool {
	switch m.screen {
	case screenStats:
		return m.engine.keyMode
	case screenShared:
		return m.proxy.focused
	}
	return false
}

// numericEntryActive 当前屏是否正在接收数字正文（桌面密钥、端口号、导出编号）。
// 数字直达分页必须让位；帮助 / 退出等非数字键不受影响。
func (m appModel) numericEntryActive() bool {
	if m.inputFocused() {
		return true
	}
	switch m.screen {
	case screenPorts, screenDump:
		return true
	}
	return false
}

// textEntryActive 当前屏是否有「会接收正文」的输入框（供退出键让位）。
//
// 只认自由文本输入：端口一类数字框（局域共享设置）不在此列——x 不是端口字符，
// 那里按 x 更可能是想退出，而不是往端口号里塞一个非法字符——与 inputFocused
// 对 ? / [ ] 的取舍保持一致。
func (m appModel) textEntryActive() bool {
	switch m.screen {
	case screenStats:
		return m.engine.keyMode
	case screenShared:
		return m.proxy.focused
	}
	return false
}

// applyProgress 把任务进度写回发起任务的屏幕。
// 当前没有屏幕再使用共享进度条（更新与打包已迁出主程序），保留为空实现供未来任务屏复用。
func (m *appModel) applyProgress(percent int) {}

// updateMenu 与 menuAction 已随主菜单层删除：侧栏条目直接进入目标分页。

// enterScreen 进入指定屏幕并完成该屏的进入动作。
//
// 三条入口（数字直达 / 侧栏 / [ ] 顺序切换）共用这一份实现：
// 进入某屏要做的初始化（重置日志窗口、拉快照、聚焦输入框…）若分散在各入口，
// 迟早出现「从菜单进正常、从别处进就古怪」的裂缝。
func (m *appModel) enterScreen(id screenID) tea.Cmd {
	m.screen = id
	m.help = false
	// 局域共享端点设置是共享页内的就地编辑态，离开该页即收起
	if id != screenShared {
		m.leaveSharedPanel()
	}

	switch id {
	case screenStats:
		m.stats.snap = GetSnapshot()
		return tickStats()
	case screenShared:
		m.stats.snap = GetSnapshot()
		m.ensureSharedIPs()
		return nil
	case screenLogs:
		m.logView.reset()
	case screenPorts:
		m.ports.activated = true
		m.applyPortsFocus(0)
		return textinput.Blink
	case screenDump:
		return m.dumpEnter()
	case screenTools:
		return m.toolsEnter()
	}
	return nil
}

// switchScreen 按侧栏顺序切换到上/下一屏（首尾环绕）。
// 启动即处于某个分页，因此不再有「从主菜单进入」的兜底分支。
func (m *appModel) switchScreen(delta int) tea.Cmd {
	ids := navigableScreens()
	if len(ids) == 0 {
		return nil
	}
	cur := 0
	for i, id := range ids {
		if id == m.screen {
			cur = i
			break
		}
	}
	next := ((cur+delta)%len(ids) + len(ids)) % len(ids)
	return m.enterScreen(ids[next])
}
