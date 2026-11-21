package tool

import (
	"sync"
	"time"

	"YaraFlow/internal/processor/types"
)

// AsyncVisionEntry 异步视觉分析结果
type AsyncVisionEntry struct {
	Descriptions   []types.ToolResult // 每张图片的 VLM 描述
	EmojiTags      []string           // 每张图片的表情包标签
	Done           bool               // 是否已完成
	StartedAt      time.Time          // 开始时间
	CompletedAt    time.Time          // 完成时间
	ImageCount     int                // 图片总数
	CompletedCount int                // 已完成数
}

// VisionResultCache 异步视觉分析结果缓存
// 消息预处理时不阻塞等待 VLM，而是立即返回并后台分析
// 回复生成时再检查缓存，如果结果已就绪则替换占位符
type VisionResultCache struct {
	mu      sync.RWMutex
	entries map[string]*AsyncVisionEntry
}

var globalVisionCache = &VisionResultCache{
	entries: make(map[string]*AsyncVisionEntry),
}

// SetPending 标记某条消息的视觉分析为待处理状态
func (vc *VisionResultCache) SetPending(msgID string, imageCount int) {
	vc.mu.Lock()
	defer vc.mu.Unlock()
	vc.entries[msgID] = &AsyncVisionEntry{
		StartedAt:  time.Now(),
		ImageCount: imageCount,
	}
}

// SetResults 设置视觉分析结果
func (vc *VisionResultCache) SetResults(msgID string, descriptions []types.ToolResult, emojiTags []string) {
	vc.mu.Lock()
	defer vc.mu.Unlock()
	entry, ok := vc.entries[msgID]
	if !ok {
		entry = &AsyncVisionEntry{}
		vc.entries[msgID] = entry
	}
	entry.Descriptions = descriptions
	entry.EmojiTags = emojiTags
	entry.CompletedCount = len(descriptions)
	entry.CompletedAt = time.Now()
	entry.Done = true
}

// GetResults 获取视觉分析结果，返回是否已就绪
func (vc *VisionResultCache) GetResults(msgID string) (*AsyncVisionEntry, bool) {
	vc.mu.RLock()
	defer vc.mu.RUnlock()
	entry, ok := vc.entries[msgID]
	if !ok {
		return nil, false
	}
	return entry, entry.Done
}

// GetPendingImageCount 获取待处理的图片数量
func (vc *VisionResultCache) GetPendingImageCount(msgID string) int {
	vc.mu.RLock()
	defer vc.mu.RUnlock()
	entry, ok := vc.entries[msgID]
	if !ok {
		return 0
	}
	return entry.ImageCount
}

// Cleanup 清理指定消息的缓存
func (vc *VisionResultCache) Cleanup(msgID string) {
	vc.mu.Lock()
	defer vc.mu.Unlock()
	delete(vc.entries, msgID)
}

// GlobalVisionCacheCleanup 清理指定消息的视觉分析缓存
func GlobalVisionCacheCleanup(msgID string) {
	globalVisionCache.Cleanup(msgID)
}

// WaitForResult 等待异步视觉分析完成（最多等待 timeout）
// 如果超时则返回当前结果（可能为空）
func (vc *VisionResultCache) WaitForResult(msgID string, timeout time.Duration) *AsyncVisionEntry {
	deadline := time.After(timeout)
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()

	for {
		entry, ok := vc.GetResults(msgID)
		if ok {
			return entry
		}
		select {
		case <-deadline:
			entry, _ := vc.GetResults(msgID)
			return entry
		case <-ticker.C:
		}
	}
}
