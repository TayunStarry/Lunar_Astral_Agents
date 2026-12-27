//go:build windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

func openWindow(url, root string, width, height int) error {
	profile := filepath.Join(root, "local_data", "cache", "art_studio", "browser-profile")
	_ = os.MkdirAll(profile, 0o755)
	candidates := []string{
		filepath.Join(os.Getenv("ProgramFiles(x86)"), "Microsoft", "Edge", "Application", "msedge.exe"),
		filepath.Join(os.Getenv("ProgramFiles"), "Microsoft", "Edge", "Application", "msedge.exe"),
		filepath.Join(os.Getenv("ProgramFiles"), "Google", "Chrome", "Application", "chrome.exe"),
		filepath.Join(os.Getenv("ProgramFiles(x86)"), "Google", "Chrome", "Application", "chrome.exe"),
		filepath.Join(os.Getenv("LOCALAPPDATA"), "Google", "Chrome", "Application", "chrome.exe"),
	}
	for _, exe := range candidates {
		if exe == "" || exe == "\\" {
			continue
		}
		if _, err := os.Stat(exe); err != nil {
			continue
		}
		args := []string{
			"--app=" + url,
			fmt.Sprintf("--window-size=%d,%d", width, height),
			"--user-data-dir=" + profile,
			"--no-first-run",
			"--no-default-browser-check",
			"--disable-features=Translate,msEdgeTranslate",
			"--disable-background-mode",
		}
		cmd := exec.Command(exe, args...)
		if err := cmd.Start(); err != nil {
			return err
		}
		go func() { _ = cmd.Wait() }()
		return nil
	}
	// 没有 Chromium 内核时回退系统默认浏览器。
	cmd := exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	return cmd.Start()
}
