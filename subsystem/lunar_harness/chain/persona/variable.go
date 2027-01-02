package persona

import (
	"math/rand"
	"sync"
	"sync/atomic"
	"time"

	"LunarSubsystem/LunarHarness/agents/DialogueBridging"
	"LunarSubsystem/LunarHarness/agents/Search"
	"LunarSubsystem/LunarHarness/agents/Watch"
	"LunarSubsystem/LunarHarness/engine/database"
	"LunarSubsystem/LunarHarness/engine/logger"
)

// 操作性状态文件的相对路径（统一经 engine/database 按后缀归档）。
var (
	// conversationCacheFile 对话缓存文件（相对 LocalDir）
	conversationCacheFile = database.RelFor("messages.json")
	// tickStateFile 调度器状态文件（相对 LocalDir）
	tickStateFile = database.RelFor("tick_state.json")
	// routeStateFile 路由状态文件（相对 LocalDir）
	routeStateFile = database.RelFor("route_state.json")
)

// ==== 日志标签 ====

const lunarCoreModule = "Dialogue"

// lunarLoopRetries 模型输出陷入重复时，单次调用的额外重试次数。
// 对话者的正式回答对完整性要求高，命中后先重试一次；仍失败交给人格回合的失败处理。
const lunarLoopRetries = 1

// desktopActorStopHook 对话者开始推理前需终止的外部桌面智能体中断器（宿主注入，返回是否确有任务被中断）。
var desktopActorStopHook atomic.Pointer[func() bool]

// 远程图片回源：超时与大小上限（本机文件与同源地址不受此限制）
const (
	// remoteImageTimeout 远程图片回源超时
	remoteImageTimeout = 30 * time.Second
	// maxRemoteImageBytes 远程图片回源上限（32 MiB）：
	// 网页原图与聊天图片通常远小于此值，留足余量同时避免无上限读入内存。
	maxRemoteImageBytes = 32 * 1024 * 1024
	// maxPainterRefDocBytes 从文档片段解析参考图时最多读取的字节数
	maxPainterRefDocBytes = 256 * 1024
	// maxPainterReferences 单次绘图任务最多携带的参考图数量
	maxPainterReferences = 4
)

// ==== 队列与思考状态 ====

var (
	// unreadMu 保护统一未读队列与本回合消息缓冲
	unreadMu sync.Mutex
	// unreadContext 统一未读队列：文本与视频/音频 URL 内容项按到达时序混排
	unreadContext []PostMessage
	// turnContext 本回合消息缓冲：pullContext 取走队列后由 writeMessage 写入这里，
	// 供本轮上下文重组与回合末写入近期窗口。它不会回填 unreadContext——
	// 否则提前返回的分支（如点名琉璃）会把同一批消息留在队列里，下个 Tick 反复处理。
	turnContext []PostMessage
	// lastUserTextMu 保护最新用户发言
	lastUserTextMu sync.Mutex
	// lastUserText 最新用户发言（供生活体系更新心情/情感取向）
	lastUserText string

	// fastAckSent 本轮人格回合是否已经发过高耗时任务的快速应答
	fastAckSent bool
	// finalResponse 最终响应
	finalResponse string
	// lastFailure 本轮应答失败原因（空串表示本轮没有失败）
	lastFailure string
	// memoryReady 记忆库是否已初始化
	memoryReady bool

	// stateMu 保护上述人格回合状态字段
	stateMu sync.Mutex
)

// ==== 运行时实例 ====

var (
	// runtimeMu 串行化启动/停止
	runtimeMu sync.Mutex
	// running 循环是否已启动
	running atomic.Bool
	// agentReady 智能体是否已就绪（数据导出等宿主侧入口据此判断）
	agentReady atomic.Bool
	// stopCh 循环停止信号
	stopCh chan struct{}
	// loopWG 循环退出等待
	loopWG sync.WaitGroup
	// dialogueRole 对话者角色实例
	dialogueRole *DialogueRole
)

// ==== 工具注册表 ====

// dialogueModelRun 对话者单轮模型调用入口；测试可替换，生产默认走 ModelBuilder.run。
var dialogueModelRun ModelRunFunc = defaultModelRun

// 工具处理函数注册表在 protocol/toolreg：声明在智能体，执行器由本链装配时注册。

// ==== 广播 ====

var (
	// PushMessageFunc 结构化广播函数，由装配层注入为统一集线器的 BroadcastMessage。
	// 未注入时打一条明确错误，避免推送静默丢失让对话表现为「模型说了但前端没收到」。
	PushMessageFunc func(msgType string, data any) = func(msgType string, data any) {
		logger.Error(lunarCoreModule, "PushMessageFunc 未初始化, 消息类型: %s", msgType)
	}
)

// ==== 对话缓存 ====

var (
	// cacheMu 保护近期记忆缓存
	cacheMu sync.Mutex
	// cachedMessages 缓存内存副本（与 messages.json 一一对应）
	cachedMessages []CachedMessage
	// lastSnapshot 上次成功写盘的序列化快照
	lastSnapshot string
)

// ==== 常量 ====

const (
	// maxCacheMessages 近期记忆与对话窗口共用的消息条数上限（128 条）。
	//
	// 字符预算会先一步触发治理；条数上限是保底：达到上限时一次性淘汰最早的
	// 80 条、保留最新 48 条，剩下的继续累加，直到下一次触顶。一次多退一些，
	// 窗口能在更长的时间里保持整体追加，引擎快照才能持续从末尾续算。
	maxCacheMessages = 128
	// recentKeepMessages 触顶后保留的最新条数。
	recentKeepMessages = 48
	// recentArchiveBatch 单次触顶淘汰的条数（128 - 48）。
	recentArchiveBatch = maxCacheMessages - recentKeepMessages
	// archiveWriteBatch 淘汰记录写入记忆库时的分组条数：
	// 80 条按 20 条一组，分组生成向量并按发言人批量落盘。
	archiveWriteBatch = 20

	// contextRuneBudget 人格上下文里消息正文的近似字符预算。
	//
	// 模型上下文为 32k：系统提示词、工具声明与输出各占一部分，留给历史与
	// 运行时状态约 16k 字（中文约 1 字 1 token）。只治理正文，不改系统提示词；
	// 需要更激进的压缩时调小该值即可。
	contextRuneBudget = 16000
	// contextRuneSoftPercent 占用达到预算的该比例即视为濒临告急，开始治理。
	contextRuneSoftPercent = 85
	// contextKeepPercent 治理后希望回落到预算的该比例以下。
	contextKeepPercent = 45
	// userMessageOversizeRunes 单条用户消息超过该长度即视为超长消息。
	userMessageOversizeRunes = 5000
	// oversizedHeadRunes 超长消息在窗口里保留的开头长度。
	oversizedHeadRunes = 1200
	// oversizedTailRunes 存档失败时，头尾截断保留的结尾长度。
	oversizedTailRunes = 400

	// affectionRoundWindow 情感认知评估时每个角色取用的最近轮数
	affectionRoundWindow = 5
	// maxToolRounds 单次应答允许的工具调用轮次上限
	maxToolRounds = 5

	// memoryHintTimeLayout 运行时记忆索引的时间格式（本地时区，分钟精度）
	memoryHintTimeLayout = "2006-01-02 15:04"

	// fileReadPath 前端可查看原图的读取端点
	fileReadPath = "/file/read/"

	// channelOrigin 渠道消息来源（资源目录的 origin 语义）
	channelOrigin = "channel"
	// clientUploadOrigin 前端直传来源
	clientUploadOrigin = "client-upload"

	// unavailableLinkText 链接无法登记时的中性占位（绝不回显地址与 BV 号）
	unavailableLinkText = "（这条链接暂时无法归档）"

	// missingImageHandleText 远期记忆里没有句柄的图片的兜底：宁可留一条说明，也不静默丢弃
	missingImageHandleText = "（一张未能登记句柄的图片）"

	// tickModule Tick 调度日志模块名
	tickModule = "TickLoop"
	// tickInterval Tick 判定间隔：一秒 5 次；空闲进度以 Tick 格计数，
	// 因此所有按时间表达的阈值都由这一份间隔换算，不另写一份秒数常数。
	tickInterval = 200 * time.Millisecond
	// ticksPerMinute 每分钟的 Tick 数（5Hz 下为 300）
	ticksPerMinute = int(time.Minute / tickInterval)
	// tickPersistEveryN 空闲计数每 N 个 Tick 落盘一次（触发/释放时立即落盘）；
	// 5Hz 下按分钟落盘，避免每秒多次写状态文件
	tickPersistEveryN = ticksPerMinute

	// 各体系运行结束后的空闲进度重置值：
	//   - 对话结束 → 从 0 开始计，空闲满 15 分钟进入生活；
	//   - 生活结束 → 同样从 0 开始，下一次生活判定仍隔 15 分钟；
	//   - 小憩结束 → 同样从 0 开始，让小憩后的生活判定重新计满空闲时间。
	dialogueIdleReset  = 0
	lifeIdleReset      = 0
	memoryNapIdleReset = 0
)

// ==== 人格与路由 ====

const (
	// PersonaLunar 月华人格标识（多媒体艺术创作）
	PersonaLunar = "lunar"
	// PersonaCrystal 琉璃人格标识（文件与配置的编辑与操作）
	PersonaCrystal = "crystal"
	// mentionLunar 正文里的月华点名标记
	mentionLunar = "@月华"
	// mentionCrystal 正文里的琉璃点名标记
	mentionCrystal = "@琉璃"
	// personaFallbackLunarPercent 无明确点名（含同时点名两人）时分配给月华的概率（百分比）
	personaFallbackLunarPercent = 75
)

var (
	// routeMu 保护路由状态
	routeMu sync.Mutex
	// routeLastAddressed 上一轮被明确点名的人格（空串表示还没有）
	routeLastAddressed string
	// routeLoaded 路由状态是否已从磁盘恢复
	routeLoaded bool
	// routeRandHook 路由随机源（75/25 分派）；测试可替换为确定性实现
	routeRandHook = rand.Intn
)

// tickSchedulerInstance 全局 Tick 调度器（Start 时创建）
var tickSchedulerInstance *tickScheduler

// readPageHook 指定网页的现场读取入口；测试可替换，生产默认走搜索链的 ReadURL。
var readPageHook = Search.ReadURL

// bilibiliWatchHook 聊天里出现 BV 号时的标准观看流程入口；测试可替换。
var bilibiliWatchHook = Watch.WatchBV

// notifyIdleHook 空闲 Tick 通知 QQ 桥接推进队列；测试可替换。
var notifyIdleHook = DialogueBridging.NotifyAgentIdle

// ==== 快速应答 ====

// fastAckPushHook 快速应答推送入口（带发送者）；测试可替换，生产默认写入上下文缓存。
var fastAckPushHook = pushAssistantContextFrom

// assistantTextPushHook 模型在工具调用轮次中产出的正文推送入口（带发送者）；
// 测试可替换，生产默认写入上下文缓存。
var assistantTextPushHook = pushAssistantContextFrom

// synthesizeSpeech 月华的语音合成入口；调用前由 synthesizeSpeechFor 统一判定主控端桌宠，测试可替换。
var synthesizeSpeech = synthesizeSpeechImpl

// 快速应答三段的舍弃概率：先各自独立抽签决定这一段是否缺席，再从对应候选池取词。
// 首尾更容易被舍弃（开口一句「好嘞」和结尾一句「稍等」都可有可无），正文是语义主干，
// 保留概率最高；三段同时缺席时由正文兜底，保证不会推出空消息。
// 词库本身在 prompts/fastAck.md，改词不需要改这里。
var (
	fastAckOpeningDrop = 0.45
	fastAckActionDrop  = 0.15
	fastAckEndingDrop  = 0.55
)
