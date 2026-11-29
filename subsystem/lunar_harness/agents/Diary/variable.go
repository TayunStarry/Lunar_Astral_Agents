package Diary

// variable.go 双人格共享日记的常量与职能描述。

import "time"

const (
	// TypeWrite 写一篇日记
	TypeWrite = "write"
	// TypeRead 按关键词或时间段回忆日记
	TypeRead = "read"
)

const (
	// window 写日记时汇总的记忆时间窗
	window = 24 * time.Hour
	// recallTopK 读取日记时召回的条数
	recallTopK = 5
	// dateLayout 日记标题里的日期格式
	dateLayout = "2006-01-02"
	// stampLayout 素材与召回条目里的时间格式
	stampLayout = "01-02 15:04"
	// recallStampLayout 召回条目里展示的完整时间格式
	recallStampLayout = "2006-01-02 15:04"
	// logModule 日志模块名
	logModule = "Diary"
	// dynamicMaxRunes B 站动态正文的字符上限。
	// 这是平台硬限制（B 站动态正文上限 2000 字），只作用于对外发布出口。
	dynamicMaxRunes = 2000
)

// WriteScope 写日记的职能范围（details=true 专用）。
const WriteScope = "写日记：把最近 24 小时的记忆整理成一篇当事人格口吻的日记，写入双人格共享的日记分组。"

// ReadScope 读日记的职能范围（details=true 专用）。
const ReadScope = "读日记：按关键词或时间段召回双人格共享的日记，返回带时间的条目。"

// Branches 返回日记工具 type 的固定顺序。
func Branches() []string {
	return []string{TypeWrite, TypeRead}
}

// Scope 返回指定分支的职能范围描述。
func Scope(branch string) (string, bool) {
	switch branch {
	case TypeWrite:
		return WriteScope, true
	case TypeRead:
		return ReadScope, true
	}
	return "", false
}
