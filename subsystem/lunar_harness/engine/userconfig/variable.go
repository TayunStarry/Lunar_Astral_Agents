package userconfig

// variable.go 统一用户配置的常量与进程级状态。

import "sync"

const (
	// FileName 统一用户配置文件名（位于 local_data/config）。
	FileName = "user.yaml"
	// DocumentVersion 各段结构版本（当前 1）。
	DocumentVersion = 1
	// MaxPetSize 悬浮窗边长上限；只用于配置校验，具体缩放范围由 desktoppet 约束。
	MaxPetSize = 4096
	// corruptMarker 损坏文件的备份后缀前缀。
	corruptMarker = ".corrupt-"
)

var (
	// mu 串行化「读取 → 修改 → 写盘」，保证三段配置并发写入不互相覆盖。
	mu sync.Mutex
)
