package Vision

// image.go 静态图片描述：通过视觉读取副本交给模型，结论写回资源目录
//
// 图片进入模型的唯一形态是视觉读取管线产物（约束尺寸 + 句柄叠印副本），
// 原图字节不出 Go 侧。

import (
	"strings"

	"LunarSubsystem/LunarHarness/engine/resource"
	"LunarSubsystem/LunarHarness/protocol/agentbase"
)

// describeStaticImage 观看一张静态图片并返回描述
func describeStaticImage(res resource.Resource, abs, question string) (string, error) {
	uri, err := resourceVisionURI(res, abs)
	if err != nil {
		return "", err
	}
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
				{Type: "image_url", ImageURL: &agentbase.ImageURL{URL: uri}},
			},
		},
	}
	text, err := agentbase.ChatWithRetryOptions(roleLabel, messages, nil, res.Handle,
		// 视觉理解是看图取事实，显式关闭思考。
		agentbase.ChatOptions{Extra: agentbase.NoThinkingExtra()})
	if err != nil && strings.Contains(err.Error(), "空内容") {
		// 少数无文字小图（表情包）在完整任务提示下会返回空正文。
		// 先用一句最简任务重试：只要求主体、动作与情绪，降低模型「无话可说」的概率。
		simple := []agentbase.Message{
			{Role: "system", Content: system},
			{
				Role: "user",
				Content: []agentbase.ContentPart{
					{Type: "text", Text: "用一句话描述这张图片的主体、动作与情绪，不要解释规则。"},
					{Type: "image_url", ImageURL: &agentbase.ImageURL{URL: uri}},
				},
			},
		}
		text, err = agentbase.ChatWithRetryOptions(roleLabel, simple, nil, res.Handle,
			agentbase.ChatOptions{Extra: agentbase.NoThinkingExtra()})
	}
	if err != nil && strings.Contains(err.Error(), "空内容") {
		// 再保留思考重试一次：宁可多一段推理，也不能让一张图被永久判成「没有描述」。
		text, err = agentbase.ChatWithRetryOptions(roleLabel, messages, nil, res.Handle, agentbase.ChatOptions{})
	}
	if err != nil {
		return "", err
	}
	if question == "" {
		storeResourceSummary(res, text)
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
