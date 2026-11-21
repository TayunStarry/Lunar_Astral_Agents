package viewer

// type.go 哔哩观影的共享类型定义。
//
// 观影流程由生活链的五步回合编排驱动（见 chain/life）：
// 待看列表补齐 → 选片 → 切片理解 → 里程碑 → 被动回应。
// 待看列表与记忆的持久化由 engine/viewerstore 负责，
// B 站接口协议与响应字段映射由 engine/bilibili 负责。

import (
	"LunarSubsystem/LunarHarness/engine/bilibili"
	"LunarSubsystem/LunarHarness/engine/viewerstore"
)

// MentionTarget 分享时 @ 的目标：来自当前账号的特别关注列表。
type MentionTarget = bilibili.MentionTarget

// mentionComment 一条待发布评论与它自己的 @ 目标。
type mentionComment struct {
	Text    string
	Targets []MentionTarget
}

// mentionSession 一次评论发布会话：同一次浏览器会话里先读特别关注候选，再发布评论。
type mentionSession interface {
	// Candidates 特别关注候选（读取失败时为空，评论降级为不 @）。
	Candidates() []MentionTarget
	// Post 逐条发布评论，每条只挂自己的 @ 目标，返回（成功条数、是否真的 @ 到、错误）。
	Post(video viewerstore.WatchVideo, comments []mentionComment, aid int64) (int, bool, error)
	// Close 关闭浏览器会话。
	Close()
}

// directedWatch 对话者点名观看的准备工作结果。
//
// Segment 是刚下载好的片段，Session 是已经停在对应视频页的评论会话；
// 两者复用同一个浏览器窗口，本次观看不再另开页面。
type directedWatch struct {
	Segment viewerstore.WatchSegment
	Session mentionSession
}

// Config 哔哩观影的长期配置（local_data/config/bilibili.yaml）。
//
// videos_per_round 已移除：候选数量由机制决定。
type Config struct {
	// PreferenceKeywords 更倾向看的主题词（标题/标签命中即加分），来自配置文件。
	PreferenceKeywords []string `json:"preference_keywords"`

	// DesireKeywords 本轮强倾向词：由观看历史回流的主题词生成，权重高于静态偏好；
	// 只在本次运行内生效，不写回配置文件。
	DesireKeywords []string `json:"-"`

	// WatchlistBudgetSec 待看列表补齐整阶段的时间上限（秒）；<=0 用机制默认值。
	WatchlistBudgetSec int `json:"watchlist_budget_sec,omitempty"`
	// WatchlistCandidateBudgetSec 单个候选（采集+审核+下载）的子预算（秒）；<=0 用机制默认值。
	WatchlistCandidateBudgetSec int `json:"watchlist_candidate_budget_sec,omitempty"`
}

// videoLink 列表页上的视频卡片。
type videoLink struct {
	Href   string `json:"href"`
	Title  string `json:"title"`
	Score  int    `json:"-"`
	Source string `json:"-"`
}

// videoInfo 视频的基础信息（详情接口）。
type videoInfo = bilibili.Video

// commentItem 一条评论（视频印象与风险复核共用）。
type commentItem = bilibili.Comment

// videoRecord 一个候选视频的采集结果（审核材料与观看期视频印象共用）。
type videoRecord struct {
	Info     videoInfo     `json:"info"`
	Tags     []string      `json:"tags,omitempty"`
	Comments []commentItem `json:"comments,omitempty"`
	Danmaku  []string      `json:"danmaku,omitempty"`
}

// videoReview 主模型审核结果：只回答「是否适合公开讨论」。
type videoReview struct {
	Pass   bool   `json:"pass"`
	Reason string `json:"reason"`
}

// watchMedia 观看期补充的播放信息：评论发布所需的 aid 与实时弹幕。
//
// 读取失败不阻断观看，只在 Note 里说明并降级为无弹幕，评论发布时再尝试一次。
type watchMedia struct {
	Aid     int64    `json:"aid,omitempty"`
	Danmaku []string `json:"danmaku,omitempty"`
	Note    string   `json:"note,omitempty"`
}

// inboxSeenStore 已处理消息去重键的快照（键 → 最后处理时间）。
type inboxSeenStore struct {
	Keys map[string]int64
}

// notifyCategory 被动消息的分类（只处理 @ 与追评两类）。
type notifyCategory int

const (
	notifyAt notifyCategory = iota
	notifyVideoReply
	notifyVideoComment
	notifyDynamic
)

// String 类别名称（日志与提示词使用）。
func (c notifyCategory) String() string {
	switch c {
	case notifyAt:
		return "@我的"
	case notifyVideoReply:
		return "视频评论追评"
	case notifyVideoComment:
		return "视频新增评论"
	case notifyDynamic:
		return "动态互动"
	}
	return "通知"
}

// inboxItem 归一化后的待回应消息。
//
// 回应优先通过页面操作发布（找到对方评论 → 点回复 → 输入发送）；
// 页面定位失败时用 RootID/TargetID/SourceID 拼出正确的 root/parent 走接口兜底。
// 三个 ID 都来自消息中心，不需要自己推断评论树。
type inboxItem struct {
	Kind      string         `json:"kind"` // reply / at
	Category  notifyCategory `json:"category"`
	Venue     string         `json:"venue"` // video / dynamic / article
	Type      int            `json:"type"`  // 1=视频，11=图片动态，12=专栏，17=纯文字动态
	Oid       string         `json:"oid"`
	SourceID  string         `json:"source_id,omitempty"`
	RootID    string         `json:"root_id,omitempty"`
	TargetID  string         `json:"target_id,omitempty"`
	MessageID string         `json:"message_id,omitempty"`
	User      string         `json:"user"`
	Mid       int64          `json:"mid,omitempty"`
	Message   string         `json:"message"`
	MyContent string         `json:"my_content,omitempty"`
	Title     string         `json:"title,omitempty"`
	URI       string         `json:"uri,omitempty"`
	Time      int64          `json:"time,omitempty"`
}
