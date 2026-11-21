package MutualForum

// last_action.go 本轮论坛工具调用最后完成的有效动作。
//
// 这是给链侧生成运行时标题用的元数据：只记录工具名对应的动作、话题标题与作者，
// 不解析模型正文。读操作优先级低于写操作；同一轮内多次调用取最后一次。

import (
	"strings"
	"sync"

	"LunarSubsystem/LunarHarness/engine/activity"
)

const (
	actionCreateTopic = "create_topic"
	actionReply       = "reply"
	actionComment     = "comment"
	actionRead        = "read"
)

type lastAction struct {
	Action string
	Topic  string
	Actor  string
}

var (
	lastActionMu sync.Mutex
	lastActionAt lastAction
)

// ResetLastAction 在每轮开始前清空动作记录。
func ResetLastAction() {
	lastActionMu.Lock()
	lastActionAt = lastAction{}
	lastActionMu.Unlock()
}

// recordLastAction 记录一次成功动作；读操作不覆盖已有的写操作。
// 本次没有带出话题或作者时沿用上一次的值，避免回复动作丢标题。
func recordLastAction(action, topic, actor string) {
	lastActionMu.Lock()
	defer lastActionMu.Unlock()
	if action == actionRead && lastActionAt.Action != "" && lastActionAt.Action != actionRead {
		return
	}
	topic = strings.TrimSpace(topic)
	if topic == "" {
		topic = lastActionAt.Topic
	}
	actor = strings.TrimSpace(actor)
	if actor == "" {
		actor = lastActionAt.Actor
	}
	lastActionAt = lastAction{Action: action, Topic: topic, Actor: actor}
}

// LastActionActivity 把最近一次动作渲染为统一运行时标题；没有动作时返回空串。
func LastActionActivity() string {
	lastActionMu.Lock()
	action := lastActionAt
	lastActionMu.Unlock()
	switch action.Action {
	case actionCreateTopic:
		return activity.CreateTitle(action.Topic, activity.DetailWrite)
	case actionReply, actionComment:
		return activity.ReplyTitle(action.Topic, action.Actor)
	case actionRead:
		return activity.WatchTitle(action.Topic)
	default:
		return ""
	}
}
