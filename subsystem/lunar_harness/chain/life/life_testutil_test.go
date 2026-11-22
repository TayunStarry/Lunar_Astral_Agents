package life

// life_testutil_test.go 生活链测试隔离：数据目录、全局状态、事件注册与注入点。
// 只重置现行机制（固定四步、回合五阶段、机会性维护），不重建已删除的旧流程。

import (
	"context"
	"testing"

	"LunarSubsystem/LunarHarness/agents/MutualForum"
	"LunarSubsystem/LunarHarness/chain/viewer"
	"LunarSubsystem/LunarHarness/engine/activity"
	"LunarSubsystem/LunarHarness/internal/testenv"
)

// lifeTestHooks 测试会替换的注入点快照，用例结束后原样还原，避免互相污染。
type lifeTestHooks struct {
	wishStep         func(context.Context) error
	moodStep         func(context.Context) error
	affectionStep    func(context.Context) error
	memoryStep       func(context.Context) error
	ensureWatchlist  func(context.Context) (viewer.WatchlistResult, error)
	biliAutoRespond  func(context.Context) (viewer.AutoRespondResult, error)
	forumAutoRespond func(context.Context) (MutualForum.Summary, error)
	pause            func() bool
	watchStep        func(context.Context, string) (viewer.WatchOutcome, error)
	setActivity      func(kind, text string)
	randHook         func(int) int
	chooseLifeEvent  func(context.Context, ChoiceRequest) (string, error)
	speak            func(context.Context, SpeakRequest) (SpeakResult, error)
	pushUtterance    func(string)
	recordUtterance  func(string)
	whitelistTarget  func() (WhitelistTarget, bool)
	bridgeSend       func(string) (string, error)
}

func snapshotLifeTestHooks() lifeTestHooks {
	return lifeTestHooks{
		wishStep:         wishStepHook,
		moodStep:         moodStepHook,
		affectionStep:    affectionStepHook,
		memoryStep:       memoryPendingStepHook,
		ensureWatchlist:  ensureWatchlistHook,
		biliAutoRespond:  biliAutoRespondHook,
		forumAutoRespond: forumAutoRespondHook,
		pause:            pauseHook,
		watchStep:        watchStepHook,
		setActivity:      setActivityHook,
		randHook:         randHook,
		chooseLifeEvent:  chooseLifeEventHook,
		speak:            speakHook,
		pushUtterance:    pushUtteranceHook,
		recordUtterance:  recordUtteranceHook,
		whitelistTarget:  whitelistTargetHook,
		bridgeSend:       bridgeSendHook,
	}
}

func (h lifeTestHooks) restore() {
	wishStepHook = h.wishStep
	moodStepHook = h.moodStep
	affectionStepHook = h.affectionStep
	memoryPendingStepHook = h.memoryStep
	ensureWatchlistHook = h.ensureWatchlist
	biliAutoRespondHook = h.biliAutoRespond
	forumAutoRespondHook = h.forumAutoRespond
	pauseHook = h.pause
	watchStepHook = h.watchStep
	setActivityHook = h.setActivity
	randHook = h.randHook
	chooseLifeEventHook = h.chooseLifeEvent
	speakHook = h.speak
	pushUtteranceHook = h.pushUtterance
	recordUtteranceHook = h.recordUtterance
	whitelistTargetHook = h.whitelistTarget
	bridgeSendHook = h.bridgeSend
}

// resetLifeForTest 隔离数据目录并重置生活链的全局状态、事件注册与注入点。
// 默认把所有外部依赖换成离线桩：用例只需替换自己真正要验证的那一环。
func resetLifeForTest(t *testing.T) {
	t.Helper()
	testenv.Isolate(t)
	old := snapshotLifeTestHooks()
	t.Cleanup(old.restore)

	mu.Lock()
	state = State{Version: 1, Used: map[string]int{}, LastRecords: map[string]string{}}
	registry = nil
	mu.Unlock()

	wishStepHook = func(context.Context) error { return nil }
	moodStepHook = func(context.Context) error { return nil }
	affectionStepHook = func(context.Context) error { return nil }
	memoryPendingStepHook = func(context.Context) error { return nil }
	ensureWatchlistHook = func(context.Context) (viewer.WatchlistResult, error) {
		return viewer.WatchlistResult{Reason: "测试环境跳过"}, nil
	}
	biliAutoRespondHook = func(context.Context) (viewer.AutoRespondResult, error) {
		return viewer.AutoRespondResult{Reason: "测试环境跳过"}, nil
	}
	forumAutoRespondHook = func(context.Context) (MutualForum.Summary, error) {
		return MutualForum.Summary{}, nil
	}
	pauseHook = func() bool { return false }
	watchStepHook = func(context.Context, string) (viewer.WatchOutcome, error) {
		return viewer.WatchOutcome{Reason: "测试环境跳过"}, nil
	}
	setActivityHook = activity.Set
	randHook = func(int) int { return dazeChance } // 默认不发呆
	chooseLifeEventHook = func(_ context.Context, req ChoiceRequest) (string, error) {
		if len(req.Candidates) == 0 {
			return "", nil
		}
		return req.Candidates[0].ID, nil
	}
	speakHook = func(context.Context, SpeakRequest) (SpeakResult, error) {
		return SpeakResult{Text: "测试发言", Channel: SpeakChannelFrontend}, nil
	}
	pushUtteranceHook = func(string) {}
	recordUtteranceHook = func(string) {}
	whitelistTargetHook = func() (WhitelistTarget, bool) { return WhitelistTarget{}, false }
	bridgeSendHook = func(string) (string, error) { return "测试投递完成", nil }
	Init()
}

// withFixedStepHooks 固定四步全部换成空实现，只让用例关心的环节产生副作用。
func withFixedStepHooks(t *testing.T) {
	t.Helper()
	wishStepHook = func(context.Context) error { return nil }
	moodStepHook = func(context.Context) error { return nil }
	affectionStepHook = func(context.Context) error { return nil }
	memoryPendingStepHook = func(context.Context) error { return nil }
}
