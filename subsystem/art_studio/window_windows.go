//go:build windows

package main

import (
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"unsafe"
)

var (
	consoleKernel32          = syscall.NewLazyDLL("kernel32.dll")
	consoleUser32            = syscall.NewLazyDLL("user32.dll")
	procGetConsoleWindow     = consoleKernel32.NewProc("GetConsoleWindow")
	procGetConsoleProcessCnt = consoleKernel32.NewProc("GetConsoleProcessList")
	procShowWindow           = consoleUser32.NewProc("ShowWindow")
)

// hideOwnConsole 隐藏控制台子系统构建意外带出的独立终端窗口。
// 仅当控制台只属于本进程（双击启动时系统分配的空终端）才隐藏；
// 从已有终端启动时控制台进程数大于 1，保持原样以免隐藏调用方终端。
func hideOwnConsole() {
	hwnd, _, _ := procGetConsoleWindow.Call()
	if hwnd == 0 {
		return
	}
	var pids [2]uint32
	count, _, _ := procGetConsoleProcessCnt.Call(uintptr(unsafe.Pointer(&pids[0])), uintptr(len(pids)))
	if count == 1 {
		const swHide = 0
		_, _, _ = procShowWindow.Call(hwnd, swHide)
	}
}

// appBrowserProfile 返回独立应用窗口专用的 Chromium profile 目录（纯缓存）。
func appBrowserProfile(root string) string {
	return filepath.Join(root, "local_data", "cache", "art_studio", "browser-profile")
}

// findChromiumBrowser 按优先级查找可用的 Edge / Chrome 可执行文件。
func findChromiumBrowser() string {
	candidates := []string{
		filepath.Join(os.Getenv("ProgramFiles(x86)"), "Microsoft", "Edge", "Application", "msedge.exe"),
		filepath.Join(os.Getenv("ProgramFiles"), "Microsoft", "Edge", "Application", "msedge.exe"),
		filepath.Join(os.Getenv("ProgramFiles"), "Google", "Chrome", "Application", "chrome.exe"),
		filepath.Join(os.Getenv("ProgramFiles(x86)"), "Google", "Chrome", "Application", "chrome.exe"),
		filepath.Join(os.Getenv("LOCALAPPDATA"), "Google", "Chrome", "Application", "chrome.exe"),
	}
	for _, exe := range candidates {
		if exe == "" || exe == `\` {
			continue
		}
		if _, err := os.Stat(exe); err == nil {
			return exe
		}
	}
	return ""
}

// openWindow 用 Edge/Chromium --app 打开独立应用窗口。
//
// 窗口生命周期不再绑定启动器子进程：启动器可能因 Edge compat relaunch 或向已有同 profile
// 浏览器实例交接而先于窗口退出（见 window_lifecycle.go）。只有“profile 对应的浏览器主进程
// 出现后又全部退出”才调用 onClosed（异步一次）；如果浏览器主进程始终没有出现（启动失败），
// 则回退系统默认浏览器并保持后端常驻。onClosed 传 nil 表示复用已有实例的第二个窗口，不接管后端生命周期。
func openWindow(url, root string, width, height int, onClosed func()) error {
	profile := appBrowserProfile(root)
	if err := os.MkdirAll(profile, 0o755); err != nil {
		return fmt.Errorf("创建浏览器 profile 目录失败: %w", err)
	}

	exe := findChromiumBrowser()
	if exe == "" {
		// 没有 Chromium 内核时回退系统默认浏览器：命令立即返回，无法跟踪页面关闭，后端保持常驻。
		openInDefaultBrowser(url)
		return nil
	}
	exeBase := filepath.Base(exe)

	if onClosed != nil {
		if n := closeStaleProfileBrowsers(exeBase, profile); n > 0 {
			log.Printf("[ArtStudio] 已清理 %d 个残留的旧应用窗口进程", n)
		}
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
	if onClosed == nil {
		go func() { _ = cmd.Wait() }()
		return nil
	}

	launcherExited := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(launcherExited)
	}()
	go watchAppWindow(
		launcherExited,
		func() []int { return listProfileBrowserPIDs(exeBase, profile) },
		defaultWindowWatchOptions(),
		func(pids []int) {
			log.Printf("[ArtStudio] 独立应用窗口已就绪（浏览器主进程 PID %v）", pids)
		},
		func(neverAppeared bool) {
			if neverAppeared {
				log.Printf("[ArtStudio] 独立应用窗口未检测到浏览器主进程，改用系统默认浏览器打开 %s（后端保持常驻）", url)
				openInDefaultBrowser(url)
				return
			}
			onClosed()
		},
	)
	return nil
}

// openInDefaultBrowser 把 URL 交给系统默认浏览器后立即返回，不跟踪页面关闭。
func openInDefaultBrowser(url string) {
	cmd := exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	if err := cmd.Start(); err != nil {
		log.Printf("[ArtStudio] 打开系统默认浏览器失败: %v", err)
		return
	}
	go func() { _ = cmd.Wait() }()
}
