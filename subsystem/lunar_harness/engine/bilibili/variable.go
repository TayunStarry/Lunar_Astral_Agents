package bilibili

// variable.go B 站接口客户端的常量集中管理。

import (
	"time"

	"LunarSubsystem/LunarHarness/engine/netsource"
)

const (
	// UserAgent B 站接口要求的桌面端 UA（部分接口会拒绝无 UA / 非浏览器 UA 的请求）。
	UserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
	// Referer B 站接口的默认来源页。
	Referer = "https://www.bilibili.com/"
)

const (
	// viewURL 视频详情
	viewURL = "https://api.bilibili.com/x/web-interface/view?bvid="
	// playURL 播放地址
	playURL = "https://api.bilibili.com/x/player/playurl"
	// searchURL 关键词检索（%s 为已转义的检索词）
	searchURL = "https://api.bilibili.com/x/web-interface/search/type?search_type=video&keyword=%s&page=1"
	// replyAddURL 发布视频评论
	replyAddURL = "https://api.bilibili.com/x/v2/reply/add"
	// followTagURL 关注分组
	followTagURL = "https://api.bilibili.com/x/relation/tag"
)

const (
	// apiTimeout 普通 JSON 接口超时
	apiTimeout = 25 * time.Second
	// replyAddTimeout 发布评论超时
	replyAddTimeout = 25 * time.Second
	// followTimeout 特别关注读取超时
	followTimeout = 20 * time.Second
)

const (
	// maxJSONBytes JSON 响应体读取上限（8MB）
	maxJSONBytes = 8 << 20
)

const (
	// specialFollowTagID B 站「特别关注」分组的固定 tagid。
	specialFollowTagID = -10
	// specialFollowPageSize 关注分组单页人数，足够覆盖常见特别关注规模。
	specialFollowPageSize = 50
)

var (
	// httpTransport B 站直连接口共用的连接池。
	// 第二个参数开启代理环境变量跟随，与原生 http.DefaultTransport 的行为一致。
	httpTransport = netsource.NewHTTPTransport(false, true)

	// apiClient 普通 JSON 接口共用（25s）。
	apiClient = newBiliClient(httpTransport, apiTimeout)
)
