package Dialogue

// tools.go 对话者的工具声明与执行器注册：schema + 说明 + 所属智能体 ID（dialogue）。
//
// 一个能力一个工具，全部按 protocol/agentdispatch 的统一输入三输出契约声明；
// 有分支的聚合工具带 type，单分支工具不暴露 type。
// 执行器实现见 tool_*.go，跨链能力由装配层以函数变量注入，本包不导入任何链。
// qq_send 是条件可用工具：只有通讯桥接就绪时才通过 provider 出现在枚举里。

import (
	"context"

	"LunarSubsystem/LunarHarness/agents/DialogueBridging"
	"LunarSubsystem/LunarHarness/engine/resourcehub"
	"LunarSubsystem/LunarHarness/protocol/agentdispatch"
	"LunarSubsystem/LunarHarness/protocol/toolreg"
)

// 各工具分支的职能范围（details=true 专用）。
const (
	paintScope      = "绘画子智能体：按自然语言创作图像，支持文生图、图生图、立绘、合照与超分；handle 可传参考图句柄（如 @I.003）。"
	singScope       = "音乐子智能体：演唱（song）只产出歌曲与歌词；音乐MV（mv）会写歌词、设计分镜画面并拼成可播放 MV 页面。"
	screenshotScope = "截图子智能体：截取屏幕、窗口或指定区域，并把截图展示给用户。"
	webScope        = "网页检索子智能体：联网搜索并用自然语言返回摘要与来源。"
	qqSendScope     = "通讯桥接子智能体：向指定 QQ 群或好友发送文本、图片或文件；handle 传待发送的图片 / 文件句柄。"
	watchScope      = "观影：可传已有视频页句柄（如 @V.003）直接取该视频的观看描述；" +
		"不传句柄时在哔哩哔哩搜索相关视频，随机挑一条看其中随机一分钟，返回视频句柄与切片描述；" +
		"搜索观看时会自动打开页面播放，月华看完后的第一句发言会作为视频评论发出并 @1~3 个特别关注（未登录跳过）。"
)

func init() {
	toolreg.Register(AgentID,
		toolreg.Schema{
			Name:        ToolFetchResources,
			Description: resourcehub.ToolDescription(),
			Parameters:  resourcehub.ToolSchema(),
		},
		toolreg.Schema{
			Name:        ToolPaint,
			Description: "绘画：按自然语言创作图像，支持文生图、图生图、立绘、合照与超分。",
			Parameters: agentdispatch.SingleSchema(
				"用自然语言描述画面、风格与用途，例如：画一张赛博朋克自画像",
				"可传参考图句柄（如 @I.003）；纯文生图传空数组。",
			),
		},
		toolreg.Schema{
			Name:        ToolSing,
			Description: "音乐：演唱歌曲（song）或制作音乐 MV（mv）。",
			Parameters: agentdispatch.Schema(
				"song=演唱（只产出可播放歌曲与歌词）；mv=音乐MV（歌曲 + 分镜画面 + 可播放 MV 页面）",
				[]string{singSongType, singMVType},
				"写清主题、情绪、用途等创作要求",
				"该工具不接收句柄，固定传空数组。",
			),
		},
		toolreg.Schema{
			Name:        ToolScreenshot,
			Description: "截图：截取屏幕、窗口或指定区域，并把截图展示给用户。",
			Parameters: agentdispatch.SingleSchema(
				"说明要截哪里，例如：截取当前屏幕 / 截一下浏览器窗口",
				"该工具不接收句柄，固定传空数组。",
			),
		},
		toolreg.Schema{
			Name:        ToolWeb,
			Description: "联网检索：按自然语言检索网页并返回带来源的摘要。",
			Parameters: agentdispatch.SingleSchema(
				"用自然语言说明要查什么；需要具体页数时在指令里说明「前 N 个」",
				"该工具不接收句柄，固定传空数组。",
			),
		},
		toolreg.Schema{
			Name:        ToolWatch,
			Description: "观影：传已有视频句柄（如 @V.003）直接返回该视频的切片描述；不传句柄时在哔哩哔哩搜索并随机看一条视频的随机一分钟，返回片名、链接、句柄、观看区间与描述。搜索观看时自动打开页面播放，第一句发言会发成评论。",
			Parameters: agentdispatch.SingleSchema(
				"传句柄时可留空；搜索观看时写想看的题材或检索条件，例如：找一段关于深海纪录片的视频",
				"可传已有视频页句柄（如 @V.003）：已有描述会直接返回，不会重新搜索；搜索观看时传空数组。",
			),
		},
	)
	toolreg.RegisterProvider(AgentID, qqSendSchemas)
	registerExecutors()
}

// registerExecutors 把工具执行器注册进全局注册表（同名后写覆盖先写）。
func registerExecutors() {
	toolreg.RegisterExecutor(ToolFetchResources, func(_ context.Context, args map[string]any) (any, error) {
		return ExecuteFetchResources(args), nil
	})
	toolreg.RegisterExecutor(ToolPaint, func(_ context.Context, args map[string]any) (any, error) {
		return ExecutePaint(args), nil
	})
	toolreg.RegisterExecutor(ToolSing, func(_ context.Context, args map[string]any) (any, error) {
		return ExecuteSing(args), nil
	})
	toolreg.RegisterExecutor(ToolScreenshot, func(_ context.Context, args map[string]any) (any, error) {
		return ExecuteScreenshot(args), nil
	})
	toolreg.RegisterExecutor(ToolWeb, func(_ context.Context, args map[string]any) (any, error) {
		return ExecuteWeb(args), nil
	})
	toolreg.RegisterExecutor(ToolQQSend, func(_ context.Context, args map[string]any) (any, error) {
		return ExecuteQQSend(args), nil
	})
	toolreg.RegisterExecutor(ToolWatch, func(ctx context.Context, args map[string]any) (any, error) {
		return ExecuteWatch(ctx, args), nil
	})
}

// qqSendSchemas 通讯桥接工具声明：仅在桥接就绪时加入模型工具清单。
func qqSendSchemas() []toolreg.Schema {
	if !DialogueBridging.Ready() {
		return nil
	}
	return []toolreg.Schema{{
		Name:        ToolQQSend,
		Description: "通讯桥接：向指定 QQ 群 / 好友发送文本、图片或文件。",
		Parameters: agentdispatch.SingleSchema(
			"写清目标（群名 / 群号、好友昵称 / QQ 号）与要发送的内容",
			"待发送的图片 / 文件用句柄传入（如 @I.007、@D.012）；纯文本传空数组。",
		),
	}}
}

// parseToolCall 校验统一输入；失败时返回可直接回填的错误文本。
func parseToolCall(args map[string]any) (agentdispatch.Call, string) {
	call, err := agentdispatch.Parse(args)
	if err != nil {
		return agentdispatch.Call{}, err.Error()
	}
	return call, ""
}

// executeSingle 处理非分支工具：只依赖 instruction + handle。
func executeSingle(
	args map[string]any,
	scope string,
	run func(instruction string, handles []string) agentdispatch.Result,
) ToolResult {
	call, errText := parseToolCall(args)
	if errText != "" {
		return toolJSON(agentdispatch.Failure(errText, nil))
	}
	if call.Details {
		return toolJSON(agentdispatch.Success(scope, nil))
	}
	if call.Instruction == "" {
		return toolJSON(agentdispatch.Failure("instruction 不能为空，请用自然语言说明要做什么", call.Handle))
	}
	result := run(call.Instruction, call.Handle)
	return toolJSON(result)
}
