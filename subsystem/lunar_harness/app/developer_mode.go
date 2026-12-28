package app

// developer_mode.go 开发者模式（general.system.developer）的应用层热开关。
//
// 旧的「完整模式 / 纯服务器模式」及独立开关已移除，全部控制能力统一收进
// system.developer：启动是否自动弹前端、WebView 内置开发者工具、纯 AI 服务器
// 运行（暂停人格 Tick 调度与桌宠）。开关是热项：配置页写入后调用这里即时生效，
// 无需重启。开启开发者模式时不会关闭已打开的前端窗口，前端界面与其他业务机制
// 保持原有运行状态。
//
// 告警调试快照已改为全局始终生效，不再受本开关控制。

import (
	"sync"

	"LunarSubsystem/LunarHarness/chain/persona"
	"LunarSubsystem/LunarHarness/engine/agentstatus"
	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/desktoppet"
	"LunarSubsystem/LunarHarness/engine/devmode"
	"LunarSubsystem/LunarHarness/engine/logger"
)

// developerModeResumeState 记录进入开发者模式前桌宠是否处于打开状态，
// 关闭开发者模式时按原状态恢复（避免关机后桌宠被永久关掉，也不强制弹出用户原本未开的桌宠）。
var developerModeResumeState struct {
	mu        sync.Mutex
	petOpened bool
}

// InitDeveloperMode 在装配前把配置解析结果同步到运行时门控。
func InitDeveloperMode() {
	enabled := config.Developer
	devmode.Set(enabled)
	if enabled {
		logger.Info("LunarHarness", "开发者模式已开启：人格 Tick 调度与桌宠暂停，前端界面及其他业务保持运行")
	} else {
		logger.Info("LunarHarness", "开发者模式未开启")
	}
}

// ApplyDeveloperMode 热切换开发者模式（配置页写入 general.system.developer 后调用）。
func ApplyDeveloperMode(enabled bool) string {
	prev := devmode.Enabled()
	config.Developer = enabled
	if prev == enabled {
		return developerModeSummary(enabled)
	}
	devmode.Set(enabled)

	if enabled {
		// 只暂停人格侧与桌宠；前端窗口、消息广播与其他业务机制保持原样。
		persona.ResetForDeveloperMode()
		agentstatus.PauseForDeveloperMode()
		developerModeResumeState.mu.Lock()
		developerModeResumeState.petOpened = desktoppet.IsOpen()
		desktoppet.Close()
		developerModeResumeState.mu.Unlock()
		logger.Info("LunarHarness", "开发者模式切换：已开启（人格 Tick 调度与桌宠已暂停，前端界面及其他业务保持运行）")
		return "已开启开发者模式：人格 Tick 调度与桌宠已暂停，前端界面及其他业务保持运行"
	}

	// 关闭开发者模式：恢复进入前处于打开状态的桌宠（原本未打开则不强制弹出）。
	developerModeResumeState.mu.Lock()
	resumePet := developerModeResumeState.petOpened
	developerModeResumeState.petOpened = false
	developerModeResumeState.mu.Unlock()
	if resumePet {
		if err := desktoppet.Open(desktoppet.Options{
			OnOpenChat: func() { OpenFrontendChat() },
		}); err != nil {
			logger.Warn("LunarHarness", "关闭开发者模式后恢复桌宠失败: %v", err)
		}
	}
	logger.Info("LunarHarness", "开发者模式切换：已关闭（人格 Tick 调度与桌宠恢复可用）")
	return "已关闭开发者模式：人格 Tick 调度与桌宠已恢复"
}

func developerModeSummary(enabled bool) string {
	if enabled {
		return "当前已是开发者模式：人格 Tick 调度与桌宠处于暂停状态"
	}
	return "当前已是普通模式：人格 Tick 调度与桌宠正常运行"
}