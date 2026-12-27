package Watch

// variable.go 观影能力的常量与模块名。

import "time"

const (
	// Module 观影能力日志模块名
	Module = "BilibiliWatch"
	// autoWatchTimeout 一次观看（下载 + 视觉切片描述）的总超时
	autoWatchTimeout = 5 * time.Minute
	// searchCandidates 搜索候选条数：搜到后从中随机挑一条
	searchCandidates = 20
	// watchQuality 播放地址清晰度（360P，抽帧够用且下载快）
	watchQuality = 32
	// watchDownloadTimeout 下载视频的超时
	watchDownloadTimeout = 2 * time.Minute
	// maxWatchVideoBytes 单个下载体积上限（抽帧只需要画面，不做收藏入库）
	maxWatchVideoBytes = 256 << 20
	// maxCommentMentions 一条视频评论最多 @ 的特别关注人数
	maxCommentMentions = 3
	// pendingCommentTTL 待评论视频的有效期：超时后月华再说的话不再当作看完视频的发言
	pendingCommentTTL = 5 * time.Minute
)
