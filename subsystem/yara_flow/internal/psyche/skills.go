package psyche

import (
	"sort"
	"strings"
)

// 模式库（skills）：不是把一大本手册塞进提示词，而是按触发词挑 0-2 条经验。
// 目录：agent_home/office/skills/<name>/SKILL.md
// 格式：
//
//	---
//	name: go-cli
//	triggers: go, cli, 命令行
//	---
//	什么时候用、步骤、坑、怎么验证
type skillDoc struct {
	Name     string
	Triggers []string
	Body     string
	Score    int
}

// loadSkillHint 从家目录的 skills/ 里挑和这次需求相关的经验，最多 2 条。
func (r *WorkRunner) loadSkillHint(objective string) string {
	if r.box == nil || strings.TrimSpace(objective) == "" {
		return ""
	}
	entries, err := r.box.ListDir(dirOfficeSkills, 50)
	if err != nil {
		return ""
	}
	lower := strings.ToLower(objective)
	var hits []skillDoc
	for _, e := range entries {
		if !e.Dir {
			continue
		}
		raw, rerr := r.box.ReadText(e.Path+"/SKILL.md", 4000)
		if rerr != nil {
			continue
		}
		doc := parseSkillDoc(raw)
		if len(doc.Triggers) == 0 {
			continue
		}
		score := 0
		for _, t := range doc.Triggers {
			if t = strings.ToLower(strings.TrimSpace(t)); t != "" && strings.Contains(lower, t) {
				score++
			}
		}
		if score == 0 {
			continue
		}
		doc.Score = score
		hits = append(hits, doc)
	}
	if len(hits) == 0 {
		return ""
	}
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].Score != hits[j].Score {
			return hits[i].Score > hits[j].Score
		}
		return hits[i].Name < hits[j].Name
	})
	var b strings.Builder
	b.WriteString("可参考的经验（不是命令，按需用；和这次无关就忽略）：\n")
	for i, h := range hits {
		if i >= 2 {
			break
		}
		b.WriteString("## " + h.Name + "\n")
		b.WriteString(truncateRunes(strings.TrimSpace(h.Body), 1000) + "\n")
	}
	return strings.TrimSpace(b.String())
}

func parseSkillDoc(raw string) skillDoc {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	var doc skillDoc
	text := strings.TrimSpace(raw)
	if strings.HasPrefix(text, "---") {
		parts := strings.SplitN(text, "---", 3)
		if len(parts) >= 3 {
			front := parts[1]
			doc.Body = parts[2]
			for _, line := range strings.Split(front, "\n") {
				k, v, ok := strings.Cut(line, ":")
				if !ok {
					continue
				}
				key := strings.ToLower(strings.TrimSpace(k))
				val := strings.TrimSpace(v)
				switch key {
				case "name":
					doc.Name = strings.Trim(val, `"'`)
				case "triggers":
					val = strings.Trim(val, "[]")
					for _, t := range strings.FieldsFunc(val, func(r rune) bool {
						return r == ',' || r == '，' || r == '|' || r == ' '
					}) {
						if t = strings.Trim(strings.TrimSpace(t), `"'`); t != "" {
							doc.Triggers = append(doc.Triggers, t)
						}
					}
				}
			}
		}
	}
	if doc.Name == "" {
		doc.Name = "经验"
	}
	doc.Body = strings.TrimSpace(doc.Body)
	return doc
}
