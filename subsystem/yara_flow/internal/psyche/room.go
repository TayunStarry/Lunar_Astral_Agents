package psyche

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// roomSnapshot 生成"房间现状"：她写过哪些文件、最近任务做到哪、哪些还卡着。
// 只给索引（文件名/大小/时间/首行标题），不给正文；正文仍由执行器按需 read_file。
// 没有这段时，她会写"结合最近的笔记"，却不知道该读哪一份，执行器只能瞎搜。
func (w *Watcher) roomSnapshot() string {
	w.stateMu.Lock()
	box := w.lifeSandbox
	w.stateMu.Unlock()
	if box == nil {
		return ""
	}

	var notes, loose []FileEntry
	if list, err := box.ListDir(dirLifeNotes, 50); err == nil {
		for _, e := range list {
			if !e.Dir {
				notes = append(notes, e)
			}
		}
	}
	if list, err := box.ListDir("", 50); err == nil {
		for _, e := range list {
			if !e.Dir && isNoteName(e.Name) {
				loose = append(loose, e)
			}
		}
	}

	var b strings.Builder
	fmt.Fprintf(&b, "（%s）\n", time.Now().Format("01-02 15:04"))

	// 愿望续接放在最前面：整段房间快照有 1800 字上限，按原顺序（笔记→项目→愿望→任务）
	// 时，长期项目一多就会把"上次做到哪"截掉，下一次思考只能从头再来。
	// 先给愿望本身 + 上次做到哪、写了哪些文件、下一步，再给文件索引。
	if wishes, err := w.store.ActiveWishes(5); err == nil && len(wishes) > 0 {
		b.WriteString("愿望和上次做到哪：\n")
		for _, wv := range wishes {
			b.WriteString("· " + wishCardLine(w.store, wv) + "\n")
		}
	}

	// 上一轮被拦住的事：告诉模型"别再重复"，并给出唯一正确的下一步。
	// 以前这段完全看不到，她只能每半小时再试一遍同一个派不出去的任务。
	if hint := w.lastBlockedHint(time.Now()); hint != "" {
		b.WriteString("上一轮想做但被拦住了：" + hint + "\n")
		if strings.Contains(hint, "暂停") {
			b.WriteString("（愿望是停着的：真想继续就先用 wish 动作 resume，不想继续就换一件别的事；不要重复派同一个任务。）\n")
		} else {
			b.WriteString("（换个做法，或者先做别的；不要原样再来一次。）\n")
		}
	}

	if tasks, err := w.store.Tasks("", 6); err == nil && len(tasks) > 0 {
		b.WriteString("最近做过的：\n")
		for _, t := range tasks {
			line := formatTaskCardLine(t)
			if line != "" {
				b.WriteString("· " + line + "\n")
			}
		}
	}

	if len(notes) == 0 && len(loose) == 0 {
		b.WriteString(dirLifeNotes + "/ 里还什么都没有。\n")
	} else {
		writeEntryList(&b, dirLifeNotes+"/", notes, 10, box)
		if len(loose) > 0 {
			writeEntryList(&b, "根目录（旧文件）", loose, 4, box)
		}
	}

	if projs, err := box.ListDir(dirLifeProjects, 20); err == nil && len(projs) > 0 {
		b.WriteString("她自己的项目（" + dirLifeProjects + "/，每个项目一个目录）：\n")
		shown := 0
		for _, e := range projs {
			if !e.Dir {
				continue
			}
			if shown >= 5 {
				b.WriteString("· …\n")
				break
			}
			b.WriteString("· " + projectCardLine(box, e.Path) + "\n")
			shown++
		}
	}
	return truncateRunes(strings.TrimSpace(b.String()), 1800)
}

// wishCardLine 把"愿望 + 上次那件任务"压成一行人话，给下一次思考接着做。
func wishCardLine(st *Store, wv Wish) string {
	line := fmt.Sprintf("#%d %s", wv.ID, cleanText(wv.Title, 30))
	if p := cleanText(wv.Progress, 50); p != "" {
		line += "（上次结果：" + p + "）"
	}
	if dir := cleanText(wv.Direction, 40); dir != "" {
		line += "（下一轮方向：" + dir + "）"
	}
	prev, err := st.LastTaskByWish(wv.ID)
	if err != nil || prev == nil {
		return line
	}
	card := ParseResultCard(prev.Verdict)
	verdict := card.Verdict
	if verdict == "" {
		verdict = prev.Status
	}
	line += fmt.Sprintf("；上次 #%d %s", prev.ID, verdict)
	if s := cleanText(card.Summary, 80); s != "" {
		line += "：" + s
	}
	if len(card.Artifacts) > 0 {
		line += "；产物：" + strings.Join(resumeArtifactPaths(card.Artifacts, 3), "、")
	}
	if len(card.Missing) > 0 {
		line += "；还欠：" + cleanText(strings.Join(card.Missing, "、"), 50)
	} else if card.Verdict == "partial" && card.NextHint != "" {
		line += "；下次：" + cleanText(card.NextHint, 50)
	}
	return line
}

func writeEntryList(b *strings.Builder, label string, list []FileEntry, max int, box *Sandbox) {
	fmt.Fprintf(b, "%s（%d 个）：\n", label, len(list))
	for i, e := range list {
		if i >= max {
			b.WriteString("· …\n")
			break
		}
		line := fmt.Sprintf("· %s（%s，%s）", e.Path, humanSize(e.Size), time.Unix(e.ModAt, 0).Format("01-02"))
		if h := firstHeading(box, e.Path); h != "" {
			line += "《" + h + "》"
		}
		b.WriteString(line + "\n")
	}
}

// formatTaskCardLine 把一条任务压成一行人话：编号、结论、产物、卡在哪。
func formatTaskCardLine(t WorkTask) string {
	card := ParseResultCard(t.Verdict)
	verdict := card.Verdict
	if verdict == "" {
		verdict = t.Status
	}
	line := fmt.Sprintf("#%d %s", t.ID, verdict)
	if t.WishID > 0 {
		line += fmt.Sprintf("（愿望 #%d）", t.WishID)
	}
	if card.Deliverable != "" {
		line += " → " + card.Deliverable
	} else if t.Title != "" {
		line += " " + cleanText(t.Title, 30)
	}
	// 结果卡里的 summary 才是"做了什么"；只给标题的话，下一次思考只知道名字。
	if s := cleanText(card.Summary, 60); s != "" {
		line += "；结果：" + s
	}
	if len(card.Artifacts) > 0 {
		var names []string
		for i, a := range card.Artifacts {
			if i >= 3 {
				names = append(names, "…")
				break
			}
			names = append(names, a)
		}
		line += "；文件：" + strings.Join(names, "、")
	}
	if len(card.Checks) > 0 {
		line += "；检查：" + strings.Join(card.Checks, "、")
	}
	if len(card.Changes) > 0 {
		n := len(card.Changes)
		if n > 2 {
			n = 2
		}
		line += "；改动：" + cleanText(strings.Join(card.Changes[:n], " / "), 80)
	}
	if card.FailureCode != "" {
		line += "（" + card.FailureCode + "）"
	}
	if card.NextHint != "" && (verdict == "failed" || verdict == "partial" || verdict == "blocked") {
		line += "；下次：" + cleanText(card.NextHint, 50)
	}
	return line
}

// projectCardLine 把项目目录压成一行：目录、愿望号/标题、进度最后一行。
// 心灵只看这一行就知道"哪个心愿对应哪个目录"，不需要翻代码。
func projectCardLine(box *Sandbox, dir string) string {
	line := dir
	if raw, err := box.ReadText(dir+"/project.json", 2000); err == nil {
		var m projectMeta
		if json.Unmarshal([]byte(raw), &m) == nil {
			if m.WishID > 0 {
				line += fmt.Sprintf("（#%d）", m.WishID)
			}
			if m.Title != "" {
				line += " " + cleanText(m.Title, 30)
			}
		}
	}
	if raw, err := box.ReadText(dir+"/PROGRESS.md", 4000); err == nil {
		lines := strings.Split(raw, "\n")
		for i := len(lines) - 1; i >= 0; i-- {
			if s := strings.TrimSpace(lines[i]); s != "" && !strings.HasPrefix(s, "#") {
				line += "；进度：" + cleanText(s, 50)
				break
			}
		}
	}
	return line
}

// firstHeading 读文件开头，取第一行有内容的文字当标题；读不了就返回空。
func firstHeading(box *Sandbox, rel string) string {
	raw, err := box.ReadText(rel, 600)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "---") {
			continue
		}
		line = strings.TrimSpace(strings.TrimLeft(line, "#"))
		if line != "" {
			return cleanText(line, 40)
		}
	}
	return ""
}

// isNoteName 只把看起来像笔记的文件算进房间索引，不把下载物/压缩包混进来。
func isNoteName(name string) bool {
	low := strings.ToLower(name)
	for _, ext := range []string{".md", ".txt", ".json", ".js", ".ts", ".html", ".csv", ".yaml", ".yml", ".go", ".sql"} {
		if strings.HasSuffix(low, ext) {
			return true
		}
	}
	return false
}
