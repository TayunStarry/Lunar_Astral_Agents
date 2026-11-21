package tool

import (
	"fmt"
	"strings"

	"YaraFlow/internal/config"
	"YaraFlow/internal/logger"
	"YaraFlow/internal/processor/types"
)

func (r *BuiltinToolRegistry) registerInjectReplyContext() {
	r.addTool("inject_reply_context", builtinToolEntry{
		Def: config.ToolDefData{
			Name: "inject_reply_context",
			Description: "将重要的参考信息注入到回复生成器中。当你通过搜索/记忆查询等工具获得了对回复有用的信息时，" +
				"调用此工具将精选信息传递给回复生成器。只传对生成回复真正有用的内容，不要传原始工具结果全文。" +
				"可以多次调用，每次调用会追加信息。" + fmt.Sprintf("同一内容只注入一次（重复注入会被丢弃），最多 %d 条。", types.MaxReplyContextEntries),
			Parameters: []config.ToolParamData{
				{
					Name:        "key_points",
					Type:        "string",
					Description: "回答用户时需要包含的关键信息点。简洁概括，不要长段落。用“这件事已经办成”的口吻写事实（如“已经安排好，6点会去叫他”），不要出现任务、工具、调用、系统这类内部说法。",
					Required:    false,
				},
				{
					Name:        "references",
					Type:        "string",
					Description: "相关的参考资料、链接、数据等。",
					Required:    false,
				},
			},
			Visibility: "visible",
			ToolType:   "core",
		},
		Handler: r.handleInjectReplyContext,
	})
}

func (r *BuiltinToolRegistry) handleInjectReplyContext(args map[string]any, ctx *BuiltinToolContext) (string, error) {
	entry := types.ReplyContextEntry{
		KeyPoints:  getStringArg(args, "key_points"),
		References: getStringArg(args, "references"),
	}

	if entry.KeyPoints == "" && entry.References == "" {
		return "", fmt.Errorf("inject_reply_context 至少需要提供 key_points 或 references 之一")
	}

	if ctx.ReplyContextBuffer == nil {
		ctx.ReplyContextBuffer = &types.ReplyContextBuffer{}
	}
	added, reason := ctx.ReplyContextBuffer.Append(entry)

	logger.Sugar.Infow("[内置工具] inject_reply_context",
		"key_points_len", len(entry.KeyPoints),
		"references_len", len(entry.References),
		"added", added,
		"reason", reason,
		"total_entries", len(ctx.ReplyContextBuffer.Entries),
	)

	if !added {
		return fmt.Sprintf("%s。本轮已注入过，再次注入会被忽略。", reason), nil
	}

	return fmt.Sprintf("已注入第%d条参考信息，包含%s。",
		len(ctx.ReplyContextBuffer.Entries),
		summarizeEntry(entry)), nil
}

func getStringArg(args map[string]any, key string) string {
	if v, ok := args[key]; ok {
		if s, ok := v.(string); ok {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

func summarizeEntry(entry types.ReplyContextEntry) string {
	var parts []string
	if entry.KeyPoints != "" {
		parts = append(parts, "要点")
	}
	if entry.References != "" {
		parts = append(parts, "参考")
	}
	if len(parts) == 0 {
		return "无内容"
	}
	return strings.Join(parts, "、")
}
