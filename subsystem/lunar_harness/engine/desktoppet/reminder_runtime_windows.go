//go:build windows

package desktoppet

// reminder_runtime_windows.go 时间提醒运行层：读取系统最后输入时间判定用户是否在电脑前，
// 触发时只以琉璃身份给月华发内部调度提示（不把提示内容展示在桌宠头上）。

import (
	"time"
	"unsafe"

	"LunarSubsystem/LunarHarness/engine/logger"
	"LunarSubsystem/LunarHarness/engine/userconfig"
)

type lastInputInfo struct {
	cbSize uint32
	dwTime uint32
}

func init() {
	userDisplayName = func() string {
		name := userconfig.ProfileName()
		if name == "" {
			return defaultUserName
		}
		return name
	}
}

// systemIdleMS 距离用户最后一次键鼠输入的毫秒数（无输入视为不在电脑前）。
func systemIdleMS() int64 {
	var info lastInputInfo
	info.cbSize = uint32(unsafe.Sizeof(info))
	ret, _, _ := procGetLastInputInfo.Call(uintptr(unsafe.Pointer(&info)))
	if ret == 0 {
		return 0
	}
	tick, _, _ := procGetTickCount64.Call()
	now32 := uint32(tick)
	return int64(now32 - info.dwTime)
}

// tickReminder 按节拍检查时间提醒：命中后只通知月华，不在桌宠头上显示提示内容。
func (p *petWindow) tickReminder(now time.Time, nowMS int64) {
	if p.reminders == nil || p.brain == nil || p.display == nil {
		return
	}
	interval := p.brain.cfg.reminderCheckIntervalMS
	if p.reminderLastCheckMS > 0 && nowMS-p.reminderLastCheckMS < interval {
		return
	}
	p.reminderLastCheckMS = nowMS
	// 正在被拖拽、语音通话、输入 / 设置面板或已有状态展示时保持安静，避免叠加打扰。
	busy := p.brain.Mode() == modeDragging || voiceRunning() || p.inputVisible() || p.sizePanelVisible() || p.display.Active(nowMS)
	idle := time.Duration(systemIdleMS()) * time.Millisecond
	prompt := p.reminders.Tick(now, idle, busy)
	if prompt == nil {
		return
	}
	go notifyReminderAgent(*prompt)
}

// notifyReminderAgent 通过装配层桥接的通道发送内部提示；
// 未注入桥接时回退到本机 HTTP 内部消息通道。
func notifyReminderAgent(prompt reminderPrompt) {
	bridge := currentReminderBridge()
	if bridge.Generate != nil {
		bridge.Generate(prompt)
		return
	}
	if err := sendReminderMessage(prompt.AgentPrompt); err != nil {
		logger.Warn("DesktopPet", "提醒消息发送失败: %v", err)
	}
}
