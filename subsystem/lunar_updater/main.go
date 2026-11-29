package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

func main() {
	var (
		rootFlag    = flag.String("root", "", "程序根目录（默认：更新器所在目录）")
		channelFlag = flag.String("channel", "", "启动通道（stable/beta/dev）")
		listOnly    = flag.Bool("list", false, "仅列出可用更新包后退出")
		showVersion = flag.Bool("version", false, "显示更新器版本")
	)
	flag.Parse()

	if *showVersion {
		fmt.Println("Lunar Updater 1.0.0")
		return
	}

	root, err := resolveRoot(*rootFlag)
	if err != nil {
		fmt.Fprintln(os.Stderr, "定位程序目录失败:", err)
		os.Exit(1)
	}
	if err := initLog(root); err != nil {
		fmt.Fprintln(os.Stderr, "初始化日志失败:", err)
	}
	defer closeLog()
	logf("[INFO] 更新器启动，根目录 %s", root)

	cfg, err := ensureUpdaterConfig(root)
	if err != nil {
		fatal(err)
	}
	backupKeep = cfg.BackupKeep
	if *channelFlag != "" {
		if cfg.channelByID(*channelFlag) == nil {
			fatal(fmt.Errorf("未知通道: %s", *channelFlag))
		}
		cfg.Channel = *channelFlag
	}

	if err := stopRunningMain(root, cfg); err != nil {
		fatal(err)
	}

	unlock, err := acquireUpdaterLock(root)
	if err != nil {
		fatal(err)
	}
	defer unlock()
	stopHeartbeat := make(chan struct{})
	defer close(stopHeartbeat)
	go heartbeatLoop(lockPath(root), stopHeartbeat)

	recovered, err := RecoverOnStart(root)
	if err != nil {
		fatal(err)
	}
	if recovered {
		logf("[WARN] 检测到上次中断的事务，已回滚")
	}

	if *listOnly {
		runList(cfg, root)
		return
	}

	m := newModel(cfg, root)
	p := tea.NewProgram(m, tea.WithAltScreen())
	final, err := p.Run()
	if err != nil {
		fatal(err)
	}
	if fm, ok := final.(model); ok && fm.installed && cfg.RelaunchOnExit {
		mainExe := filepath.Join(root, cfg.ProgramFiles[0])
		logf("[INFO] 安装完成，重新启动主程序: %s", mainExe)
		if err := restartProgram(mainExe, cfg.RestartArgs); err != nil {
			fmt.Fprintln(os.Stderr, "启动主程序失败:", err)
			os.Exit(1)
		}
	}
}

func resolveRoot(flagValue string) (string, error) {
	if flagValue != "" {
		return filepath.Abs(flagValue)
	}
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.Dir(exe), nil
}

func fatal(err error) {
	logf("[ERROR] %v", err)
	fmt.Fprintln(os.Stderr, "错误:", err)
	if logFilePath != "" {
		fmt.Fprintln(os.Stderr, "日志:", logFilePath)
	}
	closeLog()
	os.Exit(1)
}

// stopRunningMain 是更新器启动的第一项动作：确认并终止旧主程序及其子进程。
func stopRunningMain(root string, cfg *ReleaseConfig) error {
	targets, missing := mainProgramTargets(root, cfg)
	for _, m := range missing {
		logf("[WARN] 配置的主程序文件不存在: %s", m)
	}
	if len(targets) == 0 {
		return fmt.Errorf("未在 %s 找到主程序文件（program_files: %v）", root, cfg.ProgramFiles)
	}
	procs, err := runningProgramProcesses(targets)
	if err != nil {
		return fmt.Errorf("检查主程序进程失败: %w", err)
	}
	if len(procs) == 0 {
		logf("[INFO] 未发现正在运行的主程序")
		return nil
	}
	var pids []int
	for _, p := range procs {
		logf("[INFO] 发现主程序进程 PID=%d %s", p.PID, p.Exe)
		pids = append(pids, p.PID)
	}
	grace := time.Duration(cfg.TerminateGraceSeconds) * time.Second
	terminateProcessTree(pids, grace)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if left, _ := runningProgramProcesses(targets); len(left) == 0 {
			return nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	return fmt.Errorf("主程序进程仍在运行，无法继续（请手动结束后重试）")
}

func runList(cfg *ReleaseConfig, root string) {
	ch := cfg.effectiveChannel()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	rels, err := fetchReleases(ctx, cfg, ch)
	if err != nil {
		fatal(err)
	}
	cur := currentVersion(root)
	fmt.Printf("通道 %s · 当前版本 %s\n", ch.Name, orDash(cur))
	for _, rel := range rels {
		if rel.Index == nil {
			continue
		}
		for _, pkg := range rel.Index.Packages {
			if pkg.Kind != "update" {
				continue
			}
			fmt.Printf("%-18s %-12s %-10s %s\n", rel.Index.Version, pkg.Kind, humanBytes(pkg.Bytes), rel.CreatedAt.Format("2006-01-02 15:04"))
		}
	}
}
