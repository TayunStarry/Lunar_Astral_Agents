package main

// ==== 应用层原语：移动、解锁等待、重启 ====

import (
	"io"
	"os"
	"time"
)

const (
	fileMoveAttempts   = 40
	fileMoveInterval   = 250 * time.Millisecond
	unlockPollInterval = 300 * time.Millisecond
)

// waitForUnlock 轮询等待目标文件可写。
func waitForUnlock(path string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	var last error
	for {
		f, err := os.OpenFile(path, os.O_WRONLY, 0)
		if err == nil {
			_ = f.Close()
			return nil
		}
		last = err
		if time.Now().After(deadline) {
			return last
		}
		time.Sleep(unlockPollInterval)
	}
}

// moveWithRetry 带重试的文件搬迁（改名优先，跨卷回退复制后删除）。
func moveWithRetry(src, dest string) error {
	var last error
	for i := 0; i < fileMoveAttempts; i++ {
		if err := moveOnce(src, dest); err == nil {
			return nil
		} else {
			last = err
		}
		time.Sleep(fileMoveInterval)
	}
	return last
}

func moveOnce(src, dest string) error {
	if err := os.Rename(src, dest); err == nil {
		return nil
	}
	if err := copyFileSimple(src, dest); err != nil {
		return err
	}
	return os.Remove(src)
}

func copyFileSimple(src, dest string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	out, err := os.OpenFile(dest, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		_ = in.Close()
		return err
	}
	_, copyErr := io.Copy(out, in)
	outErr := out.Close()
	inErr := in.Close()
	if copyErr != nil {
		return copyErr
	}
	if outErr != nil {
		return outErr
	}
	return inErr
}
