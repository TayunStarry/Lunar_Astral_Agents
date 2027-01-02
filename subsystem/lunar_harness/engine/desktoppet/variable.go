package desktoppet

// variable.go 悬浮精灵的常量、帧表、全局状态与缓存。

import (
	"image"
	"net/http"
	"sync"
	"time"
)

const (
	// petClassName 原生窗口类名
	petClassName = "LunarHarnessDesktopPet"
	// petWindowTitle 窗口标题（无标题栏，仅用于诊断与任务栏工具）
	petWindowTitle = "星月智能悬浮窗"

	// 默认 / 最小 / 最大精灵边长
	defaultPetSize = 168
	minPetSize     = 96
	maxPetSize     = 320

	// 动画节拍与尺寸
	tickIntervalMS = 33
	walkFrameMS    = 250
	blinkMS        = 120
	activityMinMS  = 12000
	activityMaxMS  = 20000
	walkDistance   = 0.65

	// 拖动时举起的贴图（与 manifest/安卓悬浮窗一致）
	liftedFrame = "lifted.webp"
	// 截图反馈贴图
	screenshotFrame = "camera.webp"
	// 等待回应时的贴图（与 manifest 回复状态保持同一动作）
	waitingFrame = "phone.webp"
	// actionOneShotMS 单次播放动作的完整时长：内嵌动画 WebP 124 帧 × 42ms，不裁剪资源。
	actionOneShotMS = 5208
	// 截图反馈持续时间（完整播放一轮截图动画）
	screenshotFeedbackMS = actionOneShotMS
	// 截图前隐藏悬浮窗、等待合成器刷新的时长（与安卓一致）
	captureHideDelayMS = 220

	// 输入条窗口类名与子控件 ID（背景层与输入层分开注册）
	inputClassName   = "LunarHarnessDesktopPetInput"
	inputBgClassName = "LunarHarnessDesktopPetInputBg"
	inputWindowTitle = "星月智能输入条"
	inputEditID      = 1001
	inputHeight      = 48
	inputMinWidth    = 260
	inputPadX        = 14
	inputSendSize    = 32
	inputFieldTop    = 12
	inputFieldHeight = 24
	// 圆角椭圆直径（视觉半径为高度的一半，与 web 端胶囊输入条一致）
	inputCorner = 48

	// 状态文字窗口（分层圆角胶囊）
	statusClassName   = "LunarHarnessDesktopPetStatus"
	statusWindowTitle = "星月智能状态"
	// 键帽叠加层窗口
	keycapClassName     = "LunarHarnessDesktopPetKeycap"
	keycapWindowTitle   = "星月智能键帽"
	keycapOverlayMargin = 8
	// touchedFrame 点击互动时展示的动作贴图（内嵌动画 WebP）。
	touchedFrame = "touched.webp"
	// 桌宠设置面板（自绘分层圆角面板，与商城同风格）
	settingsClassName   = "LunarHarnessDesktopPetSettings"
	settingsWindowTitle = "星月智能 · 桌宠设置"
	statusChipHeight    = 26
	statusChipPadX      = 26
	statusChipMinW      = 72
	statusFontRed       = 143
	statusFontGreen     = 211
	statusFontBlue      = 255
	// 智能体状态存活时长（与安卓一致：心跳 5s，连续丢失约 4 次才回待机）
	agentStateTimeout = 20 * time.Second

	// 自定义窗口消息：后台协程 → 窗口线程的状态同步
	wmPetState      = 0x8000 + 1
	wmPetAgentState = 0x8000 + 2
	wmPetKey        = 0x8000 + 3
	wmPetEffect     = 0x8000 + 4
	wmPetAssetReady = 0x8000 + 5

	// 自绘设置面板 / 通用消息与按键
	wmActivate       = 0x0006
	wmMouseWheel     = 0x020A
	wmCaptureChanged = 0x0215
	vkLeft           = 0x25
	vkUp             = 0x26
	vkRight          = 0x27
	vkDown           = 0x28
	vkHome           = 0x24
	vkEnd            = 0x23
	chaseFrameMS     = 140
	fastTickMS       = 16
	// 状态参数
	petStateIdle         = 0
	petStateWaiting      = 1
	petStateScreenshot   = 2
	petStateRestore      = 3
	petStateVoiceFailure = 4
	// 语音状态文字
	petStateVoiceListening = 5
	petStateVoiceCapturing = 6
	petStateVoiceIdle      = 7

	// WebSocket 频道：语音通话与网页聊天端使用同一频道收发消息；状态联动用独立频道。
	channelMessageTerminal = "message-terminal"
	channelPetStatus       = "pet-status"

	// 录音参数（与安卓悬浮窗 / 网页 voice-chat 保持同一口径）
	voiceSampleRate    = 16000
	voiceFrameSamples  = 1024
	voiceFrameMS       = voiceFrameSamples * 1000 / voiceSampleRate
	voiceStartFrames   = 3
	voiceEndSilenceMS  = 800
	voiceTailKeepMS    = 200
	voiceMinSpeechMS   = 250
	voiceMaxSpeechMS   = 30000
	voicePrerollFrames = 5
	// 能量 VAD 阈值
	voiceAbsThreshold  = 0.012
	voiceNoiseFactor   = 2.2
	voiceMinNoiseFloor = 0.002
	// 语音送出后等待回复的兜底时长 / TTS 播完后的恢复延迟
	voiceReplyGuardMS  = 30000
	voiceResumeDelayMS = 600
)

// 待机朝向索引：正面 / 左前 / 右前，由鼠标相对桌宠中心的方位决定。
const (
	idleViewFront = iota
	idleViewLeft
	idleViewRight
)

// 待机朝向（与 atlas manifest 一致）。
// 仅保留 3 种状态帧及其配套眨眼帧：正面 / 左前 / 右前。
var idleViews = []idleViewSpec{
	{frame: "idle_S.webp", blink: "idle_S_blink.webp"},
	{frame: "idle_SW.webp", blink: "idle_SW_blink.webp"},
	{frame: "idle_SE.webp", blink: "idle_SE_blink.webp"},
}

// idleActivities 待机小动作。
//
// 待机时只保留三种朝向的眨眼；吃喝等互动统一由小卖铺购买与投喂流程触发。
var idleActivities = []string{}

// 小卖铺（分层自绘面板）常量：左列商品与库存，右列最近 30 条购买记录。
const (
	shopClassName   = "LunarHarnessDesktopPetShop"
	shopWindowTitle = "星月智能 · 小卖铺"
	shopPanelWidth  = 620
	shopPanelHeight = 720
	shopPad         = 20
	shopLeftX       = 20
	shopLeftW       = 368
	shopRecordsX    = 404
	shopRecordsY    = 82
	shopRecordsW    = 196
	shopRecordsH    = 618
	shopSectionY    = 84
	shopFoodCardsY  = 100
	shopFoodCardW   = 178
	shopFoodCardH   = 92
	shopFoodColGap  = 12
	shopFoodRowGap  = 10
	shopBuyBtnW     = 40
	shopBuyBtnH     = 24
	shopInvTitleY   = 420
	shopInvRowsY    = 432
	shopInvRowH     = 34
	shopInvRowGap   = 6
	shopFeedBtnW    = 44
	shopFeedBtnH    = 22
	shopRecordRows  = 30
	shopRecordLineH = 18
	shopRecordTopY  = 132
	shopFooterY     = 692
	shopHeaderLineY = 66
	shopDividerY    = 120
	shopToastMS     = 2800

	// 悬浮小摊图标（常驻桌面的折叠入口，点击展开/收起小卖铺，可拖拽）。
	stallClassName   = "LunarHarnessDesktopPetStall"
	stallWindowTitle = "星月智能 · 小摊"
	stallIconSize    = 84
	// 小摊徽章使用嵌入的 WebP 插画（圆形暖色徽章），在窗内留出展开光圈与投影边距。
	stallIconAsset       = "stall.webp"
	stallArtSize         = 70
	stallBadgeCanvasSize = 30
	// 面板无操作 30 秒后自动折叠回小摊图标。
	shopIdleCollapseMS = 30000
	// 悬浮小摊与展开面板之间的间距。
	shopStallPanelGap = 12
	// 点击库存行「喂」后食物飞向月华的动画时长与飞行窗口尺寸。
	shopFeedFlightMS   = 700
	shopFlyClassName   = "LunarHarnessDesktopPetFoodFly"
	shopFlyWindowSize  = 64
	shopFlyIconSize    = 56
	shopStallDragLimit = 4
)

// walkDirections 8 方向行走帧表
var walkDirections = []walkDirection{
	{dx: 0, dy: 1, frameMS: 42, file: "move-s.webp"},
	{dx: -0.7071, dy: 0.7071, frameMS: 42, file: "move-sw.webp"},
	{dx: -1, dy: 0, frameMS: 42, file: "move-w.webp"},
	{dx: -0.7071, dy: -0.7071, frameMS: 42, file: "move-nw.webp"},
	{dx: 0, dy: -1, frameMS: 42, file: "move-n.webp"},
	{dx: 0.7071, dy: -0.7071, frameMS: 42, file: "move-ne.webp"},
	{dx: 1, dy: 0, frameMS: 42, file: "move-e.webp"},
	{dx: 0.7071, dy: 0.7071, frameMS: 42, file: "move-se.webp"},
}

var (
	// petMu 保护 activePet 与帧缓存
	petMu sync.Mutex
	// activePet 当前打开的悬浮精灵（同一时刻只允许一个）
	activePet *petWindow
	// frameCache 已缩放帧缓存（键：帧名@尺寸）
	frameCache = map[string]*image.RGBA{}
	// animatedFrameCache 动画 WebP 解码后的画布帧缓存（键：动画文件@尺寸）
	animatedFrameCache = map[string]*animatedClip{}
	// animatedFrameOrder 动画缓存淘汰顺序（旧→新），控制常驻内存
	animatedFrameOrder []string
	// animatedFrameBytes 当前动画缓存占用的 RGBA 字节数
	animatedFrameBytes int64
	// animatedPinnedBytes 其中常驻的行走动画字节数（不参与淘汰预算）
	animatedPinnedBytes int64
	// animatedCacheEpoch 缓存重置代数：尺寸变化清空动画缓存后，旧代解码结果不再写回
	animatedCacheEpoch int64
	// animatedPrefetching 正在后台排队 / 解码的动画缓存键，避免重复排队
	animatedPrefetching = map[string]bool{}
	// petClassAtom 已注册的窗口类
	petClassAtom uintptr
	// petWndProcCallback 窗口过程回调（必须长期存活）
	petWndProcCallback uintptr
	// inputClassAtom 输入条窗口类
	inputClassAtom uintptr
	// inputBgClassAtom 输入条背景层窗口类
	inputBgClassAtom uintptr
	// inputBgWndProcCallback 背景层窗口过程回调（必须长期存活）
	inputBgWndProcCallback uintptr
	// inputWndProcCallback 输入条窗口过程回调
	inputWndProcCallback uintptr
	// inputEditOldProc 输入框原始窗口过程（子类化后转发）
	inputEditOldProc uintptr
	// inputEditCallback 输入框子类化回调
	inputEditCallback uintptr
	// uiFont 输入条 / 状态文字共用的字体
	uiFont uintptr
	// inputBgBrush 输入条浅色背景画刷（半透明由窗口整体 alpha 提供）
	inputBgBrush uintptr
	// statusClassAtom 状态文字窗口类
	statusClassAtom uintptr
	// statusWndProcCallback 状态文字窗口过程回调
	statusWndProcCallback uintptr
	// statusBrush 状态文字窗口背景画刷
	statusBrush uintptr
	// settingsClassAtom 设置面板窗口类
	settingsClassAtom uintptr
	// settingsWndProcCallback 设置面板窗口过程回调（必须长期存活）
	settingsWndProcCallback uintptr
	// shopClassAtom 小卖铺窗口类
	shopClassAtom uintptr
	// shopWndProcCallback 小卖铺窗口过程回调（必须长期存活）
	shopWndProcCallback uintptr
	// stallClassAtom 悬浮小摊图标窗口类
	stallClassAtom uintptr
	// stallWndProcCallback 悬浮小摊窗口过程回调（必须长期存活）
	stallWndProcCallback uintptr
	// flyClassAtom 食物投喂飞行窗口类
	flyClassAtom uintptr
	// flyWndProcCallback 投喂飞行窗口过程回调（必须长期存活）
	flyWndProcCallback uintptr
	// keycapClassAtom 键帽叠加层窗口类
	keycapClassAtom uintptr
	// keycapWndProcCallback 键帽叠加层窗口过程回调（必须长期存活）
	keycapWndProcCallback uintptr
	// gdiFontFamilies 已缓存的字体族（GDI+ 键帽 / 面板 / 状态胶囊共用）
	gdiFontFamilies = map[string]uintptr{}
	// agentManifestOnce 内嵌 manifest 只解析一次
	agentManifestOnce sync.Once
	// agentManifest atlas manifest 中的状态分组与文案
	agentManifest atlasManifest
	// voiceMu 保护 activeVoice
	voiceMu sync.Mutex
	// activeVoice 当前语音会话（nil 表示未开启）
	activeVoice *voiceSession
	// chatClient 普通接口（消息写入 / 截图）
	chatClient = &http.Client{Timeout: 20 * time.Second}
	// uploadClient 文件上传（体积较大，单独放宽超时）
	uploadClient = &http.Client{Timeout: 60 * time.Second}
)

// userDisplayName 由窗口层覆盖注入（读取用户配置中的实例名）。
var userDisplayName = func() string { return "" }
