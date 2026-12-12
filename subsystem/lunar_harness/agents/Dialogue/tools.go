package Dialogue

// tools.go 对话者的工具声明与执行器注册：schema + 说明 + 所属智能体 ID（dialogue）。
//
// 一个能力一个工具，全部按 protocol/agentdispatch 的四输入三输出契约声明；
// 执行器实现见 tool_*.go，跨链能力由装配层以函数变量注入，本包不导入任何链。
// qq_send 是条件可用工具：只有通讯桥接就绪时才通过 provider 出现在枚举里。

import (
	"context"
	"strings"

	"LunarSubsystem/LunarHarness/agents/DialogueBridging"
	"LunarSubsystem/LunarHarness/agents/Diary"
	"LunarSubsystem/LunarHarness/engine/resourcehub"
	"LunarSubsystem/LunarHarness/protocol/agentdispatch"
	"LunarSubsystem/LunarHarness/protocol/toolreg"
)

// 各工具分支的职能范围（details=true 专用）。
const (
	paintScope      = "绘画子智能体：按自然语言创作图像，支持文生图、图生图、立绘、合照与超分；handle 可传参考图句柄（如 @I.003）。"
	singScope       = "音乐子智能体：创作歌曲、纯音乐或音乐 MV；歌曲写歌词，纯音乐无人声，只有明确要 MV/分镜时才绘制画面并拼成可播放页面。"
	screenshotScope = "截图子智能体：截取屏幕、窗口或指定区域，并把截图展示给用户。"
	performScope    = "演绎子智能体：把故事拆成分镜并逐镜绘制，图片输出到多媒体标题目录，分镜文档写入 documents/lens/标题；故事正文可写进 instruction，也可把故事正文文件句柄放进 handle。"
	forumScope      = "互助论坛：按自然语言逛论坛、发帖、回帖或评论，结果同步回填；有具体帖子时把对应句柄放进 handle。"
	webScope        = "网页检索子智能体：联网搜索并用自然语言返回摘要与来源。"
	qqSendScope     = "通讯桥接子智能体：向指定 QQ 群或好友发送文本、图片或文件；handle 传待发送的图片 / 文件句柄。"
	pushScope       = "主动向前端推送一条消息：正文会带上你的名字与语音，用于提醒、通知或补充说明。"
	watchScope      = "观影：打开 B 站挑一条视频看一段，把片子、句柄、观看区间与观感带回来说给对方听；" +
		"看完之后可以用 fetch_resources 取回同一段观感，不必重看。"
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
			Parameters: agentdispatch.Schema(
				paintType+"=创作或修改图像",
				[]string{paintType},
				"用自然语言描述画面、风格与用途，例如：画一张赛博朋克自画像",
				"可传参考图句柄（如 @I.003）；纯文生图传空数组。",
			),
		},
		toolreg.Schema{
			Name:        ToolSing,
			Description: "音乐：创作歌曲、纯音乐或音乐 MV。",
			Parameters: agentdispatch.Schema(
				singType+"=创作歌曲、纯音乐或音乐 MV",
				[]string{singType},
				"讲清要哪一种：只要歌（纯演唱）、无人声的纯音乐，还是带分镜画面的 MV，并写明主题",
				"该工具不接收句柄，固定传空数组。",
			),
		},
		toolreg.Schema{
			Name:        ToolScreenshot,
			Description: "截图：截取屏幕、窗口或指定区域，并把截图展示给用户。",
			Parameters: agentdispatch.Schema(
				screenshotType+"=截取当前屏幕、某个窗口或指定区域",
				[]string{screenshotType},
				"说明要截哪里，例如：截取当前屏幕 / 截一下浏览器窗口",
				"该工具不接收句柄，固定传空数组。",
			),
		},
		toolreg.Schema{
			Name:        ToolPerform,
			Description: "演绎：把故事拆成分镜并逐镜绘制成幻灯片。",
			Parameters: agentdispatch.Schema(
				performType+"=把故事演绎成分镜画面，后台逐镜绘制",
				[]string{performType},
				"写清要演绎的故事；续写类需求请先确认是哪一篇",
				"可传故事正文文件句柄；没有目标时传空数组。",
			),
		},
		toolreg.Schema{
			Name:        ToolForum,
			Description: "互助论坛：逛论坛、发帖、回帖或评论。",
			Parameters: agentdispatch.Schema(
				forumType+"=在互助论坛里逛、发帖、回帖或评论",
				[]string{forumType},
				"用自然语言说明想在论坛里做什么，例如：发个帖子问问大家都怎么安排周末",
				"有具体帖子时传对应句柄；没有目标时传空数组。",
			),
		},
		toolreg.Schema{
			Name:        ToolWeb,
			Description: "联网检索：按自然语言检索网页并返回带来源的摘要。",
			Parameters: agentdispatch.Schema(
				webType+"=联网检索并整理摘要",
				[]string{webType},
				"用自然语言说明要查什么；需要具体页数时在指令里说明「前 N 个」",
				"该工具不接收句柄，固定传空数组。",
			),
		},
		toolreg.Schema{
			Name:        ToolWish,
			Description: "愿望管理：记录、改写或标记完成自己的愿望。",
			Parameters: agentdispatch.Schema(
				wishTypeWrite+"=记录 / 改写 / 删除愿望；"+wishTypeComplete+"=把愿望标记为完成",
				wishTypeOrder,
				"用自然语言描述愿望本身或它已达成",
				"该工具不接收句柄，固定传空数组。",
			),
		},
		toolreg.Schema{
			Name:        ToolDiary,
			Description: "双人格共享的日记：写今天的日记，或按关键词回忆以前的日记。",
			Parameters: agentdispatch.Schema(
				Diary.TypeWrite+"=把最近 24 小时的记忆写成今天的日记；"+
					Diary.TypeRead+"=按关键词或时间段回忆日记",
				Diary.Branches(),
				"write 说明今天想记什么；read 写要回忆的时间段或关键词",
				"write 可传相关文件 / 图片句柄；read 无目标时传空数组。",
			),
		},
		toolreg.Schema{
			Name:        ToolPushMessage,
			Description: "主动向前端推送一条消息（带名字与语音），用于提醒或通知。",
			Parameters: agentdispatch.Schema(
				pushTypeMessage+"=立即向前端推送一条正式消息",
				[]string{pushTypeMessage},
				"要推送的正文；写成你可以直接说出口的一句话",
				"该工具不接收句柄，固定传空数组。",
			),
		},
		toolreg.Schema{
			Name:        ToolWatch,
			Description: "观影：打开 B 站挑一条视频看其中一段，返回片名、链接、视频句柄、观看区间与观感。",
			Parameters: agentdispatch.Schema(
				watchType+"=挑一条视频看一段并说出观感",
				[]string{watchType},
				"想看什么题材、大概什么范围，例如：找一段关于深海纪录片的视频",
				"该工具不接收句柄，固定传空数组。",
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
	toolreg.RegisterExecutor(ToolPerform, func(_ context.Context, args map[string]any) (any, error) {
		return ExecutePerform(args), nil
	})
	toolreg.RegisterExecutor(ToolForum, func(_ context.Context, args map[string]any) (any, error) {
		return ExecuteForum(args), nil
	})
	toolreg.RegisterExecutor(ToolWeb, func(_ context.Context, args map[string]any) (any, error) {
		return ExecuteWeb(args), nil
	})
	toolreg.RegisterExecutor(ToolQQSend, func(_ context.Context, args map[string]any) (any, error) {
		return ExecuteQQSend(args), nil
	})
	toolreg.RegisterExecutor(ToolWish, func(_ context.Context, args map[string]any) (any, error) {
		return ExecuteWish(args), nil
	})
	toolreg.RegisterExecutor(ToolDiary, func(ctx context.Context, args map[string]any) (any, error) {
		return ExecuteDiary(ctx, args), nil
	})
	toolreg.RegisterExecutor(ToolPushMessage, func(_ context.Context, args map[string]any) (any, error) {
		return ExecutePushMessage(args), nil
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
		Parameters: agentdispatch.Schema(
			qqSendType+"=向指定 QQ 群或好友发送内容",
			[]string{qqSendType},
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

// executeSingleBranch 处理只有一个分支、只依赖 instruction + handle 的工具。
func executeSingleBranch(
	args map[string]any,
	branch, scope string,
	run func(instruction string, handles []string) agentdispatch.Result,
) ToolResult {
	call, errText := parseToolCall(args)
	if errText != "" {
		return toolJSON(agentdispatch.Failure(errText, nil))
	}
	if strings.ToLower(call.Type) != branch {
		return toolJSON(agentdispatch.Failure("type 只能取 "+branch, nil))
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
