package app

// observability_hooks.go 将宿主可观测性与人工中断能力接入遥测层。
//
// 旧控制台前端管理 / 数据导出 / 桌面操作 / 工具列表等专属屏幕已移除；
// 这里只保留 Astral Deck 与运行实况需要的 Observer、模型计量与推理中断钩子，
// 另保留 buildToolCatalog 供智能体工具登记完整性测试使用。

import (
	"context"
	"errors"
	"time"

	"LunarSubsystem/LunarHarness/agents/Crystal"
	"LunarSubsystem/LunarHarness/agents/DialogueBridging"
	"LunarSubsystem/LunarHarness/agents/DocumentReader"
	"LunarSubsystem/LunarHarness/agents/MemoryOrganizer"
	"LunarSubsystem/LunarHarness/agents/Musician"
	"LunarSubsystem/LunarHarness/agents/MutualForum"
	"LunarSubsystem/LunarHarness/agents/Painter"
	"LunarSubsystem/LunarHarness/agents/Screenshoter"
	"LunarSubsystem/LunarHarness/agents/Search"
	"LunarSubsystem/LunarHarness/agents/SearchPlanner"
	"LunarSubsystem/LunarHarness/agents/SearchSummarizer"
	"LunarSubsystem/LunarHarness/agents/StoryboardPlanner"
	"LunarSubsystem/LunarHarness/agents/StoryboardResearch"
	"LunarSubsystem/LunarHarness/agents/Vision"
	"LunarSubsystem/LunarHarness/agents/WishManager"
	desktopaccess "LunarSubsystem/LunarHarness/agents/desktop/access"
	desktopexecute "LunarSubsystem/LunarHarness/agents/desktop/execute"
	desktoporch "LunarSubsystem/LunarHarness/agents/desktop/orchestrator"
	desktopperceive "LunarSubsystem/LunarHarness/agents/desktop/perceive"
	desktopplan "LunarSubsystem/LunarHarness/agents/desktop/plan"
	filecatalog "LunarSubsystem/LunarHarness/agents/file/catalog"
	viewercatalog "LunarSubsystem/LunarHarness/agents/viewer/catalog"
	"LunarSubsystem/LunarHarness/chain/persona"
	"LunarSubsystem/LunarHarness/engine/logbuf"
	"LunarSubsystem/LunarHarness/executors/ArchiveReader"
	"LunarSubsystem/LunarHarness/executors/WebCrawler"
	"LunarSubsystem/LunarHarness/protocol/agentbase"
	"LunarSubsystem/LunarHarness/protocol/agentinfo"
)

// WireObservabilityHooks 接入统一推理观测与人工中断能力：
//   - 模型调用流式事件与计量进入 telemetry（Astral Deck 实况/计量数据源）；
//   - KV 前缀缓存统计进入 telemetry；
//   - 模型推理中断入口供 Astral Deck「取消运行」写操作调用；
//   - 对话者与桌面操纵的互斥中断由装配层注入；琉璃桌面工具仍要求用户在本地解锁。
func WireObservabilityHooks() {
	logbuf.SetModelInterruptHook(agentbase.InterruptAll)

	// 模型调用计量：Go 侧调用一并计入运行实况，并按频次维护保留 KV 快照的热点智能体名单。
	meter := func(agent string, prompt, completion, cached int64, promptGen, generation time.Duration, estimated bool) {
		logbuf.RecordModelCall(agent, prompt, completion, cached, promptGen, generation, estimated)
		refreshHotAgents()
	}
	streamObserver := func(role string) { logbuf.StreamBegin(role) }
	streamModel := func(role, model string) { logbuf.StreamModel(role, model) }
	streamDelta := func(role, kind, text string) {
		streamKind := logbuf.KindContent
		if kind == "think" {
			streamKind = logbuf.KindThink
		}
		logbuf.StreamDelta(role, streamKind, text)
	}
	streamEnd := func(role string) { logbuf.StreamEnd(role) }
	streamTool := func(role, name, args string) { logbuf.StreamTool(role, name, args) }
	agentbase.SetObserver(agentbase.Observer{
		Begin: streamObserver,
		Model: streamModel,
		Delta: streamDelta,
		End:   streamEnd,
		Tool:  streamTool,
		ToolResult: func(role, name string, state agentbase.ToolResultState, summary string) {
			logbuf.StreamToolResultFor(role, name, state.Label()+" "+name+"："+summary)
		},
		Meter: meter,
		KV: func(agent string, stats agentbase.KVCacheStats) {
			logbuf.RecordKVCache(agent, toTelemetryKV(stats))
		},
	})

	// 桌面操纵：中断器注入对话者，避免与新一轮响应争抢键鼠。
	persona.SetDesktopActorStopHook(desktoporch.Stop)
	// 琉璃的 desktop 工具走统一编排；未解锁时拒绝执行。
	Crystal.DesktopRun = func(ctx context.Context, instruction string) (string, error) {
		if !desktopaccess.Unlocked() {
			return "", errors.New("桌面操作已锁定：请先在本机解锁桌面操作后再试")
		}
		return desktoporch.RunTracked(ctx, instruction)
	}
}

// buildToolCatalog 汇总全部 Go 智能体的工具目录（供工具登记完整性测试使用）。
func buildToolCatalog() []agentinfo.Agent {
	out := persona.ToolCatalog()
	out = append(out, Painter.ToolCatalog()...)
	out = append(out, Musician.ToolCatalog()...)
	out = append(out, Screenshoter.ToolCatalog()...)
	out = append(out, Vision.ToolCatalog()...)
	out = append(out, DocumentReader.ToolCatalog()...)
	out = append(out, ArchiveReader.ToolCatalog()...)
	out = append(out, WebCrawler.ToolCatalog()...)
	out = append(out, filecatalog.ToolCatalogs()...)
	out = append(out, WishManager.ToolCatalog()...)
	out = append(out, DialogueBridging.ToolCatalog()...)
	out = append(out, Search.ToolCatalog()...)
	out = append(out, SearchPlanner.ToolCatalog()...)
	out = append(out, SearchSummarizer.ToolCatalog()...)
	out = append(out, viewercatalog.ToolCatalogs()...)
	out = append(out, desktopperceive.ToolCatalog()...)
	out = append(out, desktopplan.ToolCatalog()...)
	out = append(out, desktopexecute.ToolCatalog()...)
	out = append(out, MutualForum.ToolCatalog()...)
	out = append(out, MemoryOrganizer.ToolCatalog()...)
	out = append(out, Crystal.ToolCatalog()...)
	out = append(out, StoryboardResearch.ToolCatalog()...)
	out = append(out, StoryboardPlanner.ToolCatalog()...)
	return out
}
