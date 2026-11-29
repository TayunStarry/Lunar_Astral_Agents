package life

// type.go 生活体系的类型定义。
//
// 生活系统只剩两件事：固定维护（愿望 / 心情 / 态度 / 记忆整理）与
// 产出「生活规划设想」。所有业务动作（含看视频）都由人格在聊天里互相喊一声，
// 再由被喊的那个人格在自己的回合里用工具完成，生活侧不再派发执行器。

import (
	"time"

	"LunarSubsystem/LunarHarness/engine/bilibili"
)

// 生活活动类别。
const (
	// activityKindIdle 纯空闲：醒来但什么都不做（发呆 / 逛街 / 休息），不调用模型
	activityKindIdle = "idle"
	// activityKindPlan 产出了一条生活规划，推入聊天由另一人格接手
	activityKindPlan = "plan"
)

// State 生活体系持久化状态。
type State struct {
	Version int    `json:"version"`
	Date    string `json:"date"`
	// LastPlanAt 上次产出规划的时间（Unix 秒）
	LastPlanAt int64 `json:"last_plan_at,omitempty"`
	// LastPlanOwner 上次规划的归属人格
	LastPlanOwner string `json:"last_plan_owner,omitempty"`
	// LastPlanText 上次规划的正文：再次规划时作为「不要重复」的输入，并拦掉完全重复的一条
	LastPlanText string `json:"last_plan_text,omitempty"`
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
	// LastActivity 最近一次生活活动（纯空闲的「发呆 / 逛街 / 休息」或规划类别的中文标签）
	LastActivity string `json:"last_activity,omitempty"`
	// LastActivityKind 活动类别：idle（纯空闲，未调用模型）/ plan（产出了规划）
	LastActivityKind string `json:"last_activity_kind,omitempty"`
	// LastActivityAt 最近一次生活活动时间（Unix 秒）
	LastActivityAt int64 `json:"last_activity_at,omitempty"`
	UpdatedAt      int64 `json:"updated_at"`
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

// Plan 生活规划设想：只描述想做什么，不执行。
type Plan struct {
	// Owner 归属人格（agentinfo.PersonaLunar / PersonaCrystal）
	Owner string `json:"owner"`
	// Category 规划类别（watch / paint / music / perform / forum / web / file_edit / config）
	Category string `json:"category"`
	// Message 以发送方人格口吻写给对方的一句话，直接就是聊天里的正文
	Message string `json:"message"`
}

// PlanRequest 生活规划智能体的输入。
type PlanRequest struct {
	Now time.Time
	// Voices 两个人格各自的完整设定（直接取自人格系统提示词，按人格标识索引）
	Voices    map[string]string
	Moods     map[string]string
	Records   []string
	Abilities []PlanAbility
}

// PlanAbility 某个可规划的能力，用于告诉模型「人格能做什么」。
type PlanAbility struct {
	ID    string
	Label string
	Owner string
	Hint  string
}

// Env 记忆整理执行器使用的空环境（保留以复用 memory_event.go 的步骤接口）。
type Env struct {
	Now         time.Time
	MoodLabel   string
	LastRecords map[string]string
}

// EventStep 记忆整理单个原子步骤的结果。
type EventStep struct {
	Done   bool
	Record string
	Detail string
}

// memoryRunData 记忆整理运行状态（仅用于进度展示）。
type memoryRunData struct {
	Index int `json:"index"`
	Total int `json:"total"`
}
