package main

import (
	"encoding/json"
	"fmt"
	"os"
	"time"
)

type lockInfo struct {
	PID       int    `json:"pid"`
	Role      string `json:"role"`
	StartedAt string `json:"started_at"`
}

const (
	lockHeartbeat  = 2 * time.Minute
	lockStaleAfter = 15 * time.Minute
)

// acquireManagerLock 单实例锁：同一程序根只允许运行一个版本管理器。
func acquireManagerLock(root string) (func(), error) {
	if err := ensureDir(lockDir(root)); err != nil {
		return nil, fmt.Errorf("创建锁目录失败: %w", err)
	}
	path := managerLockPath(root)
	for attempt := 0; attempt < 2; attempt++ {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err == nil {
			info := lockInfo{PID: os.Getpid(), Role: "version-manager", StartedAt: time.Now().Format(time.RFC3339)}
			data, _ := json.Marshal(info)
			_, _ = f.Write(data)
			_ = f.Close()
			return func() { _ = os.Remove(path) }, nil
		}
		if !os.IsExist(err) {
			return nil, fmt.Errorf("创建版本管理器锁失败: %w", err)
		}
		if !genericStaleLock(path) {
			return nil, fmt.Errorf("另一个版本管理器正在运行（锁: %s）", path)
		}
		logf("[WARN] 回收陈旧锁: %s", path)
		_ = os.Remove(path)
	}
	return nil, fmt.Errorf("无法获取版本管理器锁: %s", path)
}

func genericStaleLock(path string) bool {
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
	var li struct {
		PID int `json:"pid"`
	}
	if json.Unmarshal(data, &li) != nil || li.PID <= 0 {
		return true
	}
	return !pidAlive(li.PID)
}

func heartbeatLoop(path string, stop <-chan struct{}) {
	t := time.NewTicker(lockHeartbeat)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case <-t.C:
			now := time.Now()
			_ = os.Chtimes(path, now, now)
		}
	}
}
