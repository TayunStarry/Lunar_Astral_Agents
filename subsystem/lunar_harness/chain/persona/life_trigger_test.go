package persona

// life_trigger_test.go 生活体系与未读消息的优先级约定。
//
// 新架构下生活系统只产出规划设想，不再有「强制事件抢占」通道：
// 有未读消息时先由人格回合回应，生活只在空档且空闲到期时运行。

import (
	"testing"

	"LunarSubsystem/LunarHarness/chain/life"
)

func TestLifeSystemWaitsForUnreadMessages(t *testing.T) {
	system := lifeSystem{}
	if ready, _ := system.Ready(TickSnapshot{Unread: 1, IdleTicks: life.IdleThreshold() + 10}); ready {
		t.Fatal("有未读消息时生活体系不应就绪")
	}
	if ready, _ := system.Ready(TickSnapshot{Unread: 0, IdleTicks: life.IdleThreshold() - 1}); ready {
		t.Fatal("空闲未到期时生活体系不应就绪")
	}
	if ready, _ := system.Ready(TickSnapshot{Unread: 0, IdleTicks: life.IdleThreshold()}); !ready {
		t.Fatal("空闲到期且无未读时生活体系应就绪")
	}
}
