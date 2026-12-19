package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

// ==== 发布说明：手写 notes + git 变更 + 包信息表 ====

func generateReleaseNotes(ctx context.Context, cfg *ReleaseConfig, root string, b *BuildResult) string {
	var sb strings.Builder

	manual := readManualNotes(root, cfg.NotesDir, b.Version)
	if manual != "" {
		sb.WriteString(manual)
		sb.WriteString("\n\n")
	}

	// git 变更
	if changes := gitChangesSinceLastRelease(root, cfg, b.Version, cfg.Storage.KeepVersions); changes != "" {
		sb.WriteString("### 变更\n\n")
		sb.WriteString(changes)
		sb.WriteString("\n\n")
	}

	// 包信息表
	sb.WriteString("### 包信息\n\n")
	sb.WriteString("| 类型 | 版本 | 文件数 | 原始体积 | 分卷 | 体积 |\n")
	sb.WriteString("| --- | --- | --- | --- | --- | --- |\n")
	fmt.Fprintf(&sb, "| %s | %s | %d | %s | %d | %s |\n",
		kindLabel(b.Kind), b.Version, b.Files, humanBytes(b.Bytes), len(b.Volumes), humanBytes(archiveBytes(b)))

	sb.WriteString("\n### 下载与运行库说明\n\n")
	fmt.Fprintf(&sb, "- 分卷共 %d 个，请全部下载到同一目录后解压 `%s.7z.001`\n", len(b.Volumes), assetPrefix(b.Kind, b.Version))
	sb.WriteString("- 版本管理器「版本更新」页可直接下载并安装\n")
	sb.WriteString("- Gitee 仅分发可执行文件层；推理引擎 DLL 与 Priori-Routing 先验路由模型由 ModelScope 提供：\n")
	fmt.Fprintf(&sb, "  %s\n", runtimeModelHomepage)
	return sb.String()
}

func archiveBytes(b *BuildResult) int64 {
	var n int64
	for _, v := range b.Volumes {
		n += v.Size
	}
	return n
}

// readManualNotes 读取手写发布说明：按版本 tag，其次按通道默认文件，最后取目录最新 .md。
func readManualNotes(root, notesDir, version string) string {
	dir := filepath.Join(root, filepath.FromSlash(notesDir))
	candidates := []string{
		filepath.Join(dir, version+".md"),
	}
	if entries, err := os.ReadDir(dir); err == nil {
		var names []string
		for _, e := range entries {
			if !e.IsDir() && strings.HasSuffix(strings.ToLower(e.Name()), ".md") {
				names = append(names, e.Name())
			}
		}
		sort.Strings(names)
		for i := len(names) - 1; i >= 0; i-- {
			candidates = append(candidates, filepath.Join(dir, names[i]))
		}
	}
	for i, p := range candidates {
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		text := strings.TrimSpace(string(data))
		if text == "" {
			continue
		}
		// 只有首选项（精确命名的版本 notes）或唯一的手写文件可直接使用
		if i == 0 || len(candidates) == 1 {
			return text
		}
		return text
	}
	return ""
}

// gitChangesSinceLastRelease 读取上一次同通道发布以来的提交摘要；失败返回空串。
func gitChangesSinceLastRelease(root string, cfg *ReleaseConfig, version string, keepVersions int) string {
	prev := previousTagForRelease(root, cfg, version, keepVersions)
	args := []string{"log", "--no-merges", "--pretty=format:- %s (%h)", "-n", "40"}
	if prev != "" {
		args = append(args, prev+"..HEAD")
	}
	cmd := exec.Command("git", args...)
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	var keep []string
	for _, l := range lines {
		l = strings.TrimSpace(l)
		if l != "" {
			keep = append(keep, l)
		}
		if len(keep) >= 20 {
			break
		}
	}
	return strings.Join(keep, "\n")
}

func previousTagForRelease(root string, cfg *ReleaseConfig, version string, keepVersions int) string {
	ch := cfg.effectiveChannel()
	ctx := context.Background()
	releases, err := fetchReleases(ctx, cfg, ch)
	if err == nil {
		var better string
		for _, r := range releases {
			if CompareTagNatural(r.Tag, version) < 0 {
				if better == "" || CompareTagNatural(r.Tag, better) > 0 {
					better = r.Tag
				}
			}
		}
		if better != "" {
			return better
		}
	}
	// 回退：对比上次构建账本里的上一个同通道版本
	led, err := loadLedger(root)
	if err != nil || led == nil {
		return ""
	}
	var better string
	for _, b := range led.Builds {
		if b.Channel != ch.ID || b.Version == version {
			continue
		}
		if CompareTagNatural(b.Version, version) < 0 {
			if better == "" || CompareTagNatural(b.Version, better) > 0 {
				better = b.Version
			}
		}
	}
	return better
}
