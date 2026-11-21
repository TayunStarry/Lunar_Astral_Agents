package assets

import "sync"

// iconCacheState 内嵌图标的落盘缓存状态（进程内共享）
type iconCacheState struct {
	mu    sync.Mutex
	dir   string            // 已解出的目录（空串表示尚未创建）
	paths map[string]string // 图标名 → 解出后的绝对路径
}
