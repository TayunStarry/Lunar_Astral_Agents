package console

// tui_navigation_test.go 单层目录的导航契约：启动即详情、数字直达、输入态让位。

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// TestStartupEntersDetail 启动后不应出现主菜单，而是直接落在推理实况。
func TestStartupEntersDetail(t *testing.T) {
	t.Setenv(colorModeEnv, "")
	m := newAppModel()
	m.width, m.height = 120, 36
	if m.screen != screenAgent {
		t.Fatalf("启动屏应为推理实况，实得 %d", m.screen)
	}
	out := ansi.Strip(m.View())
	if strings.Contains(out, "主菜单") {
		t.Fatalf("启动画面不应再有主菜单层:\n%s", out)
	}
	if !strings.Contains(out, "推理实况") {
		t.Fatalf("启动画面应直接显示推理实况详情:\n%s", out)
	}
}

// TestDigitsJumpDirectly 任何分页按 0-6 都直接切到对应分页。
func TestDigitsJumpDirectly(t *testing.T) {
	for i, item := range menuItems {
		if item.screen == screenMenu {
			continue
		}
		m := newAppModel()
		m.width, m.height = 120, 36
		m.screen = screenTools // 从任意非输入页出发
		next, _ := m.Update(keyMsg(item.key))
		if got := next.(appModel).screen; got != item.screen {
			t.Fatalf("按 %q 应直达 %q（screen=%d），实得 %d", item.key, item.title, item.screen, got)
		}
		if want := string(rune('0' + i)); item.key != want {
			t.Fatalf("第 %d 项快捷键应为 %q，实得 %q", i, want, item.key)
		}
	}
}

// TestDigitsYieldToDesktopKey 输入桌面密钥时数字属于密钥正文，不触发分页切换。
func TestDigitsYieldToDesktopKey(t *testing.T) {
	m := newAppModel()
	m.width, m.height = 120, 36
	m.screen = screenStats
	m.engine.keyMode = true
	if next, _ := m.Update(keyMsg("1")); next.(appModel).screen != screenStats {
		t.Fatalf("桌面密钥输入态按 1 不应切页，实得 %d", next.(appModel).screen)
	}
}

// TestDigitsYieldToPorts 端口输入框是数字正文，按 1 不应切页。
func TestDigitsYieldToPorts(t *testing.T) {
	m := newAppModel()
	m.width, m.height = 120, 36
	m.screen = screenPorts
	if next, _ := m.Update(keyMsg("1")); next.(appModel).screen != screenPorts {
		t.Fatalf("端口输入态按 1 不应切页，实得 %d", next.(appModel).screen)
	}
}

// TestSidebarListsMergedAccess 扫码接入与前端群聊合并为左侧目录的一项，
// 不再拆成两个分页条目。
func TestSidebarListsMergedAccess(t *testing.T) {
	m := newAppModel()
	m.width, m.height = 120, 40
	nav := ansi.Strip(strings.Join(m.navLines(26, 30), "\n"))
	for _, want := range []string{"共享与前端", "[2]"} {
		if !strings.Contains(nav, want) {
			t.Fatalf("左侧目录缺少 %q:\n%s", want, nav)
		}
	}
	if strings.Contains(nav, "前端群聊") || strings.Contains(nav, "[3] 前端") {
		t.Fatalf("前端群聊不应再单独占目录项:\n%s", nav)
	}
}
