// Package instanceguard 负责启动前的端口占用检查与“是否接管旧实例”的决策。
// 默认绝不杀进程；只有显式 allowTakeover 才会终止占用者。
package instanceguard

import (
	"errors"
	"fmt"
	"os"
	"sync"
	"time"

	"golang.org/x/sys/windows"
)

var ErrTakeoverFailed = errors.New("takeover failed")

// DefaultLockName 进程级命名互斥，用于真正的单实例判定（端口探测存在 TOCTOU）。
const DefaultLockName = `Local\YaraFlow-Agent-SingleInstance`

var (
	instanceMutex   windows.Handle
	instanceMutexMu sync.Mutex
)

// Acquire 抢占命名互斥并全程持有句柄（不主动关闭），进程退出时由系统释放。
// 返回 false 表示已有其他进程持有同名互斥；端口探测只能拿到占用者信息，不能代替这把锁。
func Acquire(name string) (bool, error) {
	if name == "" {
		name = DefaultLockName
	}
	instanceMutexMu.Lock()
	defer instanceMutexMu.Unlock()
	if instanceMutex != 0 {
		return true, nil
	}

	namePtr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return false, err
	}
	handle, err := windows.CreateMutex(nil, true, namePtr)
	if err != nil {
		// 互斥已存在时 CreateMutex 会返回有效句柄 + ERROR_ALREADY_EXISTS，
		// 这代表“已有实例在运行”，不是获取锁失败。
		if handle != 0 {
			windows.CloseHandle(handle)
		}
		if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
			return false, nil
		}
		return false, err
	}

	// 用 WaitForSingleObject 判断归属：CreateMutex 在互斥已存在时同样返回有效句柄。
	status, waitErr := windows.WaitForSingleObject(handle, 0)
	if waitErr != nil {
		windows.CloseHandle(handle)
		return false, waitErr
	}
	if status == windows.WAIT_OBJECT_0 || status == windows.WAIT_ABANDONED {
		instanceMutex = handle
		return true, nil
	}

	windows.CloseHandle(handle)
	return false, nil
}

// Occupant 一个占用端口的进程快照。
type Occupant struct {
	Port int
	PID  int
	Path string
}

// Result 检查结果：Blocked=true 表示应提示“已有实例”并退出。
type Result struct {
	Occupants []Occupant
	Blocked   bool
	TookOver  bool
}

// Deps 便于单测注入；生产实现见 cmd/agent。
type Deps struct {
	Listening   func(port int) bool
	OwnerPID    func(port int) (int, bool)
	ProcessPath func(pid int) string
	Kill        func(pid int) error
	BeforeKill  func(Occupant)
	Sleep       func(d time.Duration)
}

func withDefaults(d Deps) Deps {
	if d.Sleep == nil {
		d.Sleep = time.Sleep
	}
	return d
}

// Check 检查多个端口。
// allowTakeover=false：只要有一个端口被占用就返回 Blocked，且绝不调用 Kill。
// allowTakeover=true：记录 PID/路径并终止旧进程，等待 2 秒复查；仍被占用则报错。
func Check(ports []int, allowTakeover bool, deps Deps) (Result, error) {
	deps = withDefaults(deps)
	var result Result
	seenPort := map[int]bool{}
	for _, port := range ports {
		if port <= 0 || seenPort[port] {
			continue
		}
		seenPort[port] = true
		if !deps.Listening(port) {
			continue
		}
		pid, hasPID := deps.OwnerPID(port)
		occupant := Occupant{Port: port, PID: pid}
		if hasPID && pid > 0 {
			occupant.Path = deps.ProcessPath(pid)
		}
		if !allowTakeover {
			result.Occupants = append(result.Occupants, occupant)
			result.Blocked = true
			return result, nil
		}
		if !hasPID || pid <= 0 {
			return result, fmt.Errorf("%w: 端口 %d 被占用但找不到进程 PID", ErrTakeoverFailed, port)
		}
		if pid == os.Getpid() {
			continue
		}
		// 终止之前先留痕：调用方负责记录旧进程的 PID 与路径。
		if deps.BeforeKill != nil {
			deps.BeforeKill(occupant)
		}
		if err := deps.Kill(pid); err != nil {
			return result, fmt.Errorf("%w: 终止 PID %d 失败: %v", ErrTakeoverFailed, pid, err)
		}
		result.Occupants = append(result.Occupants, occupant)
		result.TookOver = true
	}
	if !result.TookOver {
		return result, nil
	}
	deps.Sleep(2 * time.Second)
	for _, occupant := range result.Occupants {
		if deps.Listening(occupant.Port) {
			return result, fmt.Errorf("%w: 端口 %d 仍被占用", ErrTakeoverFailed, occupant.Port)
		}
	}
	return result, nil
}
