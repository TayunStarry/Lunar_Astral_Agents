package Storyboard

// memory.go 演绎的记忆库写入。
//
// 提交与完成各写一条「月华·演绎」记录：标题说明是哪段故事，正文只写故事内容与摘要，
// 任务 ID、产物路径这类执行细节不进记忆。正文不做截断。

import (
	"context"
	"strings"

	"LunarSubsystem/LunarHarness/engine/console/logger"
	"LunarSubsystem/LunarHarness/engine/memory"
)

// recordStoryboardSubmit 写入一次演绎提交。
func recordStoryboardSubmit(req SubmitRequest) {
	detail := "提交了一段故事用于演绎"
	if handle := strings.TrimSpace(req.Handle); handle != "" {
		detail += "，故事句柄：" + handle
	} else if text := strings.TrimSpace(req.Text); text != "" {
		detail += "，故事文本：" + text
	}
	record := memory.ContextRecord{
		Subject: "《待命名故事》",
		Detail:  detail,
	}
	if _, err := memory.StoreChatRecord(context.Background(), memory.ChatRecord{
		Speaker: memory.GroupStoryboard,
		Role:    memory.RoleAssistant,
		Content: record.String(),
	}); err != nil {
		logger.Warn("Storyboard", "写入演绎提交记忆失败: %v", err)
	}
}

// recordStoryboardDone 写入一次演绎完成。
func recordStoryboardDone(title, summary string) {
	record := memory.ContextRecord{
		Subject: "《" + strings.TrimSpace(title) + "》",
		Detail:  strings.TrimSpace(summary),
	}
	if _, err := memory.StoreChatRecord(context.Background(), memory.ChatRecord{
		Speaker: memory.GroupStoryboard,
		Role:    memory.RoleAssistant,
		Content: record.String(),
	}); err != nil {
		logger.Warn("Storyboard", "写入演绎完成记忆失败: %v", err)
	}
}
