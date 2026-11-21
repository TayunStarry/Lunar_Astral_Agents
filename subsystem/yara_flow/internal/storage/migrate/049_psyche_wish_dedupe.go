package migrate

import (
	"database/sql"
	"regexp"
	"strings"
	"time"
	"unicode"
)

// 心灵：把早期反复"新建"出来的同义愿望合并成一条。
// 只跑一次：保留每组里最早的愿望，合并最新进展，其余标成 dropped。
func init() {
	Register(Migration{
		Version:     49,
		Description: "心灵: 合并重复愿望",
		Up:          mergeDuplicateWishes,
	})
}

type wishDedupeRow struct {
	id        int64
	title     string
	status    string
	progress  string
	detail    string
	updatedAt int64
}

type wishDedupeGroup struct {
	canonical wishDedupeRow
	members   []wishDedupeRow
}

func mergeDuplicateWishes(tx *sql.Tx) error {
	rows, err := tx.Query(`
		SELECT id, title, status, progress, detail, updated_at
		FROM psyche_wishes
		ORDER BY id ASC`)
	if err != nil {
		return err
	}
	var list []wishDedupeRow
	for rows.Next() {
		var r wishDedupeRow
		if err := rows.Scan(&r.id, &r.title, &r.status, &r.progress, &r.detail, &r.updatedAt); err != nil {
			rows.Close()
			return err
		}
		list = append(list, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	var groups []*wishDedupeGroup
	for _, r := range list {
		var g *wishDedupeGroup
		for _, it := range groups {
			for _, m := range it.members {
				if wishTitleSimilar(m.title, r.title) {
					g = it
					break
				}
			}
			if g != nil {
				break
			}
		}
		if g == nil {
			g = &wishDedupeGroup{canonical: r}
			groups = append(groups, g)
		}
		g.members = append(g.members, r)
	}

	now := time.Now().Unix()
	for _, g := range groups {
		if len(g.members) < 2 {
			continue
		}
		progress := strings.TrimSpace(g.canonical.progress)
		newest := int64(-1)
		for _, r := range g.members {
			if p := strings.TrimSpace(r.progress); p != "" && r.updatedAt >= newest {
				progress = p
				newest = r.updatedAt
			}
		}
		detail := strings.TrimSpace(g.canonical.detail)
		if detail == "" {
			for _, r := range g.members {
				if d := strings.TrimSpace(r.detail); d != "" {
					detail = d
					break
				}
			}
		}
		status := g.canonical.status
		if status != "done" && status != "dropped" {
			status = "active"
		}
		if _, err := tx.Exec(`
			UPDATE psyche_wishes SET status=?, progress=?, detail=?, updated_at=? WHERE id=?`,
			status, progress, detail, now, g.canonical.id); err != nil {
			return err
		}
		for _, r := range g.members[1:] {
			if _, err := tx.Exec(`
				UPDATE psyche_wishes SET status='dropped', updated_at=? WHERE id=?`,
				now, r.id); err != nil {
				return err
			}
		}
	}
	return nil
}

var wishDedupeNoise = []string{
	"开发", "做一个", "一个", "这个", "那个", "的",
	"核心", "功能", "模块", "实现", "插件", "版本", "项目", "系统",
}

// v1.0 / v2 这类版本号不该影响"是不是同一件事"的判断。
var wishDedupeVersionRe = regexp.MustCompile(`(?i)v\d+(?:\.\d+)*`)

func wishTitleKey(s string) string {
	s = wishDedupeVersionRe.ReplaceAllString(strings.TrimSpace(s), "")
	s = strings.ToLower(s)
	for _, n := range wishDedupeNoise {
		s = strings.ReplaceAll(s, n, "")
	}
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', unicode.Is(unicode.Han, r):
			b.WriteRune(r)
		}
	}
	return b.String()
}

func wishTitleSimilar(a, b string) bool {
	ka, kb := wishTitleKey(a), wishTitleKey(b)
	if ka == "" || kb == "" {
		return false
	}
	if ka == kb {
		return true
	}
	short, long := ka, kb
	if len([]rune(short)) > len([]rune(long)) {
		short, long = long, short
	}
	if len([]rune(short)) >= 6 && strings.Contains(long, short) {
		return true
	}
	sa, sb := wishBigrams(ka), wishBigrams(kb)
	if len(sa) == 0 || len(sb) == 0 {
		return false
	}
	inter := 0
	for g := range sa {
		if sb[g] {
			inter++
		}
	}
	denom := len(sa)
	if len(sb) < denom {
		denom = len(sb)
	}
	return float64(inter)/float64(denom) >= 0.8
}

func wishBigrams(s string) map[string]bool {
	r := []rune(s)
	out := make(map[string]bool, len(r))
	for i := 0; i+1 < len(r); i++ {
		out[string(r[i:i+2])] = true
	}
	return out
}
