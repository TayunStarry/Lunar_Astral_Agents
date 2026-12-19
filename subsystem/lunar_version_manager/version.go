package main

import (
	"strconv"
	"strings"
	"time"
)

// ==== 版本比较与建议 ====

const (
	relationNewer   = "newer"
	relationSame    = "same"
	relationOlder   = "older"
	relationUnknown = "unknown"
)

// defaultTag 生成默认版本号（vYY.MMDD.HHmm）。
func defaultTag() string {
	return time.Now().Format("v06.0102.1504")
}

// normalizeTag 把 v2026.11.22-1230 形式的 tag 归一到 26.1122.1230。
func normalizeTag(tag string) string {
	raw := strings.TrimSpace(tag)
	raw = strings.TrimPrefix(raw, "beta-")
	raw = strings.TrimPrefix(raw, "dev-")
	raw = strings.TrimPrefix(raw, "v")
	if t, err := time.Parse("2006.01.02-1504", raw); err == nil {
		return t.Format("06.0102.1504")
	}
	return raw
}

// CompareTagNatural 按数字段自然序比较两个 tag，返回 -1 / 0 / 1。
func CompareTagNatural(a, b string) int {
	pa := tagTokens(normalizeTag(a))
	pb := tagTokens(normalizeTag(b))
	n := len(pa)
	if len(pb) < n {
		n = len(pb)
	}
	for i := 0; i < n; i++ {
		na, aNum := strconv.Atoi(pa[i])
		nb, bNum := strconv.Atoi(pb[i])
		if aNum == nil && bNum == nil {
			if na < nb {
				return -1
			}
			if na > nb {
				return 1
			}
			continue
		}
		if pa[i] < pb[i] {
			return -1
		}
		if pa[i] > pb[i] {
			return 1
		}
	}
	switch {
	case len(pa) < len(pb):
		return -1
	case len(pa) > len(pb):
		return 1
	}
	return 0
}

func tagTokens(tag string) []string {
	tag = strings.TrimPrefix(strings.TrimSpace(tag), "v")
	var out []string
	cur := strings.Builder{}
	curDigit := false
	flush := func() {
		if cur.Len() > 0 {
			out = append(out, cur.String())
			cur.Reset()
		}
	}
	for _, r := range tag {
		switch {
		case r >= '0' && r <= '9':
			if cur.Len() > 0 && !curDigit {
				flush()
			}
			curDigit = true
			cur.WriteRune(r)
		case r == '.' || r == '-' || r == '_' || r == '+' || r == ' ':
			flush()
			curDigit = false
		default:
			if cur.Len() > 0 && curDigit {
				flush()
			}
			curDigit = false
			cur.WriteRune(r)
		}
	}
	flush()
	return out
}

// VersionRelation 返回目标相对当前版本的关系。
func VersionRelation(current, target string) string {
	if current == "" || target == "" {
		return relationUnknown
	}
	switch CompareTagNatural(current, target) {
	case 0:
		return relationSame
	case -1:
		return relationNewer
	default:
		return relationOlder
	}
}

func relationLabel(relation string) string {
	switch relation {
	case relationNewer:
		return "可升级"
	case relationSame:
		return "重装"
	case relationOlder:
		return "降级"
	}
	return "未知"
}

// suggestVersion 基于版本信标或当前时间生成新 tag（含通道前缀）。
func suggestVersion(root string, ch *ChannelConfig) string {
	prefix := "v"
	if ch != nil && ch.TagPrefix != "" {
		prefix = ch.TagPrefix
	}
	cur := currentAppVersion(root)
	body := strings.TrimPrefix(cur, "beta-v")
	body = strings.TrimPrefix(body, "dev-v")
	body = strings.TrimPrefix(body, "v")
	if body != "" && !strings.ContainsAny(body, `/\: `) && !strings.Contains(body, "..") {
		if t, err := time.Parse("06.0102.1504", body); err == nil {
			return prefix + t.Add(time.Minute).Format("06.0102.1504")
		}
		return prefix + body
	}
	return prefix + time.Now().Format("06.0102.1504")
}

// validateVersion 校验版本号字符集，并提示通道前缀不匹配。
func validateVersion(version string, ch *ChannelConfig) error {
	v := strings.TrimSpace(version)
	if v == "" {
		return errEmptyVersion
	}
	if strings.ContainsAny(v, `/\: `) || strings.Contains(v, "..") {
		return errBadVersion
	}
	if ch != nil && ch.TagPrefix != "" && !strings.HasPrefix(v, ch.TagPrefix) {
		return errChannelPrefix{v: v, id: ch.ID, prefix: ch.TagPrefix}
	}
	return nil
}

type errString string

func (e errString) Error() string { return string(e) }

const (
	errEmptyVersion = errString("版本号不能为空")
	errBadVersion   = errString("版本号包含非法字符（不允许空格、斜杠、冒号或 ..）")
)

type errChannelPrefix struct {
	v, id, prefix string
}

func (e errChannelPrefix) Error() string {
	return "版本 " + e.v + " 不属于通道 " + e.id + "（应以 " + e.prefix + " 开头）"
}
