package app

// alert_sound.go 告警提示音装配。
//
// 音效是展示层副作用：由装配层通过 logger 的警告钩子注入，日志核心不直接依赖音频设备。

import (
	"LunarSubsystem/LunarHarness/engine/logger"
	"LunarSubsystem/LunarHarness/engine/sound"
)

// wireAlertSound 装配告警提示音：警告/错误异步节流播放，致命错误同步播完再退出。
func wireAlertSound() {
	logger.SetWarnHook(func(level string) {
		switch level {
		case "FATAL":
			sound.FailureBlocking()
		default:
			sound.Failure()
		}
	})
}