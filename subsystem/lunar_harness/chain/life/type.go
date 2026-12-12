package life

// type.go 生活体系的类型定义。
//
// 生活系统负责三件事：固定维护（愿望 / 心情 / 对他人态度）、
// 在长时间空闲时唤醒一个人格，以及为「月华 ↔ 琉璃」的互动回合
// 维护生活事件状态、事件库并产出本轮的生活背景素材。
// 记忆整理不在这里：窗口轮转时由人格链的轮转管线异步完成。
// 生活侧不生成聊天正文、不派发执行器，所有说话与工具调用都发生在人格回合里。

import (
	"LunarSubsystem/LunarHarness/engine/bilibili"
)

// State 生活体系持久化状态。
type State struct {
	Version int `json:"version"`
	// LastWakeAt 上次唤醒人格的时间（Unix 秒）
	LastWakeAt int64 `json:"last_wake_at,omitempty"`
	// LastWakePersona 上次被唤醒的人格：下次唤醒另一个人，保证双方都有发起机会
	LastWakePersona string `json:"last_wake_persona,omitempty"`
	// BiliPending 待投递的 B 站消息队列：逐条投递，直到清空
	BiliPending []BiliMessage `json:"bili_pending,omitempty"`
	// BiliReplyPending 待回帖队列：发布失败后重试
	BiliReplyPending []BiliReplyTask `json:"bili_reply_pending,omitempty"`
	// BiliSeen 已处理过的消息中心条目 ID（只保留最近若干条）
	BiliSeen []string `json:"bili_seen,omitempty"`
	// BiliReplied 已经成功回过的评论坐标（venue|type|oid|parent），
	// 用来保证同一条评论不会因为重启、重复通知或重试而回复两次。
	BiliReplied []string `json:"bili_replied,omitempty"`
	// BiliWatermark 已处理到的最新消息时间（Unix 秒）：早于它的消息视为已经回应过。
	BiliWatermark int64 `json:"bili_watermark,omitempty"`
	// LastBiliPullAt 上次拉取消息中心的时间（Unix 秒）
	LastBiliPullAt int64 `json:"last_bili_pull_at,omitempty"`
	// Event 生活事件系统的持久化状态：日切、饭点槽位、场景与冷却。
	Event     EventState `json:"event,omitempty"`
	UpdatedAt int64      `json:"updated_at"`
}

// BiliMessage 一条待投递的 B 站消息。
//
// 只保留消息本体与回帖坐标：不携带对方原评论、视频标题、历史串等关联上下文。
type BiliMessage struct {
	// MessageID 消息中心条目 ID（去重）
	MessageID string `json:"message_id,omitempty"`
	// Mid 消息发送者的 B 站 UID（同一批消息里每位用户只回一条）
	Mid int64 `json:"mid,omitempty"`
	// User 发言用户名（B 站消息中心给出的真实昵称）
	User string `json:"user"`
	// Body 消息正文
	Body string `json:"body"`
	// Target 回帖坐标
	Target bilibili.ReplyTarget `json:"target"`
	// Time 消息时间（Unix 秒）
	Time int64 `json:"time,omitempty"`
}

// BiliReplyTask 一条待回帖任务。
type BiliReplyTask struct {
	Target    bilibili.ReplyTarget `json:"target"`
	Text      string               `json:"text"`
	Attempts  int                  `json:"attempts,omitempty"`
	LastError string               `json:"last_error,omitempty"`
}
