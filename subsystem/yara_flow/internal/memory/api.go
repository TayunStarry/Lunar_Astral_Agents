// Package memory 是 YaraFlow 唯一的记忆入口。
//
// 扁平单包：存储、召回、注入、写入、嵌入与索引都放在本包内，不拆子包。
// 依赖方向单向：processor / webui / psyche → memory → storage / embedding / llm。
// memory 不导入 processor、chat、psyche、webui，避免反向依赖。
package memory

import (
	"strings"
	"time"
)

// Kind 记忆条目类型。
type Kind int

const (
	// KindFact 长期人物事实（mem_facts）。
	KindFact Kind = iota + 1
	// KindEpisode 中期情景（mem_episodes）。
	KindEpisode
	// KindProfile 人物画像投影（mem_profiles）。
	KindProfile
	// KindRaw 原始聊天片段（messages + messages_fts），用于原文召回。
	KindRaw
)

func (k Kind) String() string {
	switch k {
	case KindFact:
		return "fact"
	case KindEpisode:
		return "episode"
	case KindProfile:
		return "profile"
	case KindRaw:
		return "raw"
	default:
		return "unknown"
	}
}

// Scope 记忆作用域：group:<群号> 或 private:<QQ号>。
// 与 mem_* 表的 scope_id 列一一对应，不做额外编码。
type Scope struct {
	Kind string // group / private
	ID   string
}

// String 返回写入 scope_id 列的形式；任一字段为空时返回空串（调用方应拒绝空 scope）。
func (s Scope) String() string {
	if s.Kind == "" || s.ID == "" {
		return ""
	}
	return s.Kind + ":" + s.ID
}

// ScopeFor 按既有约定推导作用域：群聊用群号，私聊（群号为空 / "0" / local:*）用发送者。
func ScopeFor(groupID, senderID string) Scope {
	if groupID == "" || groupID == "0" || strings.HasPrefix(groupID, "local:") {
		return Scope{Kind: "private", ID: senderID}
	}
	return Scope{Kind: "group", ID: groupID}
}

// Message 待写入的一条会话消息。ID 必须是已落库的消息主键，写入流水线按 id 回读原文。
type Message struct {
	ID         int64
	Scope      Scope
	SenderID   string
	SenderName string
	Content    string
	Direction  string // in / out
	EventTS    time.Time
}

// RecallRequest 召回请求。语义优先：Query 是当前用户消息原文。
type RecallRequest struct {
	Query    string
	Scope    Scope
	PersonID string // 说话者；空表示不按人过滤
	Kinds    []Kind // 默认 facts + episodes
	TopK     int    // 默认取配置 recall.top_k
	MinScore float32
	From, To time.Time
	// AllScopes 跨全部作用域召回（主动查询工具的"跨群"语义）；true 时忽略 Scope。
	AllScopes   bool
	BudgetChars int
	// NoRecentFallback 语义/FTS 都没命中时，不用最近条目兜底。
	NoRecentFallback bool
}

// RecallItem 召回结果的一行，带证据锚点便于模型引用原话。
type RecallItem struct {
	Kind       Kind
	ID         int64
	PersonID   string
	ScopeID    string // 条目所属 scope（跨群查询时用于标出来源）
	Text       string
	Score      float32 // 原始召回分（语义相似度 / FTS 名次）
	Rank       float32 // 叠加鲜活度、重要度后的排序分
	Confidence float64
	EventTS    int64
	RankTS     int64 // 排序用的时间锚点（情景最后一次被提到），0 表示退回 EventTS
	MsgIDs     []int64
	Label      string // 真人 / AI人格 / 系统
	MatchedBy  string // semantic / keyword / filter
}

// InjectionRequest 被动注入请求。
type InjectionRequest struct {
	SessionID string
	Query     string
	Scope     Scope
	PersonID  string
	// Turn 会话轮次（从 1 开始）；0 表示由包内按 SessionID 自增。
	Turn int
}

// Injection 被动注入结果。
// Text 为空且 Skipped=false 表示触发成立但本轮无可用条目（不注入，避免空块污染上下文）。
type Injection struct {
	Text       string
	ItemIDs    []int64
	Skipped    bool
	SkipReason string
}
