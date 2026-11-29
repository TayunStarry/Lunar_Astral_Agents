package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// releaseNotes 生成发行说明正文：变更分组 + 包表格 + 人工补充。
func releaseNotes(root string, cfg *PublisherConfig, results []*BuildResult, lastTag string) string {
	var b strings.Builder
	ch := cfg.channel()
	version := ""
	for _, r := range results {
		if r != nil {
			version = r.Version
			break
		}
	}
	fmt.Fprintf(&b, "## 星月智能 %s · %s\n\n", version, ch.Name)
	b.WriteString("星月智能（Lunar Astral Agents）纯本地化 AI 智能体平台发布。\n\n")

	manual := readManualNotes(root, cfg, version)
	b.WriteString("### 本次变更\n\n")
	if manual != "" {
		b.WriteString(manual)
		b.WriteString("\n")
	} else {
		b.WriteString(gitChanges(root, lastTag))
	}

	b.WriteString("\n### 发布包\n\n")
	b.WriteString("| 类型 | 版本 | 文件数 | 原始大小 | 分卷 |\n")
	b.WriteString("| --- | --- | ---: | ---: | ---: |\n")
	for _, r := range results {
		if r == nil {
			continue
		}
		fmt.Fprintf(&b, "| %s | %s | %d | %s | %d |\n", kindLabel(r.Kind), r.Version, r.Files, humanBytes(r.Bytes), len(r.Volumes))
	}
	b.WriteString("\n### 附件与校验\n\n")
	for _, r := range results {
		for _, v := range r.Volumes {
			fmt.Fprintf(&b, "- `%s`（%s）\n  SHA-256: `%s`\n", v.Name, humanBytes(v.Size), v.SHA256)
		}
	}
	b.WriteString("\n### 安装\n\n")
	b.WriteString("1. 推荐运行 `Lunar_Updater.exe`，选择本版本更新；更新器会先关闭主程序、校验分卷并保留备份。\n")
	b.WriteString("2. 模型包、整合包体积较大，仅本地交付（网盘），不在线分发。\n")
	b.WriteString("3. 分卷需全部齐备再解压；不要单独覆盖部分文件。\n")
	b.WriteString("\n> 本说明由发布器自动生成；工作区存在未提交改动时会在上方标注。\n")
	return b.String()
}

func kindLabel(kind string) string {
	switch kind {
	case "update":
		return "更新包"
	case "engine":
		return "引擎包"
	case "patch":
		return "补丁包"
	case "model":
		return "模型包"
	case "full":
		return "整合包"
	case "diff":
		return "差分包"
	}
	return kind
}

func readManualNotes(root string, cfg *PublisherConfig, version string) string {
	if version == "" || cfg.NotesDir == "" {
		return ""
	}
	for _, name := range []string{version + ".md", version + "-notes.md"} {
		path := filepath.Join(root, cfg.NotesDir, name)
		data, err := os.ReadFile(path)
		if err == nil && strings.TrimSpace(string(data)) != "" {
			return strings.TrimSpace(string(data))
		}
	}
	return ""
}

func gitChanges(root, lastTag string) string {
	var b strings.Builder
	rangeArg := ""
	if lastTag != "" {
		rangeArg = lastTag + "..HEAD"
	}
	args := []string{"log", "--no-merges", "--pretty=format:%h%x09%s"}
	if rangeArg != "" {
		args = append(args, rangeArg)
	} else {
		args = append(args, "-n", "40")
	}
	out, err := gitOutput(root, args...)
	if err != nil || strings.TrimSpace(out) == "" {
		if rangeArg != "" {
			out, _ = gitOutput(root, "log", "--no-merges", "--pretty=format:%h%x09%s", "-n", "40")
		}
	}
	if strings.TrimSpace(out) == "" {
		b.WriteString("- 本次发布未读取到 Git 提交记录。\n")
	} else {
		groups := map[string][]string{}
		order := []string{"feat", "fix", "perf", "refactor", "docs", "chore", "test", "build", "ci", "other"}
		for _, line := range strings.Split(out, "\n") {
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}
			parts := strings.SplitN(line, "\t", 2)
			hash, subject := parts[0], ""
			if len(parts) == 2 {
				subject = parts[1]
			}
			group := "other"
			if i := strings.IndexAny(subject, ":："); i > 0 {
				prefix := strings.ToLower(strings.TrimSpace(subject[:i]))
				if _, ok := groups[prefix]; ok || contains(order, prefix) {
					group = prefix
					subject = strings.TrimSpace(subject[i+1:])
				}
			}
			groups[group] = append(groups[group], fmt.Sprintf("- %s（`%s`）", subject, hash))
		}
		for _, g := range order {
			items := groups[g]
			if len(items) == 0 {
				continue
			}
			fmt.Fprintf(&b, "\n**%s**\n\n", groupLabel(g))
			for _, it := range items {
				b.WriteString(it)
				b.WriteString("\n")
			}
		}
	}
	status, _ := gitOutput(root, "status", "--porcelain")
	if strings.TrimSpace(status) != "" {
		b.WriteString("\n> 工作区存在未提交改动，本次构建可能包含未入库内容：\n")
		lines := strings.Split(strings.TrimSpace(status), "\n")
		if len(lines) > 10 {
			lines = lines[:10]
		}
		for _, l := range lines {
			b.WriteString("> - `")
			b.WriteString(strings.TrimSpace(l))
			b.WriteString("`\n")
		}
	}
	return b.String()
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func groupLabel(g string) string {
	switch g {
	case "feat":
		return "新功能"
	case "fix":
		return "修复"
	case "perf":
		return "性能"
	case "refactor":
		return "重构"
	case "docs":
		return "文档"
	case "chore":
		return "杂项"
	case "test":
		return "测试"
	case "build":
		return "构建"
	case "ci":
		return "持续集成"
	}
	return "其他"
}

func gitOutput(root string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = root
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// latestChannelTag 取当前通道下比给定版本旧的最近 tag。
func latestChannelTag(root string, cfg *PublisherConfig, current string) string {
	rels, err := listChannelReleases(cfg)
	if err == nil {
		sort.SliceStable(rels, func(i, j int) bool {
			return parseGiteeTime(rels[i].CreatedAt).After(parseGiteeTime(rels[j].CreatedAt))
		})
		for _, r := range rels {
			if r.TagName == current {
				continue
			}
			if CompareTagNatural(r.TagName, current) < 0 {
				return r.TagName
			}
		}
	}
	out, err := gitOutput(root, "describe", "--tags", "--abbrev=0")
	if err == nil {
		tag := strings.TrimSpace(out)
		if tag != "" && tag != current {
			return tag
		}
	}
	return ""
}

func parseGiteeTime(s string) time.Time {
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05+08:00", "2006-01-02 15:04:05"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t
		}
	}
	return time.Time{}
}
