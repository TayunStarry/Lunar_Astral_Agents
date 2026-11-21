package llm

import (
	"regexp"
	"strings"
)

// 推理模型偶尔会把思考过程直接写进正文 content（而不是放在独立的 reasoning_content），
// 带上 <think>…</think> 之类的标签。这些内容一旦落库（聊天摘要、日记、回复），
// 就会被当成正文反复注入后续 prompt，越滚越脏，所以统一在模型出口处剥掉。
var (
	thinkBlockPattern = regexp.MustCompile(`(?is)<(?:think|thinking|reasoning|analysis|thought)(?:\s[^>]*)?>.*?</(?:think|thinking|reasoning|analysis|thought)\s*>`)
	thinkOpenPattern  = regexp.MustCompile(`(?is)<(?:think|thinking|reasoning|analysis|thought)(?:\s[^>]*)?>`)
	thinkClosePattern = regexp.MustCompile(`(?is)</(?:think|thinking|reasoning|analysis|thought)\s*>`)
)

// StripThinking 剥离模型正文中的思考块，只留下真正的回答。
// 处理三种情况：
//  1. 完整的 <think>…</think>：整块删除；
//  2. 只剩孤立的结束标签 </think>：标签之前的内容都是思考，删到结束标签为止；
//  3. 只有未闭合的开始标签 <think>：标签之后的内容都视为思考，直接丢弃。
func StripThinking(content string) string {
	if content == "" || !strings.Contains(content, "<") {
		return content
	}

	// 1. 完整的思考块整块删除
	content = thinkBlockPattern.ReplaceAllString(content, "")

	// 2/3. 处理不配对或未闭合的标签。每轮至少删掉一段，循环必然收敛。
	for {
		closeLoc := thinkClosePattern.FindStringIndex(content)
		if closeLoc == nil {
			break
		}
		if openLoc := thinkOpenPattern.FindStringIndex(content[:closeLoc[1]]); openLoc != nil {
			// 有未闭合的开始标签：从开始标签一直删到结束标签
			content = content[:openLoc[0]] + content[closeLoc[1]:]
			continue
		}
		// 没有开始标签：结束标签前的内容是思考残留，直接丢掉
		content = content[closeLoc[1]:]
	}
	if openLoc := thinkOpenPattern.FindStringIndex(content); openLoc != nil {
		content = content[:openLoc[0]]
	}

	return strings.TrimSpace(content)
}
