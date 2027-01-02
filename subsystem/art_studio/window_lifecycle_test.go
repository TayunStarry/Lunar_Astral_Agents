package main

import (
	"sync"
	"testing"
	"time"
)

func TestWindowLifecycleCompatRelaunchKeepsWindowOpen(t *testing.T) {
	base := time.Unix(1_800_000_000, 0)
	lc := newWindowLifecycle(base, 30*time.Second, 3*time.Second, 3*time.Second)

	// 启动器存活、真正的浏览器主进程尚未被观测到
	if got := lc.Observe(base.Add(100*time.Millisecond), true, nil); got != windowStarting {
		t.Fatalf("启动阶段应返回 windowStarting，得到 %v", got)
	}
	// 启动器先退出（Edge compat relaunch），真正浏览器稍后才出现：不能判为关闭
	if got := lc.Observe(base.Add(300*time.Millisecond), false, nil); got != windowStarting {
		t.Fatalf("启动器退出后的宽限内应保持 windowStarting，得到 %v", got)
	}
	// 真正浏览器主进程出现
	if got := lc.Observe(base.Add(700*time.Millisecond), false, []int{1848}); got != windowOpen {
		t.Fatalf("浏览器主进程出现后应返回 windowOpen，得到 %v", got)
	}
	// 浏览器主进程短暂清空（重启/交接间隙）不能立即关闭
	if got := lc.Observe(base.Add(10*time.Second), false, nil); got != windowOpen {
		t.Fatalf("宽限期内清空应保持 windowOpen，得到 %v", got)
	}
	if got := lc.Observe(base.Add(12*time.Second), false, nil); got != windowOpen {
		t.Fatalf("宽限期内（2s < 3s）仍应返回 windowOpen，得到 %v", got)
	}
	// 超过宽限仍未重新出现：窗口关闭
	if got := lc.Observe(base.Add(13*time.Second), false, nil); got != windowGone {
		t.Fatalf("超过宽限应返回 windowGone，得到 %v", got)
	}
	// 关闭后保持终态，不会再次触发
	if got := lc.Observe(base.Add(60*time.Second), false, []int{9999}); got != windowGone {
		t.Fatalf("关闭后应保持 windowGone，得到 %v", got)
	}
}

func TestWindowLifecycleHandoffToExistingBrowser(t *testing.T) {
	base := time.Unix(1_800_000_000, 0)
	lc := newWindowLifecycle(base, 30*time.Second, 3*time.Second, 3*time.Second)

	// 同 profile 已有浏览器进程：启动器把窗口交接过去后立即退出
	if got := lc.Observe(base.Add(50*time.Millisecond), true, []int{4321}); got != windowOpen {
		t.Fatalf("已有浏览器主进程存在时应为 windowOpen，得到 %v", got)
	}
	if got := lc.Observe(base.Add(200*time.Millisecond), false, []int{4321}); got != windowOpen {
		t.Fatalf("启动器退出、已有浏览器仍在时应保持 windowOpen，得到 %v", got)
	}
	// 已有浏览器进程一直存活（窗口开着）就一直是打开状态
	if got := lc.Observe(base.Add(10*time.Minute), false, []int{4321}); got != windowOpen {
		t.Fatalf("窗口存活期间应保持 windowOpen，得到 %v", got)
	}
	// 用户关闭窗口：浏览器主进程退出
	if got := lc.Observe(base.Add(11*time.Minute), false, nil); got != windowOpen {
		t.Fatalf("浏览器主进程刚退出时应处于关闭宽限，得到 %v", got)
	}
	if got := lc.Observe(base.Add(11*time.Minute+3*time.Second), false, nil); got != windowGone {
		t.Fatalf("超过关闭宽限应返回 windowGone，得到 %v", got)
	}
}

func TestWindowLifecycleBrowserRestartWithinGrace(t *testing.T) {
	base := time.Unix(1_800_000_000, 0)
	lc := newWindowLifecycle(base, 30*time.Second, 3*time.Second, 3*time.Second)

	if got := lc.Observe(base, false, []int{100}); got != windowOpen {
		t.Fatalf("期望 windowOpen，得到 %v", got)
	}
	if got := lc.Observe(base.Add(5*time.Second), false, nil); got != windowOpen {
		t.Fatalf("清空后宽限期内期望 windowOpen，得到 %v", got)
	}
	// 宽限内新主进程出现（重启/重新拉起）：恢复打开状态
	if got := lc.Observe(base.Add(6*time.Second), false, []int{200}); got != windowOpen {
		t.Fatalf("新主进程出现后期望 windowOpen，得到 %v", got)
	}
	if got := lc.Observe(base.Add(7*time.Second), false, nil); got != windowOpen {
		t.Fatalf("第二次清空后宽限期内期望 windowOpen，得到 %v", got)
	}
	if got := lc.Observe(base.Add(9*time.Second), false, nil); got != windowOpen {
		t.Fatalf("第二次清空 2s 后期望 windowOpen，得到 %v", got)
	}
	if got := lc.Observe(base.Add(10*time.Second), false, nil); got != windowGone {
		t.Fatalf("超过宽限期望 windowGone，得到 %v", got)
	}
}

func TestWindowLifecycleLauncherExitsWithoutBrowser(t *testing.T) {
	base := time.Unix(1_800_000_000, 0)
	lc := newWindowLifecycle(base, 30*time.Second, 3*time.Second, 3*time.Second)

	if got := lc.Observe(base.Add(100*time.Millisecond), true, nil); got != windowStarting {
		t.Fatalf("期望 windowStarting，得到 %v", got)
	}
	if got := lc.Observe(base.Add(500*time.Millisecond), false, nil); got != windowStarting {
		t.Fatalf("启动器刚退出时期望 windowStarting，得到 %v", got)
	}
	if got := lc.Observe(base.Add(3*time.Second), false, nil); got != windowStarting {
		t.Fatalf("退出后 2.5s 期望 windowStarting，得到 %v", got)
	}
	if got := lc.Observe(base.Add(4*time.Second), false, nil); got != windowGone {
		t.Fatalf("启动器退出超过宽限应返回 windowGone，得到 %v", got)
	}
	if lc.seenBrowser {
		t.Fatal("从未观测到浏览器主进程时 seenBrowser 应为 false")
	}
}

func TestWindowLifecycleSlowLaunchWhileLauncherAlive(t *testing.T) {
	base := time.Unix(1_800_000_000, 0)
	lc := newWindowLifecycle(base, 30*time.Second, 3*time.Second, 3*time.Second)

	for _, off := range []time.Duration{5 * time.Second, 15 * time.Second, 29 * time.Second} {
		if got := lc.Observe(base.Add(off), true, nil); got != windowStarting {
			t.Fatalf("t+%s 启动器存活时期望 windowStarting，得到 %v", off, got)
		}
	}
	if got := lc.Observe(base.Add(31*time.Second), true, nil); got != windowGone {
		t.Fatalf("启动器存活但超过最长等待应返回 windowGone，得到 %v", got)
	}
}

func TestWatchAppWindowRelaunchCallsReadyThenClosedOnce(t *testing.T) {
	launcherExited := make(chan struct{})
	start := time.Now()
	var mu sync.Mutex
	var events []string
	done := make(chan struct{})
	opts := windowWatchOptions{
		appearBy:    2 * time.Second,
		launchGrace: 400 * time.Millisecond,
		closeGrace:  250 * time.Millisecond,
		poll:        10 * time.Millisecond,
	}
	go watchAppWindow(
		launcherExited,
		func() []int {
			elapsed := time.Since(start)
			if elapsed >= 80*time.Millisecond && elapsed < 450*time.Millisecond {
				return []int{777}
			}
			return nil
		},
		opts,
		func(pids []int) {
			mu.Lock()
			events = append(events, "ready")
			mu.Unlock()
		},
		func(neverAppeared bool) {
			mu.Lock()
			if neverAppeared {
				events = append(events, "closed-never")
			} else {
				events = append(events, "closed")
			}
			mu.Unlock()
			close(done)
		},
	)
	// 启动器在真正浏览器出现前就退出（模拟 compat relaunch）
	time.Sleep(20 * time.Millisecond)
	close(launcherExited)

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("等待窗口关闭信号超时")
	}
	elapsed := time.Since(start)
	if elapsed < 600*time.Millisecond {
		t.Fatalf("浏览器主进程退出后立即判关闭（耗时 %s），未经过关闭宽限", elapsed)
	}
	time.Sleep(100 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if len(events) != 2 || events[0] != "ready" || events[1] != "closed" {
		t.Fatalf("事件序列应为 [ready closed]，得到 %v", events)
	}
}

func TestWatchAppWindowNeverAppearsReportsNever(t *testing.T) {
	launcherExited := make(chan struct{})
	done := make(chan bool, 1)
	opts := windowWatchOptions{
		appearBy:    2 * time.Second,
		launchGrace: 120 * time.Millisecond,
		closeGrace:  100 * time.Millisecond,
		poll:        10 * time.Millisecond,
	}
	start := time.Now()
	go watchAppWindow(
		launcherExited,
		func() []int { return nil },
		opts,
		func([]int) { t.Error("不应触发 onReady") },
		func(neverAppeared bool) { done <- neverAppeared },
	)
	time.Sleep(20 * time.Millisecond)
	close(launcherExited)

	select {
	case never := <-done:
		if !never {
			t.Fatal("浏览器从未出现时 neverAppeared 应为 true")
		}
		if elapsed := time.Since(start); elapsed < 100*time.Millisecond {
			t.Fatalf("未等待启动宽限就判关闭（耗时 %s）", elapsed)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("等待 neverAppeared 回调超时")
	}
}

func TestWatchAppWindowLauncherAliveTimeoutReportsNever(t *testing.T) {
	launcherExited := make(chan struct{}) // 永不关闭
	defer close(launcherExited)
	done := make(chan bool, 1)
	opts := windowWatchOptions{
		appearBy:    120 * time.Millisecond,
		launchGrace: 100 * time.Millisecond,
		closeGrace:  100 * time.Millisecond,
		poll:        10 * time.Millisecond,
	}
	go watchAppWindow(
		launcherExited,
		func() []int { return nil },
		opts,
		func([]int) { t.Error("不应触发 onReady") },
		func(neverAppeared bool) { done <- neverAppeared },
	)
	select {
	case never := <-done:
		if !never {
			t.Fatal("浏览器从未出现时 neverAppeared 应为 true")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("启动器存活但超时后应回调 neverAppeared")
	}
}

func TestWatchAppWindowHandoffNotClosedWhileExistingBrowserAlive(t *testing.T) {
	launcherExited := make(chan struct{})
	start := time.Now()
	closed := make(chan bool, 1)
	opts := windowWatchOptions{
		appearBy:    2 * time.Second,
		launchGrace: 200 * time.Millisecond,
		closeGrace:  150 * time.Millisecond,
		poll:        10 * time.Millisecond,
	}
	go watchAppWindow(
		launcherExited,
		func() []int {
			// 已有浏览器进程一直存活到 350ms 才退出
			if time.Since(start) < 350*time.Millisecond {
				return []int{4321}
			}
			return nil
		},
		opts,
		func([]int) {},
		func(neverAppeared bool) { closed <- neverAppeared },
	)
	time.Sleep(20 * time.Millisecond)
	close(launcherExited) // 启动器立即退出（交接给已有浏览器进程）

	select {
	case never := <-closed:
		if never {
			t.Fatal("交接给已有浏览器进程时不应判定为从未出现")
		}
		if elapsed := time.Since(start); elapsed < 400*time.Millisecond {
			t.Fatalf("已有浏览器进程仍存活时就触发了关闭（耗时 %s）", elapsed)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("等待关闭回调超时")
	}
}
