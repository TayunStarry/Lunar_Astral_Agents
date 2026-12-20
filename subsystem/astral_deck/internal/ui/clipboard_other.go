//go:build !windows

package ui

// clipboard_other.go 在 macOS / Linux 上通过系统剪贴板工具写入 UTF-8 文本。

import (
	"context"
	"fmt"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

func writeSystemClipboard(text string) error {
	var cmds [][]string
	switch runtime.GOOS {
	case "darwin":
		cmds = [][]string{{"pbcopy"}}
	default:
		cmds = [][]string{
			{"wl-copy"},
			{"xclip", "-selection", "clipboard"},
			{"xsel", "--clipboard", "--input"},
		}
	}
	var lastErr error
	for _, spec := range cmds {
		ctx, cancel := context.WithTimeout(context.Background(), 1200*time.Millisecond)
		cmd := exec.CommandContext(ctx, spec[0], spec[1:]...)
		cmd.Stdin = strings.NewReader(text)
		err := cmd.Run()
		cancel()
		if err == nil {
			return nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("未找到可用的剪贴板工具")
	}
	return lastErr
}
