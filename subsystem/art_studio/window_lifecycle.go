package main

import (
	"time"
)

// 独立应用窗口生命周期判定。
//
// 不能把 msedge.exe 直接子进程（启动器）的退出当作“用户关闭了窗口”：
//  1. Edge 在 compat relaunch 时会先拉起真正的浏览器进程，随后启动器自身立即退出；
//  2. 同一 profile 已有残留浏览器进程时，新启动器把 URL 交接过去后也会立即退出。
//
// 这两种情况下窗口其实仍然活着；旧实现监听启动器退出，会让后端在启动瞬间自行关闭，
// 窗口只剩一个“127.0.0.1 拒绝连接”的错误页。
//
// 因此窗口生命周期只由“本应用 profile 的 Chromium 主进程集合”决定：启动器只用来判断
// 浏览器是否仍在启动中，真正的关闭信号来自主进程全部退出，且带一段宽限覆盖浏览器重启与交接间隙。

type windowLifecycleState int

const (
	windowStarting windowLifecycleState = iota // 尚未观察到浏览器主进程
	windowOpen                                 // 浏览器主进程存在（或刚消失、处于交接/重启宽限内）
	windowGone                                 // 浏览器主进程已退出且超过宽限：窗口已关闭
)

type windowLifecycle struct {
	appearBy    time.Duration // 启动器存活时，等待浏览器主进程出现的最长时间
	launchGrace time.Duration // 启动器退出后，仍等待浏览器主进程出现的宽限
	closeGrace  time.Duration // 浏览器主进程清空后的宽限（覆盖重启、交接与快速重开）

	startedAt      time.Time
	seenBrowser    bool
	open           bool
	emptySince     time.Time
	launcherExitAt time.Time
	closed         bool
}

func newWindowLifecycle(startedAt time.Time, appearBy, launchGrace, closeGrace time.Duration) *windowLifecycle {
	return &windowLifecycle{
		startedAt:   startedAt,
		appearBy:    appearBy,
		launchGrace: launchGrace,
		closeGrace:  closeGrace,
	}
}

// Observe 喂入一次观测：now 为当前时间，launcherAlive 表示启动器进程是否仍在运行，
// browserPIDs 为当前命令行匹配本应用 profile 的浏览器主进程 PID 列表。
func (w *windowLifecycle) Observe(now time.Time, launcherAlive bool, browserPIDs []int) windowLifecycleState {
	if w.closed {
		return windowGone
	}
	if len(browserPIDs) > 0 {
		w.seenBrowser = true
		w.open = true
		w.emptySince = time.Time{}
		return windowOpen
	}
	if w.open {
		// 浏览器主进程全部消失：先进入宽限，宽限期间若重新出现（自我重启/交接）则继续视为打开。
		if w.emptySince.IsZero() {
			w.emptySince = now
		}
		if now.Sub(w.emptySince) >= w.closeGrace {
			w.open = false
			w.closed = true
			return windowGone
		}
		return windowOpen
	}
	// 仍在等待浏览器主进程出现。
	if launcherAlive {
		if w.appearBy > 0 && now.Sub(w.startedAt) >= w.appearBy {
			w.closed = true
			return windowGone
		}
		return windowStarting
	}
	if w.launcherExitAt.IsZero() {
		w.launcherExitAt = now
	}
	if now.Sub(w.launcherExitAt) >= w.launchGrace {
		w.closed = true
		return windowGone
	}
	return windowStarting
}

type windowWatchOptions struct {
	appearBy    time.Duration
	launchGrace time.Duration
	closeGrace  time.Duration
	poll        time.Duration
}

func defaultWindowWatchOptions() windowWatchOptions {
	return windowWatchOptions{
		appearBy:    30 * time.Second,
		launchGrace: 3 * time.Second,
		closeGrace:  3 * time.Second,
		poll:        120 * time.Millisecond,
	}
}

// watchAppWindow 持续观测窗口生命周期，直到能确定窗口关闭或浏览器主进程始终没有出现。
//
//   - launcherExited：启动器进程退出后关闭；
//   - scan：返回当前命令行匹配本应用 profile 的浏览器主进程 PID 列表（nil 视为没有）；
//   - onReady：首次观察到浏览器主进程时调用一次；
//   - onClosed：浏览器主进程出现过、随后全部退出并超过宽限时调用一次；
//     neverAppeared 为 true 表示浏览器主进程自始至终没有出现（由调用方回退其它打开方式）。
func watchAppWindow(launcherExited <-chan struct{}, scan func() []int, opts windowWatchOptions, onReady func(pids []int), onClosed func(neverAppeared bool)) {
	if opts.poll <= 0 {
		opts.poll = 120 * time.Millisecond
	}
	lc := newWindowLifecycle(time.Now(), opts.appearBy, opts.launchGrace, opts.closeGrace)
	readyReported := false
	ticker := time.NewTicker(opts.poll)
	defer ticker.Stop()
	for {
		launcherAlive := !channelClosed(launcherExited)
		var pids []int
		if scan != nil {
			pids = scan()
		}
		switch lc.Observe(time.Now(), launcherAlive, pids) {
		case windowOpen:
			if !readyReported {
				readyReported = true
				if onReady != nil {
					onReady(pids)
				}
			}
		case windowGone:
			if onClosed != nil {
				onClosed(!lc.seenBrowser)
			}
			return
		}
		<-ticker.C
	}
}

func channelClosed(ch <-chan struct{}) bool {
	if ch == nil {
		return false
	}
	select {
	case <-ch:
		return true
	default:
		return false
	}
}
