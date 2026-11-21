package thinking

import (
	"context"

	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/console/logger"
	"LunarSubsystem/LunarHarness/engine/memory"
)

// ensureMemoryReady 确保记忆库已初始化
func ensureMemoryReady() bool {
	stateMu.Lock()
	ready := memoryReady
	stateMu.Unlock()
	if ready {
		return true
	}
	memory.Init(config.MemoryDBDir)
	if err := memory.EnsureReady(); err != nil {
		logger.Error(lunarCoreModule, "记忆库初始化失败: %v", err)
		return false
	}
	stateMu.Lock()
	memoryReady = true
	stateMu.Unlock()
	return true
}

// queryStickerMatched 表情包入口：回复正文直接嵌入 → 表情包分区召回 → 随机一张。
func queryStickerMatched(query string) string {
	if !ensureMemoryReady() {
		return ""
	}
	match, err := memory.MatchEmotionToEmoji(context.Background(), query)
	if err != nil {
		logger.Warn(lunarCoreModule, "[表情包] 匹配失败，本轮不推送: %v", err)
		return ""
	}
	return match.URL
}
