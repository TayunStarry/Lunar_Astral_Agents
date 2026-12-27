package Vision

// image.go 静态图片描述：原图地址交给引擎媒体层缩放与叠印，只返回描述文本
//
// 图片进入模型时只携带原始资源 URL 与句柄，解码/缩放/叠印都在原生媒体层完成；
// 描述持久化与来源声明由统一调用方（resourcehub.RenderHandle）负责。

import (
	"strings"

	"LunarSubsystem/LunarHarness/engine/resource"
	"LunarSubsystem/LunarHarness/protocol/agentbase"
)

// describeStaticImage 观看一张静态图片并返回描述
func describeStaticImage(res resource.Resource, abs, question string) (string, error) {
	uri := resourceVisionURI(res)
	_ = abs
	system := agentbase.PromptText("visionImageRole.md")
	task := imageTask(question)
	// 句柄写入任务前缀：同一张图换句柄时，请求文本与图片 token 都不会与上一轮完全一致，
	// 避免推理引擎把上一轮已生成完的上下文当成本轮前缀而直接返回空内容。
	if handle := strings.TrimSpace(res.Handle); handle != "" {
		task += "\n\n当前图片句柄 " + handle + "（仅用于核对右上角标签，不要写入描述正文）。"
	}
	messages := []agentbase.Message{
		{Role: "system", Content: system},
		{
			Role: "user",
			Content: []agentbase.ContentPart{
				{Type: "text", Text: task},
				{Type: "image_url", ImageURL: &agentbase.ImageURL{URL: uri, Handle: res.Handle}},
			},
		},
	}
	// 视觉理解是看图取事实，显式关闭思考；空正文的重试由 ChatWithRetryOptions 统一负责，
	// 这里不再叠加多轮换提示词的重发，避免同一张图被连续判失败。
	// 描述写回由统一调用方（resourcehub.RenderHandle）负责，本函数只产出文本。
	text, err := agentbase.ChatWithRetryOptions(roleLabel, messages, nil, res.Handle,
		agentbase.ChatOptions{Agent: agentID})
	if err != nil {
		return "", err
	}
	return text, nil
}

// imageTask 构建图片描述任务：前置与影像观看共用的判定标准，图片只降低篇幅。
func imageTask(question string) string {
	task := ""
	if question != "" {
		task = agentbase.RenderPrompt(agentbase.PromptText("visionImageQuestionTask.md"), "{question}", question)
	} else {
		task = agentbase.PromptText("visionImageTask.md")
	}
	return WithVisualRules(task)
}
