package memory

// ingest.go 用户聊天记录入库。

import (
	"context"
	"strings"

	"LunarSubsystem/LunarHarness/engine/console/logger"
)

// StoreUserChatRecord 写入一条用户聊天记录。
//
// 输入先做前缀匹配：剥掉 `[群聊: 群名]` 与 `[用户: 昵称]: `，只落真实正文；
// 分区目录名直接使用 userName 原文，不做任何编码、转义或哈希改写。
// userName 为空时归入 UNCLASSIFIED_BACKBONE。
// 正文为空（例如纯图片/纯引用消息）属于正常情况：静默跳过，不报错也不告警。
func (d *Store) StoreUserChatRecord(ctx context.Context, userName, chatRecord string) (string, error) {
	body := stripBody(chatRecord)
	if body == "" {
		return "", nil
	}
	partition := strings.TrimSpace(userName)
	if !validPartitionName(partition) {
		partition = UnclassifiedPartition
	}
	rec := Record{
		Content:   body,
		Timestamp: nowUnix(),
	}
	if vector, err := d.embedText(ctx, currentEmbeddingModel(), body); err == nil {
		rec.Embedding = vector
	} else {
		// 嵌入服务不可用时仍保留正文：关键词通道还能命中，不能因此丢数据。
		logger.Warn("FileManager", "[记忆] 聊天记录向量生成失败（仅保留正文）: %v", err)
	}
	if err := d.appendRecord(partition, rec); err != nil {
		return "", err
	}
	return rec.ID, nil
}
