// Package logger 是适配器内部沿用的日志门面，统一转发到主程序 logger。
// 这里只保留 ANSI 颜色常量，供少量直接 fmt.Printf 的地方使用，不再维护第二套日志输出。
package logger

import (
	applog "YaraFlow/internal/logger"
)

const (
	Reset  = "\033[0m"
	Red    = "\033[31m"
	Green  = "\033[32m"
	Yellow = "\033[33m"
	Blue   = "\033[34m"
	Purple = "\033[35m"
	Cyan   = "\033[36m"
	White  = "\033[37m"
	Bold   = "\033[1m"
)

func Debug(format string, v ...any) {
	applog.Sugar.Debugf(format, v...)
}

func Info(format string, v ...any) {
	applog.Sugar.Infof(format, v...)
}

func Warn(format string, v ...any) {
	applog.Sugar.Warnf(format, v...)
}

func Error(format string, v ...any) {
	applog.Sugar.Errorf(format, v...)
}
