package console

import (
	"errors"
	"sync"
	"time"

	"LunarSubsystem/LunarHarness/engine/console/logbuf"
)

// ==== 管线容量常量 ====

const (
	// logStoreCap 每类日志环形缓冲最大条数（实际存储位于 logbuf）
	logStoreCap = logbuf.LogStoreCap
	// eventChanCap 流式事件通道容量（实际存储位于 logbuf）
	eventChanCap = logbuf.EventChanCap
	// turnTextCap 单轮思考/输出文本的最大保留字符数（实际存储位于 logbuf）
	turnTextCap = logbuf.TurnTextCap
	// turnHistoryCap 历史轮次最大保留数（实际存储位于 logbuf）
	turnHistoryCap = logbuf.TurnHistoryCap
	// statsInterval 运行实况采样间隔
	statsInterval = time.Second
)

// ==== 推理实况用时着色阈值 ====
//
// 单轮用时分四档：绿=轻快 / 蓝=偏慢 / 黄=明显偏慢 / 红=过慢
// （过慢通常意味着工具等待或模型循环，值得一眼看出来）。
const (
	// turnDurCool 超过该值由绿转蓝
	turnDurCool = 10 * time.Second
	// turnDurWarn 超过该值由蓝转黄
	turnDurWarn = 30 * time.Second
	// turnDurErr 超过该值由黄转红
	turnDurErr = 60 * time.Second
)

// ==== 日志管线状态 ====

var (
	// pipelineOnce 保证 Install 只执行一次
	pipelineOnce sync.Once

	// notifyCh 日志/事件到达通知（TUI 唤醒信号，缓冲 1 防阻塞）
	notifyCh = make(chan struct{}, 1)

	// realStdout / realStderr 原始终端输出句柄（TUI 渲染目标，Install 时捕获）
	realStdout interface{ Write([]byte) (int, error) }
	realStderr interface{ Write([]byte) (int, error) }

	// intercepted 标记 stdout 是否已被管道接管
	intercepted bool

	// screenReadyOnce 保证首帧就绪信号只关闭一次
	screenReadyOnce sync.Once
	// screenReadyCh 控制台首帧渲染完成信号：关闭表示界面已就绪。
	// 宿主用它安排「必须等界面起来后才能做」的启动后置任务（如放行恢复的演绎任务）。
	screenReadyCh = make(chan struct{})

	// autoProxyStart 启动时是否自动用默认参数启动 HTTPS 代理（宿主注入）
	autoProxyStart bool
)

// ==== 运行状态采样 ====

var (
	// startTime 进程运行起点（Install 时刻）
	startTime = time.Now()
	// statsMu 保护最新快照
	statsMu sync.RWMutex
	// latestStats 最新状态快照
	latestStats Snapshot
	// lastProcTimes 上次采样的进程 CPU 时间（用户态+内核态，100ns 单位）
	lastProcTimes int64
	// lastSampleAt 上次采样时刻
	lastSampleAt time.Time
	// winProcHandle 当前进程伪句柄（Windows 采样用）
	winProcHandle uintptr
)

// ==== 前端管理钩子（宿主注入，TUI 不反向依赖宿主） ====

var (
	// frontendStatusMu 保护前端状态/唤起钩子的并发读写
	frontendStatusMu sync.RWMutex

	// statusChat 前端群聊在线探针
	statusChat func() bool
	// relaunchChat 前端群聊唤起器
	relaunchChat func() error
)

// ==== 功能子包日志/进度钩子（子包经 SetLogHook 注入，避免反向依赖） ====

// errNotWired 宿主未注入对应钩子时的统一错误
var errNotWired = errors.New("宿主程序未注入该能力（仅独立运行 TUI 模块时出现）")
