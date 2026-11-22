package activity

import "sync"

const (
	// stateFile 活动状态文件（相对 LocalDir），与心情状态同目录。
	stateFile = "database/life/activity_state.json"
	// fieldPrefix 运行时消息里活动条目的统一前缀。
	fieldPrefix = "刚才在做什么："
	// stateVersion 当前状态文件版本。
	stateVersion = 1
	// dayLayout 跨日清空用的日期格式。
	dayLayout = "2006-01-02"
)

// 事件类型常量：生活事件与回合阶段共用同一套 key，
// 避免各链在写活动状态时各自拼字符串。
const (
	// KindWatch 看视频。
	KindWatch = "watch"
	// KindForum 逛互助论坛。
	KindForum = "forum"
	// KindCreative 创作。
	KindCreative = "creative"
	// KindStoryboard 演绎。
	KindStoryboard = "storyboard"
	// KindDiary 写日记。
	KindDiary = "diary"
	// KindSpeak 随口说一句。
	KindSpeak = "speak"
	// KindDaze 发呆。
	KindDaze = "daze"
	// KindWatchlist 补齐待看列表。
	KindWatchlist = "watchlist"
	// KindBiliReply 回应 B 站消息。
	KindBiliReply = "bili_reply"
	// KindForumReply 回应互助论坛消息。
	KindForumReply = "forum_reply"
	// KindLifeFixed 生活回合的固定整理步骤。
	KindLifeFixed = "life_fixed"
	// KindLifeGeneral 生活链的其它通用状态。
	KindLifeGeneral = "life_general"
)

// kindOrder 运行时消息里的固定展示顺序。
var kindOrder = []string{
	KindWatch,
	KindForum,
	KindCreative,
	KindStoryboard,
	KindDiary,
	KindSpeak,
	KindWatchlist,
	KindBiliReply,
	KindForumReply,
	KindLifeFixed,
	KindLifeGeneral,
	KindDaze,
}

// kindLabels 事件类型中文名。
var kindLabels = map[string]string{
	KindWatch:       "看视频",
	KindForum:       "逛论坛",
	KindCreative:    "创作",
	KindStoryboard:  "演绎",
	KindDiary:       "写日记",
	KindSpeak:       "随口说",
	KindDaze:        "发呆",
	KindWatchlist:   "补待看列表",
	KindBiliReply:   "回 B 站消息",
	KindForumReply:  "回论坛消息",
	KindLifeFixed:   "整理生活",
	KindLifeGeneral: "生活",
}

var (
	mu     sync.Mutex
	state  State
	loaded bool
)
