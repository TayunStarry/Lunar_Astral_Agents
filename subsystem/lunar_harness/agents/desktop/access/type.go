package access

// type.go 桌面操作密钥与解锁状态的数据类型。

// State 桌面操作密钥与当前解锁状态（控制台「运行实况」屏渲染用）。
type State struct {
	// Key 当前桌面操作密钥：首次使用生成并落盘在本机，只有本机可见。
	Key string
	// Unlocked 是否已由用户在本机输入密钥解锁；解锁后琉璃才能操作桌面。
	Unlocked bool
}
