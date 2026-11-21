package thinking

// memory_write.go 记忆写入路径。
//
// 聊天记录只写文本与资源句柄（StoreUserChatRecord），图片本体与地址都不入库：
// 记忆库的图片分区只承载表情包，由内容管理界面维护，聊天里的图片不进入。
// 写入失败只记日志并跳过，绝不让一条记忆写失败卡住整轮对话。

import (
	"context"
	"strings"

	"LunarSubsystem/LunarHarness/engine/console/logger"
	"LunarSubsystem/LunarHarness/engine/memory"
)

// persistMemory 落一条消息正文，返回是否写入成功。
func persistMemory(content string) bool {
	if strings.TrimSpace(content) == "" {
		return false
	}
	userName := strings.TrimSpace(memory.SplitConversationPrefix(content).UserName)
	id, err := memory.StoreUserChatRecord(context.Background(), userName, content)
	if err != nil {
		logger.Warn(lunarCoreModule, "[记忆] 会话写入失败（已跳过本条正文）: %v", err)
		return false
	}
	// 正文为空（纯图片 / 纯引用等）时记忆库静默跳过，不计入写入数
	return id != ""
}
