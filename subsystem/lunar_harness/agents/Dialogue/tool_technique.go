package Dialogue

// tool_technique.go 技法创作分支：绘制 / 音乐 / 截图。
//
// 这些分支已并入创作聚合工具 creative_work，本文件只保留子智能体调用与宿主能力注入。
// 输入仍严格使用统一原语 {type, instruction, handle, details}，输出统一为 {result, handle, error}。

import (
	"context"
	"fmt"
	"strings"

	"LunarSubsystem/LunarHarness/agents/Musician"
	"LunarSubsystem/LunarHarness/agents/Painter"
	"LunarSubsystem/LunarHarness/agents/Screenshoter"
	"LunarSubsystem/LunarHarness/engine/agentstatus"
	"LunarSubsystem/LunarHarness/engine/resourcehub"
	"LunarSubsystem/LunarHarness/protocol/agentdispatch"
	"LunarSubsystem/LunarHarness/protocol/agentinfo"
)

const (
	// TechniquePainter 绘图子工具
	TechniquePainter = "painter"
	// TechniqueMusician 音乐子工具
	TechniqueMusician = "musician"
	// TechniqueScreenshoter 截图子工具
	TechniqueScreenshoter = "screenshoter"
)

// dispatchPainter 把绘画需求交给绘制者子智能体。
func dispatchPainter(instruction string, handles []string) agentdispatch.Result {
	if instruction == "" {
		return agentdispatch.Failure("绘画任务调度失败：创作描述不能为空", nil)
	}
	var reference *Painter.Reference
	usedHandles := make([]string, 0, 2)
	if len(handles) > 0 {
		tag := strings.TrimSpace(handles[0])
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

// dispatchMusician 把音乐 MV 需求交给音乐 MV 导演子智能体。
func dispatchMusician(instruction string) agentdispatch.Result {
	if instruction == "" {
		return agentdispatch.Failure("音乐 MV 调度失败：创作描述不能为空", nil)
	}
	// 创作期间人物显示「演奏中」；结束后回到推理态。
	agentstatus.Push(agentstatus.Music)
	result, err := Musician.Perform(context.Background(), instruction)
	agentstatus.Push(agentstatus.Thinking)
	if err != nil {
		return agentdispatch.Failure("音乐 MV 没能完成："+err.Error(), nil)
	}
	// 两个前端共用同一份音乐消息：可播放音频地址 + 标题 + 描述 + 时长。
	if PushMusic != nil {
		PushMusic(result.Title, result.Description, result.Duration, result.AudioURL)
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

// techniqueScope 返回技法创作各分支的职能范围描述。
func techniqueScope(kind string) (string, bool) {
	switch kind {
	case TechniquePainter:
		return agentinfo.NamePainter + "子智能体：按自然语言创作图像，支持文生图、图生图、立绘、合照与超分；handle 可传参考图句柄（如 @I.003）。", true
	case TechniqueMusician:
		return agentinfo.NameMusician + "子智能体：创作歌曲、纯音乐或音乐 MV；歌曲写歌词，纯音乐无人声，只有明确要 MV/分镜时才绘制画面并拼成可播放页面。", true
	case TechniqueScreenshoter:
		return agentinfo.NameScreenshoter + "子智能体：截取屏幕、窗口或指定区域，并把截图展示给用户。", true
	}
	return "", false
}

// ExecuteFetchResources 统一资源入口：memory / handle / path / list。
// 句柄解析、路径登记与内容渲染全部由 engine/resourcehub 完成。
func ExecuteFetchResources(args map[string]any) ToolResult {
	return ToolResult{Text: resourcehub.RunArgs(context.Background(), args).Text}
}
