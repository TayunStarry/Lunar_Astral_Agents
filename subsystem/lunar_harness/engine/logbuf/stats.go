package logbuf

// stats.go 运行实况快照读取（采样循环实现见 stats_windows.go / stats_other.go）。

// GetSnapshot 返回最新运行状态快照
func GetSnapshot() Snapshot {
	statsMu.RLock()
	snap := latestStats
	statsMu.RUnlock()

	// 版本号由宿主注入，与采样周期无关，取快照时直接附带
	snap.BuildVersion = BuildVersion()
	return snap
}
