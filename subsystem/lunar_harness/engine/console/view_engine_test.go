package console

import (
	"errors"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// keyMsg 构造一个字符按键（bubbletea v1 的 KeyMsg 是 Key 的别名）
func keyMsg(s string) tea.KeyMsg {
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}
}

// 覆盖：桌面操作不再由控制台发起——本屏只展示密钥，并接收用户输入的密钥解锁。
func TestEngineScreenDesktopKeyUnlock(t *testing.T) {
	var tried []string
	SetDesktopOperatorHooks(func() bool { return false }, func() DesktopOperatorStatus {
		return DesktopOperatorStatus{}
	})
	SetDesktopKeyHooks(
		func() DesktopKeyState { return DesktopKeyState{Key: "abc123"} },
		func(key string) error {
			tried = append(tried, key)
			if key != "abc123" {
				return errors.New("桌面操作密钥不正确")
			}
			return nil
		},
		func() {},
	)
	defer func() {
		SetDesktopOperatorHooks(nil, nil)
		SetDesktopKeyHooks(nil, nil, nil)
	}()

	m := newAppModel()
	m.width, m.height = 120, 40
	m.screen = screenStats

	model, _ := m.updateEngine(keyMsg("i"))
	m = model.(appModel)
	if !m.engine.keyMode {
		t.Fatal("按 i 应进入桌面操作密钥输入态")
	}
	for _, r := range "wrong" {
		model, _ = m.updateEngine(keyMsg(string(r)))
		m = model.(appModel)
	}
	model, _ = m.updateEngine(tea.KeyMsg{Type: tea.KeyEnter})
	m = model.(appModel)
	if len(tried) != 1 || tried[0] != "wrong" {
		t.Fatalf("Enter 应把输入的密钥交给解锁钩子，实得 %#v", tried)
	}
	if !m.engine.err || !m.engine.keyMode {
		t.Fatalf("密钥错误时应留在输入态并提示失败: keyMode=%v err=%v", m.engine.keyMode, m.engine.err)
	}

	m.engine.keyInput.SetValue("")
	for _, r := range "abc123" {
		model, _ = m.updateEngine(keyMsg(string(r)))
		m = model.(appModel)
	}
	model, _ = m.updateEngine(tea.KeyMsg{Type: tea.KeyEnter})
	m = model.(appModel)
	if m.engine.keyMode || m.engine.err {
		t.Fatalf("解锁后应退出输入态且无错误: keyMode=%v err=%v", m.engine.keyMode, m.engine.err)
	}
}

// 覆盖：面板完整展示密钥与授权状态（用户要照着密钥输入才能解锁，不能被截断）。
func TestEngineScreenShowsDesktopKey(t *testing.T) {
	SetDesktopOperatorHooks(func() bool { return false }, func() DesktopOperatorStatus {
		return DesktopOperatorStatus{}
	})
	SetDesktopKeyHooks(
		func() DesktopKeyState {
			return DesktopKeyState{Key: "0123456789abcdef01234567", Unlocked: true}
		},
		func(string) error { return nil },
		func() {},
	)
	defer func() {
		SetDesktopOperatorHooks(nil, nil)
		SetDesktopKeyHooks(nil, nil, nil)
	}()

	m := newAppModel()
	m.width, m.height = 120, 46
	m.screen = screenStats
	out := m.View()
	for _, want := range []string{"桌面密钥", "0123456789abcdef01234567", "授权", "已解锁"} {
		if !strings.Contains(out, want) {
			t.Fatalf("桌面操作面板缺少 %q:\n%s", want, out)
		}
	}
}

// 覆盖：运行中按 x 请求中断；桌面操纵空闲时 x 与其他屏一致退出。
func TestEngineScreenDesktopOperatorInterrupt(t *testing.T) {
	stopped := 0
	running := true
	SetDesktopOperatorHooks(func() bool { stopped++; return true }, func() DesktopOperatorStatus {
		return DesktopOperatorStatus{Running: running}
	})
	defer SetDesktopOperatorHooks(nil, nil)

	m := newAppModel()
	m.width, m.height = 120, 40
	m.screen = screenStats

	model, cmd := m.updateStats(keyMsg("x"))
	m = model.(appModel)
	if stopped != 1 {
		t.Fatalf("运行中按 x 应调用中断钩子，实得 %d", stopped)
	}
	if isQuitCmd(cmd) {
		t.Fatal("运行中按 x 应保留中断语义，不应退出程序")
	}

	running = false
	if _, cmd := m.updateStats(keyMsg("x")); !isQuitCmd(cmd) {
		t.Fatal("桌面操纵空闲时按 x 应退出程序")
	}
}

// isQuitCmd 判断命令是否为 tea.Quit。
func isQuitCmd(cmd tea.Cmd) bool {
	if cmd == nil {
		return false
	}
	_, ok := cmd().(tea.QuitMsg)
	return ok
}

// 覆盖：x/X（界面显示 X）在所有非输入态屏幕都能退出程序（不再只有主菜单生效）。
func TestQuitKeyAcrossScreens(t *testing.T) {
	// 未接入桌面操纵钩子：运行实况屏没有本地 x 语义，应与其他屏一致退出
	SetDesktopOperatorHooks(nil, nil)
	defer SetDesktopOperatorHooks(nil, nil)

	for _, id := range []screenID{screenAgent, screenStats, screenShared, screenLogs, screenPorts, screenDump, screenTools} {
		for _, k := range []string{"x", "X"} {
			m := newAppModel()
			m.width, m.height = 120, 40
			m.screen = id
			if _, cmd := m.Update(keyMsg(k)); !isQuitCmd(cmd) {
				t.Fatalf("屏幕 %d 按 %q 应退出程序", id, k)
			}
		}
	}
}

// 覆盖：输入框正在接收字符时 x 让位，不触发退出。
func TestQuitKeyYieldsToTextEntry(t *testing.T) {
	t.Setenv(colorModeEnv, "")
	SetDesktopOperatorHooks(nil, nil)
	defer SetDesktopOperatorHooks(nil, nil)

	stats := newAppModel()
	stats.width, stats.height = 120, 40
	stats.screen = screenStats
	stats.engine.keyMode = true
	if _, cmd := stats.Update(keyMsg("x")); isQuitCmd(cmd) {
		t.Fatal("运行状态输入态按 x 应作为输入，不应退出")
	}

	ports := newAppModel()
	ports.width, ports.height = 120, 40
	ports.screen = screenPorts
	if _, cmd := ports.Update(keyMsg("x")); !isQuitCmd(cmd) {
		t.Fatal("端口释放屏的数字输入框不应吞掉退出键 x")
	}

	// 运行实况屏：设置面板未聚焦时 x 仍走全局退出；聚焦后字符归端口输入，不退出
	idle := newAppModel()
	idle.width, idle.height = 120, 40
	idle.screen = screenStats
	if _, cmd := idle.Update(keyMsg("x")); !isQuitCmd(cmd) {
		t.Fatal("运行实况屏未聚焦设置时按 x 应退出")
	}
}

// 覆盖：未接入钩子时，屏上要明确说明（不能让人以为按了没反应）。
func TestEngineScreenDesktopOperatorWithoutHooks(t *testing.T) {
	SetDesktopOperatorHooks(nil, nil)
	SetDesktopKeyHooks(nil, nil, nil)

	m := newAppModel()
	m.width, m.height = 120, 46
	m.screen = screenStats
	out := m.View()
	if !strings.Contains(out, "桌面操作") || !strings.Contains(out, "宿主未接入桌面操作") {
		t.Fatalf("未接入桌面操作钩子时应明确提示:\n%s", out)
	}
}
