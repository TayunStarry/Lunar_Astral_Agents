package memory

// ingest.go 聊天发言入库：用户与人格发言走同一个写入口。

import (
	"context"
	"strings"

	"LunarSubsystem/LunarHarness/engine/console/logger"
)

// StoreChatRecord 写入一条聊天发言。
//
// 输入先做前缀匹配：剥掉 `[群聊: 群名]` 与 `[用户: 昵称]: `，只落真实正文。
// 归属由 Speaker 直接决定，与正文前缀无关；Role 区分用户与人格。
// 没有发言者或角色缺失的发言属于无效数据：直接丢弃，不写库。
// 正文为空（例如纯图片/纯引用消息）属于正常情况：静默跳过，不报错也不告警。
func (d *Store) StoreChatRecord(ctx context.Context, input ChatRecord) (string, error) {
	speaker := strings.TrimSpace(input.Speaker)
	if !validPartitionName(speaker) {
		return "", nil
	}
	role := strings.TrimSpace(input.Role)
	if role != RoleUser && role != RoleAssistant {
		return "", nil
	}
	body := stripBody(input.Content)
	if body == "" {
		return "", nil
	}
	rec := Record{
		ID:        strings.TrimSpace(input.MessageID),
		Role:      role,
		Content:   body,
		Timestamp: nowUnix(),
	}
	if vector, err := d.embedText(ctx, body); err == nil {
		rec.Embedding = vector
	} else {
		// 嵌入服务不可用时仍保留正文：关键词通道还能命中，不能因此丢数据。
		logger.Warn("FileManager", "[记忆] 聊天记录向量生成失败（仅保留正文）: %v", err)
	}
	saved, err := d.appendChatRecord(speaker, rec)
	if err != nil {
		return "", err
	}
	return saved.ID, nil
}
