package textutil

// username.go 用户称呼的合法性判据与默认回落。
//
// 聊天消息、网页端、安卓端、桌面悬浮窗、QQ 桥接与用户配置共用同一套
// 「合法用户名」口径：去掉首尾空白后不能为空、不能过长、不能包含会破坏
// `[用户: 名字]: ` 前缀语法或文件路径的字符。缺失或不合规时统一回落到
// DefaultUserName，不允许各入口各写一份裸拼接。

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// DefaultUserName 用户名缺失或不合规时的统一默认称呼。
const DefaultUserName = "子幽"

// MaxUserNameRunes 用户名最大字符数（按 Unicode 码点计）。
const MaxUserNameRunes = 32

// invalidUserNameChars 前缀分隔符与常见路径非法字符。
const invalidUserNameChars = "[]:：\\/:*?\"<>|"

// ValidUserName 判断已经 TrimSpace 的用户名是否合法。
func ValidUserName(name string) bool {
	if name == "" || !utf8.ValidString(name) {
		return false
	}
	if len([]rune(name)) > MaxUserNameRunes {
		return false
	}
	if name == "." || name == ".." {
		return false
	}
	for _, r := range name {
		if unicode.IsControl(r) || strings.ContainsRune(invalidUserNameChars, r) {
			return false
		}
	}
	return true
}

// NormalizeUserName 返回合法用户名；空值或不合规值统一回落默认用户名。
func NormalizeUserName(name string) string {
	name = strings.TrimSpace(name)
	if !ValidUserName(name) {
		return DefaultUserName
	}
	return name
}