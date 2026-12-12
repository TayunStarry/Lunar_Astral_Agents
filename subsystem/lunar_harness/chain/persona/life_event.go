package persona

// life_event.go 把愿望与历史演绎作品接给生活事件库。
//
// 生活系统不直接依赖记忆库或演绎任务：人格链在启动时注入一个只读素材
// 提供者，事件真正命中后才调用，避免每回合查询。

import (
	"strings"

	"LunarSubsystem/LunarHarness/agents/Storyboard"
	"LunarSubsystem/LunarHarness/chain/life"
	"LunarSubsystem/LunarHarness/engine/wishchain"
)

func lifeEventAnchors() life.EventAnchors {
	anchors := life.EventAnchors{}
	seen := make(map[string]bool)

	for _, wish := range wishchain.List() {
		content := strings.TrimSpace(wish.Content)
		if content == "" || seen[content] {
			continue
		}
		seen[content] = true
		anchors.Wishes = append(anchors.Wishes, content)
	}

	for _, task := range Storyboard.TaskList(2) {
		title := strings.TrimSpace(task.Title)
		if title == "" {
			continue
		}
		label := "之前做过的《" + title + "》"
		if seen[label] {
			continue
		}
		seen[label] = true
		anchors.Creations = append(anchors.Creations, label)
	}
	return anchors
}
