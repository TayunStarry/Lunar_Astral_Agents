package Vision

// image.go 静态图片描述：通过视觉读取副本交给模型，结论写回资源目录
//
// 图片进入模型的唯一形态是视觉读取管线产物（约束尺寸 + 句柄叠印副本），
// 原图字节不出 Go 侧。

import (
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
