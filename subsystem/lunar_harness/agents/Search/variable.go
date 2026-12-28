package Search

// variable.go 联网检索链路的常量与并发闸门。

import "sync"

const (
	// readPageMaxSeconds 「读取指定页面」入口的单次时长上限（秒）。
	readPageMaxSeconds = 180
	// readURLInstruction 未提供阅读指令时的默认任务。
	readURLInstruction = "打开这个页面，提炼内容摘要"
	// logPreviewRunes 仅用于日志预览的截断长度，不参与任何内容处理预算。
	logPreviewRunes = 256
)

// runMu 串行化搜索/读页请求：浏览器常驻窗口只有一个，避免并发检索互相换页。
var runMu sync.Mutex
