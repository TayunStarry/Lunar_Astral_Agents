package logbuf

// logfile.go 日志旁路落盘：进程内环形缓冲在进程被原生层 abort 或 panic 杀掉后
// 什么都不剩（用户反馈「闪退后日志是空的」就是这条链路的必然结果）。
// 这里把管线入口的每一行同步追加到 <日志目录>/app-YYYYMMDD.log，
// 不做批量缓冲：进程被强杀时，已经写出的行仍在系统页缓存里可读。
// Go runtime 的崩溃输出（见 main 的 crashlog.go）也写进同一个当日文件，
// 日志目录扁平到 local_data/logs，不再派生 crash.log 或更深子目录。
//
// 该文件是诊断用途的旁路，不替代 Astral Deck 的日志视图；写入失败只关闭旁路落盘，不影响业务。
// 日志目录默认相对工作目录的 local_data/logs，可通过 SetLogDir 注入（测试用临时目录隔离）。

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

// LogDir 返回当前日志落盘目录。
func LogDir() string {
	logFileSink.mu.Lock()
	defer logFileSink.mu.Unlock()
	return logFileDir
}

// SetLogDir 切换日志落盘目录（关闭已打开文件，下一行按新目录重新打开）。
func SetLogDir(dir string) {
	logFileSink.mu.Lock()
	defer logFileSink.mu.Unlock()
	if logFileSink.file != nil {
		_ = logFileSink.file.Close()
		logFileSink.file = nil
	}
	logFileSink.day = ""
	logFileSink.broken = false
	logFileDir = dir
}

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
		if err := os.MkdirAll(logFileDir, 0o755); err != nil {
			logFileSink.broken = true
			return
		}
		path := filepath.Join(logFileDir, "app-"+day+".log")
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
