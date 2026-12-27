package multimodal

import (
	"sync"
)

// TaskQueue 生成任务队列
var TaskQueue = make(chan GenerateTask, 10)

// TaskStatus 任务状态映射
var TaskStatus = make(map[string]*GenerateTask)

// TaskStatusMu 任务状态映射互斥锁
var TaskStatusMu sync.RWMutex

// WaitClients 等待任务映射
var WaitClients = make(map[string]chan *GenerateTask)

// WaitClientsMu 等待任务映射互斥锁
var WaitClientsMu sync.RWMutex

// 截图互斥锁
var ScreenshotMutex sync.RWMutex

// 最后截图时间和频率限制
var (
	LastCapture     int64                    // 最后截图时间（UnixNano）
	CaptureCooldown int64 = 50 * 1000 * 1000 // 50ms 最小截图间隔（纳秒）
)

// ==== 视觉观看（时间切片） ====
//
// 抽帧由原生媒体层按时间区间自动完成；这里只定义「看哪几段时间」，
// 帧数、帧率与尺寸均由引擎定档，Go 侧不得再维护第二套抽帧参数。
const (
	// MediaChunkSeconds 单个观看切片的最大时长（秒）
	MediaChunkSeconds = 60.0
	// WatchMaxSlices 单次观看最多处理的切片数（超出的部分不看）
	WatchMaxSlices = 8
)

// ==== 日志模块标签 ====
//
// 控制台按模块名路由：绘图屏只接收绘图编排链路。视频抽帧与关键帧
// 属于「视觉处理」，混用同一个模块名会把切片消息打进绘图日志。
const (
	// LogModuleDraw 绘图编排日志（统一推理引擎出图）
	LogModuleDraw = "MultimodalAnalysis"
	// LogModuleMedia 视频抽帧 / 关键帧等视觉处理日志（只进原始日志）
	LogModuleMedia = "MediaAnalysis"
)

// ==== 生成产物登记钩子 ====

var (
	// generatedRegisterMu 保护生成产物登记钩子的并发读写
	generatedRegisterMu sync.RWMutex
	// generatedRegisterHook 生成产物登记钩子：入参为产物的绝对路径，
	// 返回实际存活的相对路径、句柄与错误（产物被判重收回时指向既有实体）。
	// 由装配层注入句柄体系的登记入口；engine/resource 依赖本包，
	// 反向 import 会形成循环，故以函数钩子衔接。
	generatedRegisterHook func(absPath string) (relPath, handle string, err error)
)
