package access

// variable.go 桌面操作密钥的全局状态与常量。

import "sync"

const (
	// keyDirName 密钥落盘目录（相对 config.LocalDir）
	keyDirName = "database"
	// keyFileName 密钥文件名
	keyFileName = "desktop_key.txt"
	// keyBytes 随机密钥字节数（十六进制后 24 个字符，足够抵抗猜测）
	keyBytes = 12
	// logModule 日志模块名
	logModule = "DesktopAccess"
)

var (
	// mu 保护密钥与解锁状态（控制台解锁与智能体调用可能来自不同协程）
	mu sync.Mutex
	// currentKey 当前桌面操作密钥（空表示尚未加载）
	currentKey string
	// unlocked 是否已解锁；只存在于内存，进程重启后回到锁定
	unlocked bool
)
