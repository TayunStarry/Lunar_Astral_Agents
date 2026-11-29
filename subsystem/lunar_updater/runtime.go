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
	backupKeep  = defaultBackupKeep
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

func closeLog() {
	if logFile != nil {
		_ = logFile.Close()
		logFile = nil
	}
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

func logPathFor(root string) string {
	return filepath.Join(root, "local_data", "logs", "updater", "updater-"+time.Now().Format("20060102")+".log")
}

func initLog(root string) error {
	path := logPathFor(root)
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

func percentOf(done, total int64) int {
	if total <= 0 {
		return 0
	}
	p := int(done * 100 / total)
	if p > 100 {
		return 100
	}
	return p
}
