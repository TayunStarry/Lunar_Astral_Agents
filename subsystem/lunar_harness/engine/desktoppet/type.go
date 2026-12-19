package desktoppet

// type.go 桌面悬浮精灵的类型定义。

import (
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

// petWindow 一个原生分层窗口实例（透明背景，仅绘制人物序列帧）。
type petWindow struct {
	// hwnd 窗口句柄
	hwnd uintptr
	// size 当前精灵边长
	size int
	// x/y 窗口左上角屏幕坐标
	x int
	y int

	// 拖动状态
	dragging    bool
	dragMoved   bool
	dragStartX  int
	dragStartY  int
	dragCursorX int
	dragCursorY int
	lastClickAt time.Time

	// 分层窗口绘制表面
	hdcMem    uintptr
	hbmp      uintptr
	bits      unsafe.Pointer
	oldBitmap uintptr

	// 当前帧名（避免重复重绘）
	currentFrame string
	// 覆盖帧：非空时优先显示（语音等待 / 截图反馈 / 智能体状态），到期后恢复
	overrideFrame string
	overrideUntil time.Time
	// overrideAgent 当前覆盖帧是否由智能体状态驱动（本地状态优先）
	overrideAgent bool
	// dragPrevFrame 拖动前的帧，松手后原样恢复
	dragPrevFrame string

	// 智能体运行状态
	agentState string
	agentFrame string
	agentUntil time.Time
	// voiceLabel 语音对话状态文字（聆听中 / 录音中 / 等待回应），优先于智能体状态
	voiceLabel string
	// agent 状态长连接（随悬浮精灵启停）
	agent *agentChannel
	// ttsQueue 前端关闭时由悬浮窗播放的 TTS 地址队列
	ttsQueue chan string
	// ttsStop TTS 播放协程停止信号
	ttsStop chan struct{}

	// 状态文字窗口（分层圆角胶囊）
	statusHwnd    uintptr
	statusLabel   uintptr
	statusText    string
	statusWidth   int
	statusHeight  int
	statusPainted string

	// 输入条窗口（首次打开文本对话时创建，随宠物窗口销毁）
	inputBgHwnd uintptr
	inputHwnd   uintptr
	inputEdit   uintptr
	// inputX / inputY 输入条左上角屏幕坐标
	inputX int
	inputY int
	// inputPressed 发送键是否按下
	inputPressed bool
	// inputGlassW / inputGlassPressed 背景位图缓存键（尺寸或按下态变化时才重绘）
	inputGlassW       int
	inputGlassPressed bool
	// inputWasVisible 截图前输入条是否可见（截图结束后恢复）
	inputWasVisible bool

	// 尺寸滑块面板（右键「调整大小」时创建，自绘分层圆角面板）
	sizeHwnd        uintptr
	sizeTrack       uintptr
	sizeW           int
	sizeH           int
	sizeX           int
	sizeY           int
	sizeTracking    bool
	sizeDoneHover   bool
	sizeDonePressed bool
	sizeHoverTrack  bool

	// 随机行为（按键回显 / 追逐鼠标）与键帽叠加层
	behavior      *petBehaviorController
	keycapOverlay *keycapOverlay
	keycapHwnd    uintptr
	keycapW       int
	keycapH       int
	keycapX       int
	keycapY       int
	chasing       bool
	chaseFrameIdx int
	chaseFrameAt  time.Time
	chaseDirIdx   int

	// 交互动效（点击星屑 / 放下尘雾 / 回复星屑 / 语音音符）
	effects           *petEffectSystem
	effectsWereActive bool

	// 动态节拍间隔（毫秒）
	tickIntervalMS int

	// 动画状态
	lastTick      time.Time
	idleView      int
	blinkUntil    time.Time
	activityUntil time.Time
	activityFrame string
	nextBlink     time.Time
	nextView      time.Time
	nextActivity  time.Time
	nextWalk      time.Time

	walking    bool
	walkFrames []string
	walkStart  time.Time
	walkDur    time.Duration
	walkFromX  int
	walkFromY  int
	walkToX    int
	walkToY    int

	onOpenChat func()
}

// idleViewSpec 待机朝向。
type idleViewSpec struct {
	// frame 默认帧
	frame string
	// blink 眨眼帧
	blink string
	// weight 随机权重
	weight float64
}

// walkDirection 8 方向行走定义。
type walkDirection struct {
	// dx/dy 单位方向向量
	dx float64
	dy float64
	// frames 行走帧序列
	frames []string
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

// atlasManifest atlas 引擎 manifest 的裁剪视图（只取状态联动需要的字段）。
type atlasManifest struct {
	// Groups 分组 → 贴图列表
	Groups map[string][]string `json:"groups"`
	// Actions 状态 → 动作定义
	Actions map[string]atlasAction `json:"actions"`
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
