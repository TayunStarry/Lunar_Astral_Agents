package memory

// prefix.go 会话前缀剥离：群聊 `[群聊: 群名]` 与用户 `[用户: 昵称]: `。

import (
	"regexp"
	"strings"

	"LunarSubsystem/LunarHarness/internal/textutil"
)

var (
	// GroupPrefixRegex 群聊消息的 `[群聊: 群名]` 前缀（可缺省）。
	GroupPrefixRegex = regexp.MustCompile(`^\[群聊:\s*([^\]]*)\]\s*`)
	// UserPrefixRegex 用户消息的 `[用户: 昵称]: ` 前缀（可缺省，冒号全角/半角均可）。
	UserPrefixRegex = regexp.MustCompile(`^\[用户:\s*([^\]]*)\]\s*[:：]\s*`)
	// mentionRegex 入站 @ 标记 `[对 昵称 说]`（含其后的空白）。
	// 它只表示「这句话对谁说」，不是发言内容，入库前剔除；`[回复 …]` 引用块不在其列。
	mentionRegex = regexp.MustCompile(`\[对\s*[^\]]*?\s*说\][ \t]*`)
	// repeatedSpacesRegex 剔除 @ 标记后残留的连续空格。
	repeatedSpacesRegex = regexp.MustCompile(`[ \t]{2,}`)
)

// ConversationParts 一条会话原文拆分后的中间结构。
type ConversationParts struct {
	GroupName string // 群名原文（可空，入库存正文后丢弃）
	UserName  string // 用户名原文（可空）
	Body      string // 剥离前缀后的正文
}

// SplitConversationPrefix 剥离串首的群聊 / 用户前缀。
//
// 只有完整匹配串首才剥离；群名与用户名允许为空；
// 返回的 Body 不做 trim，调用方自行决定空白处理。
func SplitConversationPrefix(content string) ConversationParts {
	parts := ConversationParts{Body: content}
	if loc := GroupPrefixRegex.FindStringSubmatchIndex(parts.Body); loc != nil {
		parts.GroupName = parts.Body[loc[2]:loc[3]]
		parts.Body = parts.Body[loc[1]:]
	}
	if loc := UserPrefixRegex.FindStringSubmatchIndex(parts.Body); loc != nil {
		parts.UserName = parts.Body[loc[2]:loc[3]]
		parts.Body = parts.Body[loc[1]:]
	}
	return parts
}

// SpeakerPrefix 构造统一的用户说话人前缀。
// 缺失或不合规的用户名统一回落到默认用户名（子幽），保证前缀语法始终完整。
func SpeakerPrefix(name string) string {
	return "[用户: " + textutil.NormalizeUserName(name) + "]: "
}

// WithSpeakerPrefix 给正文补说话人前缀。
//
// 已带群聊 / 用户前缀时先剥掉旧前缀再补，保证同一条正文只有一份前缀。
func WithSpeakerPrefix(name, content string) string {
	body := strings.TrimSpace(SplitConversationPrefix(content).Body)
	if body == "" {
		return ""
	}
	return SpeakerPrefix(name) + body
}

// stripBody 剥离前缀与 @ 标记，并去掉首尾空白。//
// @ 标记 `[对 … 说]` 剔除后不能带走真实发言，也不能残留空括号或双空格；
// `[回复 …]` 引用块保持原样（块内若含 @ 标记，只剔标记本身）。
func stripBody(content string) string {
	body := SplitConversationPrefix(content).Body
	if mentionRegex.MatchString(body) {
		body = mentionRegex.ReplaceAllString(body, "")
		body = repeatedSpacesRegex.ReplaceAllString(body, " ")
	}
	return strings.TrimSpace(body)
}

// CleanChatBody 剥离群聊 / 用户前缀与 @ 标记，返回纯正文。
//
// 轮转管线用它把窗口消息变成可入库正文，保证与聊天入库使用同一套前缀文法。
func CleanChatBody(content string) string { return stripBody(content) }

// invalidPartitionChars 不能出现在 Windows 目录名中的字符（含路径分隔符）。
const invalidPartitionChars = "\\/:*?\"<>|"

// validPartitionName 判断用户名能否直接作为分区目录名。
//
// 不合法情形：空字符串、"."、".."、含路径分隔符或 Windows 非法字符、
// Windows 保留设备名（含带扩展名形式）、以点或空格结尾。
// 调用方判定为不合法时一律归入 UNCLASSIFIED_BACKBONE，不改名、不编码。
func validPartitionName(name string) bool {
	if strings.TrimSpace(name) == "" {
		return false
	}
	if name == "." || name == ".." {
		return false
	}
	if strings.ContainsAny(name, invalidPartitionChars) {
		return false
	}
	if strings.HasSuffix(name, ".") || strings.HasSuffix(name, " ") {
		return false
	}
	base := name
	if index := strings.IndexByte(base, '.'); index >= 0 {
		base = base[:index]
	}
	return !reservedPartitionNames[strings.ToUpper(strings.TrimSpace(base))]
}
