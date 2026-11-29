package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

const (
	publishDirName   = ".publish"
	publishStateFile = "ledger.json"
	publisherLock    = "publisher.lock"
)

func workRoot(root string) string {
	return filepath.Join(root, publishDirName)
}

func packagesRoot(root string) string {
	return filepath.Join(workRoot(root), "packages")
}

func ledgerPath(root string) string {
	return filepath.Join(workRoot(root), publishStateFile)
}

func selfPath() string {
	if exe, err := os.Executable(); err == nil {
		return exe
	}
	return ""
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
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

func acquirePublisherLock(root string) (func(), error) {
	if err := os.MkdirAll(workRoot(root), 0o755); err != nil {
		return nil, err
	}
	path := filepath.Join(workRoot(root), publisherLock)
	for attempt := 0; attempt < 2; attempt++ {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err == nil {
			data, _ := json.Marshal(map[string]any{"pid": os.Getpid(), "role": "publisher", "started_at": time.Now().Format(time.RFC3339)})
			_, _ = f.Write(data)
			_ = f.Close()
			return func() { _ = os.Remove(path) }, nil
		}
		if !os.IsExist(err) {
			return nil, err
		}
		if !stalePublisherLock(path) {
			return nil, fmt.Errorf("另一个发布器正在运行（锁: %s）", path)
		}
		_ = os.Remove(path)
	}
	return nil, fmt.Errorf("无法获取发布器锁")
}

func stalePublisherLock(path string) bool {
	info, err := os.Stat(path)
	if err != nil {
		return true
	}
	if time.Since(info.ModTime()) > 15*time.Minute {
		return true
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	var v struct {
		PID int `json:"pid"`
	}
	if json.Unmarshal(data, &v) != nil || v.PID <= 0 {
		return false
	}
	return !pidAlive(v.PID)
}

// stopRunningMain 发布器启动即终止主程序，避免 exe/DLL 被占用。
func stopRunningMain(root string, cfg *ReleaseConfig) error {
	targets, missing := mainProgramTargets(root, cfg)
	for _, m := range missing {
		logf("[WARN] 主程序文件不存在: %s", m)
	}
	if len(targets) == 0 {
		return fmt.Errorf("未找到主程序文件（paths.exe: %s）", cfg.Paths.Exe)
	}
	procs, err := runningProgramProcesses(targets)
	if err != nil {
		return fmt.Errorf("检查主程序进程失败: %w", err)
	}
	if len(procs) == 0 {
		return nil
	}
	var pids []int
	for _, p := range procs {
		logf("[INFO] 终止主程序 PID=%d %s", p.PID, p.Exe)
		pids = append(pids, p.PID)
	}
	terminateProcessTree(pids, 15*time.Second)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if left, _ := runningProgramProcesses(targets); len(left) == 0 {
			return nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	return fmt.Errorf("主程序仍在运行，无法继续")
}

func ensureDir(path string) error {
	return os.MkdirAll(path, 0o755)
}

func copyFile(src, dst string) error {
	if err := ensureDir(filepath.Dir(dst)); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := out.ReadFrom(in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
