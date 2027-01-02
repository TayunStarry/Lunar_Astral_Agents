//go:build windows

package main

import (
	"fmt"
	"os"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

var procNtQueryInformationProcess = syscall.NewLazyDLL("ntdll.dll").NewProc("NtQueryInformationProcess")

const (
	processQueryLimitedInformation = 0x1000
	processTerminateFlag           = 0x0001
	processSynchronizeFlag         = 0x00100000

	processCommandLineInformation = 60 // PROCESSINFOCLASS: ProcessCommandLineInformation
	statusInfoLengthMismatch      = 0xC0000004
)

// unicodeStringHeader 对应 NT 的 UNICODE_STRING 头部；Buffer 指向同一缓冲区内的 UTF-16 内容。
type unicodeStringHeader struct {
	Length        uint16
	MaximumLength uint16
	Buffer        *uint16
}

// queryProcessCommandLine 读取指定进程的完整命令行（NtQueryInformationProcess 的
// ProcessCommandLineInformation，Windows 8.1+）。失败时返回错误，由调用方跳过该进程。
func queryProcessCommandLine(pid uint32) (string, error) {
	h, err := syscall.OpenProcess(processQueryLimitedInformation, false, pid)
	if err != nil {
		return "", err
	}
	defer syscall.CloseHandle(h)

	size := uint32(2048)
	for attempt := 0; attempt < 3; attempt++ {
		buf := make([]byte, size)
		var retLen uint32
		r1, _, _ := procNtQueryInformationProcess.Call(
			uintptr(h),
			uintptr(processCommandLineInformation),
			uintptr(unsafe.Pointer(&buf[0])),
			uintptr(size),
			uintptr(unsafe.Pointer(&retLen)),
		)
		status := uint32(r1)
		if status == 0 {
			hdr := (*unicodeStringHeader)(unsafe.Pointer(&buf[0]))
			if hdr.Length == 0 || hdr.Buffer == nil {
				return "", nil
			}
			return syscall.UTF16ToString(unsafe.Slice(hdr.Buffer, int(hdr.Length)/2)), nil
		}
		if status == statusInfoLengthMismatch && retLen > size && retLen <= 1<<20 {
			size = retLen
			continue
		}
		return "", fmt.Errorf("NtQueryInformationProcess 失败: 0x%08X", status)
	}
	return "", fmt.Errorf("NtQueryInformationProcess 缓冲区不足")
}

// listProfileBrowserPIDs 枚举命令行匹配指定 profile 的浏览器主进程 PID（排除 --type= 子进程）。
// exeBase 为浏览器可执行文件名（msedge.exe / chrome.exe）。
func listProfileBrowserPIDs(exeBase, profile string) []int {
	snap, err := syscall.CreateToolhelp32Snapshot(syscall.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer syscall.CloseHandle(snap)

	var entry syscall.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	self := uint32(os.Getpid())
	var pids []int
	for err = syscall.Process32First(snap, &entry); err == nil; err = syscall.Process32Next(snap, &entry) {
		name := syscall.UTF16ToString(entry.ExeFile[:])
		if !strings.EqualFold(name, exeBase) || entry.ProcessID == 0 || entry.ProcessID == self {
			continue
		}
		cmdline, qerr := queryProcessCommandLine(entry.ProcessID)
		if qerr != nil || cmdline == "" {
			continue
		}
		if isProfileBrowserMainProcess(cmdline, profile) {
			pids = append(pids, int(entry.ProcessID))
		}
	}
	return pids
}

// closeStaleProfileBrowsers 结束仍占用本应用 profile 的残留浏览器进程，返回被清理的主进程数量。
//
// 后端成功占有监听端口后，同一 profile 上不可能存在由存活后端托管的窗口（那会先占住端口），
// 因此这些浏览器进程只可能属于已经结束的旧后端，其窗口停留在“127.0.0.1 拒绝连接”的旧页面。
// 先清理它们，再拉起全新的独立窗口，避免残留窗口与新窗口共用一个浏览器进程。
func closeStaleProfileBrowsers(exeBase, profile string) int {
	pids := listProfileBrowserPIDs(exeBase, profile)
	if len(pids) == 0 {
		return 0
	}
	for _, pid := range pids {
		h, err := syscall.OpenProcess(processTerminateFlag|processSynchronizeFlag|processQueryLimitedInformation, false, uint32(pid))
		if err != nil {
			continue
		}
		_ = syscall.TerminateProcess(h, 1)
		_, _ = syscall.WaitForSingleObject(h, 1500)
		syscall.CloseHandle(h)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && len(listProfileBrowserPIDs(exeBase, profile)) > 0 {
		time.Sleep(80 * time.Millisecond)
	}
	return len(pids)
}
