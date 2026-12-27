//go:build windows

package main

import "golang.org/x/sys/windows"

const stillActive = 259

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
