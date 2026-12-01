//go:build windows

package instance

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

const (
	// wmClose 关闭控制台窗口（conhost 会向挂接进程派发 CTRL_CLOSE_EVENT）。
	wmClose = 0x0010
	// ctrlBreakEvent 共享控制台时只对旧实例所在进程组发中断，不波及调用方。
	ctrlBreakEvent = 1
	// stillActive GetExitCodeProcess 的「仍在运行」返回值。
	stillActive = 259
	// terminateGrace 等待旧实例随关闭请求退出的最长时间。
	terminateGrace = 8 * time.Second
)

var (
	kernel32                     = syscall.NewLazyDLL("kernel32.dll")
	user32                       = syscall.NewLazyDLL("user32.dll")
	procFreeConsole              = kernel32.NewProc("FreeConsole")
	procAttachConsole            = kernel32.NewProc("AttachConsole")
	procGetConsoleWindow         = kernel32.NewProc("GetConsoleWindow")
	procGenerateConsoleCtrlEvent = kernel32.NewProc("GenerateConsoleCtrlEvent")
	procPostMessageW             = user32.NewProc("PostMessageW")
)

// CloseInstance 关闭 pid 的控制台窗口，令其 TUI 走正常退出路径。
// 返回非 0 表示无法处置（调用方回退到强制终止）。
func CloseInstance(pid int) int {
	// 调用方可能已挂在自己的控制台上（例如由编译脚本直接调用），先脱离才能挂接目标
	own, _, _ := procGetConsoleWindow.Call()
	_, _, _ = procFreeConsole.Call()
	if r, _, _ := procAttachConsole.Call(uintptr(pid)); r == 0 {
		return 1
	}
	target, _, _ := procGetConsoleWindow.Call()
	shared := own != 0 && own == target

	var ok bool
	if shared {
		// 旧实例就开在调用方的终端里：关窗会连带终止调用方，只能按进程组发中断
		ok = ctrlBreak(pid)
	} else {
		// 目标控制台与调用方不同：可安全地对整座控制台发中断，让旧实例的 TUI 走正常退出路径；
		// 再关闭控制台窗口兜底，即使中断没能送达，也能把终端页面一并收掉。
		if ctrlBreakAll() {
			ok = true
		}
		if target != 0 && postClose(target) {
			ok = true
		}
	}
	_, _, _ = procFreeConsole.Call()

	if !ok {
		return 1
	}
	return 0
}

// ctrlBreak 只对 pid 所在的进程组发中断（共享同一控制台的其他进程不受影响）。
// 仅当旧实例是进程组根（启动器以 CREATE_NEW_PROCESS_GROUP 拉起）时才可能成功。
func ctrlBreak(pid int) bool {
	r, _, _ := procGenerateConsoleCtrlEvent.Call(ctrlBreakEvent, uintptr(pid))
	return r != 0
}

// ctrlBreakAll 向当前挂接的整座控制台发中断。
// 只能用于「目标控制台与调用方不同」的场景，否则会把调用方一并中断。
func ctrlBreakAll() bool {
	r, _, _ := procGenerateConsoleCtrlEvent.Call(ctrlBreakEvent, 0)
	return r != 0
}

// postClose 关闭控制台窗口（conhost 随后向挂接进程派发 CTRL_CLOSE_EVENT）
func postClose(hwnd uintptr) bool {
	r, _, _ := procPostMessageW.Call(hwnd, wmClose, 0, 0)
	return r != 0
}

// TerminateRunning 处置除自身外的同程序实例，返回是否发现旧实例。
// 先请求关闭（优雅退出并关闭终端），超时后强制终止。
func TerminateRunning() bool {
	pids := runningInstances()
	if len(pids) == 0 {
		return false
	}
	requested := make([]int, 0, len(pids))
	for _, pid := range pids {
		if runCloser(pid) {
			requested = append(requested, pid)
		}
	}
	if len(requested) > 0 {
		deadline := time.Now().Add(terminateGrace)
		for time.Now().Before(deadline) && anyAlive(requested) {
			time.Sleep(200 * time.Millisecond)
		}
	}
	for _, pid := range pids {
		if pidAlive(pid) {
			terminate(pid)
		}
	}
	// 等系统回收端口与窗口句柄后再重试绑定
	time.Sleep(500 * time.Millisecond)
	return true
}

// ReleaseConsole 解除本进程与控制台的挂接：
// 启动器为程序单独开辟的控制台在最后一个客户端离开后由系统销毁，不会留下空终端；
// 与用户共用终端时只解除本进程的挂接，不影响对方的窗口。
func ReleaseConsole() {
	_, _, _ = procFreeConsole.Call()
}

// runCloser 拉起关闭助手（自身可执行文件的内部开关）处置指定旧实例。
// 助手继承调用方的控制台，以便判断旧实例是否与调用方共用同一个终端。
// 返回助手是否成功发出了关闭请求。
func runCloser(pid int) bool {
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	cmd := exec.Command(exe, InstanceFlag, strconv.Itoa(pid))
	return cmd.Run() == nil
}

// runningInstances 列出除自身外、与当前程序同名的存活进程
func runningInstances() []int {
	exe, err := os.Executable()
	if err != nil {
		return nil
	}
	name := strings.ToLower(filepath.Base(exe))
	self := os.Getpid()

	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer windows.CloseHandle(snap)

	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	if err := windows.Process32First(snap, &entry); err != nil {
		return nil
	}

	var out []int
	for {
		pid := int(entry.ProcessID)
		base := strings.ToLower(windows.UTF16ToString(entry.ExeFile[:]))
		if pid != self && base == name && pidAlive(pid) {
			out = append(out, pid)
		}
		if err := windows.Process32Next(snap, &entry); err != nil {
			break
		}
	}
	return out
}

// anyAlive 任一 PID 仍存活
func anyAlive(pids []int) bool {
	for _, pid := range pids {
		if pidAlive(pid) {
			return true
		}
	}
	return false
}

// pidAlive PID + 退出码双重确认：打开失败或已退出都视为不在运行
func pidAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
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

// terminate 强制结束仍未退出的旧实例
func terminate(pid int) {
	h, err := windows.OpenProcess(windows.PROCESS_TERMINATE|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return
	}
	defer windows.CloseHandle(h)
	_ = windows.TerminateProcess(h, 1)
}
