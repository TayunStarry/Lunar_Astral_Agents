package desktoppet

// type.go 桌面悬浮精灵的类型定义。
//
// petWindow 按职责拆成若干内嵌子结构（绘制表面 / 拖拽 / 状态胶囊 / 输入条 /
// 设置面板 / 键帽叠加层 / 小卖铺），行为状态收敛到 petBrain，展示状态收敛到
// displayController，避免旧版由一个大结构体混装全部状态的问题。

import (
	"image"
	"sync"
	"time"
	"unsafe"
)

// Options 打开桌面悬浮精灵的参数。
type Options struct {
	// Size 精灵显示边长（像素）
	Size int
	// OnOpenChat 双击精灵时的回调（通常打开前端群聊窗口）
	OnOpenChat func()
}

// windowSurface 分层窗口绘制表面。
type windowSurface struct {
	// 内存 DC / DIB 位图
	hdcMem    uintptr
	hbmp      uintptr
	bits      unsafe.Pointer
	oldBitmap uintptr
	// currentFrame 当前帧名（避免重复重绘）
	currentFrame string
}

// dragState 桌面拖拽状态。
type dragState struct {
	dragging    bool
	dragMoved   bool
	dragStartX  int
	dragStartY  int
	dragCursorX int
	dragCursorY int
	lastClickAt time.Time
}

// statusUIState 状态文字胶囊窗口。
type statusUIState struct {
	statusHwnd    uintptr
	statusLabel   uintptr
	statusText    string
	statusWidth   int
	statusHeight  int
	statusPainted string
}

// inputBarState 文本输入条窗口（首次打开文本对话时创建）。
type inputBarState struct {
	inputBgHwnd       uintptr
	inputHwnd         uintptr
	inputEdit         uintptr
	inputX            int
	inputY            int
	inputPressed      bool
	inputGlassW       int
	inputGlassPressed bool
	inputWasVisible   bool
}

// settingsPanelState 桌宠设置面板（与商城同风格的自绘分层窗口：尺寸调节 + 快捷功能 + 窗口控制）。
type settingsPanelState struct {
	settingsHwnd           uintptr
	settingsX              int
	settingsY              int
	settingsDragging       bool
	settingsDragDX         int
	settingsDragDY         int
	settingsPressed        bool
	settingsPressedAction  string
	settingsPressedValue   int
	settingsSliderTracking bool
	settingsHoverAction    string
	settingsHoverValue     int
	settingsHoverSlider    bool
	settingsToast          string
	settingsToastUntilMS   int64
	settingsLastInteractMS int64
	settingsSignature      string
}

// keycapUIState 按键展示状态。按键展示与朝向 / 状态展示并列，是本体的一种
// 外观状态：进入 modeKeyEcho 时本体图片直接切换为键帽图像，不创建任何额外
// 窗口或角色，单次展示 2 秒后自动恢复待机。
type keycapUIState struct {
	// keycapDisplay 当前展示的单个按键
	keycapDisplay *keycapDisplay
	// keycapShown 本体当前是否正在直接显示键帽图像
	keycapShown bool
	// keycapImage 本体当前键帽图像（透明画布，居中键帽）
	keycapImage *image.RGBA
	// keycapEntry 当前显示的按键
	keycapEntry keycapEntry
}

// shopUIState 小卖铺与小摊、投喂飞行动画的分层窗口状态（常驻小摊图标、展开面板可拖拽、显示余额 / 商品 / 库存 / 购买记录）。
type shopUIState struct {
	shopHwnd          uintptr
	shopX             int
	shopY             int
	shopW             int
	shopH             int
	shopDragging      bool
	shopDragDX        int
	shopDragDY        int
	shopPressed       bool
	shopPressedAction string
	shopPressedKind   string
	shopRecordsScroll int
	shopToast         string
	shopToastUntilMS  int64
	shopVersion       uint64
	// 小摊悬浮图标：stallX/stallY 为屏幕左上角并持久化到 petstate.ShopPos。
	stallHwnd  uintptr
	stallX     int
	stallY     int
	stallReady bool
	// 按下 / 拖拽状态（区分点击切换界面与拖动小摊）。
	stallPressed     bool
	stallDragMoved   bool
	stallDragStartX  int
	stallDragStartY  int
	stallDragCursorX int
	stallDragCursorY int
	stallVersion     uint64
	// 展开面板最近一次有效操作时间（无操作 30 秒自动折叠）。
	shopLastInteractMS int64
	// 食物飞向月华的投喂飞行窗口与状态。
	flyHwnd    uintptr
	feedFlight *foodFlightState
}

// petWindow 一个原生分层窗口实例（透明背景，仅绘制人物序列帧）。
type petWindow struct {
	// hwnd 窗口句柄
	hwnd uintptr
	// size 当前精灵边长
	size int
	// x/y 窗口左上角屏幕坐标
	x int
	y int

	windowSurface
	dragState
	statusUIState
	inputBarState
	settingsPanelState
	keycapUIState
	shopUIState

	// 行为大脑与外观动画
	brain    *petBrain
	animator *idleAnimator

	// 展示层（智能体状态 / 提醒 / 进食反馈 / 截图 / 语音）
	display *displayController

	// 点击互动、时间提醒与统一状态节拍
	clicks              *clickTracker
	reminders           *reminderScheduler
	reminderLastCheckMS int64
	stateLastTickMS     int64
	hungerNotifier      hungerBrokeNotifier

	// agent 状态长连接（随悬浮精灵启停）
	agent *agentChannel
	// ttsQueue 前端关闭时由悬浮窗播放的 TTS 地址队列
	ttsQueue chan string
	// ttsStop TTS 播放协程停止信号
	ttsStop chan struct{}

	// 交互动效（点击星屑 / 放下尘雾 / 回复星屑 / 语音音符）
	effects           *petEffectSystem
	effectsWereActive bool

	// 动态节拍间隔（毫秒）
	tickIntervalMS int

	// 帧节拍
	lastTick time.Time

	// 序列帧动画时钟：animBase 为当前播放动画的基础帧路径，animSinceMS 为开始时刻
	animBase    string
	animSinceMS int64

	onOpenChat func()
}

// idleViewSpec 待机朝向。
type idleViewSpec struct {
	// frame 默认帧
	frame string
	// blink 眨眼帧
	blink string
}

// walkDirection 8 方向行走定义。
type walkDirection struct {
	// dx/dy 单位方向向量
	dx float64
	dy float64
	// file 该方向的动画 WebP（相对 atlas/）
	file string
	// frameMS 该方向的帧间隔；0 表示使用全局 walkFrameMS
	frameMS int64
}

// wsContext context 帧的正文（只取悬浮窗需要的字段）。
type wsContext struct {
	// Audio TTS 音频地址（/file/read/... 或 http(s)）
	Audio string `json:"audio"`
	// Auto 是否为过程内容
	Auto bool `json:"auto"`
}

// voiceSession 语音对话会话：录音 → 发送 → 等待回复 → 播放 TTS → 继续收音。
type voiceSession struct {
	// mu 保护会话状态
	mu sync.Mutex
	// pet 所属悬浮精灵
	pet *petWindow
	// running 会话是否在运行
	running bool
	// awaiting 已送出语音、等待回复
	awaiting bool
	// playing 正在播放 TTS
	playing bool
	// recorder 录音器
	recorder *wavRecorder
	// tts 待播放的 TTS 地址队列
	tts chan string
	// replyTimer 回复超时兜底
	replyTimer *time.Timer
}

// wavRecorder 16kHz 单声道 PCM 录音器（WinMM waveIn + 能量 VAD）。
type wavRecorder struct {
	// mu 保护运行 / 暂停标记
	mu sync.Mutex
	// running 是否在采集
	running bool
	// paused 暂停采集（等待回复或播放 TTS 期间）
	paused bool
	// session 所属语音会话
	session *voiceSession
}

// vadState 语音活动检测状态。
type vadState struct {
	// preroll 说话前的预卷帧
	preroll [][]byte
	// utterance 当前这句话的全部帧
	utterance [][]byte
	// noiseFloor 自适应噪声底
	noiseFloor float64
	// aboveCount 连续超过阈值的帧数
	aboveCount int
	// speaking 是否正在说话
	speaking bool
	// speechMs 本句总时长
	speechMs int64
	// voicedMs 有声时长
	voicedMs int64
	// silenceMs 连续静音时长
	silenceMs int64
}

// atlasAction manifest 中的动作定义。
type atlasAction struct {
	// Group 贴图分组
	Group string `json:"group"`
	// Label 状态文字
	Label string `json:"label"`
}

// atlasClip manifest 中的动画定义：每个动作对应一个 512×512 透明底动画 WebP。
type atlasClip struct {
	// File 动画 WebP 路径（相对 atlas/）
	File string `json:"file"`
	// FrameMs 每帧停留毫秒数（资源无帧时长时兜底）
	FrameMs int `json:"frameMs"`
	// Loop 是否循环播放；false 时停在最后一帧
	Loop bool `json:"loop"`
}

// animatedClip 解码并缩放后的动画 WebP：全部画布帧与按内嵌帧时长累计的时间轴。
type animatedClip struct {
	// frames 缩放后的画布帧
	frames []*image.RGBA
	// starts 每帧起始毫秒（与 frames 一一对应）
	starts []int64
	// totalMS 全部帧的总时长（毫秒）
	totalMS int64
}

// atlasManifest atlas 引擎 manifest 的裁剪视图（只取状态联动需要的字段）。
type atlasManifest struct {
	// Groups 分组 → 贴图列表
	Groups map[string][]string `json:"groups"`
	// Actions 状态 → 动作定义
	Actions map[string]atlasAction `json:"actions"`
	// Animations 基础贴图路径 → 序列帧动画。展示层 / 待机小动作 / 进食仍引用原基础帧，
	// 命中有动画时按时间播放序列帧，缺失时照旧显示静态帧。
	Animations map[string]atlasClip `json:"animations"`
}

// agentChannel 智能体状态长连接（/ws 结构化消息通道）。
type agentChannel struct {
	// pet 所属悬浮精灵
	pet *petWindow
	// stop 停止信号
	stop chan struct{}
	// mu 保护连接与待处理状态
	mu sync.Mutex
	// closeConn 关闭当前连接（停止时解除 ReadMessage 阻塞）
	closeConn func()
	// pending 最近一次收到的状态
	pending string
	// hasPending 是否有待处理状态
	hasPending bool
}

// textSize GDI 文本尺寸。
type textSize struct {
	// cx 宽
	cx int32
	// cy 高
	cy int32
}
