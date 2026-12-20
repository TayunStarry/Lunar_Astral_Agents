package logbuf

// scrub.go 日志正文清洗：剥离 ANSI 转义序列、归位控制符、按行拆分。
// 缓冲、导出与界面渲染必须共享同一套清洗口径，否则三处会各自漂移。

import "strings"

// stripANSI 去除常见 ANSI/VT 转义序列（CSI、OSC、DCS/SS2/SS3 等）。
//
// 这里不依赖终端渲染库：日志清洗只关心「哪些字节是转义控制」，
// 自行按 ECMA-48 的终止规则消费即可，避免为遥测层引入整套终端 UI 依赖。
func stripANSI(s string) string {
	if !strings.ContainsRune(s, 0x1b) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	rs := []rune(s)
	for i := 0; i < len(rs); i++ {
		if rs[i] != 0x1b {
			b.WriteRune(rs[i])
			continue
		}
		if i+1 >= len(rs) {
			break
		}
		next := rs[i+1]
		switch {
		case next == '[': // CSI：参数直到 0x40-0x7E 终止字节
			i += 2
			for i < len(rs) {
				if rs[i] >= 0x40 && rs[i] <= 0x7e {
					break
				}
				i++
			}
		case next == ']' || next == 'P' || next == '^' || next == '_': // OSC / DCS / PM / APC：直到 BEL 或 ST
			i += 2
			for i < len(rs) {
				if rs[i] == 0x07 {
					break
				}
				if rs[i] == 0x1b && i+1 < len(rs) && rs[i+1] == '\\' {
					i++
					break
				}
				i++
			}
		case next == '(' || next == ')' || next == '*' || next == '+':
			i += 2 // 字符集选择：ESC ( X
		default:
			i++ // 两字节转义
		}
	}
	return b.String()
}

// ScrubLogText 清洗日志正文：剥离 ANSI 转义序列、归位控制符、按行拆分。
//
// 必须做这一步的原因：
//   - `putchar('\r')` 原地刷新进度（模型加载、图像引擎采样、7z 进度）；
//   - 彩色工具输出（git / npm / 编译器）与 OSC 序列（终端标题、超链接）。
//
// 实现顺序：先剥序列，再清理控制符（显式放行 \r），最后按 \r 分行。
// 返回切片：正文可能被 \r 拆成多行（进度行的历史片段本身就是有价值的日志）。
func ScrubLogText(raw string) []string {
	if raw == "" {
		return nil
	}
	clean := stripANSI(raw)
	// 去掉无显示意义的控制符（\x00-\x08、\x0b、\x0c、\x0e-\x1f、\x7f）。
	// 注意：\n 与 \t 有意义需保留；\r 也要放行——它是下面分行的依据。
	clean = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' || r == '\r' || r >= 0x20 {
			return r
		}
		return -1
	}, clean)

	parts := strings.Split(clean, "\r")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		// \r 拆分处常残留空格（原地刷新时常先写空格覆盖旧内容）
		if p = strings.TrimRight(p, " \t"); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// ScrubSingleLine 清洗单行日志正文（取清洗后的首行；无内容时返回空串）。
func ScrubSingleLine(raw string) string {
	if lines := ScrubLogText(raw); len(lines) > 0 {
		return lines[0]
	}
	return ""
}
