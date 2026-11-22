package thinking

import (
	"strings"
	"testing"

	"LunarSubsystem/LunarHarness/engine/activity"
	"LunarSubsystem/LunarHarness/engine/config"
)

// TestRuntimeMessageCarriesActivity 每轮运行时消息按事件类型列出活动，且随写入刷新。
func TestRuntimeMessageCarriesActivity(t *testing.T) {
	oldDir := config.LocalDir
	config.LocalDir = t.TempDir()
	t.Cleanup(func() { config.LocalDir = oldDir })

	activity.Set(activity.KindWatch, "正在整理今天的观影笔记")
	first, _ := buildRuntimeGlobalMessage().Content.(string)
	if !strings.Contains(first, "## 刚才在做什么") ||
		!strings.Contains(first, "- 看视频：正在整理今天的观影笔记") {
		t.Fatalf("运行时消息未携带活动条目：%s", first)
	}

	activity.Set(activity.KindForum, "正在和论坛里的朋友聊天")
	activity.Set(activity.KindWatch, "刚看完第二段")
	second, _ := buildRuntimeGlobalMessage().Content.(string)
	if !strings.Contains(second, "- 看视频：刚看完第二段") ||
		!strings.Contains(second, "- 逛论坛：正在和论坛里的朋友聊天") {
		t.Fatalf("运行时消息应按事件类型分别刷新：%s", second)
	}
}
