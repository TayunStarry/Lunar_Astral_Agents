package memory

// api.go 全局包装：Init 建立全局实例，其余函数委托给该实例。

import (
	"context"
	"fmt"
)

// Init 全局初始化（幂等）；localDir 为数据根目录（LocalDir）。
func Init(localDir string) *Store {
	globalMu.Lock()
	defer globalMu.Unlock()
	if globalStore != nil {
		return globalStore
	}
	globalStore = newStore(localDir)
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

// StoreChatRecord 全局入库一条聊天发言。
func StoreChatRecord(ctx context.Context, input ChatRecord) (string, error) {
	if globalStore == nil {
		return "", fmt.Errorf("全局记忆库未初始化")
	}
	return globalStore.StoreChatRecord(ctx, input)
}

// StoreChatRecords 全局批量入库聊天发言。
func StoreChatRecords(ctx context.Context, inputs []ChatRecord) ([]Record, error) {
	if globalStore == nil {
		return nil, fmt.Errorf("全局记忆库未初始化")
	}
	return globalStore.StoreChatRecords(ctx, inputs)
}

// SpeakerMemoryStat 全局发言人记忆统计（人格运行时消息使用）。
func SpeakerMemoryStat(speaker string) (SpeakerMemory, bool) {
	if globalStore == nil {
		return SpeakerMemory{}, false
	}
	return globalStore.SpeakerMemoryStat(speaker)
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

// SearchEmoji 全局表情包检索。
func SearchEmoji(ctx context.Context, query string, topK int) ([]Entry, error) {
	if globalStore == nil {
		return nil, fmt.Errorf("全局记忆库未初始化")
	}
	return globalStore.SearchEmoji(ctx, query, topK)
}

// AppendRotationRecords 全局把一批标准化后的记忆按用户分区写入远期记忆库。
func AppendRotationRecords(ctx context.Context, inputs []RotationRecord) (RotationWriteReport, error) {
	if globalStore == nil {
		return RotationWriteReport{}, fmt.Errorf("全局记忆库未初始化")
	}
	return globalStore.AppendRotationRecords(ctx, inputs)
}

// ListConsolidationItems 全局列出聊天记录及向量（日记生成与记忆导出使用）。
func ListConsolidationItems() []ConsolidationItem {
	if globalStore == nil {
		return nil
	}
	return globalStore.ListConsolidationItems()
}

// GetTopicProfile 全局读取指定分区的话题质心画像。
func GetTopicProfile(partition string) (*PartitionTopics, bool) {
	if globalStore == nil {
		return nil, false
	}
	return globalStore.GetTopicProfile(partition)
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

// UpdateManagedRecord 全局改写一条记忆并重新生成向量（内容管理界面使用）：
// 图片条目按图片本体嵌入，文本条目按正文嵌入。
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

// GetUserImpression 全局读取某位用户的粗略印象缓存（人格运行时消息使用）。
func GetUserImpression(user string) (UserImpression, bool) {
	if globalStore == nil {
		return UserImpression{}, false
	}
	return globalStore.UserImpression(user)
}

// RequestUserImpressionRefresh 全局异步触发某位用户的印象刷新。
func RequestUserImpressionRefresh(user string) {
	if globalStore == nil {
		return
	}
	globalStore.RequestUserImpressionRefresh(user)
}

// RefreshUserImpressions 全局按受影响分区刷新用户印象（记忆整理完成后调用）。
func RefreshUserImpressions(ctx context.Context, users []string) error {
	if globalStore == nil {
		return fmt.Errorf("全局记忆库未初始化")
	}
	return globalStore.RefreshUserImpressions(ctx, users)
}
