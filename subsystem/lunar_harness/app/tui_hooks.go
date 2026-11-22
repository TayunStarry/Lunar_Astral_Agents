package app

import (
	"context"
	"errors"
	"time"

	"LunarSubsystem/LunarHarness/agents/Crystal"
	"LunarSubsystem/LunarHarness/agents/DialogueBridging"
	"LunarSubsystem/LunarHarness/agents/DocumentReader"
	"LunarSubsystem/LunarHarness/agents/LifeChooser"
	"LunarSubsystem/LunarHarness/agents/LifeSpeaker"
	"LunarSubsystem/LunarHarness/agents/MemoryConsolidator"
	"LunarSubsystem/LunarHarness/agents/Musician"
	"LunarSubsystem/LunarHarness/agents/MutualForum"
	"LunarSubsystem/LunarHarness/agents/Painter"
	"LunarSubsystem/LunarHarness/agents/Screenshoter"
	"LunarSubsystem/LunarHarness/agents/SearchPlanner"
	"LunarSubsystem/LunarHarness/agents/SearchSummarizer"
	"LunarSubsystem/LunarHarness/agents/StoryboardPlanner"
	"LunarSubsystem/LunarHarness/agents/StoryboardResearch"
	"LunarSubsystem/LunarHarness/agents/Vision"
	"LunarSubsystem/LunarHarness/agents/WishManager"
	desktopexecute "LunarSubsystem/LunarHarness/agents/desktop/execute"
	desktopperceive "LunarSubsystem/LunarHarness/agents/desktop/perceive"
	desktopplan "LunarSubsystem/LunarHarness/agents/desktop/plan"
	filecatalog "LunarSubsystem/LunarHarness/agents/file/catalog"
	viewercatalog "LunarSubsystem/LunarHarness/agents/viewer/catalog"
	"LunarSubsystem/LunarHarness/chain/desktop"
	"LunarSubsystem/LunarHarness/chain/search"
	"LunarSubsystem/LunarHarness/chain/thinking"
	"LunarSubsystem/LunarHarness/chain/viewer"
	"LunarSubsystem/LunarHarness/engine/browser"
	"LunarSubsystem/LunarHarness/engine/console"
	"LunarSubsystem/LunarHarness/engine/console/archive"
	module "LunarSubsystem/LunarHarness/engine/multimodal"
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
//   - 资源库与琉璃应用界面不再由后端启动，控制台只管理「前端群聊」这一个窗口；
//   - 绘图引擎（sd.cpp）日志钩子接入「绘图引擎日志」屏（按行切分后统一排版）。
func WireTUIFrontendHooks() {
	module.SetEngineLogHook(console.PushEngineLog)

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

// WireTUIMaintenanceHook 把「打包期间暂停思维链」注入打包归档：
//
// 7z 压缩会长时间占用 CPU 与磁盘，若 Tick 同时推进思维链，会突然拉起
// primary_reasoning / light_reasoning / text_embedding。这里在压缩前后暂停 Tick 并卸载模型，
// 压缩完成后再恢复调度。这是归档与主程序运行状态的必要联动，更新器不参与。
func WireTUIMaintenanceHook() {
	archive.SetMaintenanceHook(func(fn func() error) error {
		resume := thinking.BeginMaintenance()
		defer resume()
		return fn()
	})
}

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
//   - 桌面操纵：唯一人工入口在「运行状态」屏（输入要求启动 / 随时中断）。
//
// 思维链状态重建（自动/手动）已整体移除：实测无法真正恢复正常运行，
// 控制台不再提供该入口。
func WireTUIEngineHooks() {
	// 「工具列表」屏：宿主汇总全部 Go 智能体的工具目录（控制台只负责展示）。
	console.SetToolCatalogHook(buildToolCatalog)

	// 「推理实况」屏 c 键：取消进行中的模型请求，由基座原地重新执行。
	console.SetModelInterruptHook(agentbase.InterruptAll)

	// 哔哩观影的模型调用也进「推理实况」，用户不用只盯着日志干等。
	// 计量回调让这些 Go 侧调用一并计入「运行状态」的模型计量。
	meter := func(prompt, completion, cached int64, generation time.Duration, estimated bool) {
		console.RecordModelCall(prompt, completion, cached, generation, estimated)
	}
	// 网络搜索、视觉理解、文献解析、通讯桥接、互助论坛、桌面操纵与哔哩观影
	// 的模型调用统一经 protocol/agentbase 进入实况与计量。
	streamObserver := func(role string) { console.StreamBegin(role) }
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
		Delta: streamDelta,
		End:   streamEnd,
		Tool:  streamTool,
		ToolResult: func(role, name string, state agentbase.ToolResultState, summary string) {
			console.StreamToolResult(role, state.Label()+" "+name+"："+summary)
		},
		Meter: meter,
	})
	// 桌面操纵智能体：唯一入口在控制台「运行状态」屏（人工输入要求启动、随时中断）。
	// 同时把中断器注入对话者：对话者开始推理与应答前会自动终止桌面操纵，
	// 避免它继续抢占桌面键鼠、与本轮响应互相干扰。
	console.SetDesktopOperatorHooks(
		desktopchain.Start,
		desktopchain.Stop,
		func() console.DesktopOperatorStatus {
			state := desktopchain.Snapshot()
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
	thinking.SetDesktopActorStopHook(desktopchain.Stop)
}

// buildToolCatalog 汇总全部 Go 智能体的工具目录（供控制台「工具列表」屏扫描展示）。
func buildToolCatalog() []agentinfo.Agent {
	out := thinking.ToolCatalog()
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
	out = append(out, search.ToolCatalog()...)
	out = append(out, SearchPlanner.ToolCatalog()...)
	out = append(out, SearchSummarizer.ToolCatalog()...)
	out = append(out, viewercatalog.ToolCatalogs()...)
	out = append(out, viewer.ToolCatalog()...)
	out = append(out, desktopperceive.ToolCatalog()...)
	out = append(out, desktopplan.ToolCatalog()...)
	out = append(out, desktopexecute.ToolCatalog()...)
	out = append(out, MutualForum.ToolCatalog()...)
	out = append(out, MemoryConsolidator.ToolCatalog()...)
	out = append(out, LifeChooser.ToolCatalog()...)
	out = append(out, LifeSpeaker.ToolCatalog()...)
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
