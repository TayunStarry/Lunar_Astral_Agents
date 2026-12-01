package main

// ==== 常量与默认配置 ====

const (
	// AppName 控制台输出中显示的程序名
	AppName = "月枢启动器 Lunar Launcher"

	// ConfigRelDir 统一配置目录（相对仓库根目录）
	ConfigRelDir = "local_data/config"

	// ConfigFileName 唯一配置源文件名（位于统一配置目录）
	ConfigFileName = "launcher.yaml"

	// DefaultMinDelaySeconds 相邻两次启动之间的随机等待下限（秒）
	DefaultMinDelaySeconds = 5

	// DefaultMaxDelaySeconds 相邻两次启动之间的随机等待上限（秒）
	DefaultMaxDelaySeconds = 15

	// LogTimeLayout 日志时间戳格式
	LogTimeLayout = "2006-01-02 15:04:05"
)

// utf8BOM UTF-8 文件头，读取配置时剔除
var utf8BOM = []byte{0xEF, 0xBB, 0xBF}

// SupportedExts 允许纳入执行序列的程序 / 脚本扩展名（小写，含点）
var SupportedExts = map[string]bool{
	".exe": true,
	".bat": true,
	".cmd": true,
	".ps1": true,
}
