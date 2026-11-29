package app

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
	"LunarSubsystem/LunarHarness/chain/life"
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
	"LunarSubsystem/LunarHarness/engine/browser"
	"LunarSubsystem/LunarHarness/engine/console"
	"LunarSubsystem/LunarHarness/engine/websocket"
	"LunarSubsystem/LunarHarness/executors/ArchiveReader"
	"LunarSubsystem/LunarHarness/executors/WebCrawler"
	"LunarSubsystem/LunarHarness/protocol/agentbase"
	"LunarSubsystem/LunarHarness/protocol/agentinfo"
	"LunarSubsystem/LunarHarness/server"
)

// WireTUIFrontendHooks 将前端在线探针与窗口唤起器注入控制台的前端管理屏：
//   - 前端群聊以 bus=0 接入并按 lunarTerminalChannel 声明频道 → 探针取该频道连接数；
//   - 唤起器复用装配层的窗口规格，重建桌面窗口（已存在时由 browser 聚焦）；
//   - 资源库与琉璃应用界面不再由后端启动，控制台只管理「前端群聊」这一个窗口。
func WireTUIFrontendHooks() {
	console.SetFrontendHooks(
		// 前端群聊探针：消息终端声明的接入频道连接数。
		// 该终端以 bus=0 接入（不订阅引擎总线），故不能用总线订阅数判定
		// ——否则前端正常在线时会被误判为离线。
		func() bool {
			return websocket.Instance != nil && websocket.Instance.ChannelClientCount(lunarTerminalChannel) > 0
		},
		// 前端群聊窗口唤起器（重启语义：存活重载页面，残留死窗口清理重建）
		func() error {
			return browser.RestartDesktopWindow(chatWindowSpec())
		},
	)
}

// WireTUIMaintenanceHook 已移除：打包归档整体迁移到独立发布器，主程序不再在打包前暂停思维链。

// WireTUIDataDumpHooks 把「数据导出」能力注入控制台：控制台只负责触发与展示回执，
// 取数与落盘直接调用 server 的数据导出服务函数（server.DataDump），不再经 HTTP 自调。
//
// 为什么复用服务函数而不是在 app 层重写一遍：导出的**日志/实况/上下文结构**必须
// 与对外端点保持同一份定义，否则"控制台导出的文件"和"调用端点拿到的文件"会逐渐分叉。
func WireTUIDataDumpHooks() {
	console.SetDataDumpHooks(
		func() (console.DataDumpResult, error) {
			return callDataDump(server.DataDumpRequest{Kind: server.DataDumpLogs})
		},
		// 核心智能实况（模型调用轮次）——与另外两项并列，因为其数据来源互不重叠
		func() (console.DataDumpResult, error) {
			return callDataDump(server.DataDumpRequest{Kind: server.DataDumpTranscript})
		},
		func(agent string) (console.DataDumpResult, error) {
			return callDataDump(server.DataDumpRequest{Kind: server.DataDumpAgentContext, Agent: agent})
		},
	)
}

// WireTUIEngineHooks 把控制台需要的观测与人工入口注入宿主：
//   - 工具列表：汇总全部 Go 智能体的工具目录（控制台只负责展示）；
//   - 核心智能实况与模型计量：各 Go 智能体的模型调用统一进实况与计量；
//   - 桌面操纵：控制台只展示运行状态、随时中断，并展示 / 接收桌面操作密钥解锁。
//
// 思维链状态重建（自动/手动）已整体移除：实测无法真正恢复正常运行，
// 控制台不再提供该入口。
func WireTUIEngineHooks() {
	// 「工具列表」屏：宿主汇总全部 Go 智能体的工具目录（控制台只负责展示）。
	console.SetToolCatalogHook(buildToolCatalog)

	// 运行实况「活动」面板的生活动态：直接读生活链的持久化状态。
	console.SetLifeStatusProvider(life.StatusLine)

	// 「推理实况」屏 c 键：取消进行中的模型请求，由基座原地重新执行。
	console.SetModelInterruptHook(agentbase.InterruptAll)

	// 哔哩观影的模型调用也进「推理实况」，用户不用只盯着日志干等。
	// 计量回调让这些 Go 侧调用一并计入「运行实况」的模型计量，
	// 顺带按调用频次维护「跨调用保留 KV 快照」的热点智能体名单。
	meter := func(agent string, prompt, completion, cached int64, promptGen, generation time.Duration, estimated bool) {
		console.RecordModelCall(agent, prompt, completion, cached, promptGen, generation, estimated)
		refreshHotAgents()
	}
	// 网络搜索、视觉理解、文献解析、通讯桥接、互助论坛、桌面操纵与哔哩观影
	// 的模型调用统一经 protocol/agentbase 进入实况与计量。
	streamObserver := func(role string) { console.StreamBegin(role) }
	// 本轮实测模型名进了「推理实况」的「当前模型」，不再用角色标签顶替。
	streamModel := func(role, model string) { console.StreamModel(role, model) }
	streamDelta := func(role, kind, text string) {
		streamKind := console.KindContent
		if kind == "think" {
			streamKind = console.KindThink
		}
		console.StreamDelta(role, streamKind, text)
	}
	streamEnd := func(role string) { console.StreamEnd(role) }
	// 工具调用由基座通过 Observer.Tool 上报，装配层桥接到控制台实况；
	// protocol/agentbase 不再直接依赖 engine/console。
	streamTool := func(role, name, args string) { console.StreamTool(role, name, args) }
	// 所有 Go 智能体统一经 protocol/agentbase 登记推理实况与模型计量。
	agentbase.SetObserver(agentbase.Observer{
		Begin: streamObserver,
		Model: streamModel,
		Delta: streamDelta,
		End:   streamEnd,
		Tool:  streamTool,
		ToolResult: func(role, name string, state agentbase.ToolResultState, summary string) {
			console.StreamToolResult(role, state.Label()+" "+name+"："+summary)
		},
		Meter: meter,
		// 引擎 KV 前缀缓存的运行统计：只做呈现（驻留体积、恢复命中率），
		// 判断「缓存到底有没有省下预填充」不看猜，看这里的计数。
		KV: func(agent string, stats agentbase.KVCacheStats) {
			console.RecordKVCache(agent, toConsoleKV(stats))
		},
	})
	// 桌面操纵：控制台只展示运行状态、随时中断，并展示 / 接收桌面操作密钥。
	// 控制台不再发起任务——桌面操作由琉璃在用户解锁后调用。
	// 同时把中断器注入对话者：对话者开始推理与应答前会自动终止桌面操纵，
	// 避免它继续抢占桌面键鼠、与本轮响应互相干扰。
	console.SetDesktopOperatorHooks(
		desktoporch.Stop,
		func() console.DesktopOperatorStatus {
			state := desktoporch.Snapshot()
			return console.DesktopOperatorStatus{
				Running:     state.Running,
				Stopping:    state.Stopping,
				Instruction: state.Instruction,
				StartedAt:   state.StartedAt,
				FinishedAt:  state.FinishedAt,
				Result:      state.Result,
				Error:       state.Error,
			}
		},
	)
	console.SetDesktopKeyHooks(
		func() console.DesktopKeyState {
			state := desktopaccess.Current()
			return console.DesktopKeyState{Key: state.Key, Unlocked: state.Unlocked}
		},
		desktopaccess.Unlock,
		desktopaccess.Lock,
	)
	persona.SetDesktopActorStopHook(desktoporch.Stop)
	// 琉璃的 desktop 工具同样走这条编排：agents 不 import chain，由装配层注入。
	// 未解锁时直接拒绝——密钥只能由用户在本机控制台输入，模型无法自行解锁。
	Crystal.DesktopRun = func(ctx context.Context, instruction string) (string, error) {
		if !desktopaccess.Unlocked() {
			return "", errors.New("桌面操作已锁定：请让用户在控制台「运行实况」屏输入桌面操作密钥解锁后再试")
		}
		return desktoporch.RunTracked(ctx, instruction)
	}
}

// buildToolCatalog 汇总全部 Go 智能体的工具目录（供控制台「工具列表」屏扫描展示）。
func buildToolCatalog() []agentinfo.Agent {
	out := persona.ToolCatalog()
	// 思维链内的扁平智能体按既有展示顺序紧随对话者。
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

// callDataDump 直接调用导出服务并解析回执。
func callDataDump(req server.DataDumpRequest) (console.DataDumpResult, error) {
	resp, err := server.DataDump(context.Background(), req)
	if err != nil {
		return console.DataDumpResult{}, err
	}
	if !resp.OK {
		reason := resp.Error
		if reason == "" {
			reason = "导出失败"
		}
		return console.DataDumpResult{}, errors.New(reason)
	}
	return console.DataDumpResult{Path: resp.Path, Bytes: resp.Bytes, Records: resp.Records}, nil
}
