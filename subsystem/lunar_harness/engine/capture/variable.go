package capture

// variable.go 截图范围模式常量。

const (
	// ModeWindow 捕获整个窗口矩形（含标题栏、边框，与 GetWindowRect 一致）
	ModeWindow Mode = iota
	// ModeClient 捕获客户区（与 GetClientRect / ClientToScreen 一致，不含标题栏）
	ModeClient
)
