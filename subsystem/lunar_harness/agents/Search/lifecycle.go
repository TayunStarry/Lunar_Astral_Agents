package Search

// lifecycle.go 模型生命周期：步骤 0 卸载 primary_reasoning、改用 light_reasoning
// （由 router 在首个请求时加载），收尾时卸载 light_reasoning（主模型交给 router
// 在月华下一次请求时按需重载）。

import (
	"time"

	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/console/logger"
	"LunarSubsystem/LunarHarness/engine/selenode/runtime"
	"LunarSubsystem/LunarHarness/executors/WebCrawler"
	"LunarSubsystem/LunarHarness/protocol/modellease"
)

// prepareSearchModel 执行步骤 0 的模型切换：卸载主多模态模型并改用搜索模型。
// 返回的 model 交给规划/摘要智能体；返回的函数在收尾时卸载搜索模型、释放租约，
// 并在后台把主模型预热回显存，避免下一次人格回合再付一次装载时间。
func prepareSearchModel(cfg WebCrawler.Config) (model string, unload func()) {
	// 与文献解析的轻量扫描通道共用同一把切换锁，避免两个智能体同时卸载/加载模型
	releaseLease, _, err := modellease.AcquireUnload(config.AgentMultimodalModel)
	if err != nil {
		logger.SubWarn("CrystalAstral", "WebSearch", "卸载多模态模型[%s]失败，继续尝试搜索模型: %v", config.AgentMultimodalModel, err)
	} else {
		logger.Info("CrystalAstral", "Web-Search 已卸载多模态模型[%s]", config.AgentMultimodalModel)
	}
	logger.Info("CrystalAstral", "Web-Search 本次使用搜索模型[%s]", cfg.SearchModel)

	return cfg.SearchModel, func() {
		if _, err := modellease.UnloadHeld(cfg.SearchModel); err != nil {
			logger.SubWarn("CrystalAstral", "WebSearch", "收尾卸载搜索模型[%s]失败: %v", cfg.SearchModel, err)
		} else {
			logger.Info("CrystalAstral", "Web-Search 已卸载搜索模型[%s]", cfg.SearchModel)
		}
		releaseLease()
		// 预热放在租约释放之后：它只是把主模型装回槽位，不占用模型切换窗口。
		go prewarmPrimaryModel()
	}
}

// prewarmPrimaryModel 后台把主多模态模型装载回显存。
//
// 装载期间若有真实请求先到，调度器的槽位锁会让两者串行，先到者负责装载，
// 后到者直接复用；预热失败只记日志，下一次真实请求仍会按需加载。
func prewarmPrimaryModel() {
	start := time.Now()
	if err := runtime.Prewarm(config.AgentMultimodalModel); err != nil {
		logger.SubWarn("CrystalAstral", "WebSearch", "主模型预热[%s]失败（不影响后续按需加载）: %v", config.AgentMultimodalModel, err)
		return
	}
	logger.Info("CrystalAstral", "Web-Search 已预热主模型[%s]，耗时 %s",
		config.AgentMultimodalModel, time.Since(start).Truncate(time.Millisecond))
}
