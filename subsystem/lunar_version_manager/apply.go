package main

// ==== 应用层原语：移动、解锁等待、重启 ====

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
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

// restartProgram 启动目标可执行文件（工作目录设为该文件所在目录）。
// 显式接回控制台句柄：否则子进程标准流落到 NUL，重启后的主程序控制台会一片空白。
func restartProgram(exe string, args []string) error {
	if !fileExists(exe) {
		return fmt.Errorf("主程序不存在: %s", exe)
	}
	cmd := exec.Command(exe, args...)
	cmd.Dir = filepath.Dir(exe)
	in, out := consoleHandles()
	if out != nil {
		cmd.Stdout, cmd.Stderr = out, out
	} else {
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	}
	if in != nil {
		cmd.Stdin = in
	} else {
		cmd.Stdin = os.Stdin
	}
	return cmd.Start()
}
