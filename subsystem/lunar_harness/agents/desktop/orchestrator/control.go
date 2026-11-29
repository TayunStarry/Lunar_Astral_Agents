//go:build windows

package orchestrator

// ==== 运行控制（琉璃在用户解锁后发起，控制台「运行实况」屏展示与中断） ====
// 桌面操纵直接操作真实桌面键鼠，存在安全风险：
//   - 只由琉璃的 desktop 工具发起，且必须由用户在控制台输入桌面操作密钥解锁；
//   - 控制台不再发起任务，只展示本轮要求与已运行时长，并可随时中断；
//   - 对话者开始推理/应答前，宿主动作会自动调用 Stop 终止其继续运行。
//
// 中断语义：
//   - 第一次 Stop：取消上下文并等待任务自行退出（最多 stopWaitTimeout）；
//   - 等待期间再按一次 Stop：立即强制收尾，允许重新启动新任务；
//   - 等待超时：自动强制收尾，避免界面永远卡在「运行中」。

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"LunarSubsystem/LunarHarness/agents/desktop"
	"LunarSubsystem/LunarHarness/engine/console/logger"
)

// RunState 桌面操纵当前/最近一次运行状态（供控制台「运行实况」屏展示）。
type RunState struct {
	Running     bool      // 是否正在运行
	Stopping    bool      // 是否已请求中断、正在等待任务退出
	Instruction string    // 本轮指令
	StartedAt   time.Time // 启动时间
	FinishedAt  time.Time // 结束时间（未结束时为零值）
	Result      string    // 成功时的结果文本
	Error       string    // 失败/中断原因（空串表示无）
}

const (
	// stopWaitTimeout 请求中断后等待任务自行退出的时长；超时则强制收尾。
	stopWaitTimeout = 4 * time.Second
)

var (
	// runMu 保护运行状态与取消句柄（同一时间只允许一个任务）。
	runMu sync.Mutex
	// runCancel 取消当前运行中的任务（nil 表示没有任务在运行）。
	runCancel context.CancelFunc
	// runDone 当前任务的退出信号；任务 goroutine 在真正收尾时关闭。
	runDone chan struct{}
	// runSeq 运行代次：强制结束后递增，用于忽略旧任务迟到的收尾。
	runSeq int64
	// runState 当前/最近一次运行状态。
	runState RunState
)

// RunTracked 同步执行一次桌面操纵，并把运行过程登记为控制台可见的当前任务。
//
// 琉璃的 desktop 工具走这条路径：调用方要拿结果文本，所以这里阻塞执行；
// 控制台「运行实况」屏因此能看到本轮要求与已运行时长，并随时按 x 中断。
// 已有任务在运行时拒绝启动，保证同一时间只有一个任务操作桌面。
func RunTracked(ctx context.Context, instruction string) (string, error) {
	instruction = strings.TrimSpace(instruction)
	if instruction == "" {
		return "", errors.New("请先填写要" + scopeLabel + "执行的桌面任务")
	}

	runMu.Lock()
	if runState.Running {
		runMu.Unlock()
		return "", errors.New(scopeLabel + "正在运行，请先中断当前任务")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	taskCtx, cancel := context.WithCancel(ctx)
	runSeq++
	seq := runSeq
	done := make(chan struct{})
	runCancel = cancel
	runDone = done
	runState = RunState{Running: true, Instruction: instruction, StartedAt: time.Now()}
	runMu.Unlock()
	defer cancel()

	logger.Info("LunarHarness", scopeLabel+"已启动（琉璃）：%s", instruction)
	text, err := Run(taskCtx, instruction)

	runMu.Lock()
	if runSeq == seq {
		// 未被强制收尾：如实登记结果，并放行等待中的中断流程。
		runCancel = nil
		runState.Running = false
		runState.Stopping = false
		runState.FinishedAt = time.Now()
		if err != nil {
			if errors.Is(err, desktop.ErrCanceled) {
				runState.Error = "已中断"
			} else {
				runState.Error = err.Error()
			}
		} else {
			runState.Result = text
		}
		close(done)
	}
	runMu.Unlock()

	switch {
	case err == nil:
		logger.Info("LunarHarness", scopeLabel+"执行完成: %s", text)
	case errors.Is(err, desktop.ErrCanceled):
		logger.Warn("LunarHarness", scopeLabel+"已中断")
	default:
		logger.Error("LunarHarness", scopeLabel+"执行失败: %v", err)
	}
	return text, err
}

// Stop 请求中断当前任务并返回是否确有任务在处理。
//
// 第一次调用只发出取消；若任务在 stopWaitTimeout 内没有退出，自动强制收尾。
// 已经处于「停止中」时再次调用会立即强制收尾，保证界面与状态可恢复。
func Stop() bool {
	runMu.Lock()
	if !runState.Running {
		runMu.Unlock()
		return false
	}
	if runState.Stopping {
		forceFinishLocked("已中断（强制结束）")
		runMu.Unlock()
		logger.Warn("LunarHarness", scopeLabel+"被强制结束（第二次中断请求）")
		return true
	}
	cancel := runCancel
	done := runDone
	seq := runSeq
	runState.Stopping = true
	runMu.Unlock()

	logger.Warn("LunarHarness", scopeLabel+"收到中断请求，正在停止")
	if cancel != nil {
		cancel()
	}
	if done != nil {
		go waitDesktopStop(seq, done)
	}
	return true
}

// waitDesktopStop 等待任务退出；超时则强制收尾。
func waitDesktopStop(seq int64, done chan struct{}) {
	select {
	case <-done:
		return
	case <-time.After(stopWaitTimeout):
	}

	runMu.Lock()
	if runSeq == seq && runState.Running {
		forceFinishLocked("已中断（超时强制结束）")
		logger.Warn("LunarHarness", scopeLabel+"未在 %s 内退出，已强制收尾", stopWaitTimeout)
	}
	runMu.Unlock()
}

// forceFinishLocked 强制收尾（调用方需持有 runMu）：递增代次，让旧任务迟到的结果失效。
func forceFinishLocked(reason string) {
	runState.Running = false
	runState.Stopping = false
	runState.FinishedAt = time.Now()
	runState.Result = ""
	runState.Error = reason
	runCancel = nil
	runSeq++
}

// Snapshot 返回当前/最近一次运行状态快照。
func Snapshot() RunState {
	runMu.Lock()
	defer runMu.Unlock()
	return runState
}
