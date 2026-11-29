package Crystal

// tools.go 琉璃的工具声明与执行器注册：schema + 说明 + 所属智能体 ID（crystal）。
//
// 面向人格的能力统一按 protocol/agentdispatch 的四输入三输出契约声明：
// type 选择分支、instruction 写自然语言任务、handle 传目标句柄、details 只查职能说明；
// 输出固定为 result / handle / error。执行器实现见 tool_*.go，跨链能力
// （桌面操作）由装配层以函数变量注入，本包不导入任何链。
// config_manage / fetch_resources 是直接能力工具，用于精确读写配置与句柄，
// 沿用各自既有的参数结构。

import (
	"context"

	"LunarSubsystem/LunarHarness/agents/Diary"
	"LunarSubsystem/LunarHarness/engine/resourcehub"
	"LunarSubsystem/LunarHarness/protocol/agentdispatch"
	"LunarSubsystem/LunarHarness/protocol/toolreg"
)

// 各分支的职能范围（details=true 专用）。
const (
	// fileEditScope 文件编辑的职能范围
	fileEditScope = "文件编辑：读写文档、整理目录、处理压缩包、运行脚本与回滚内容变更。" +
		"写故事或续写故事请改用 story 分支。"
	// storyScope 故事创作的职能范围
	storyScope = "故事创作子智能体：以文件夹为单位管理故事，包含大纲与若干章节。" +
		"新建故事会先起标题、建目录、写大纲；延续故事会先读大纲，再按章节纲要续写下一章。" +
		"续写时在 instruction 里写明「续写《故事名》」或「继续写下一章」。"
	// desktopScope 桌面操作的职能范围
	desktopScope = "桌面操作：启动目标软件，按界面逐步感知、决策并执行，直到完成指令描述的操作；" +
		"连续无变化或达到轮次上限会暂停并说明原因。桌面操作需要用户先在控制台「运行实况」屏" +
		"输入桌面操作密钥解锁，未解锁时会被拒绝执行。"
)

func init() {
	toolreg.Register(AgentID,
		toolreg.Schema{
			Name:        ToolConfigManage,
			Description: "调控本地配置文件：查看、读取或按点分路径修改；写回前校验并保留可回退副本。",
			Parameters:  configManageSchema(),
		},
		toolreg.Schema{
			Name:        ToolFetchResources,
			Description: resourcehub.ToolDescription(),
			Parameters:  resourcehub.ToolSchema(),
		},
		toolreg.Schema{
			Name:        ToolFileEdit,
			Description: "文件编辑：读写、整理、压缩包、脚本运行与内容回滚；写故事请用 story。",
			Parameters: agentdispatch.Schema(
				fileEditTypeEdit+"=文件编辑（读写文档、整理目录、处理压缩包、运行脚本、回滚内容变更）",
				[]string{fileEditTypeEdit},
				"用自然语言说明要对文件做什么，例如：把 documents/说明.md 里的错别字改掉",
				"任务涉及的文件句柄（如 @D.012）；没有目标时传空数组。",
			),
		},
		toolreg.Schema{
			Name:        ToolStory,
			Description: "故事创作：新建一个故事，或按已有大纲续写下一章（即「文件创作」）。",
			Parameters: agentdispatch.Schema(
				storyTypeStory+"=故事创作（新建故事或续写下一章）",
				[]string{storyTypeStory},
				"用自然语言说明要写什么：新故事的题材设定，或「续写《故事名》」「继续写下一章」",
				"故事正文或参考资料的文件句柄；没有目标时传空数组。",
			),
		},
		toolreg.Schema{
			Name: ToolDesktop,
			Description: "操作本机桌面：启动软件并按界面步骤完成指令描述的操作。" +
				"需要用户先在控制台「运行实况」屏输入桌面操作密钥解锁，未解锁会被拒绝。",
			Parameters: agentdispatch.Schema(
				desktopTypeOperate+"=启动目标软件并完成界面操作",
				[]string{desktopTypeOperate},
				"用自然语言说明要在桌面上完成什么，例如：打开记事本写下今天要做的事",
				"该工具不接收句柄，固定传空数组。",
			),
		},
		toolreg.Schema{
			Name:        ToolDiary,
			Description: "双人格共享的日记：写一篇今天的日记，或按关键词回忆以前的日记。",
			Parameters: agentdispatch.Schema(
				Diary.TypeWrite+"=把最近 24 小时的记忆写成今天的日记；"+
					Diary.TypeRead+"=按关键词或时间段回忆日记",
				Diary.Branches(),
				"write 说明今天想记什么；read 写要回忆的时间段或关键词",
				"write 可传相关文件 / 图片句柄；read 无目标时传空数组。",
			),
		},
	)
	toolreg.RegisterProvider(AgentID, programSchemas)
	registerExecutors()
}

// registerExecutors 把工具执行器注册进全局注册表（同名后写覆盖先写）。
func registerExecutors() {
	toolreg.RegisterExecutor(ToolConfigManage, func(_ context.Context, args map[string]any) (any, error) {
		return executeConfigManage(args).JSON(), nil
	})
	toolreg.RegisterExecutor(ToolUseTheProgram, func(_ context.Context, args map[string]any) (any, error) {
		return executeUseTheProgram(args).JSON(), nil
	})
	toolreg.RegisterExecutor(ToolFileEdit, func(ctx context.Context, args map[string]any) (any, error) {
		return parseAndExecute(ctx, args, executeFileEdit).JSON(), nil
	})
	toolreg.RegisterExecutor(ToolStory, func(ctx context.Context, args map[string]any) (any, error) {
		return parseAndExecute(ctx, args, executeStory).JSON(), nil
	})
	toolreg.RegisterExecutor(ToolDesktop, func(ctx context.Context, args map[string]any) (any, error) {
		return parseAndExecute(ctx, args, executeDesktop).JSON(), nil
	})
	toolreg.RegisterExecutor(ToolDiary, func(ctx context.Context, args map[string]any) (any, error) {
		return parseAndExecute(ctx, args, func(ctx context.Context, call agentdispatch.Call) agentdispatch.Result {
			return Diary.Execute(ctx, SpeakerName, call)
		}).JSON(), nil
	})
}

// parseAndExecute 校验统一输入后交给具体执行器；未知字段与类型错误在此统一收口。
func parseAndExecute(ctx context.Context, args map[string]any, run func(context.Context, agentdispatch.Call) agentdispatch.Result) agentdispatch.Result {
	call, err := agentdispatch.Parse(args)
	if err != nil {
		return agentdispatch.Failure(err.Error(), nil)
	}
	return run(ctx, call)
}
