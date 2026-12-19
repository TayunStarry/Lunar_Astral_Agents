package main

// ==== 主程序存活判定与启动即关闭 ====
//
// 判定依据只有一条：目标 exe 是否真的有进程在运行。
// 启动时先关闭主程序（LunarHarnessFlash / Lunar_Harness.exe 等 program_files 中的进程），
// 保证安装覆盖与打包读取时 exe/DLL 不被占用；失败则不进入主界面。

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func normalizePath(p string) string {
	return strings.ToLower(filepath.Clean(p))
}

func selfPath() string {
	if exe, err := os.Executable(); err == nil {
		return exe
	}
	return ""
}

func samePath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	fa, errA := os.Stat(a)
	fb, errB := os.Stat(b)
	if errA != nil || errB != nil {
		return false
	}
	return os.SameFile(fa, fb)
}

// mainProgramTargets 从配置中筛出真实存在的目标文件，跳过自身与目录。
func mainProgramTargets(root string, cfg *ReleaseConfig) (targets, missing []string) {
	if cfg == nil {
		return nil, nil
	}
	self := selfPath()
	for _, rel := range cfg.ProgramFiles {
		p, err := safeJoin(root, rel)
		if err != nil {
			continue
		}
		if samePath(p, self) {
			continue
		}
		info, err := os.Stat(p)
		if err != nil || info.IsDir() {
			missing = append(missing, rel)
			continue
		}
		targets = append(targets, p)
	}
	return targets, missing
}

// matchTarget 判断进程可执行文件路径是否命中目标。
func matchTarget(exe string, targets []string) bool {
	if exe == "" {
		return false
	}
	for _, t := range targets {
		if normalizePath(exe) == normalizePath(t) || samePath(exe, t) {
			return true
		}
	}
	return false
}

// stopRunningMain 版本管理器启动的第一项动作：确认并终止主程序及其子进程。
// 返回启动前主程序是否在运行。
func stopRunningMain(root string, cfg *ReleaseConfig) (bool, error) {
	targets, missing := mainProgramTargets(root, cfg)
	for _, m := range missing {
		logf("[WARN] 配置的主程序文件不存在: %s", m)
	}
	if len(targets) == 0 {
		// 所有配置的主程序文件都不存在（例如尚未安装主程序的干净目录）：无可关闭对象
		logf("[WARN] 未找到可关闭的主程序文件（program_files: %v），跳过关闭步骤", cfg.ProgramFiles)
		return false, nil
	}
	procs, err := runningProgramProcesses(targets)
	if err != nil {
		return false, fmt.Errorf("检查主程序进程失败: %w", err)
	}
	if len(procs) == 0 {
		logf("[INFO] 未发现正在运行的主程序")
		return false, nil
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
			return true, nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	return true, fmt.Errorf("主程序进程仍在运行，无法继续（请手动结束后重试）")
}

// ensureMainStopped 在每个安装/构建任务开始前复核主程序是否被重新启动。
func ensureMainStopped(root string, cfg *ReleaseConfig) error {
	targets, _ := mainProgramTargets(root, cfg)
	if len(targets) == 0 {
		return nil
	}
	procs, err := runningProgramProcesses(targets)
	if err != nil {
		return err
	}
	if len(procs) == 0 {
		return nil
	}
	var pids []int
	for _, p := range procs {
		pids = append(pids, p.PID)
	}
	terminateProcessTree(pids, time.Duration(cfg.TerminateGraceSeconds)*time.Second)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if left, _ := runningProgramProcesses(targets); len(left) == 0 {
			return nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	return fmt.Errorf("主程序被重新启动且无法关闭，已中止当前任务")
}
