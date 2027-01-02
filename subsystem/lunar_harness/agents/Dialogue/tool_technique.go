package Dialogue

// tool_technique.go 技法创作子智能体调度：绘制 / 音乐 / 截图。
//
// 每个技法能力都是独立工具，输入严格使用统一原语 {instruction, handle, details}，
// 输出统一为 {result, handle, error}；本文件只保留调度与宿主能力注入。

import (
	"context"
	"fmt"
	"strings"
	"time"

	"LunarSubsystem/LunarHarness/agents/Musician"
	"LunarSubsystem/LunarHarness/agents/Painter"
	"LunarSubsystem/LunarHarness/agents/Screenshoter"
	"LunarSubsystem/LunarHarness/engine/agentstatus"
	"LunarSubsystem/LunarHarness/engine/petstate"
	"LunarSubsystem/LunarHarness/engine/resourcehub"
	"LunarSubsystem/LunarHarness/protocol/agentdispatch"
)

// dispatchPainter 把绘画需求交给绘制者子智能体。
func dispatchPainter(instruction string, handles []string) agentdispatch.Result {
	if instruction == "" {
		return agentdispatch.Failure("绘画任务调度失败：创作描述不能为空", nil)
	}
	var reference *Painter.Reference
	usedHandles := make([]string, 0, 2)
	for _, raw := range handles {
		tag := strings.TrimSpace(raw)
		// 空句柄与占位符在纯文生图里很常见，跳过即可，不该让整次创作失败。
		if tag == "" || strings.EqualFold(tag, "null") || strings.EqualFold(tag, "none") {
			continue
		}
		if ResolveImageRef == nil {
			return agentdispatch.Failure("绘画任务调度失败：图片句柄解析未接入", nil)
		}
		handle, source, desc, ok := ResolveImageRef(tag)
		if !ok {
			return agentdispatch.Failure("绘画任务调度失败：图片句柄 "+tag+" 不存在，请用 fetch_resources（type=[\"list\"], query=[\"I\"]）查看可引用的图片句柄后重试", nil)
		}
		if source == "" {
			note := ""
			if desc != "" {
				note = "：" + desc
			}
			return agentdispatch.Failure("绘画任务调度失败："+handle+" 的图片本体已从内容仓库回收（仅存描述"+note+"），请让用户重新发送该图片", nil)
		}
		reference = &Painter.Reference{Handle: handle, Source: source, Desc: desc}
		usedHandles = append(usedHandles, handle)
		break
	}
	result, err := Painter.Perform(context.Background(), instruction, reference, painterEnv{}, Painter.Options{})
	// 绘制结束（无论成败），人格回到推理。
	agentstatus.Push(agentstatus.Thinking)
	usedHandles = append(usedHandles, result.Handles...)
	summary := strings.TrimSpace(result.Summary)
	if err != nil {
		return agentdispatch.PartialFailure("绘画任务失败："+err.Error(), summary, usedHandles)
	}
	if summary == "" {
		summary = "绘画已完成"
	}
	return agentdispatch.Success(summary, usedHandles)
}

// painterEnv 把绘制者需要的宿主能力接到注入面。
// 绘制者只声明能力，具体传输细节留在装配层。
type painterEnv struct{}

func (painterEnv) PushImages(images []string) []string {
	if PushImages == nil {
		return nil
	}
	return PushImages(images)
}

func (painterEnv) VisionCopy(relPath, tag string) (int, int, error) {
	if VisionCopy == nil {
		return 0, 0, fmt.Errorf("视觉副本未接入")
	}
	return VisionCopy(relPath, tag)
}

func (painterEnv) VisionReference(handle, blobPath string) string {
	if VisionReference == nil {
		return ""
	}
	return VisionReference(handle, blobPath)
}

func (painterEnv) ReadImageBytes(source string) ([]byte, error) {
	if ReadImageBytes == nil {
		return nil, fmt.Errorf("图片读取未接入")
	}
	return ReadImageBytes(source)
}

// dispatchMusician 把音乐创作交给音乐子智能体，mode 为 song 或 mv。
func dispatchMusician(instruction, mode string) agentdispatch.Result {
	if instruction == "" {
		return agentdispatch.Failure("音乐任务调度失败：创作描述不能为空", nil)
	}
	// 创作期间人物显示「演奏中」；结束后回到推理态。
	agentstatus.Push(agentstatus.Music)
	result, err := Musician.Perform(context.Background(), instruction, mode)
	agentstatus.Push(agentstatus.Thinking)
	if err != nil {
		return agentdispatch.Failure("音乐任务没能完成："+err.Error(), nil)
	}
	// 月华完成一次音乐创作（演唱 / 音乐 MV）：按统一经济规则发放星月币。
	petstate.AwardCreation(time.Now(), petstate.CreationKindMusic)
	// 两个前端共用同一份音乐消息：可播放音频地址 + 标题 + 描述 + 时长；
	// 音乐 MV 再附带页面打开参数，前端可直接在 WebView / 内嵌视图中渲染 MV。
	// 歌词带演唱时间轴一起下发：播放器据此做同步高亮，不需要前端自己猜位置。
	if PushMusic != nil {
		PushMusic(result.Title, result.Description, result.Duration, result.AudioURL,
			result.MVURL, result.MVHandle, result.MVPath, result.LyricTimeline)
	}
	// MV 页面句柄作为文件回传，对话者可以像普通文件一样展示与打开。
	return agentdispatch.Success(result.Summary, result.Handles)
}

// dispatchScreenshoter 把截图需求交给独立截图智能体，只消费其汇报与主帧。
func dispatchScreenshoter(requirement string) (agentdispatch.Result, string) {
	if requirement == "" {
		return agentdispatch.Failure("截图任务调度失败：截图要求不能为空", nil), ""
	}
	result, err := Screenshoter.Perform(context.Background(), requirement, screenshotEnv{})
	if err != nil {
		return agentdispatch.Failure("截图任务调度失败："+err.Error(), nil), ""
	}
	return agentdispatch.Success(result.Summary, nil), result.Image
}

// screenshotEnv 把截图者需要的宿主能力接到注入面。
type screenshotEnv struct{}

func (screenshotEnv) PushImages(images []string) []string {
	if PushImages == nil {
		return nil
	}
	return PushImages(images)
}

func (screenshotEnv) SaveImage(name string, data []byte) (string, error) {
	if SaveImage == nil {
		return "", fmt.Errorf("图片落盘未接入")
	}
	return SaveImage(name, data)
}

// ExecutePaint 执行一次绘画工具调用。
func ExecutePaint(args map[string]any) ToolResult {
	return executeSingle(args, paintScope, dispatchPainter)
}

// ExecuteSing 执行一次音乐工具调用：type 选择演唱（song）或音乐MV（mv）。
func ExecuteSing(args map[string]any) ToolResult {
	call, errText := parseToolCall(args)
	if errText != "" {
		return toolJSON(agentdispatch.Failure(errText, nil))
	}
	mode := strings.ToLower(call.Type)
	if mode != singSongType && mode != singMVType {
		return toolJSON(agentdispatch.Failure("type 只能取 "+singSongType+" 或 "+singMVType, nil))
	}
	if call.Details {
		return toolJSON(agentdispatch.Success(singScope, nil))
	}
	if call.Instruction == "" {
		return toolJSON(agentdispatch.Failure("instruction 不能为空，请用自然语言说明音乐主题与要求", call.Handle))
	}
	return toolJSON(dispatchMusician(call.Instruction, mode))
}

// ExecuteScreenshot 执行一次截图工具调用，把主帧随结果一并返回。
func ExecuteScreenshot(args map[string]any) ToolResult {
	call, errText := parseToolCall(args)
	if errText != "" {
		return toolJSON(agentdispatch.Failure(errText, nil))
	}
	if call.Details {
		return toolJSON(agentdispatch.Success(screenshotScope, nil))
	}
	if call.Instruction == "" {
		return toolJSON(agentdispatch.Failure("instruction 不能为空，请说明要截哪里", nil))
	}
	result, image := dispatchScreenshoter(call.Instruction)
	outcome := toolJSON(result)
	outcome.Image = image
	return outcome
}

// ExecuteFetchResources 统一资源入口：memory / handle / path / list。
// 句柄解析、路径登记与内容渲染全部由 engine/resourcehub 完成。
func ExecuteFetchResources(args map[string]any) ToolResult {
	return ToolResult{Text: resourcehub.RunArgs(context.Background(), args).Text}
}
