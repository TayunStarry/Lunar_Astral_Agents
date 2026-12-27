package persona

// prefix_normalize.go 说话人前缀的统一清洗与补齐。
//
// 两条固定规则：
//  1. 人格对外输出与历史记录只保留正文；模型自己模仿上下文写出的
//     `[月华]: `、`月华：`、重复的 `[用户: 月华]: ` 等句首标签一律剥掉，
//     再由出口补唯一一份标准前缀 `[用户: 人格名]: `。
//  2. 用户入站消息必须带标准 `[用户: 名字]: ` 前缀；缺失或用户名不合规
//     （空、含方括号/冒号/换行等）统一回落到默认用户名，群聊前缀原样保留。

import (
	"regexp"
	"strings"
	"sync"

	"LunarSubsystem/LunarHarness/engine/memory"
	"LunarSubsystem/LunarHarness/internal/textutil"
	"LunarSubsystem/LunarHarness/protocol/agentinfo"
)

// looseUserPrefixRegex 宽松匹配用户前缀：用户名允许含 `]`（如 QQ 昵称带方括号），
// 冒号可缺省；捕获到的名字仍要经过合法性校验，不合规时回落到默认用户名。
var looseUserPrefixRegex = regexp.MustCompile(`^\[用户[:：]\s*(.*?)\]\s*(?:[:：]\s*|\s+|$)`)

var speakerLabelPatternCache sync.Map

// speakerLabelRegexps 返回某个人格名可能被模型误写的句首标签形态。
func speakerLabelRegexps(name string) []*regexp.Regexp {
	if cached, ok := speakerLabelPatternCache.Load(name); ok {
		return cached.([]*regexp.Regexp)
	}
	quoted := regexp.QuoteMeta(name)
	patterns := []*regexp.Regexp{
		regexp.MustCompile(`^\s*\[用户[:：]\s*` + quoted + `\s*\]\s*(?:[:：]\s*|\s+|$)`),
		regexp.MustCompile(`^\s*\[\s*` + quoted + `\s*\]\s*(?:[:：]\s*|\s+|$)`),
		regexp.MustCompile(`^\s*` + quoted + `\s*[:：]\s*`),
		// displayAnswerText 的断句会去掉句首符号，`[月华]:` 可能只剩 `月华]:`。
		regexp.MustCompile(`^\s*` + quoted + `\s*\]\s*[:：]\s*`),
	}
	speakerLabelPatternCache.Store(name, patterns)
	return patterns
}

// replySpeakerName 把人格标识或发言名统一成正式发言名。
func replySpeakerName(persona string) string {
	switch strings.TrimSpace(persona) {
	case PersonaCrystal, agentinfo.SpeakerCrystal:
		return agentinfo.SpeakerCrystal
	case PersonaLunar, agentinfo.SpeakerLunar, "":
		return agentinfo.SpeakerLunar
	default:
		return strings.TrimSpace(persona)
	}
}

// stripModelSpeakerLabels 反复剥离句首的对话前缀与自称标签，返回纯正文。
func stripModelSpeakerLabels(name, text string) string {
	name = strings.TrimSpace(name)
	if text == "" {
		return ""
	}
	if name == "" {
		return strings.TrimSpace(text)
	}
	patterns := speakerLabelRegexps(name)
	body := text
	for i := 0; i < 4; i++ {
		before := body
		parts := memory.SplitConversationPrefix(body)
		if parts.Body != body {
			body = parts.Body
		} else {
			body = strings.TrimLeft(body, " \t\r\n")
		}
		for _, pattern := range patterns {
			if loc := pattern.FindStringIndex(body); loc != nil && loc[0] == 0 {
				body = body[loc[1]:]
			}
		}
		body = strings.TrimSpace(body)
		if body == before {
			break
		}
	}
	return body
}

// personaReplyBody 人格输出的对外正文：剥掉旧前缀与模型自写的自称标签。
func personaReplyBody(persona, text string) string {
	return strings.TrimSpace(stripModelSpeakerLabels(replySpeakerName(persona), text))
}

// normalizeInboundUserText 规整用户消息正文：
// 保留群聊前缀，用户名缺失或不合规时回落默认用户名，正文原样保留。
func normalizeInboundUserText(raw string) string {
	raw = strings.TrimLeft(raw, " \t\r\n")
	parts := memory.SplitConversationPrefix(raw)
	group := strings.TrimSpace(parts.GroupName)
	name := strings.TrimSpace(parts.UserName)
	body := parts.Body
	if name == "" {
		if loc := looseUserPrefixRegex.FindStringSubmatchIndex(body); loc != nil {
			name = strings.TrimSpace(body[loc[2]:loc[3]])
			body = body[loc[1]:]
		}
	}
	prefix := memory.SpeakerPrefix(name)
	if group != "" {
		prefix = "[群聊: " + group + "]" + prefix
	}
	return prefix + body
}

// normalizeUserContent 把入站用户消息的文本内容规整为标准前缀形态。
// 只有媒体没有文本的消息补一个默认用户前缀项，保证发送者不为空。
func normalizeUserContent(content any) any {
	if content == nil {
		return content
	}
	if text, ok := content.(string); ok {
		return normalizeInboundUserText(text)
	}
	items := asItems(content)
	if len(items) == 0 {
		return content
	}
	out := make([]ContentItem, len(items))
	copy(out, items)
	normalized := false
	for i := range out {
		if out[i].Type != ContentText {
			continue
		}
		if !normalized {
			out[i].Text = normalizeInboundUserText(out[i].Text)
			normalized = true
		}
	}
	if !normalized {
		out = append([]ContentItem{{Type: ContentText, Text: memory.SpeakerPrefix(textutil.DefaultUserName)}}, out...)
	}
	return out
}

// detectLeadingSpeakerName 识别正文开头误写的自称标签属于哪个人格。
func detectLeadingSpeakerName(content string) string {
	trimmed := strings.TrimLeft(content, " \t\r\n")
	for _, name := range []string{agentinfo.SpeakerLunar, agentinfo.SpeakerCrystal} {
		for _, pattern := range speakerLabelRegexps(name) {
			if loc := pattern.FindStringIndex(trimmed); loc != nil && loc[0] == 0 {
				return name
			}
		}
	}
	return ""
}

// cleanAssistantRecordContent 清理旧缓存或新写入的助手记录：
// 标准前缀保留一份并去掉其后的自称标签；没有前缀的卡片句柄正文不动。
func cleanAssistantRecordContent(sender, content string) string {
	parts := memory.SplitConversationPrefix(content)
	if parts.UserName != "" {
		name := strings.TrimSpace(sender)
		if name == "" {
			name = strings.TrimSpace(parts.UserName)
		}
		name = replySpeakerName(name)
		originalBody := strings.TrimSpace(parts.Body)
		body := stripModelSpeakerLabels(name, parts.Body)
		if body == "" {
			body = originalBody
		}
		if body == originalBody {
			return content
		}
		return memory.WithSpeakerPrefix(name, body)
	}
	name := strings.TrimSpace(sender)
	if name == "" {
		name = detectLeadingSpeakerName(content)
	}
	if name == "" {
		return content
	}
	return stripModelSpeakerLabels(name, content)
}
