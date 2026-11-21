package psyche

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"
)

// 项目会话的 git 检查点：每个功能一个 commit，改坏能退回上一个 commit。
// 只允许固定动作，不接收任意 git 子命令；cwd 就是项目根，不碰别的项目。
const gitIgnoreContent = `tmp/
node_modules/
dist/
build/
.DS_Store
`

func gitReady() bool {
	_, err := lookPath("git.exe", "git")
	return err == nil
}

func isGitRepo(box *Sandbox) bool {
	if box == nil {
		return false
	}
	abs, err := box.Resolve(".git")
	if err != nil {
		return false
	}
	info, serr := os.Stat(abs)
	return serr == nil && info.IsDir()
}

func gitRun(ctx context.Context, box *Sandbox, args ...string) (string, error) {
	tool, err := lookPath("git.exe", "git")
	if err != nil {
		return "", fmt.Errorf("机器上没有 git")
	}
	out, cerr := runCommand(ctx, 120*time.Second, box.home, tool, args...)
	if cerr != nil {
		return truncateCheckOutput(out, 4000), fmt.Errorf("git 命令失败")
	}
	return truncateCheckOutput(out, 4000), nil
}

// ensureGitRepo 给项目建一个 git 仓库和初始 commit；已经有仓库就跳过。
func ensureGitRepo(ctx context.Context, box *Sandbox) error {
	if !gitReady() || box == nil || isGitRepo(box) {
		return nil
	}
	if _, err := gitRun(ctx, box, "init"); err != nil {
		return err
	}
	if _, _, err := box.WriteText(".gitignore", gitIgnoreContent, false); err != nil {
		return err
	}
	if _, err := gitRun(ctx, box, "add", "-A"); err != nil {
		return err
	}
	status, err := gitRun(ctx, box, "status", "--porcelain")
	if err != nil {
		return err
	}
	if strings.TrimSpace(status) == "" {
		return nil
	}
	_, err = gitRun(ctx, box, "-c", "user.name=YaraFlow", "-c", "user.email=yaraflow@local",
		"commit", "-m", "init project")
	return err
}

// commitProject 把当前改动提交成一个检查点，返回 show --stat 的摘要。
func commitProject(ctx context.Context, box *Sandbox, message string) ([]string, error) {
	if !gitReady() || box == nil || !isGitRepo(box) {
		return nil, fmt.Errorf("这个项目还没有 git 仓库")
	}
	if _, err := gitRun(ctx, box, "add", "-A"); err != nil {
		return nil, err
	}
	status, err := gitRun(ctx, box, "status", "--porcelain")
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(status) == "" {
		return nil, nil
	}
	msg := cleanText(message, 80)
	if msg == "" {
		msg = "checkpoint"
	}
	if _, err := gitRun(ctx, box, "-c", "user.name=YaraFlow", "-c", "user.email=yaraflow@local",
		"commit", "-m", msg); err != nil {
		return nil, err
	}
	show, err := gitRun(ctx, box, "show", "--stat", "--oneline", "HEAD")
	if err != nil {
		return nil, err
	}
	return statLines(show), nil
}

// gitCheckpoint 处理模型主动调用的 git 动作。
func (r *WorkRunner) gitCheckpoint(ctx context.Context, box *Sandbox, action, message, title string) (string, bool) {
	if !gitReady() || box == nil || !isGitRepo(box) {
		return "这个项目还没有 git 仓库", false
	}
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "status":
		out, err := gitRun(ctx, box, "status", "--short")
		if err != nil {
			return out, false
		}
		if strings.TrimSpace(out) == "" {
			return "工作区是干净的，没有未提交的改动", true
		}
		return "未提交的改动：\n" + out, true
	case "diff":
		stat, err := gitRun(ctx, box, "diff", "--stat")
		if err != nil {
			return stat, false
		}
		body, _ := gitRun(ctx, box, "diff", "-U1")
		if strings.TrimSpace(stat) == "" && strings.TrimSpace(body) == "" {
			return "没有未提交的改动", true
		}
		return "改动统计：\n" + stat + "\n\n差异（截断）：\n" + body, true
	case "log":
		out, err := gitRun(ctx, box, "log", "--oneline", "-5")
		if err != nil {
			return out, false
		}
		return "最近提交：\n" + out, true
	case "commit":
		msg := cleanText(message, 80)
		if msg == "" {
			msg = "task: " + cleanText(title, 60)
		}
		changes, err := commitProject(ctx, box, msg)
		if err != nil {
			return err.Error(), false
		}
		if len(changes) == 0 {
			return "没有需要提交的改动", true
		}
		return "已提交检查点：\n" + strings.Join(changes, "\n"), true
	case "rollback":
		out, err := gitRun(ctx, box, "reset", "--hard", "HEAD")
		if err != nil {
			return out, false
		}
		log, _ := gitRun(ctx, box, "log", "--oneline", "-1")
		return "已退回上一个 commit：\n" + log + "\n" + out, true
	}
	return "action 只能是 status / diff / log / commit / rollback", false
}

func statLines(out string) []string {
	var lines []string
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		lines = append(lines, truncateRunes(line, 120))
		if len(lines) >= 4 {
			break
		}
	}
	return lines
}

// autoCommitProject 会话结束时自动留一个检查点；没有改动就什么都不做。
func autoCommitProject(ctx context.Context, box *Sandbox, taskID int64, title string) ([]string, string) {
	if !gitReady() || box == nil || !isGitRepo(box) {
		return nil, ""
	}
	msg := fmt.Sprintf("task #%d: %s", taskID, cleanText(title, 60))
	changes, err := commitProject(ctx, box, msg)
	if err != nil {
		return nil, ""
	}
	if len(changes) == 0 {
		return nil, ""
	}
	return changes, strings.Join(changes, "；")
}
