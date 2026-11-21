package memory

// context.go 跨链路统一的交互上下文文本。
//
// 记忆最终会被聊天 RAG、生活链召回直接拼进 `- [时间] 正文` 这样的单行条目，
// 所以一条记忆必须是一段完整、自洽、不含排版结构的纯文本：对象标题在前，
// 正文紧随其后，链接放在行尾。正文里的 Markdown 标题、列表符号、引用块与空行
// 只去掉排版符号并压平成一段，不截断任何可见内容。

import "strings"

// ContextRecord 一条写入记忆库的经历。
type ContextRecord struct {
	// Subject 这条记忆的对象标题，如《标题》（BV…）。
	Subject string
	// Detail 完整正文，不截断；排版符号会被压平成一段。
	Detail string
	// Link 相关链接。
	Link string
}

// String 渲染为单段 RAG 记忆：`《对象》：正文。链接：URL`；空字段整段省略。
func (r ContextRecord) String() string {
	subject := strings.TrimSpace(r.Subject)
	detail := compactParagraph(r.Detail)
	link := strings.TrimSpace(r.Link)

	var builder strings.Builder
	if subject != "" {
		builder.WriteString(subject)
		if detail != "" {
			builder.WriteString("：")
		}
	}
	builder.WriteString(detail)

	out := strings.TrimSpace(builder.String())
	if link != "" {
		// 先收掉正文末尾已有的句读，再统一补一个句号接链接，避免「。；链接」这类叠标点。
		out = strings.TrimRight(out, " \t；;，,。.")
		if out != "" {
			out += "。"
		}
		out += "链接：" + link
	}
	return strings.TrimSpace(out)
}

// compactParagraph 把可能带 Markdown 结构的正文压成一段：
// 去标题 / 列表 / 引用符号与空行，行间用空格连接，连续空白折叠为一个。
//
// 只去掉排版符号，不截断任何可见文本；代码块围栏本身不含内容，直接跳过。
func compactParagraph(text string) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	parts := make([]string, 0)
	for _, raw := range strings.Split(text, "\n") {
		line := stripLinePrefix(raw)
		if line == "" || strings.HasPrefix(line, "```") {
			continue
		}
		parts = append(parts, line)
	}
	return strings.Join(strings.Fields(strings.Join(parts, " ")), " ")
}

// stripLinePrefix 逐层剥掉行首的 Markdown 排版符号（标题、引用、无序列表），
// 直到不再是这些符号为止；返回去掉首尾空白的行内容。
func stripLinePrefix(line string) string {
	for {
		trimmed := strings.TrimSpace(line)
		if rest, ok := trimHeadingPrefix(trimmed); ok {
			line = rest
			continue
		}
		switch {
		case strings.HasPrefix(trimmed, ">"):
			line = strings.TrimPrefix(trimmed, ">")
		case strings.HasPrefix(trimmed, "- "):
			line = strings.TrimPrefix(trimmed, "- ")
		case strings.HasPrefix(trimmed, "* "):
			line = strings.TrimPrefix(trimmed, "* ")
		case strings.HasPrefix(trimmed, "• "):
			line = strings.TrimPrefix(trimmed, "• ")
		default:
			return trimmed
		}
	}
}

// trimHeadingPrefix 判断并剥掉一至六级 Markdown 标题前缀（`# ` 到 `###### `）。
func trimHeadingPrefix(line string) (string, bool) {
	count := 0
	for count < len(line) && line[count] == '#' {
		count++
	}
	if count == 0 || count > 6 {
		return line, false
	}
	rest := line[count:]
	if rest == "" {
		return "", true
	}
	if rest[0] != ' ' && rest[0] != '\t' {
		return line, false
	}
	return strings.TrimSpace(rest), true
}
