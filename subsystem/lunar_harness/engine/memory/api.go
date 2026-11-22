package memory

// api.go 全局包装：Init 建立全局实例，其余函数委托给该实例。

import (
	"context"
	"fmt"
)

// Init 全局初始化（幂等）。
func Init(baseDir string) *Store {
	globalMu.Lock()
	defer globalMu.Unlock()
	if globalStore != nil {
		return globalStore
	}
	globalStore = newStore(baseDir)
	return globalStore
}

// Current 获取全局记忆库实例。
func Current() *Store { return globalStore }

// Ready 全局检查初始化状态。
func Ready() bool {
	return globalStore != nil && globalStore.Ready()
}

// EnsureReady 全局初始化记忆库。
func EnsureReady() error {
	if globalStore == nil {
		return fmt.Errorf("全局记忆库未初始化")
	}
	return globalStore.EnsureReady()
}

// StoreUserChatRecord 全局入库一条用户聊天记录。
func StoreUserChatRecord(ctx context.Context, userName, chatRecord string) (string, error) {
	if globalStore == nil {
		return "", fmt.Errorf("全局记忆库未初始化")
	}
	return globalStore.StoreUserChatRecord(ctx, userName, chatRecord)
}

// AutomaticContextCompletion 全局自动上下文补全。
func AutomaticContextCompletion(ctx context.Context, guide string, topK int) (CompletionResult, error) {
	if globalStore == nil {
		return CompletionResult{}, fmt.Errorf("全局记忆库未初始化")
	}
	return globalStore.AutomaticContextCompletion(ctx, guide, topK)
}

// QueryAssociativeMemory 全局联想记忆查询。
func QueryAssociativeMemory(ctx context.Context, keywords []string, topK int) ([]Entry, error) {
	if globalStore == nil {
		return nil, fmt.Errorf("全局记忆库未初始化")
	}
	return globalStore.QueryAssociativeMemory(ctx, keywords, topK)
}

// SingleUserContextMemory 全局单角色上下文记忆查询。
func SingleUserContextMemory(ctx context.Context, userName, query string, topK int) ([]Entry, error) {
	if globalStore == nil {
		return nil, fmt.Errorf("全局记忆库未初始化")
	}
	return globalStore.SingleUserContextMemory(ctx, userName, query, topK)
}

// MatchEmotionToEmoji 全局表情包匹配。
func MatchEmotionToEmoji(ctx context.Context, emotion string) (EmojiMatch, error) {
	if globalStore == nil {
		return EmojiMatch{}, fmt.Errorf("全局记忆库未初始化")
	}
	return globalStore.MatchEmotionToEmoji(ctx, emotion)
}

// SearchEmoji 全局表情包候选查询。
func SearchEmoji(ctx context.Context, query string, topK int) ([]Entry, error) {
	if globalStore == nil {
		return nil, fmt.Errorf("全局记忆库未初始化")
	}
	return globalStore.SearchEmoji(ctx, query, topK)
}

// ListConsolidationItems 全局列出聊天记录及向量（生活链整理使用）。
func ListConsolidationItems() []ConsolidationItem {
	if globalStore == nil {
		return nil
	}
	return globalStore.ListConsolidationItems()
}

// ReplaceChatRecords 全局替换一组聊天记录（生活链整理使用）。
func ReplaceChatRecords(ctx context.Context, oldIDs []string, mergedContents []string) error {
	if globalStore == nil {
		return fmt.Errorf("全局记忆库未初始化")
	}
	return globalStore.ReplaceChatRecords(ctx, oldIDs, mergedContents)
}

// RemoveChatRecords 全局删除一组聊天记录（生活链丢弃逐字符重复记录时使用）。
func RemoveChatRecords(ids []string) error {
	if globalStore == nil {
		return fmt.Errorf("全局记忆库未初始化")
	}
	return globalStore.RemoveChatRecords(ids)
}

// MigrateLegacy 全局执行启动布局迁移（不包含向量重建）。
func MigrateLegacy() (MigrateReport, error) {
	if globalStore == nil {
		return MigrateReport{}, fmt.Errorf("全局记忆库未初始化")
	}
	return globalStore.MigrateLegacy()
}

// EnsureEmbeddingFresh 全局校验并补全记忆库向量；调用方应在服务启动后放到后台执行。
func EnsureEmbeddingFresh(ctx context.Context) (bool, error) {
	if globalStore == nil {
		return false, fmt.Errorf("全局记忆库未初始化")
	}
	_, rebuilt, err := globalStore.EnsureEmbeddingFresh(ctx)
	return rebuilt, err
}

// AddManagedRecord 全局向指定集合写入一条记忆（内容管理界面使用）。
func AddManagedRecord(ctx context.Context, collection, content, imageURL string) (string, error) {
	if globalStore == nil {
		return "", fmt.Errorf("全局记忆库未初始化")
	}
	return globalStore.AddManagedRecord(ctx, collection, content, imageURL)
}

// UpdateManagedRecord 全局改写一条记忆并重新生成向量（内容管理界面使用）。
func UpdateManagedRecord(ctx context.Context, collection, id, content, imageURL string) error {
	if globalStore == nil {
		return fmt.Errorf("全局记忆库未初始化")
	}
	return globalStore.UpdateManagedRecord(ctx, collection, id, content, imageURL)
}

// DeleteManagedRecord 全局删除一条记忆（内容管理界面使用）。
func DeleteManagedRecord(collection, id string) error {
	if globalStore == nil {
		return fmt.Errorf("全局记忆库未初始化")
	}
	return globalStore.DeleteManagedRecord(collection, id)
}
