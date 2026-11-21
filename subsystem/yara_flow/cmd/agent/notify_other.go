//go:build !windows

package main

import "os/exec"

// notifyPortOccupied 非 Windows 平台不弹窗，由调用方在终端停留提示。
func notifyPortOccupied(_, _ string) noticeResult { return noticeResult{} }

func openInSystemBrowser(url string) {
	_ = exec.Command("xdg-open", url).Start()
}
