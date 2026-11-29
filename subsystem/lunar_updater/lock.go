package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

type lockInfo struct {
	PID       int    `json:"pid"`
	Role      string `json:"role"`
	StartedAt string `json:"started_at"`
}

func lockDir(root string) string {
	return filepath.Join(updateRoot(root), "locks")
}

func lockPath(root string) string {
	return filepath.Join(lockDir(root), "updater.lock")
}

// acquireUpdaterLock 单实例锁：创建失败时检查是否为陈旧锁（进程已退出或心跳过期）。
func acquireUpdaterLock(root string) (func(), error) {
	if err := os.MkdirAll(lockDir(root), 0o755); err != nil {
		return nil, fmt.Errorf("创建锁目录失败: %w", err)
	}
	path := lockPath(root)
	for attempt := 0; attempt < 2; attempt++ {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err == nil {
			info := lockInfo{PID: os.Getpid(), Role: "updater", StartedAt: time.Now().Format(time.RFC3339)}
			data, _ := json.Marshal(info)
			_, _ = f.Write(data)
			_ = f.Close()
			return func() {
				_ = os.Remove(path)
			}, nil
		}
		if !os.IsExist(err) {
			return nil, fmt.Errorf("创建更新器锁失败: %w", err)
		}
		if !staleLock(path) {
			return nil, fmt.Errorf("另一个更新器正在运行（锁: %s）", path)
		}
		_ = os.Remove(path)
	}
	return nil, fmt.Errorf("无法获取更新器锁: %s", path)
}

func staleLock(path string) bool {
	info, err := os.Stat(path)
	if err != nil {
		return true
	}
	if time.Since(info.ModTime()) > lockStaleAfter {
		return true
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	var li lockInfo
	if json.Unmarshal(data, &li) != nil || li.PID <= 0 {
		return false
	}
	return !pidAlive(li.PID)
}

// heartbeatLoop 长时间安装时刷新锁文件时间，避免被误判为陈旧锁。
func heartbeatLoop(path string, stop <-chan struct{}) {
	t := time.NewTicker(lockHeartbeat)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case <-t.C:
			_ = touch(path)
		}
	}
}

func pidText(pid int) string { return strconv.Itoa(pid) }
