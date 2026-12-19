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
	screenshotFrame = "screenshot_event/camera.webp"
	// 等待回应时的贴图
	waitingFrame = "reply_event/sitting.webp"
	// 截图反馈持续时间
	screenshotFeedbackMS = 1800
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
	// 尺寸滑块面板（自绘分层圆角面板）
	sizeClassName    = "LunarHarnessDesktopPetSize"
	sizeWindowTitle  = "星月智能 · 调整大小"
	sizePanelWidth   = 328
	sizePanelHeight  = 126
	sizePad          = 20
	sizeLabelWidth   = 120
	sizeButtonWidth  = 72
	sizeButtonHeight = 30
	sizeTrackID      = 2001
	sizeDoneID       = 2002
	sizeRadius       = 18
	statusChipHeight = 26
	statusChipPadX   = 26
	statusChipMinW   = 72
	statusFontRed    = 143
	statusFontGreen  = 211
	statusFontBlue   = 255
	// 智能体状态存活时长（与安卓一致：心跳 5s，连续丢失约 4 次才回待机）
	agentStateTimeout = 20 * time.Second

	// 自定义窗口消息：后台协程 → 窗口线程的状态同步
	wmPetState      = 0x8000 + 1
	wmPetAgentState = 0x8000 + 2
	wmPetKey        = 0x8000 + 3
	wmPetEffect     = 0x8000 + 4

	// 自绘尺寸面板 / 通用消息与按键
	wmActivate   = 0x0006
	wmMouseWheel = 0x020A
	vkLeft       = 0x25
	vkUp         = 0x26
	vkRight      = 0x27
	vkDown       = 0x28
	vkHome       = 0x24
	vkEnd        = 0x23
	chaseFrameMS = 140
	fastTickMS   = 16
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

	// 用户称呼缺失时的兜底（与共享常量 DEFAULT_USER_NAME 一致）
	defaultUserName = "子幽"

	// WebSocket 频道：语音需要与网页聊天端同一频道（后端据此判断语音消费方在线）；
	// 状态联动用独立频道，避免悬浮窗常驻时被误判为语音消费方。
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

// 待机朝向（与 atlas manifest 一致，权重用于随机转向）
var idleViews = []idleViewSpec{
	{frame: "idle_S/default.webp", blink: "idle_S/blink.webp", weight: 0.30},
	{frame: "idle_SW/default.webp", blink: "idle_SW/blink.webp", weight: 0.18},
	{frame: "idle_SE/default.webp", blink: "idle_SE/blink.webp", weight: 0.18},
	{frame: "idle_W/default.webp", blink: "idle_W/blink.webp", weight: 0.13},
	{frame: "idle_E/default.webp", blink: "idle_E/blink.webp", weight: 0.13},
}

// idleActivities 待机小动作
var idleActivities = []string{
	"idle_event/music.webp", "idle_event/cake.webp", "idle_event/burger.webp",
	"idle_event/drink.webp", "idle_event/sing.webp", "idle_event/watermelon.webp",
	"idle_event/chess.webp", "idle_event/fruit_tea.webp", "idle_event/hopscotch.webp",
	"idle_event/mahjong.webp", "idle_event/noodles.webp", "idle_event/playing_cards.webp",
	"idle_event/string_figure.webp", "idle_event/swing.webp",
}

// walkDirections 8 方向行走帧表
var walkDirections = []walkDirection{
	{dx: 0, dy: 1, frames: []string{"walk_S/S_1.webp", "walk_S/S_2.webp"}},
	{dx: -0.7071, dy: 0.7071, frames: []string{"walk_SW/SW_1.webp", "walk_SW/SW_2.webp", "walk_SW/SW_3.webp"}},
	{dx: -1, dy: 0, frames: []string{"walk_W/W_1.webp", "walk_W/W_2.webp", "walk_W/W_3.webp", "walk_W/W_4.webp"}},
	{dx: -0.7071, dy: -0.7071, frames: []string{"walk_NW/NW_1.webp", "walk_NW/NW_2.webp"}},
	{dx: 0, dy: -1, frames: []string{"walk_N/N_1.webp", "walk_N/N_2.webp", "walk_N/N_3.webp"}},
	{dx: 0.7071, dy: -0.7071, frames: []string{"walk_NE/NE_1.webp", "walk_NE/NE_2.webp", "walk_NE/NE_3.webp", "walk_NE/NE_4.webp"}},
	{dx: 1, dy: 0, frames: []string{"walk_E/E_1.webp", "walk_E/E_2.webp", "walk_E/E_3.webp", "walk_E/E_4.webp"}},
	{dx: 0.7071, dy: 0.7071, frames: []string{"walk_SE/SE_1.webp", "walk_SE/SE_2.webp"}},
}

var (
	// petMu 保护 activePet 与帧缓存
	petMu sync.Mutex
	// activePet 当前打开的悬浮精灵（同一时刻只允许一个）
	activePet *petWindow
	// frameCache 已缩放帧缓存（键：帧名@尺寸）
	frameCache = map[string]*image.RGBA{}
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
	// sizeClassAtom 尺寸面板窗口类
	sizeClassAtom uintptr
	// sizeWndProcCallback 尺寸面板窗口过程回调（必须长期存活）
	sizeWndProcCallback uintptr
	// sizePanelBrush 尺寸面板背景画刷
	sizePanelBrush uintptr
	// sizeControlsReady 滑块控件类是否已初始化
	sizeControlsReady bool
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
