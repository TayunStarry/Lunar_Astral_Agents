package app

// pure_server_mode.go 纯服务器模式的应用层开关。
//
// 纯服务器模式不再走独立的轻量启动路径：宿主仍然完成完整装配（模型服务、
// 资源库、任务推进等核心能力保持一致），由 engine/runmode 门控暂停全部人格相关
// 行为——人格 Tick 调度、前端/桌宠窗口、人格消息入站与出站桥接；关闭后实时恢复。
// Astral Deck 总览的开关与 -ai-server 启动参数都落到这里。

import (
	"fmt"

	"LunarSubsystem/LunarHarness/chain/persona"
	"LunarSubsystem/LunarHarness/engine/agentstatus"
	"LunarSubsystem/LunarHarness/engine/browser"
	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/desktoppet"
	"LunarSubsystem/LunarHarness/engine/logger"
	"LunarSubsystem/LunarHarness/engine/runmode"
)

// InitPureServerMode 在装配完成前把配置解析结果同步到运行时门控。
func InitPureServerMode() {
	enabled := config.PureServerMode
	runmode.SetPureServerMode(enabled)
	if enabled {
		logger.Info("LunarHarness", "运行模式：纯服务器模式（人格 Tick、前端/桌宠与人格消息交互已暂停，仅保留模型/任务/资源库等核心能力）")
	} else {
		logger.Info("LunarHarness", "运行模式：完整模式")
	}
}

// ApplyPureServerMode 切换运行模式并同步 TUI 快照状态，同时持久化到 general.yaml。
func ApplyPureServerMode(enabled bool) string {
	return switchPureServerMode(enabled, true)
}

// applyRuntimePureServerMode 只切换运行时门控（配置页已把值写入 general.yaml 时使用）。
func applyRuntimePureServerMode(enabled bool) {
	_ = switchPureServerMode(enabled, false)
}

func switchPureServerMode(enabled, persist bool) string {
	prev := runmode.PureServerMode()
	if prev == enabled {
		if persist {
			persistNote := persistPureServerMode(enabled)
			return pureServerModeSummary(enabled) + persistNote
		}
		return pureServerModeSummary(enabled)
	}
	runmode.SetPureServerMode(enabled)
	config.PureServerMode = enabled

	if enabled {
		persona.ResetForPureServerMode()
		agentstatus.PauseForPureServerMode()
		go func() {
			browser.CloseAllDesktopWindows()
			desktoppet.Close()
		}()
		persistNote := ""
		if persist {
			persistNote = persistPureServerMode(enabled)
		}
		logger.Info("LunarHarness", "运行模式切换：纯服务器模式已开启（人格 Tick、前端/桌宠窗口与人格消息交互已暂停）")
		return "已开启纯服务器模式：人格 Tick、前端/桌宠与人格消息交互已暂停，模型、任务与资源库保持在线" + persistNote
	}

	persistNote := ""
	if persist {
		persistNote = persistPureServerMode(enabled)
	}
	logger.Info("LunarHarness", "运行模式切换：完整模式已恢复（人格 Tick、前端窗口与消息交互恢复）")
	if !config.Developer {
		go func() {
			if runmode.PureServerMode() {
				return
			}
			if err := openFrontendChat(); err != nil {
				logger.Warn("LunarHarness", "恢复完整模式时打开前端窗口失败: %v", err)
			}
		}()
	}
	return "已关闭纯服务器模式：人格思维 Tick、前端窗口与桌宠等完整功能已恢复" + persistNote
}

func persistPureServerMode(enabled bool) string {
	if err := config.PersistPureServerMode(enabled); err != nil {
		logger.Warn("LunarHarness", "纯服务器模式持久化失败（本次运行已生效）: %v", err)
		return fmt.Sprintf("（写入 general.yaml 失败：%v）", err)
	}
	return ""
}

func pureServerModeSummary(enabled bool) string {
	if enabled {
		return "当前已是纯服务器模式：人格 Tick、前端/桌宠与人格消息交互处于暂停状态"
	}
	return "当前已是完整模式：人格、前端与桌宠功能正常运行"
}
