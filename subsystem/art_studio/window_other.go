//go:build !windows

package main

import (
	"os/exec"
	"runtime"
)

func openWindow(url, root string, width, height int) error {
	var cmd *exec.Cmd
	if runtime.GOOS == "darwin" {
		cmd = exec.Command("open", url)
	} else {
		cmd = exec.Command("xdg-open", url)
	}
	return cmd.Start()
}
