package persona

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"LunarSubsystem/LunarHarness/agents/MemoryOrganizer"
	"LunarSubsystem/LunarHarness/engine/agentstatus"
	"LunarSubsystem/LunarHarness/engine/memory"
	"LunarSubsystem/LunarHarness/protocol/agentbase"
)

func resetMemoryNapTest(t *testing.T) {
	t.Helper()
	resetDialogueGlobals(t)
	previousSummarize := rotationSummarizeHook
	previousStandardize := rotationStandardizeHook
	previousFit := rotationFitHook
	previousReady := rotationMemoryReadyHook
	previousAppend := rotationAppendHook

	rotationQueue.mu.Lock()
	rotationQueue.started = false
	rotationQueue.persistEnabled = false
	rotationQueue.mu.Unlock()
	rotationActive.Store(false)
	agentstatus.Clear("")

	t.Cleanup(func() {
		rotationSummarizeHook = previousSummarize
		rotationStandardizeHook = previousStandardize
		rotationFitHook = previousFit
		rotationMemoryReadyHook = previousReady
		rotationAppendHook = previousAppend
		rotationQueue.mu.Lock()
		rotationQueue.jobs = nil
		rotationQueue.prevSummary = ""
		rotationQueue.started = false
		rotationQueue.persistEnabled = false
		rotationQueue.mu.Unlock()
		rotationActive.Store(false)
		agentstatus.Clear("")
		unreadMu.Lock()
		unreadContext = nil
		turnContext = nil
		unreadMu.Unlock()
	})
}

func pushNapTestJob(id, content string, nextAttemptAt int64, attempts int) {
	rotationQueue.mu.Lock()
	rotationQueue.jobs = append(rotationQueue.jobs, rotationJob{
		ID:            id,
		CreatedAt:     time.Now().Unix(),
		Attempts:      attempts,
		NextAttemptAt: nextAttemptAt,
		Items: []rotationItem{{
			Namespace: "月华",
			Role:      RoleUser,
			Content:   content,
			Timestamp: 100,
		}},
	})
	rotationQueue.mu.Unlock()
}

func TestNapSystemPriorityAndReadyGating(t *testing.T) {
	if newNapSystem(nil).Priority() <= (dialogueSystem{}).Priority() {
		t.Fatal("小憩优先级应高于对话体系")
	}
	if (dialogueSystem{}).Priority() <= newLifeSystem().Priority() {
		t.Fatal("对话优先级应高于生活体系")
	}
	step := newAsyncStep()
	nap := newNapSystem(step)
	if ready, _ := nap.Ready(TickSnapshot{RotationDue: 0}); ready {
		t.Fatal("没有到期整理任务时小憩不应就绪")
	}
	if ready, _ := nap.Ready(TickSnapshot{RotationDue: 2}); !ready {
		t.Fatal("有到期整理任务且生活空闲时应就绪")
	}

	release := make(chan struct{})
	step.start(context.Background(), func(_ context.Context) error {
		<-release
		return nil
	}, nil)
	if ready, _ := nap.Ready(TickSnapshot{RotationDue: 2}); ready {
		close(release)
		step.wait(time.Second)
		t.Fatal("生活步骤在途时小憩不应启动，避免和异步生活推理重叠")
	}
	close(release)
	if !step.wait(time.Second) {
		t.Fatal("生活步骤未结束")
	}
	if ready, _ := nap.Ready(TickSnapshot{RotationDue: 1}); !ready {
		t.Fatal("生活步骤结束后应允许小憩")
	}
}

func TestRunMemoryNapProcessesAllDueJobsInExclusiveSession(t *testing.T) {
	resetMemoryNapTest(t)
	pushNapTestJob("job-1", "月华喜欢在周末烘焙草莓蛋糕", 0, 0)
	pushNapTestJob("job-2", "月华记得用户答应一起看红叶", 0, 0)
	if due := rotationDueCount(time.Now()); due != 2 {
		t.Fatalf("到期任务数 = %d，期望 2", due)
	}

	var standardizeCalls atomic.Int32
	var appendCalls atomic.Int32
	rotationMemoryReadyHook = func() bool { return true }
	rotationSummarizeHook = func(_ context.Context, _ string, _ []MemoryOrganizer.SummaryInput, _ int) (string, error) {
		if agentstatus.Current() != agentstatus.Napping {
			t.Errorf("整理期间人物状态 = %q，期望 napping", agentstatus.Current())
		}
		if !rotationActive.Load() {
			t.Error("整理期间 rotationActive 应为 true")
		}
		return "小憩摘要", nil
	}
	rotationStandardizeHook = func(ctx context.Context, contents []string, _ int) (MemoryOrganizer.BatchResult, error) {
		standardizeCalls.Add(1)
		if !agentbase.InExclusiveInference(ctx) {
			t.Error("标准化调用上下文应处于独占会话")
		}
		if agentbase.InExclusiveInference(context.Background()) {
			t.Error("后台普通上下文不应处于独占会话")
		}
		return MemoryOrganizer.BatchResult{Entries: []string{"整理后的记忆：" + strings.Join(contents, "；")}}, nil
	}
	rotationAppendHook = func(_ context.Context, records []memory.RotationRecord) (memory.RotationWriteReport, error) {
		appendCalls.Add(1)
		return memory.RotationWriteReport{Written: len(records)}, nil
	}

	if err := runMemoryNap(context.Background()); err != nil {
		t.Fatalf("小憩执行失败: %v", err)
	}
	if standardizeCalls.Load() != 2 || appendCalls.Load() != 2 {
		t.Fatalf("两次到期任务应在同一小憩内连续处理: standardize=%d append=%d", standardizeCalls.Load(), appendCalls.Load())
	}
	if rotationPendingCount() != 0 {
		t.Fatalf("小憩结束后队列应清空，剩余 %d", rotationPendingCount())
	}
	if rotationActive.Load() {
		t.Fatal("小憩结束后 rotationActive 应复位")
	}
	if agentstatus.Current() != "" {
		t.Fatalf("小憩结束后人物状态应恢复待机，实际 %q", agentstatus.Current())
	}
}

func TestEnqueueDuringNapSendsRotationFastAck(t *testing.T) {
	resetMemoryNapTest(t)
	records := captureFastAck(t)
	rotationActive.Store(true)
	EnqueueMessage(PostMessage{Role: RoleUser, Content: "月华，在忙吗？"})
	got := records()
	if len(got) != 1 {
		t.Fatalf("小憩期间收到用户消息应先发一句旁白，实际 %d 条", len(got))
	}
	// 同一轮内再来消息不重复推旁白。
	EnqueueMessage(PostMessage{Role: RoleUser, Content: "月华？"})
	if len(records()) != 1 {
		t.Fatalf("同一轮内旁白应去重，实际 %d 条", len(records()))
	}
}

func TestRunMemoryNapBackoffThenFallback(t *testing.T) {
	resetMemoryNapTest(t)
	pushNapTestJob("job-fail", "月华喜欢在雨天听旧唱片", 0, 0)

	var standardizeCalls atomic.Int32
	var appendCalls atomic.Int32
	rotationMemoryReadyHook = func() bool { return true }
	rotationSummarizeHook = func(_ context.Context, _ string, _ []MemoryOrganizer.SummaryInput, _ int) (string, error) {
		return "", nil
	}
	rotationStandardizeHook = func(_ context.Context, _ []string, _ int) (MemoryOrganizer.BatchResult, error) {
		standardizeCalls.Add(1)
		return MemoryOrganizer.BatchResult{}, errors.New("模型不可用")
	}
	rotationAppendHook = func(_ context.Context, records []memory.RotationRecord) (memory.RotationWriteReport, error) {
		appendCalls.Add(1)
		return memory.RotationWriteReport{Written: len(records)}, nil
	}

	if err := runMemoryNap(context.Background()); err != nil {
		t.Fatalf("首次失败不应让调度报错: %v", err)
	}
	rotationQueue.mu.Lock()
	if len(rotationQueue.jobs) != 1 {
		rotationQueue.mu.Unlock()
		t.Fatalf("失败任务应保留在队列，实际 %d", len(rotationQueue.jobs))
	}
	job := rotationQueue.jobs[0]
	rotationQueue.mu.Unlock()
	if job.Attempts != 1 || job.NextAttemptAt <= time.Now().UnixMilli() {
		t.Fatalf("失败任务应写入退避: %+v", job)
	}
	if appendCalls.Load() != 0 {
		t.Fatal("首次失败不应入库")
	}
	if rotationDueCount(time.Now()) != 0 {
		t.Fatal("退避中的队首任务不应让下次 Tick 再次启动小憩")
	}
	backoffUntil := time.Now().Add(rotationRetryDelay(1) + time.Second)
	if rotationDueCount(backoffUntil) != 1 {
		t.Fatal("退避到期后任务应重新计入待整理")
	}
	if rotationActive.Load() || agentstatus.Current() != "" {
		t.Fatal("失败退出小憩后状态与标记应复位")
	}

	// 退避期间再次调用不应触发任何整理。
	if err := runMemoryNap(context.Background()); err != nil {
		t.Fatalf("退避期间小憩调用不应报错: %v", err)
	}
	if standardizeCalls.Load() != 1 {
		t.Fatalf("退避期间不应调用模型，实际 standardize=%d", standardizeCalls.Load())
	}

	// 模拟退避到期：第二次失败达到尝试上限，转本地兜底入库。
	rotationQueue.mu.Lock()
	rotationQueue.jobs[0].NextAttemptAt = 0
	rotationQueue.mu.Unlock()
	if err := runMemoryNap(context.Background()); err != nil {
		t.Fatalf("兜底小憩执行失败: %v", err)
	}
	if standardizeCalls.Load() != 2 {
		t.Fatalf("第二次应再次尝试标准化，实际 %d", standardizeCalls.Load())
	}
	if appendCalls.Load() != 1 {
		t.Fatalf("达到上限后应走兜底入库一次，实际 %d", appendCalls.Load())
	}
	if rotationPendingCount() != 0 {
		t.Fatalf("兜底成功后队列应清空，剩余 %d", rotationPendingCount())
	}
}
