package instanceguard

import (
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func fakeDeps(occupied map[int]int, killErr error) (Deps, *int) {
	killed := 0
	return Deps{
		Listening: func(port int) bool {
			_, ok := occupied[port]
			return ok
		},
		OwnerPID: func(port int) (int, bool) {
			pid, ok := occupied[port]
			return pid, ok
		},
		ProcessPath: func(pid int) string { return "F:\\Euton\\YaraFlow.exe" },
		Kill: func(pid int) error {
			if killErr != nil {
				return killErr
			}
			killed++
			for port, owner := range occupied {
				if owner == pid {
					delete(occupied, port)
				}
			}
			return nil
		},
		Sleep: func(time.Duration) {},
	}, &killed
}

// 默认行为：端口被占只返回 Blocked，绝不杀进程。
func TestCheckBlocksWithoutTakeover(t *testing.T) {
	occupied := map[int]int{18088: 4242}
	deps, killed := fakeDeps(occupied, nil)
	result, err := Check([]int{18088, 18089}, false, deps)
	if err != nil {
		t.Fatal(err)
	}
	if !result.Blocked || result.TookOver {
		t.Fatalf("result = %+v", result)
	}
	if *killed != 0 {
		t.Fatalf("kill called %d times, want 0", *killed)
	}
	if len(result.Occupants) != 1 || result.Occupants[0].Port != 18088 || result.Occupants[0].PID != 4242 {
		t.Fatalf("occupants = %+v", result.Occupants)
	}
	if result.Occupants[0].Path != "F:\\Euton\\YaraFlow.exe" {
		t.Fatalf("path = %q", result.Occupants[0].Path)
	}
}

// allow_takeover=true：记录旧 PID 后终止并复查端口。
func TestCheckTakesOverWhenAllowed(t *testing.T) {
	occupied := map[int]int{18088: 4242, 18089: 5252}
	deps, killed := fakeDeps(occupied, nil)
	result, err := Check([]int{18088, 18089}, true, deps)
	if err != nil {
		t.Fatal(err)
	}
	if !result.TookOver || result.Blocked {
		t.Fatalf("result = %+v", result)
	}
	if *killed != 2 {
		t.Fatalf("kill called %d times, want 2", *killed)
	}
	if len(result.Occupants) != 2 {
		t.Fatalf("occupants = %+v", result.Occupants)
	}
	if len(occupied) != 0 {
		t.Fatalf("ports still occupied: %+v", occupied)
	}
}

// 接管时必须先留痕（BeforeKill）再终止进程。
func TestCheckCallsBeforeKillBeforeKill(t *testing.T) {
	occupied := map[int]int{18088: 4242}
	deps, _ := fakeDeps(occupied, nil)
	var events []string
	deps.BeforeKill = func(o Occupant) {
		events = append(events, fmt.Sprintf("before:%d:%s", o.PID, o.Path))
	}
	baseKill := deps.Kill
	deps.Kill = func(pid int) error {
		events = append(events, fmt.Sprintf("kill:%d", pid))
		return baseKill(pid)
	}
	if _, err := Check([]int{18088}, true, deps); err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 || events[0] != "before:4242:F:\\Euton\\YaraFlow.exe" || events[1] != "kill:4242" {
		t.Fatalf("接管顺序错误: %v", events)
	}
}

// 互斥已存在时应返回“未抢到”，而不是把 ERROR_ALREADY_EXISTS 当成错误。
func TestAcquireReportsExistingMutexAsBusy(t *testing.T) {
	name := fmt.Sprintf(`Local\YaraFlow-Test-%d`, time.Now().UnixNano())
	namePtr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		t.Fatal(err)
	}
	held, err := windows.CreateMutex(nil, true, namePtr)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(held)

	acquired, err := Acquire(name)
	if err != nil {
		t.Fatalf("Acquire 返回错误: %v", err)
	}
	if acquired {
		t.Fatal("互斥被占用时 Acquire 应返回 false")
	}
}

func TestCheckFreePortsIsNoop(t *testing.T) {
	occupied := map[int]int{}
	deps, killed := fakeDeps(occupied, nil)
	result, err := Check([]int{18088}, false, deps)
	if err != nil {
		t.Fatal(err)
	}
	if result.Blocked || result.TookOver || *killed != 0 {
		t.Fatalf("result = %+v killed=%d", result, *killed)
	}
}

func TestCheckTakeoverKillFailure(t *testing.T) {
	occupied := map[int]int{18088: 4242}
	deps, _ := fakeDeps(occupied, errors.New("access denied"))
	_, err := Check([]int{18088}, true, deps)
	if err == nil || !errors.Is(err, ErrTakeoverFailed) {
		t.Fatalf("err = %v", err)
	}
}

// 自己的进程不应被自己杀掉。
func TestCheckSkipsSelf(t *testing.T) {
	occupied := map[int]int{18088: os.Getpid()}
	deps, killed := fakeDeps(occupied, nil)
	result, err := Check([]int{18088}, true, deps)
	if err != nil {
		t.Fatal(err)
	}
	if *killed != 0 || result.TookOver {
		t.Fatalf("killed=%d result=%+v", *killed, result)
	}
}
