package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

var (
	logFile     *os.File
	logFilePath string
	logMu       sync.Mutex
	logBuffer   []string
	logSink     = func(msg string) {
		logMu.Lock()
		logBuffer = append(logBuffer, msg)
		if len(logBuffer) > 400 {
			logBuffer = logBuffer[len(logBuffer)-400:]
		}
		logMu.Unlock()
		if logFile != nil {
			fmt.Fprintln(logFile, msg)
		} else {
			fmt.Println(msg)
		}
	}
)

func logf(format string, v ...any) {
	msg := time.Now().Format("2006-01-02 15:04:05") + "  " + fmt.Sprintf(format, v...)
	logSink(msg)
}

func closeLog() {
	if logFile != nil {
		_ = logFile.Close()
		logFile = nil
	}
}

func initLog(root string) error {
	path := filepath.Join(root, "local_data", "logs", "publisher", "publisher-"+time.Now().Format("20060102")+".log")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	logFile = f
	logFilePath = path
	return nil
}

func recentLogs() []string {
	logMu.Lock()
	defer logMu.Unlock()
	out := make([]string, len(logBuffer))
	copy(out, logBuffer)
	return out
}

func truncateText(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for v := n / unit; v >= unit; v /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGTPE"[exp])
}

func percent(done, total int) int {
	if total <= 0 {
		return 0
	}
	p := done * 100 / total
	if p > 100 {
		return 100
	}
	return p
}

func percent64(done, total int64) int {
	if total <= 0 {
		return 0
	}
	return int(done * 100 / total)
}
