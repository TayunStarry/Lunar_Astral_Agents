package persona

// memory_write_test.go 记忆归属：人格消息以 assistant 落库，用户消息以 user 落库。

import (
	"testing"

	"LunarSubsystem/LunarHarness/engine/memory"
)

// TestMemorySpeakerRolePersonaIsAssistant 人格以用户身份进入队列时，
// 记忆归属仍是该人格，角色锁定为助理。
func TestMemorySpeakerRolePersonaIsAssistant(t *testing.T) {
	speaker, role := memorySpeakerRole(PostMessage{Role: RoleUser}, "[用户: 琉璃]: 傍晚一起散步")
	if speaker != "琉璃" || role != memory.RoleAssistant {
		t.Fatalf("人格消息应以 assistant 归属琉璃，实得 %q / %q", speaker, role)
	}
	speaker, role = memorySpeakerRole(PostMessage{Role: RoleUser}, "[用户: 阿澈]: 晚上吃啥")
	if speaker != "阿澈" || role != memory.RoleUser {
		t.Fatalf("用户消息应以 user 归属发言人，实得 %q / %q", speaker, role)
	}
}
