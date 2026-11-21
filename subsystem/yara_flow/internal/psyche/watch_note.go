package psyche

import (
	"fmt"
	"strings"
	"time"
	"unicode"

	"YaraFlow/internal/logger"
)

// saveWatchNote 只在 B 站评论区的可信学习请求触发时调用（WatchLearning）。
// 它把视频写成 life/notes 下的一份 Markdown，并把官方字幕原文单独存一份。
// 自主刷视频、为了回复别人看片都不会走到这里；模型没给 note 时用总结/要点兜底，
// 保证"既然被要求学习，就一定留下文档"。
func (w *Watcher) saveWatchNote(info *VideoInfo, material watchMaterial, sum *Summary) string {
	if info == nil || sum == nil {
		return ""
	}
	// 笔记必须建立在真的看过/读到内容上：只靠标题/简介/评论不写"学习笔记"。
	if material.subtitleLines() == 0 && !material.hasVision() {
		return ""
	}
	// 既然用户已经明确要求学习，模型没写出 note 也不能留空：
	// 用它自己给的总结和要点拼一份最小笔记，保证"要求了就一定有文档"。
	note := strings.TrimSpace(sum.Note)
	if note == "" {
		note = fallbackWatchNote(sum)
	}
	if note == "" {
		return ""
	}
	w.stateMu.Lock()
	enabled := w.learnNotes
	box := w.lifeSandbox
	w.stateMu.Unlock()
	if !enabled {
		return ""
	}
	if box == nil {
		logger.Sugar.Debugw("[心灵] 没有家目录沙箱，视频笔记先不落盘", "bvid", info.BVID)
		return ""
	}

	base := fmt.Sprintf("%s-%s-%s", time.Now().Format("2006-01-02"), noteFilePart(info.Title, 28), noteFilePart(info.BVID, 16))
	base = strings.Trim(base, "-")
	if base == "" {
		base = info.BVID
	}
	dir := dirLifeNotes + "/视频笔记"
	noteRel := fmt.Sprintf("%s/%s.md", dir, base)
	subsRel := fmt.Sprintf("%s/%s-字幕.md", dir, base)

	if material.Subtitles != nil && len(material.Subtitles.Lines) > 0 {
		var b strings.Builder
		fmt.Fprintf(&b, "# 《%s》字幕原文\n\n", cleanText(info.Title, 120))
		fmt.Fprintf(&b, "- 视频：%s\n- UP 主：%s\n- 字幕轨道：%s（%s）\n- 抓取时间：%s\n\n",
			info.URL, cleanText(info.OwnerName, 60), material.Subtitles.LAN, material.Subtitles.LANDoc,
			time.Now().Format("2006-01-02 15:04"))
		for _, l := range material.Subtitles.Lines {
			fmt.Fprintf(&b, "[%s] %s\n", mmss(l.From), l.Text)
		}
		if _, _, err := box.WriteText(subsRel, b.String(), false); err != nil {
			logger.Sugar.Warnw("[心灵] 字幕原文没写成", "bvid", info.BVID, "error", err)
			subsRel = ""
		}
	}

	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n", noteTitleOr(info, sum))
	fmt.Fprintf(&b, "- 来源：[%s](%s)\n", cleanText(info.Title, 120), info.URL)
	fmt.Fprintf(&b, "- UP 主：%s\n", cleanText(info.OwnerName, 60))
	fmt.Fprintf(&b, "- 看完时间：%s\n", time.Now().Format("2006-01-02 15:04"))
	if len(sum.Tags) > 0 {
		fmt.Fprintf(&b, "- 标签：%s\n", strings.Join(sum.Tags, "、"))
	}
	fmt.Fprintf(&b, "- BVID：%s\n\n", info.BVID)
	if summary := strings.TrimSpace(sum.Summary); summary != "" {
		b.WriteString("## 我的总结\n\n" + summary + "\n\n")
	}
	if len(sum.KeyPoints) > 0 {
		b.WriteString("## 内容要点\n\n")
		for _, p := range sum.KeyPoints {
			b.WriteString("- " + p + "\n")
		}
		b.WriteString("\n")
	}
	b.WriteString("## 学习笔记\n\n" + note + "\n\n")
	if feeling := strings.TrimSpace(sum.Feeling); feeling != "" {
		b.WriteString("## 我的感受\n\n" + feeling + "\n")
	}
	if subsRel != "" {
		name := strings.TrimPrefix(subsRel, dir+"/")
		b.WriteString("\n> 台词原文：[" + name + "](" + name + ")\n")
	}

	if _, _, err := box.WriteText(noteRel, b.String(), false); err != nil {
		logger.Sugar.Warnw("[心灵] 视频笔记没写成", "bvid", info.BVID, "path", noteRel, "error", err)
		return ""
	}
	logger.Sugar.Infow("[心灵] 视频笔记已写成", "bvid", info.BVID, "path", noteRel, "subtitles", material.subtitleLines())
	return noteRel
}

// fallbackWatchNote 模型没按 schema 写 note 时的最小笔记：总结 + 要点。
// 只在用户明确要求学习时走到这里，所以不能因为模型漏字段就什么都不写。
func fallbackWatchNote(sum *Summary) string {
	var b strings.Builder
	if s := strings.TrimSpace(sum.Summary); s != "" {
		b.WriteString("## 我的总结\n\n" + s + "\n\n")
	}
	if len(sum.KeyPoints) > 0 {
		b.WriteString("## 内容要点\n\n")
		for _, p := range sum.KeyPoints {
			if c := strings.TrimSpace(p); c != "" {
				b.WriteString("- " + c + "\n")
			}
		}
	}
	return strings.TrimSpace(b.String())
}

func noteTitleOr(info *VideoInfo, sum *Summary) string {
	if t := strings.TrimSpace(sum.NoteTitle); t != "" {
		return cleanText(t, 40)
	}
	t := strings.TrimSpace(info.Title)
	if t == "" {
		t = "看视频笔记"
	}
	return cleanText(t, 40)
}

// noteFilePart 让标题能安全地当文件名：保留中英文/数字/下划线/短横线，其余去掉。
func noteFilePart(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	var b strings.Builder
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsNumber(r) || r == '-' || r == '_' {
			b.WriteRune(r)
		}
		if maxRunes > 0 && len([]rune(b.String())) >= maxRunes {
			break
		}
	}
	out := strings.Trim(b.String(), "-_")
	if out == "" {
		return ""
	}
	if maxRunes > 0 {
		r := []rune(out)
		if len(r) > maxRunes {
			out = string(r[:maxRunes])
		}
	}
	return out
}
