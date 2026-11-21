package agentbase

// variable.go 共享模型调用层的常量与全局变量（业务逻辑不得写在本文件）

import (
	"net/http"
	"regexp"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// retryWait 模型调用失败后的重试等待
	retryWait = 10 * time.Second
	// defaultStreamTimeout 单次模型调用默认超时
	defaultStreamTimeout = 5 * time.Minute
	// maxResponseBodyBytes 模型响应体读取上限
	maxResponseBodyBytes = 8 << 20
	// defaultMaxRounds 默认工具循环上限
	defaultMaxRounds = 10
	// defaultMaxToolResultRunes 默认单条工具结果回填上限
	defaultMaxToolResultRunes = 6000
	// contextHistoryCap 每个智能体保留的模型调用上下文快照条数
	contextHistoryCap = 20
	// contextRecordMaxBytes 单次调用请求消息快照上限（超限时省略内联二进制）
	contextRecordMaxBytes = 512 << 10
	// contextLogMaxBytes 单个智能体上下文快照的总占用上限
	contextLogMaxBytes = 8 << 20
)

var (
	// modelOnce 模型配置只解析一次
	modelOnce sync.Once
	// modelName 多模态模型名
	modelName string
	// modelURL 模型服务地址（以 /v1 结尾）
	modelURL string
	// httpClient 模型请求客户端（影像理解可能持续较久）
	httpClient = &http.Client{Timeout: 10 * time.Minute}

	// observerMu 保护实况观察者
	observerMu sync.Mutex
	// observer 当前注入的实况观察者与计量回调
	observer Observer

	// logMu 保护日志钩子
	logMu sync.Mutex
	// logHook 日志回调（由装配层注入，避免 protocol 依赖 engine/console/logger）
	logHook func(level, message string)

	// promptMu 保护提示词缓存
	promptMu sync.Mutex
	// promptCache 提示词缓存（文件名 → 文本）
	promptCache = map[string]string{}
	// placeholderPattern 提示词占位符形态（{key}）
	placeholderPattern = regexp.MustCompile(`\{[A-Za-z0-9_\-]+\}`)

	// toolCallSeq 为缺失 ID 的工具调用分配唯一序号
	toolCallSeq atomic.Int64

	// contextMu 保护智能体上下文快照
	contextMu sync.Mutex
	// contextLogs 智能体（或未声明 ID 时的角色）→ 调用快照环形缓冲
	contextLogs = map[string]*contextLog{}

	// activeCallMu 保护进行中的模型调用登记表
	activeCallMu sync.Mutex
	// activeCalls 进行中的模型调用（键为递增登记序号）
	activeCalls = map[uint64]*activeModelCall{}
	// activeCallSeq 模型调用登记序号（并发时取最新一条为「当前推理」）
	activeCallSeq atomic.Uint64
)
