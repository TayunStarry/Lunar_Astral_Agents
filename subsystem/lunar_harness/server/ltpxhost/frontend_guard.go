package ltpxhost

// LTPX 前端守护：琉璃调用 LTPX 工具时自动唤起其桌面前端。
//
// 背景：月华的机制运行不依赖前端（前端仅承担显示与记录），但琉璃与 LTPX 的功能
// 实现依托前端——ltpx_call 派发与 LTP9 插件沙箱都在琉璃桌面页面里执行。
//
// 机制：前端包工具派发前经 EnsureFrontendForDispatch：
//  1. 先经装配层注入的唤起器走 /window/open（id=crystal）同一条开窗路径：
//     窗口未开则创建，已开则置前，不会产生第二个窗口；用户主动关闭后下次调用仍会重开；
//  2. 再检查就绪探针（缺省频道上的总线订阅者数 > 0，即琉璃桌面以 /ws?bus=1 接入）；
//     不在线则轮询等待其接入（单飞 + 超时兜底），超时后回执失败。
//
// 唤起失败只记日志、不阻断派发判断：窗口可能已经打开（只是无法置前），
// 探针仍是最终判据。

import (
	"time"

	"LunarSubsystem/LunarHarness/engine/console/logger"
)

// SetFrontendReadyProbe 注入琉璃前端就绪探针（缺省频道存在总线订阅者即视为在线）
func SetFrontendReadyProbe(fn func() bool) {
	frontendReadyProbe = fn
}

// SetFrontendLauncher 注入琉璃前端唤起器（装配层复用 /window/open 的开窗路径）
func SetFrontendLauncher(fn func() error) {
	frontendLauncher = fn
}

// EnsureFrontendForDispatch 唤起并确认 LTPX 前端派发通道可用。
//
// 返回 true 表示前端可用（原本在线或等待期间接入），false 表示等待超时仍不可用——
// 调用方据此立即回执失败，不再让月华空等结果通道的上限时长。
func EnsureFrontendForDispatch() bool {
	// 每次 LTPX 派发都确保琉璃桌面可见：未打开则开窗，已打开则置前。
	// 用户手动关闭后，窗口层的句柄存活检查会清掉残留登记，这里会重新创建。
	if frontendLauncher != nil {
		if err := frontendLauncher(); err != nil {
			logger.Warn("CrystalAstral", "唤起琉璃前端窗口失败: %v", err)
		}
	}

	if frontendReadyProbe == nil {
		// 未注入探针（无前端守护能力）：按可用处理，沿用"广播后等待回执"的旧语义
		return true
	}
	if frontendReadyProbe() {
		return true
	}

	frontendGuardMu.Lock()
	defer frontendGuardMu.Unlock()

	// 双检：等锁期间前端可能已接入总线
	if frontendReadyProbe() {
		return true
	}

	logger.Info("CrystalAstral", "琉璃前端尚未接入总线，等待页面就绪")
	deadline := time.Now().Add(frontendReviveTimeout)
	for time.Now().Before(deadline) {
		if frontendReadyProbe() {
			logger.Info("CrystalAstral", "琉璃前端已接入总线，LTPX 派发通道恢复")
			return true
		}
		time.Sleep(frontendRevivePollInterval)
	}
	logger.Warn("CrystalAstral", "等待琉璃前端就绪超时（%v），本次 LTPX 派发未执行", frontendReviveTimeout)
	return false
}
