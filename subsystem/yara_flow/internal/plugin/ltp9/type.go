package ltp9

// ==== 类型定义集中区 ====

import (
	"encoding/json"
	"regexp"
	"sync"
	"time"

	"github.com/dop251/goja"
	"github.com/dop251/goja_nodejs/eventloop"
)

// jsFunc goja 回调引用（在对应插件事件循环内调用）。
type jsFunc = goja.Value

// ==== 插件（每插件独立 goja 沙箱） ====

// plugin 一个 LTP9 包对应的运行实例。持有独立事件循环（自带定时器）与 engine.* 绑定。
type plugin struct {
	ID         string // 插件 ID
	DirName    string // 包目录名
	Title      string
	Root       string
	MainPath   string // execute.js
	ConfigPath string // config.yaml
	DataDir    string // data/
	KeyPath    string // permissions.key

	config  map[string]any
	granted map[string]bool // 经 permissions.key 代码哈希解密校验通过的 allow-* 清单

	loop *eventloop.EventLoop // 每插件独立事件循环（goja.New + 自带定时器）
	mu   sync.Mutex           // 串行化同一插件全部 JS 执行

	loaded         bool
	loadErr        string
	onLoad         jsFunc
	onUnload       jsFunc
	onConfigUpdate jsFunc // config 回写后触发的生命周期回调（onConfigUpdate）

	// 订阅 id 单调计数器（事件订阅器 + 前端信号订阅共用）
	subSeq int
	// 事件订阅器：topic → 订阅器组（可重复订阅）
	events map[string][]*eventSub
	// 导出函数：fnName → 处理器（供 engine.call）
	exports map[string]jsFunc
	// 前端事件订阅器（engine.frontEvent.signal）
	frontSignal []*eventSub

	// 指令注册：指令名（含别名）→ 指令项（engine.command）
	commands map[string]*commandEntry
	// 工具注册：工具名 → 工具项（engine.tool，LLM/AutoA 可调用的函数工具）
	tools map[string]*toolEntry
	// 配置 schema 声明（engine.config.registerSchema）：插件自声明的配置结构/中文名，供宿主 WebUI 渲染
	configSchema []ConfigSectionDef
	// 异步子任务：taskId → 任务状态（engine.async）
	asyncMu    sync.Mutex
	asyncSeq   int
	asyncTasks map[int]*asyncTask
}

// ConfigFieldOption select 类型的单个选项（label 显示文本，value 实际写入值）。
type ConfigFieldOption struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

// ConfigFieldDef 单个配置字段声明（engine.config.registerSchema）。
// 中文名/说明由插件作者声明，宿主不做任何翻译；字段类型供 WebUI 生成对应控件。
type ConfigFieldDef struct {
	Name        string `json:"name"`
	Label       string `json:"label"`       // 中文名（插件自声明）
	Type        string `json:"type"`        // boolean / integer / number / string / array / object / select / textarea
	Description string `json:"description"` // 中文说明
	Default     any    `json:"default,omitempty"`
	Required    bool   `json:"required,omitempty"`
	Placeholder string `json:"placeholder,omitempty"`
	// select 类型：静态选项（options 优先于 enumValues），或从同节某个对象字段动态生成选项。
	EnumValues       []string            `json:"enumValues,omitempty"`
	Options          []ConfigFieldOption `json:"options,omitempty"`
	OptionsFrom      string              `json:"optionsFrom,omitempty"`
	OptionsFromLabel []string            `json:"optionsFromLabel,omitempty"`
	// Template 仅供 object 类型使用：WebUI 新增条目时铺开的默认字段模板。
	// 只来自插件主动声明，宿主不会从 YAML 中的真实配置值推断（避免把已有数据当模板）。
	Template any `json:"template,omitempty"`
}

// ConfigSectionDef 单个配置节声明（engine.config.registerSchema）。
type ConfigSectionDef struct {
	Name        string           `json:"name"`
	Label       string           `json:"label"`       // 中文节名（插件自声明）
	Description string           `json:"description"` // 中文说明
	Order       int              `json:"order"`       // WebUI 展示顺序（小者在前）
	Fields      []ConfigFieldDef `json:"fields"`
}

// commandEntry 单个指令项（engine.command.register 注册，engine 侧经 Command 触发）。
type commandEntry struct {
	name    string
	re      *regexp.Regexp
	handler jsFunc
	aliases []string
}

// asyncTask 单个异步子任务状态（engine.async.run 创建）。
type asyncTask struct {
	id        int
	status    string // running / done / timeout / error
	progress  any
	data      any
	fn        jsFunc
	createdAt time.Time // 创建时刻（清理已终结的过期任务记录用）
}

// toolEntry 单个工具项（engine.tool.register 注册，引擎侧经 CallTool 触发，LLM/AtoA 可调用）。
type toolEntry struct {
	name        string // 工具名（唯一标识，供 LLM tool_calls 与 CallTool 精确匹配）
	description string // 工具描述（供 LLM 理解何时调用）
	parameters  []any  // 参数定义数组（name/type/description/required 等，原样透传给 LLM）
	handler     jsFunc // (params) 处理器，params 为调用参数对象
	async       bool   // 异步工具标记（注册时 def.async=true）：宿主据此把耗时工具丢后台执行，调用方不等待
}

// eventSub 单个事件订阅项。
type eventSub struct {
	topic    string
	orderID  int // 订阅 id（插件内单调递增，同时作为时间顺序依据）
	handler  jsFunc
	priority int // 优先级（0 最高；priorityUnset 表示未设置，按时间顺序排列在设置者之后）
}

// ==== 引擎管理器 ====

// engine LTP9 引擎管理器。
type engine struct {
	mu      sync.RWMutex
	plugins map[string]*plugin // 插件 ID → 插件
	root    string             // LTP9 包根目录
	running bool

	// reconcileStop 关闭对账循环（shutdown 时关闭；nil 表示循环未启动/已停止）
	reconcileStop chan struct{}
}

// ==== 模型池配置（可选 {LocalDir}/ltp9_models.json，engine.llm 扩充用） ====
// 未配置该文件或任务未配 model_list 时，engine.llm.chat/embed 回退现有单模型直读路径。

// ltmpPoolConfig 模型池配置文件根结构（对应 yara_flow 配置块，self-contained 不 import YaraFlow）。
type ltmpPoolConfig struct {
	APIProviders []ltmpAPIProvider `json:"api_providers"`
	Models       map[string]any    `json:"models"`
	TaskConfig   ltmpTaskConfigs   `json:"model_task_config"`
}

// ltmpAPIProvider 一个 API 提供商（OpenAI / Anthropic / local 等）。
type ltmpAPIProvider struct {
	Name          string `json:"name"`
	BaseURL       string `json:"base_url"`
	APIKey        string `json:"api_key"`
	ClientType    string `json:"client_type"`
	MaxRetry      int    `json:"max_retry"`
	Timeout       int    `json:"timeout"`
	RetryInterval int    `json:"retry_interval"`
}

// ltmpTaskConfigs 各任务类型的模型池配置。
type ltmpTaskConfigs struct {
	Replyer   ltmpTaskConfig `json:"replyer"`
	Planner   ltmpTaskConfig `json:"planner"`
	ToolUse   ltmpTaskConfig `json:"tool_use"`
	VLM       ltmpTaskConfig `json:"vlm"`
	Voice     ltmpTaskConfig `json:"voice"`
	Embedding ltmpTaskConfig `json:"embedding"`
}

// ltmpTaskConfig 单个任务类型的模型池配置。
type ltmpTaskConfig struct {
	ModelList         []string `json:"model_list"`
	Temperature       float32  `json:"temperature"`
	MaxTokens         int      `json:"max_tokens"`
	SlowThreshold     float64  `json:"slow_threshold"`
	SelectionStrategy string   `json:"selection_strategy"`
}

// ltmpModel 解析后的单个模型配置（从配置 Models map 解析；visible_groups 用于群白名单）。
type ltmpModel struct {
	ModelIdentifier string   `json:"model_identifier"`
	Name            string   `json:"name"`
	APIProvider     string   `json:"api_provider"`
	Temperature     *float32 `json:"temperature"`
	MaxTokens       *int     `json:"max_tokens"`
	Timeout         *int     `json:"timeout"`
	Thinking        string   `json:"thinking"`
	VisibleGroups   []string `json:"visible_groups"`
}

// ltmpProviderConfig 解析后的单个模型 Provider 运行配置（传给 OpenAI 兼容客户端）。
type ltmpProviderConfig struct {
	BaseURL       string
	APIKey        string
	Model         string
	ModelName     string
	ProviderName  string
	TaskType      string
	Temperature   float32
	Timeout       int
	MaxRetries    int
	RetryInterval int
	Thinking      string
}

// ltmpChatResponse LLM 调用的完整响应（含用量/耗时，供调用记录）。
type ltmpChatResponse struct {
	Content          string
	ToolCalls        []any
	PromptTokens     int
	CompletionTokens int
	LatencyMs        int64
	TokensPerSecond  float64
}

// ==== 熔断器（self-contained 移植 YaraFlow circuit_breaker，去 metrics 依赖） ====

// ltmCircuitState 熔断器状态。
type ltmCircuitState int32

const (
	ltmCircuitClosed   ltmCircuitState = iota // 正常通行
	ltmCircuitOpen                            // 熔断拒绝
	ltmCircuitHalfOpen                        // 半开试探
)

func (s ltmCircuitState) String() string {
	switch s {
	case ltmCircuitClosed:
		return "closed"
	case ltmCircuitOpen:
		return "open"
	case ltmCircuitHalfOpen:
		return "half-open"
	default:
		return "unknown"
	}
}

// ltmCircuitConfig 熔断器配置。
type ltmCircuitConfig struct {
	FailureThreshold int           // 失败次数阈值（滑动窗口内）
	SuccessThreshold int           // 半开状态下连续成功次数阈值
	WindowDuration   time.Duration // 滑动窗口时长
	OpenDuration     time.Duration // 熔断打开后等待时间
	HalfOpenMaxReqs  int           // 半开状态最大允许请求数
}

// ltmCircuitBreaker 单个平台的 LLM 调用熔断器。
type ltmCircuitBreaker struct {
	name   string
	config ltmCircuitConfig

	mu       sync.Mutex
	state    ltmCircuitState
	failures []time.Time // 失败时间戳滑动窗口

	halfOpenReqs   int32
	halfOpenPassed int32
	lastFailTime   time.Time
	stateChangedAt time.Time
}

// ==== 调用记录（内存环形 + 落盘 {LocalDir}/log/ltp9_model_stats.json） ====

// ltmCallRecord 单次 LLM 调用记录。
type ltmCallRecord struct {
	Time            time.Time `json:"time"`
	Model           string    `json:"model"`
	Provider        string    `json:"provider"`
	TaskType        string    `json:"task_type"`
	PromptTokens    int       `json:"prompt_tokens"`
	CompTokens      int       `json:"completion_tokens"`
	LatencyMs       int64     `json:"latency_ms"`
	TokensPerSecond float64   `json:"tokens_per_second"`
	Success         bool      `json:"success"`
}

// ltmStatsCollector LLM 调用统计收集器。
type ltmStatsCollector struct {
	mu        sync.RWMutex
	records   []ltmCallRecord
	maxSize   int
	statsPath string
	dirty     bool
	started   bool // 自动保存 goroutine 是否已启动
}

// ==== 公开接口结果类型 ====

// Outcome 单个插件对一次事件/调用的处理结果。
type Outcome struct {
	PluginID string `json:"plugin_id"`
	Error    string `json:"error,omitempty"`
	Handled  bool   `json:"handled"`
	Result   any    `json:"result,omitempty"` // 订阅回调返回对象（intercept/modifiedData/cancel/return…）
}

// EmitSummary 一次事件分发的汇总。
type EmitSummary struct {
	Subscribed  int  `json:"subscribed"`
	Errored     int  `json:"errored"`
	Intercepted bool `json:"intercepted"` // 任一订阅器拦截，短路后续调用
	Canceled    bool `json:"canceled"`    // 任一订阅器撤回事件，不再派发
}

// EmitResult 事件分发的返回（客户端直接调用引擎功能的结果）。
type EmitResult struct {
	Topic    string      `json:"topic"`
	Outcomes []Outcome   `json:"outcomes"`
	Summary  EmitSummary `json:"summary"`
	// Data 沿订阅器 modifiedData 链更新后的最终负载；无插件改写时等于原始 payload。
	Data any `json:"data,omitempty"`
	// Modified 是否有任一订阅器通过 modifiedData 改写了负载（供调用方决定是否采用处理结果）。
	Modified bool `json:"modified"`
	// Returned 是否有任一订阅器通过 return 回传了业务结果（供调用方判断是否采用 Return）。
	Returned bool `json:"returned"`
	// Return 订阅器经 return 回传的业务结果；同主题多订阅器时以最后回传者为准，无回传时为 nil。
	// 与 Modified 的区别：modifiedData 改写的是供下游订阅器读取的事件负载，
	// return 是供事件发起方（客户端）消费的本次事件业务结果。
	Return any `json:"return,omitempty"`
}

// PluginState 插件状态（供外部 Go 程序枚举 / 前端引擎管理器填充动态选项）。
type PluginState struct {
	ID      string   `json:"id"`
	Title   string   `json:"title"`
	Loaded  bool     `json:"loaded"`
	Error   string   `json:"error,omitempty"`
	Granted []string `json:"granted,omitempty"`
	// Events 已订阅的事件主题（引擎侧注册的真实信息，供前端下拉填充）
	Events []string `json:"events,omitempty"`
	// Exports 导出的函数名（engine.export 注册的真实信息，供前端下拉填充）
	Exports []string `json:"exports,omitempty"`
	// Tools 已注册的工具名（engine.tool 注册的真实信息，供前端下拉填充）
	Tools []string `json:"tools,omitempty"`
}

// ==== 扩展类型 ====

// WsBridge 宿主注入的 WebSocket 服务端传输：Serve 挂载一个路径并返回访问地址，Publish 向该路径广播。
// 由宿主实现真实传输并调用 SetWsServer 注入；未注入时 engine.ws 返回错误提示。
type WsBridge struct {
	Serve   func(pluginID, path string, onMessage func(msg string) string) (string, error)
	Publish func(pluginID, path, data string) error
}

func ok(text string) rwResult  { return rwResult{Success: true, Text: text} }
func fail(err string) rwResult { return rwResult{Success: false, Error: err} }

// rwResult engine.* API 的统一返回（Go → JS）。
type rwResult struct {
	Success bool   `json:"success"`
	Text    string `json:"text,omitempty"`
	Error   string `json:"error,omitempty"`
	// ToolCalls LLM 响应中的工具调用（engine.llm.chat 返回；OpenAI 兼容 tool_calls 原样透传，供 AtoA 接头）
	ToolCalls []any `json:"tool_calls,omitempty"`
}

func parseJSONArgs(s string) map[string]any {
	m := map[string]any{}
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		return map[string]any{}
	}
	return m
}
