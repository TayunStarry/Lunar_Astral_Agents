package console

// logfile.go 日志落盘：TUI 的日志只存在内存环形缓冲，进程被原生层 abort 或
// panic 杀掉后什么都不剩（用户反馈「闪退后日志是空的」就是这条链路的必然结果）。
// 这里把管线入口的每一行同步追加到 local_data/logs/app-YYYYMMDD.log，
// 不做批量缓冲：进程被强杀时，已经写出的行仍在系统页缓存里可读。
//
// 该文件是诊断用途的旁路，不替代 TUI 视图；写入失败只关掉落盘，不影响任何业务。

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

var logFileSink = struct {
	mu     sync.Mutex
	file   *os.File
	day    string
	broken bool
}{}

// logDir 与记忆库 / 版本信标同一套相对路径口径（工作目录即安装目录）。
func logDir() string { return filepath.Join("local_data", "logs") }

// appendLogFile 追加一行到当日日志文件；level / module / sub 为空时自动省略。
func appendLogFile(level, module, sub, text string) {
	now := time.Now()
	day := now.Format("20060102")

	logFileSink.mu.Lock()
	defer logFileSink.mu.Unlock()
	if logFileSink.broken {
		return
	}

	if logFileSink.file == nil || logFileSink.day != day {
		if logFileSink.file != nil {
			_ = logFileSink.file.Close()
			logFileSink.file = nil
		}
		if err := os.MkdirAll(logDir(), 0o755); err != nil {
			logFileSink.broken = true
			return
		}
		path := filepath.Join(logDir(), "app-"+day+".log")
		f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err != nil {
			logFileSink.broken = true
			return
		}
		logFileSink.file = f
		logFileSink.day = day
	}

	tag := module
	if sub != "" {
		if tag != "" {
			tag += "/"
		}
		tag += sub
	}
	if tag == "" {
		tag = "Log"
	}
	_, _ = fmt.Fprintf(logFileSink.file,
		"%s [%s] %s %s\n",
		now.Format("2006-01-02 15:04:05.000"), level, tag, text)
}

// LogFileWarning 返回落盘失败原因（供控制台提示）；正常时为空串。
func LogFileWarning() string {
	logFileSink.mu.Lock()
	defer logFileSink.mu.Unlock()
	if logFileSink.broken {
		return "日志落盘已停用（local_data/logs 不可写）"
	}
	return ""
}
