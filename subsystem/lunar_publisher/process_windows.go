//go:build windows

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const wmClose = 0x0010

var (
	user32                       = syscall.NewLazyDLL("user32.dll")
	procEnumWindows              = user32.NewProc("EnumWindows")
	procGetWindowThreadProcessID = user32.NewProc("GetWindowThreadProcessId")
	procPostMessage              = user32.NewProc("PostMessageW")
)

// stillActive GetExitCodeProcess 的「进程仍在运行」返回值
const stillActive = 259

// runningProgramProcesses 枚举进程，按可执行文件完整路径匹配 targets，
// 再用 PID + 退出码复核存活。返回空切片表示确认没有目标进程在运行。
func runningProgramProcesses(targets []string) ([]procInfo, error) {
	if len(targets) == 0 {
		return nil, nil
	}
	// 先按 exe 基本名预筛，避免为每个进程都打开句柄查询完整路径
	names := make(map[string]bool, len(targets))
	for _, t := range targets {
		if t != "" {
			names[strings.ToLower(filepath.Base(t))] = true
		}
	}

	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(snap)

	self := os.Getpid()
	var out []procInfo
	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	if err := windows.Process32First(snap, &entry); err != nil {
		return nil, err
	}
	for {
		pid := int(entry.ProcessID)
		base := strings.ToLower(windows.UTF16ToString(entry.ExeFile[:]))
		if pid != self && base != "" && names[base] {
			full := processImagePath(uint32(pid))
			matched := false
			if full != "" {
				matched = matchTarget(full, targets)
			} else {
				// 路径读不到（权限不足）时按同名视为命中：宁可等待，也不误跳过
				matched = true
			}
			if matched && processAlive(uint32(pid)) {
				out = append(out, procInfo{PID: pid, Exe: full})
			}
		}
		if err := windows.Process32Next(snap, &entry); err != nil {
			break
		}
	}
	return out, nil
}

// processImagePath 查询进程可执行文件完整路径（读不到时返回空串）
func processImagePath(pid uint32) string {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, windows.MAX_PATH)
	size := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &size); err != nil {
		return ""
	}
	return windows.UTF16ToString(buf[:size])
}

// processAlive PID + 退出码双重确认：打开失败或已退出都视为不在运行
func processAlive(pid uint32) bool {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	var code uint32
	if err := windows.GetExitCodeProcess(h, &code); err != nil {
		return false
	}
	return code == stillActive
}

func pidAlive(pid int) bool { return pid > 0 && processAlive(uint32(pid)) }

// processTree 返回 root 及其全部后代 PID（按父进程快照递归）。
func processTree(roots []int) []int {
	parent := make(map[int]int)
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return roots
	}
	defer windows.CloseHandle(snap)
	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	if err := windows.Process32First(snap, &entry); err == nil {
		for {
			parent[int(entry.ProcessID)] = int(entry.ParentProcessID)
			if err := windows.Process32Next(snap, &entry); err != nil {
				break
			}
		}
	}
	seen := make(map[int]bool)
	var out []int
	var walk func(int)
	walk = func(pid int) {
		if pid <= 0 || seen[pid] {
			return
		}
		seen[pid] = true
		out = append(out, pid)
		for child, p := range parent {
			if p == pid {
				walk(child)
			}
		}
	}
	for _, r := range roots {
		walk(r)
	}
	return out
}

// terminateProcessTree 先温和关闭，超时后强制结束整棵进程树。
// 返回实际存活过并收到终止请求的 PID，用于日志与复核。
func terminateProcessTree(roots []int, grace time.Duration) []int {
	if len(roots) == 0 {
		return nil
	}
	tree := processTree(roots)
	logf("[INFO] 准备终止主程序进程树: %v", tree)

	for _, pid := range tree {
		postCloseMessage(uint32(pid))
		_ = exec.Command("taskkill", "/PID", strconv.Itoa(pid)).Run()
	}

	deadline := time.Now().Add(grace)
	for time.Now().Before(deadline) {
		alive := false
		for _, pid := range tree {
			if processAlive(uint32(pid)) {
				alive = true
				break
			}
		}
		if !alive {
			logf("[INFO] 主程序已优雅退出")
			return tree
		}
		time.Sleep(300 * time.Millisecond)
	}

	for _, pid := range tree {
		if !processAlive(uint32(pid)) {
			continue
		}
		h, err := windows.OpenProcess(windows.PROCESS_TERMINATE|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
		if err != nil {
			continue
		}
		_ = windows.TerminateProcess(h, 1)
		windows.CloseHandle(h)
	}
	time.Sleep(500 * time.Millisecond)
	logf("[WARN] 主程序未在 %s 内退出，已强制结束", grace)
	return tree
}

// postCloseMessage 向进程的顶层窗口发送 WM_CLOSE（有窗口时先给一次正常关闭机会）。
func postCloseMessage(pid uint32) {
	cb := syscall.NewCallback(func(hwnd uintptr, _ uintptr) uintptr {
		var owner uint32
		_, _, _ = procGetWindowThreadProcessID.Call(hwnd, uintptr(unsafe.Pointer(&owner)))
		if owner == pid {
			_, _, _ = procPostMessage.Call(hwnd, wmClose, 0, 0)
		}
		return 1
	})
	_, _, _ = procEnumWindows.Call(cb, 0)
}
