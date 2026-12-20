package life

// event_type.go 生活事件系统的类型与持久化结构。
//
// 生活事件只作为人格回合里的「背景素材」存在：由生活系统按概率产出，
// 交给月华 / 琉璃在对话中自然取用。它不是聊天正文，不派发执行器，
// 也不进入记忆库或前端消息流。

import (
	"fmt"
	"strings"
	"time"
)

// EventCategory 一条生活事件的维度。
type EventCategory string

const (
	EventWeather     EventCategory = "weather"
	EventSocial      EventCategory = "social"
	EventFood        EventCategory = "food"
	EventNews        EventCategory = "news"
	EventCreation    EventCategory = "creation"
	EventVideo       EventCategory = "video"
	EventShopping    EventCategory = "shopping"
	EventConsumption EventCategory = "consumption"
	EventTravel      EventCategory = "travel"
	EventScience     EventCategory = "science"
	EventFestival    EventCategory = "festival"
	EventWish        EventCategory = "wish"
	EventChore       EventCategory = "chore"
	EventExercise    EventCategory = "exercise"
	EventGame        EventCategory = "game"
	EventBedtime     EventCategory = "bedtime"
	EventScene       EventCategory = "scene"
	EventMeal        EventCategory = "meal"
	EventSnack       EventCategory = "snack"
)

// 生活场景：场景只描述两人当前所在的位置，用于内容取景与合法转移。
const (
	SceneLivingRoom = "客厅"
	SceneSofa       = "沙发"
	SceneLounge     = "躺椅"
	SceneDining     = "餐桌"
	SceneKitchen    = "厨房"
	SceneBedroom    = "卧室"
	SceneBed        = "床"
	SceneBathroom   = "卫生间"
	SceneBalcony    = "阳台"
	SceneStudy      = "书桌"
)

// LifeEvent 一次生活事件的渲染结果。
//
// Lead / Detail / Spark / Hook 分开保存，便于运行时消息分条展示，
// 也便于测试检查某一维度是否真的被覆盖。
type LifeEvent struct {
	ID        string        `json:"id"`
	Category  EventCategory `json:"category"`
	Slot      string        `json:"slot,omitempty"`
	Seed      string        `json:"seed,omitempty"`
	Title     string        `json:"title"`
	Scene     string        `json:"scene"`
	MoveFrom  string        `json:"move_from,omitempty"`
	MoveTo    string        `json:"move_to,omitempty"`
	Lead      string        `json:"lead"`
	Detail    string        `json:"detail,omitempty"`
	Spark     string        `json:"spark,omitempty"`
	Hook      string        `json:"hook,omitempty"`
	At        int64         `json:"at"`
	Signature string        `json:"signature,omitempty"`
}

// ContextText 把事件渲染成运行时消息。
//
// 只描述场景与素材，不写任何台词，也不携带用户标识；人格可以挑一两样
// 自然带进对话，不必逐条播报。
func (e LifeEvent) ContextText() string {
	if e.Lead == "" && e.Detail == "" {
		return ""
	}
	var b strings.Builder
	b.WriteString("## 此刻的生活\n")
	b.WriteString("（这是场景背景，不是对方刚说的话；挑一两样自然带进对话即可，不必逐条播报。）\n")
	b.WriteString("- 时间：")
	b.WriteString(time.Unix(e.At, 0).Format("15:04"))
	b.WriteString("\n- 场景：")
	b.WriteString(e.Scene)
	if e.MoveFrom != "" && e.MoveTo != "" && e.MoveFrom != e.MoveTo {
		b.WriteString("（刚从")
		b.WriteString(e.MoveFrom)
		b.WriteString("过来）")
	}
	b.WriteString("\n- 事件：")
	b.WriteString(e.Title)
	if e.Lead != "" {
		b.WriteString("\n- 由头：")
		b.WriteString(e.Lead)
	}
	if e.Detail != "" {
		b.WriteString("\n- 细节：")
		b.WriteString(e.Detail)
	}
	if e.Spark != "" {
		b.WriteString("\n- 也许：")
		b.WriteString(e.Spark)
	}
	if e.Hook != "" {
		b.WriteString("\n- 可以聊：")
		b.WriteString(e.Hook)
	}
	return b.String()
}

// EventState 生活事件系统的持久化状态。
//
// 槽位按「日期|槽位 ID」保存，保证每个饭点当天只掷一次独立概率；
// 日切时只清理过期槽位，不重置场景与安静时长。
type EventState struct {
	Day          string               `json:"day,omitempty"`
	CountToday   int                  `json:"count_today,omitempty"`
	LastAt       int64                `json:"last_at,omitempty"`
	NextEarliest int64                `json:"next_earliest,omitempty"`
	LastCategory EventCategory        `json:"last_category,omitempty"`
	CategoryAt   map[string]int64     `json:"category_at,omitempty"`
	Scene        string               `json:"scene,omitempty"`
	History      []string             `json:"history,omitempty"`
	Slots        map[string]EventSlot `json:"slots,omitempty"`
	// PetReminderMarks 桌面时间提醒已占用的时段（键：归属日期|时段，值：占用时间 Unix 秒）。
	PetReminderMarks map[string]int64 `json:"pet_reminder_marks,omitempty"`
	SnackDay         string           `json:"snack_day,omitempty"`
	SnackTimes       []string         `json:"snack_times,omitempty"`
	// LastTitle / LastLead 最近一条生活事件的标题与由头，供「话题延续」引用。
	LastTitle string `json:"last_title,omitempty"`
	LastLead  string `json:"last_lead,omitempty"`
	// LastContinueAt 上次话题延续提示的时间（Unix 秒）。
	LastContinueAt int64 `json:"last_continue_at,omitempty"`
}

// EventSlot 一个饭点 / 点心槽位当天的掷点结果。
type EventSlot struct {
	// Status 取 planned / skipped / fired / missed。
	Status string `json:"status"`
	// FireAt 计划触发时间（Unix 秒），仅 planned 时有意义。
	FireAt int64 `json:"fire_at,omitempty"`
}

// EventAnchors 可供事件库联动的真实素材。
//
// 由人格链注入，避免生活系统直接依赖记忆库或演绎任务；
// 没有素材时事件库自动退化为通用描述。
type EventAnchors struct {
	Wishes    []string
	Creations []string
}

// TopicContinuation 一条「接着上一轮聊」的运行时提示。
//
// 它不是新事件，不改变下一次事件的概率与冷却；只告诉人格这一轮可以
// 顺着刚才的话题补一句、追问或回应，而不是另起一个无关话题。
type TopicContinuation struct {
	At int64
	// AnchorTitle / AnchorLead 仅在上一轮生活事件仍然新鲜时提供，作为话题参考。
	AnchorTitle string
	AnchorLead  string
}

// ContextText 把话题延续提示渲染成运行时消息。
func (c TopicContinuation) ContextText() string {
	var b strings.Builder
	b.WriteString("## 对话延续\n")
	b.WriteString("（这一轮不引入新的生活事件。顺着上一轮还没聊完的话题继续：可以补一句、追问对方，或把刚才没说完的感受说完，不要另起无关话题。）")
	if c.AnchorTitle != "" {
		b.WriteString("\n- 如果还接得上，可以参考刚才的生活背景：")
		b.WriteString(c.AnchorTitle)
		if c.AnchorLead != "" {
			b.WriteString("——")
			b.WriteString(c.AnchorLead)
		}
	}
	return b.String()
}

// EventRuntimeMessage 把事件包装成运行时上下文正文。
func EventRuntimeMessage(event LifeEvent) string {
	return event.ContextText()
}

// EventSummary 一行事件摘要，用于日志与调试。
func EventSummary(event LifeEvent) string {
	return fmt.Sprintf("%s/%s %s", event.Category, event.Scene, event.Title)
}
