package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"YaraFlow/internal/agentcore"
	"YaraFlow/internal/config"
	"YaraFlow/internal/download"
	"YaraFlow/internal/forum"
	"YaraFlow/internal/llm"
	"YaraFlow/internal/logger"
	"YaraFlow/internal/memory"
	"YaraFlow/internal/processor/types"
	"YaraFlow/internal/scheduler"
	"YaraFlow/internal/tongshadow"

	websearch "YaraFlow/internal/search"
)

type BuiltinToolHandler func(args map[string]any, ctx *BuiltinToolContext) (string, error)

type BuiltinToolContext struct {
	SessionID          string
	Platform           string
	GroupID            string
	UserID             string
	SenderName         string
	OriginalMessage    string            // 原始用户消息（供工具做意图检测用）
	MessageID          string            // 当前消息ID（YaraFlow内部ID），供插件工具使用
	PlatformMessageID  string            // 当前消息的平台消息ID（QQ消息ID），供插件工具判断消息归属
	ReplyMessageID     string            // 被回复的消息ID，供插件工具使用（如撤回被回复的消息）
	MessageIDMapping   map[string]string // 短ID（m1,m2...）→ 真实消息ID 的映射表
	ImageURLs          []string          // 会话中所有图片的URL列表，按全局编号 [图片1]、[图片2]... 排序（已去重），供 describe_image 等工具使用
	IsGroupChat        bool
	Reasoning          string
	PauseExecution     bool
	ReplacedQuery      string                    // web_search 替换链接后的消息，用于覆盖原始消息
	LinkDescriptions   []string                  // web_search 链接内容描述，格式 "[链接N] 的内容：..."
	ReplyContextBuffer *types.ReplyContextBuffer // inject_reply_context 累积的回复参考信息
	Ctx                context.Context           // 消息处理上下文，用于超时控制和取消信号传递
	LocalEmojiSink     func(hash, tag string)    // 本地私聊：收集要随回复渲染的表情包
	OfficeWorkspace    string                    // 本地私聊选定的办公区（绝对路径，空=默认）
	// Voice 本轮语音意图。指针在工具上下文复制时共享，工具只填字段、不替换指针。
	Voice *types.VoiceRequest
}

// PsycheStatusProvider 心灵模块的只读状态接口（避免 tool 包依赖 processor/psyche）。
type PsycheStatusProvider interface {
	StatusJSON() map[string]any
	RecentJSON(limit int) map[string]any
	ScanInterest(groupID string) ([]string, error)
	WishesJSON(limit int) map[string]any
	ManageWish(action, title string, id int64) (string, error)
	ManageWishFrom(action, title string, id int64, source string) (string, error)
	StartWorkTask(groupID, goal, requester, workspace string, attachments []string) (int64, error)
	ResumeWorkTask(groupID string) (int64, error)
	WaitTask(taskID int64, timeoutSec int) (summary string, artifacts []string, err error)
}

type builtinToolEntry struct {
	Def     config.ToolDefData
	Handler BuiltinToolHandler
}

type BuiltinToolRegistry struct {
	searchLLMProvider llm.LLMProvider
	visionProvider    llm.VisionProvider
	webSearchSystem   *websearch.System
	downloadManager   *download.Manager
	cleanupCancel     context.CancelFunc // 下载清理循环的取消函数（Close 时停止）
	// handlers 按名字保存执行函数；定义本身只存在 registry 里。
	handlers map[string]BuiltinToolHandler
	// registry 是内置工具定义的唯一存储，也是三个入口拼表的同一条规则。
	registry *agentcore.Registry

	// crossGroupRelayFn 跨群带话回调：由宿主注入，负责把任务注入目标群规划器。
	// 未注入时 relay_task 返回"未启用"。签名：targetGroupID, task。
	crossGroupRelayFn func(targetGroupID string, task string)
	// directSendFn 直发消息回调：由宿主注入，把一条消息原样发到指定群（不经过目标群规划器/回复器）。
	directSendFn func(targetGroupID string, text string) error

	// scheduler 定时调度器，供 relay_task 的定时（指定时间）用法。
	scheduler *scheduler.Scheduler

	// psycheProvider 心灵模块只读状态；为空时 life_status 返回未启用。
	psycheProvider PsycheStatusProvider

	// forumService 论坛读/写与「去看看论坛」共用同一个实例，
	// 心灵通过 ForumBrowse 反调，账号、凭证和浏览游标不会复制成两份。
	forumService *forum.Service
	// forumAgentRunner 论坛子智能体入口：父模型只通过 forum_agent 委派，
	// 不直接拿到读/写工具。
	forumAgentRunner func(ctx context.Context, instruction string) (string, error)

	// domainAgentRunner 字段已随域代理一起移除。
	// 当前浏览器代理用户接管"让位"：userActive 后台自动检测用户是否在操作右侧真浏览器浮层。
	// 由后台协程按真实输入自动标记/清除，用于覆盖"模型决策期间用户手动操作"这一最常见场景。
	userActive atomic.Bool

	// toolsMu 保护工具表：心灵模块启用/停用会在运行时增删自主工具。
	toolsMu sync.RWMutex

	// officeEnabled 办公是否可用（配置了办公模型池才为 true）。
	// 关闭时不注册 work_task / resume_work_task，模型完全看不到办公入口。
	officeEnabled bool

	// mem 记忆模块（唯一读路径）。nil 表示未装配，查询工具返回「未启用」。
	mem *memory.Memory
}

// SetMemoryModule 注入记忆模块，供 query_memory / query_facts / query_profile 使用。
func (r *BuiltinToolRegistry) SetMemoryModule(m *memory.Memory) {
	r.mem = m
}

// SetCrossGroupRelayFunc 注入跨群带话回调（由主程序 GroupProcessor 提供）。
func (r *BuiltinToolRegistry) SetCrossGroupRelayFunc(fn func(targetGroupID, task string)) {
	r.crossGroupRelayFn = fn
}

// SetDirectSendFunc 注入"直发消息"回调（由主程序 GroupProcessor 提供）：
// relay_task 带 message 参数时，把这条消息原样发到目标群，不触发目标群的规划器与回复器。
func (r *BuiltinToolRegistry) SetDirectSendFunc(fn func(targetGroupID, text string) error) {
	r.directSendFn = fn
}

// SetPsycheProvider 注入心灵状态读取器（由 ChatBot 在初始化后调用）。
func (r *BuiltinToolRegistry) SetPsycheProvider(p PsycheStatusProvider) {
	r.psycheProvider = p
}

func NewBuiltinToolRegistry() *BuiltinToolRegistry {
	r := &BuiltinToolRegistry{
		handlers:      make(map[string]BuiltinToolHandler),
		registry:      agentcore.NewRegistry(),
		scheduler:     scheduler.New(),
		officeEnabled: true,
	}
	r.registerToolSearch()
	r.registerInjectReplyContext()
	r.registerSendEmoji()
	r.registerSendVoice()
	r.registerDescribeImage()
	r.registerListGroups()
	r.registerListGroupMembers()
	r.registerRelayTask()
	r.registerPsycheTools()
	r.registerForumRead()
	if config.AppConfig.Memory.Enabled {
		r.registerQueryMemory()
	}
	if config.AppConfig.WebSearch.Enabled {
		r.registerWebSearch()
		r.registerFetchURL()
		// 优先使用 Download 配置段，兼容旧 WebSearch 配置
		allowDownload := config.AppConfig.Download.AllowFileDownload
		if !allowDownload {
			allowDownload = config.AppConfig.WebSearch.AllowFileDownload
		}
		if allowDownload {
			r.registerDownloadFile()
		}
	}
	if config.AppConfig.Memory.Enabled {
		r.registerQueryFacts()
		r.registerQueryProfile()
	}
	// 浏览器 Agent 代理：开关关闭则不注册，机器人看不到也用不了
	SetBrowserAgentEnabled(config.AppConfig.BrowserAgent.Enabled)
	if config.AppConfig.BrowserAgent.Enabled {
		r.registerBrowserOperate()
	}
	// 域代理入口已移除：工具按归属直接给 Planner。
	r.checkLocked("startup")
	return r
}

// Specs 返回当前内置工具定义的只读快照（按名字排序），供校验、清单与页面使用。
func (r *BuiltinToolRegistry) Specs() []agentcore.ToolSpec {
	r.toolsMu.RLock()
	defer r.toolsMu.RUnlock()
	return r.specsLocked()
}

func (r *BuiltinToolRegistry) specsLocked() []agentcore.ToolSpec {
	defs := r.definitionsLocked()
	out := make([]agentcore.ToolSpec, 0, len(defs))
	for _, def := range defs {
		// 补域标签后再给出去：清单与模型看到的是同一份（Group 是展示归属）。
		out = append(out, agentcore.ToolSpec{
			Definition: fillDomainGroup(def),
			Origin:     agentcore.OriginBuiltin,
		})
	}
	return out
}

// Validate 返回当前工具表的全部定义问题；为空表示全部合法。
func (r *BuiltinToolRegistry) Validate() []error {
	r.toolsMu.RLock()
	defer r.toolsMu.RUnlock()
	return agentcore.ValidateSpecs(r.specsLocked())
}

// checkLocked 在注册/删除后立刻校验并记录问题。
// 调用方必须持有 toolsMu（读锁或写锁）；这里不再加锁，避免写锁下自锁。
func (r *BuiltinToolRegistry) checkLocked(op string) {
	for _, err := range agentcore.ValidateSpecs(r.specsLocked()) {
		logger.Sugar.Errorw("[工具] 注册校验未通过", "op", op, "error", err)
	}
}

func (r *BuiltinToolRegistry) SetSearchLLMProvider(p llm.LLMProvider) {
	r.searchLLMProvider = p
	r.registerSearchMessages()
	r.checkLocked("search_provider")
	if config.AppConfig.WebSearch.Enabled {
		r.initWebSearchSystem()
	}
}

// SetVisionProvider 注入已有的识图模型池到 websearch 子系统和内置工具
func (r *BuiltinToolRegistry) SetVisionProvider(vp llm.VisionProvider) {
	r.visionProvider = vp
	if r.webSearchSystem != nil {
		r.webSearchSystem.SetVisionProvider(vp)
	}
}

// GetBrowserAgentState 返回浏览器代理完整状态（供 WebUI 展示）
func (r *BuiltinToolRegistry) GetBrowserAgentState() BrowserAgentState {
	return GetBrowserAgentState()
}

// StartDownloadCleanup 启动下载文件定期清理循环
// 内部使用可取消的 context，Close() 时会停止该循环（不再依赖外部 ctx 的生命周期）
func (r *BuiltinToolRegistry) StartDownloadCleanup(ctx context.Context) {
	if r.downloadManager == nil {
		return
	}
	if r.cleanupCancel != nil {
		return // 已在运行
	}
	loopCtx, cancel := context.WithCancel(ctx)
	r.cleanupCancel = cancel
	r.downloadManager.StartCleanupLoop(loopCtx)
	logger.Sugar.Info("[下载] 清理循环已启动")
}

// Close 优雅释放内置工具占用的长驻资源：
//   - 常驻无头浏览器（搜索/浏览器 Agent 渲染复用）：杀进程树 + 删临时目录，避免常驻内存与残留文件
//   - 下载清理循环：取消其后台定时清理 goroutine，避免进程退出后残留
//
// 幂等，可在主程序退出流程中安全调用。
func (r *BuiltinToolRegistry) Close() {
	if r.cleanupCancel != nil {
		r.cleanupCancel()
		r.cleanupCancel = nil
	}
	if r.webSearchSystem != nil {
		r.webSearchSystem.Close()
		r.webSearchSystem = nil
		logger.Sugar.Info("[工具] 联网搜索浏览器已优雅关闭")
	}
}

// SetDownloadErrorCallback 设置异步下载失败回调
func (r *BuiltinToolRegistry) SetDownloadErrorCallback(cb download.DownloadErrorCallback) {
	if r.downloadManager != nil {
		r.downloadManager.SetDownloadErrorCallback(cb)
	}
}

// SetDownloadSuccessCallback 设置异步下载成功回调
func (r *BuiltinToolRegistry) SetDownloadSuccessCallback(cb download.DownloadSuccessCallback) {
	if r.downloadManager != nil {
		r.downloadManager.SetDownloadSuccessCallback(cb)
	}
}

// addTool 是内置工具注册的唯一入口：定义进 Registry，处理器进 handlers。
//
// 同一作用域内同名注册是冲突，保留先注册的定义并报错，
// 不允许后写静默覆盖（否则两个来源谁生效取决于调用顺序）。
// 只有定义完全相同（生命周期里重复注册同一工具）才视为幂等，只更新处理器。
func (r *BuiltinToolRegistry) addTool(name string, entry builtinToolEntry) {
	if name == "" {
		return
	}
	if entry.Def.Name == "" {
		entry.Def.Name = name
	}
	if existing, ok := r.registry.Get(name); ok {
		if !reflect.DeepEqual(existing.Definition, entry.Def) {
			logger.Sugar.Errorw("[工具] 同名工具重复注册，保留先注册的定义", "tool", name)
		}
		r.handlers[name] = entry.Handler
		return
	}
	r.handlers[name] = entry.Handler
	r.registry.Add(agentcore.ToolSpec{Definition: entry.Def, Origin: agentcore.OriginBuiltin})
}

// removeTool 同时移除定义与处理器。
func (r *BuiltinToolRegistry) removeTool(name string) {
	delete(r.handlers, name)
	r.registry.Remove(name)
}

// definitionsLocked 返回当前全部定义（按名字排序，顺序稳定便于提示词缓存）。
// 调用方必须持有 toolsMu。
func (r *BuiltinToolRegistry) definitionsLocked() []config.ToolDefData {
	defs := r.registry.AllDefinitions()
	sort.Slice(defs, func(i, j int) bool { return defs[i].Name < defs[j].Name })
	return defs
}

func (r *BuiltinToolRegistry) GetToolDefinitions() []config.ToolDefData {
	r.toolsMu.RLock()
	defer r.toolsMu.RUnlock()
	defs := r.definitionsLocked()
	out := make([]config.ToolDefData, 0, len(defs))
	for _, def := range defs {
		aware, ok := voiceAwareDef(def)
		if !ok {
			continue
		}
		out = append(out, fillDomainGroup(aware))
	}
	return out
}

// voiceAwareDef 按当前语音配置动态生成 send_voice；一种语言都没启用时不暴露该工具。
func voiceAwareDef(def config.ToolDefData) (config.ToolDefData, bool) {
	if def.Name == "send_voice" {
		if !voiceToolAvailable() {
			return def, false
		}
		return voiceToolDef("send_voice"), true
	}
	return def, true
}

// fillDomainGroup 给没写分区的工具补上域标签（core/info/work/life/...）。
// 分区是工具自己的能力归属，写在注册处最稳；插件/扩展若自己写了 Group 就不动。
func fillDomainGroup(d config.ToolDefData) config.ToolDefData {
	if d.Group == "" {
		if name := DomainGroupName(d.Name); name != "" {
			d.Group = name
		}
	}
	return d
}

func (r *BuiltinToolRegistry) GetVisibleToolDefinitions() []config.ToolDefData {
	r.toolsMu.RLock()
	defer r.toolsMu.RUnlock()
	// 常驻面：只投放 resident（visible/空），deferred 与 hidden 都不进 Planner 的 schema。
	visible := agentcore.Project(r.definitionsLocked(), agentcore.Surface{Name: "planner"})
	defs := make([]config.ToolDefData, 0, len(visible))
	for _, def := range visible {
		aware, ok := voiceAwareDef(def)
		if !ok {
			continue
		}
		defs = append(defs, fillDomainGroup(aware))
	}
	return defs
}

func (r *BuiltinToolRegistry) GetDeferredToolNames() []string {
	r.toolsMu.RLock()
	defer r.toolsMu.RUnlock()
	// 发现面：resident + on_demand，只取按需的那部分名字。
	discoverable := agentcore.Project(r.definitionsLocked(), agentcore.Surface{Name: "planner_discovery", Deferred: true})
	var names []string
	for _, def := range discoverable {
		if agentcore.VisibilityOf(def) == agentcore.VisibilityOnDemand {
			names = append(names, def.Name)
		}
	}
	return names
}

func (r *BuiltinToolRegistry) Execute(name string, args map[string]any, ctx *BuiltinToolContext) (string, error) {
	r.toolsMu.RLock()
	handler, ok := r.handlers[name]
	r.toolsMu.RUnlock()
	if !ok {
		return "", fmt.Errorf("内置工具 %s 不存在", name)
	}
	return handler(args, ctx)
}

func (r *BuiltinToolRegistry) HasTool(name string) bool {
	r.toolsMu.RLock()
	defer r.toolsMu.RUnlock()
	_, ok := r.registry.Get(name)
	return ok
}

func parseLimitArg(args map[string]any, defaultVal, maxVal int) int {
	limit := defaultVal
	if raw, ok := args["limit"]; ok {
		switch v := raw.(type) {
		case float64:
			limit = int(v)
		case int:
			limit = v
		}
	}
	if limit <= 0 {
		limit = defaultVal
	}
	if limit > maxVal {
		limit = maxVal
	}
	return limit
}

// registerPsycheTools 注册心灵模块对聊天可见的工具；办公关闭时不注册办公入口。
// 只能在持有写锁或启动阶段调用。
func (r *BuiltinToolRegistry) registerPsycheTools() {
	r.registerLifeStatus()
	r.registerLifeRecent()
	r.registerScanInterest()
	r.registerWishManage()
	if r.officeEnabled {
		r.registerWorkTask()
		r.registerResumeWorkTask()
	}
}

var psycheToolNames = []string{"life_status", "life_recent", "scan_interest", "wish_manage", "work_task", "resume_work_task"}

// SetOfficeEnabled 运行时打开/关闭办公入口。
// 关闭后模型工具表里不再出现 work_task / resume_work_task（心灵也不会触发办公）。
func (r *BuiltinToolRegistry) SetOfficeEnabled(enabled bool) {
	r.toolsMu.Lock()
	defer r.toolsMu.Unlock()
	r.officeEnabled = enabled
	if !enabled {
		r.removeTool("work_task")
		r.removeTool("resume_work_task")
		r.checkLocked("office_off")
		return
	}
	// 只有心灵工具在注册状态（说明聊天侧启用了心灵）时才补回办公入口。
	if _, alive := r.registry.Get("life_status"); alive {
		r.registerWorkTask()
		r.registerResumeWorkTask()
	}
	r.checkLocked("office_on")
}

// RegisterPsycheTools 心灵启用时注册生活工具（运行时可调用）。
func (r *BuiltinToolRegistry) RegisterPsycheTools() {
	r.toolsMu.Lock()
	defer r.toolsMu.Unlock()
	r.registerPsycheTools()
	r.checkLocked("psyche_on")
}

// UnregisterPsycheTools 心灵停用时移除生活工具，模型完全看不到它们，避免白调用。
func (r *BuiltinToolRegistry) UnregisterPsycheTools() {
	r.toolsMu.Lock()
	defer r.toolsMu.Unlock()
	for _, name := range psycheToolNames {
		r.removeTool(name)
	}
	r.checkLocked("psyche_off")
}

func (r *BuiltinToolRegistry) registerWishManage() {
	r.addTool("wish_manage", builtinToolEntry{
		Def: config.ToolDefData{
			Name: "wish_manage",
			Description: "管理你自己愿望池里长期想做成的事（不是待办清单，也不催进度）。" +
				"USE WHEN: 有人问你\"最近想做什么\"\"有什么想做成的\"，或本地主人让你把某件事记成自己以后想做的。" +
				"DO NOT use for: 记群里的链接/话题（那用 scan_interest）；也不要拿它当任务清单天天汇报。" +
				"群里/私聊里别人临时托的事用 work_task 做一次，不要记成愿望。",
			Parameters: []config.ToolParamData{
				{Name: "action", Type: "string", Description: "操作：list / add / pause / resume / done / drop", Required: true,
					Enum: []string{"list", "add", "pause", "resume", "done", "drop"}},
				{Name: "title", Type: "string", Description: "add 时的愿望标题（一句话）"},
				{Name: "id", Type: "integer", Description: "pause/resume/done/drop 时的愿望编号"},
			},
			Visibility: "visible",
			ToolType:   "core",
		},
		Handler: r.handleWishManage,
	})
}

func (r *BuiltinToolRegistry) handleWishManage(args map[string]any, ctx *BuiltinToolContext) (string, error) {
	if r.psycheProvider == nil {
		return "心灵模块未启用。", nil
	}
	action, _ := args["action"].(string)
	title, _ := args["title"].(string)
	var id int64
	if v, ok := args["id"].(float64); ok {
		id = int64(v)
	}
	// 分清是谁把愿望塞给她的：群友、私聊用户，还是本地主人。
	source := "user"
	if ctx != nil {
		switch {
		case ctx.IsGroupChat || strings.TrimSpace(ctx.GroupID) != "":
			source = "group"
		case ctx.Platform != "" && ctx.Platform != "local":
			source = "private"
		}
	}
	return r.psycheProvider.ManageWishFrom(action, title, id, source)
}

func (r *BuiltinToolRegistry) registerWorkTask() {
	r.addTool("work_task", builtinToolEntry{
		Def: config.ToolDefData{
			Name: "work_task",
			Description: "让她在后台做一件复杂的办公任务：需要动文件、写文档/笔记、解开压缩包、分析资料，或者要好几步才能收口的事。群聊里要产出成品就用这个；交付文件由任务层按交付物自动发回本群，你不需要自己发，也不用找发文件的工具。" +
				"派单前必须先判断任务合不合理：目标空泛（“随便做点东西/你看着办”）、缺必要输入、要账号密码/付款/操作未授权设备、要求违法或危险操作、明显超出办公能力的，不要调用本工具，直接用一句话说明拒绝理由并结束；理由会原样回给 Planner。" +
				"判断标准：群环境里的普通工具（聊天、搜索、发消息、看网页）做不完，或者必须产出文件，才用它；一句话能答、一个工具能查到的，不要用。" +
				"USE WHEN: 有人明确要成品文件，或事情明显超出群聊工具的能力边界。" +
				"DO NOT use for: 普通问答、查资料（用 web_search）、给别的群带话（用 relay_task）。" +
				"需求模糊时（例如只说“写点小程序/帮我做点东西”，没说用途、输入输出、运行环境），不要直接派单：先在群里问清楚再开工，否则她只能交出一个不知道为什么失败的任务。" +
				"mode=async（默认）只入队，你回一句“我去弄”，做完她会自己回来通知（通知只带结果摘要和产物文件名，不会把附件投进聊天）；mode=wait 会在这里等最多 deadline_sec 秒，拿到结果就能当场说。",
			Parameters: []config.ToolParamData{
				{Name: "goal", Type: "string", Description: "要她做什么，一句话说清楚目标，并带上可验收的产物（例如“把下载的压缩包解开，整理成一份markdown笔记”）；需求不清就先问，不要硬派", Required: true},
				{Name: "mode", Type: "string", Description: "async（默认，后台做，做完通知）或 wait（当场等一会儿）", Required: false, Enum: []string{"async", "wait"}},
				{Name: "deadline_sec", Type: "integer", Description: "mode=wait 时最多等几秒，默认 30，范围 5~60", Required: false},
				{Name: "image_indices", Type: "string", Description: "要一起交给她的图片编号，例如 \"2,3\"（对应聊天里的 [图片2]、[图片3]）；不带就是纯文字任务", Required: false},
			},
			// 重工具：schema 2.3KB、调用成本高、群聊里低频。常驻会占掉 Planner 每轮
			// 近三分之一工具预算；改为按需发现，需要时 tool_search 一次即可。
			Visibility: "deferred",
			ToolType:   "core",
			Group:      "do_task",
		},
		Handler: r.handleWorkTask,
	})
}

func (r *BuiltinToolRegistry) registerResumeWorkTask() {
	r.addTool("resume_work_task", builtinToolEntry{
		Def: config.ToolDefData{
			Name: "resume_work_task",
			Description: "把本群最近一次没做完的办公任务接着做：上次没写完、缺文件、被判失败的那件事。" +
				"USE WHEN: 委托人让你“继续”“接着做”“把剩下的做完”，而且你记得之前有一件本群的任务没完成。" +
				"DO NOT use for: 新任务（用 work_task）；别的群的任务；已经做完的任务。" +
				"调用后任务会在后台重新排队，做完自动回本群通知，你只需要说一句你接着做了。",
			Parameters: []config.ToolParamData{},
			// 与 work_task 同组：低频重操作，按需发现即可。
			Visibility: "deferred",
			ToolType:   "core",
			Group:      "do_task",
		},
		Handler: r.handleResumeWorkTask,
	})
}

func (r *BuiltinToolRegistry) handleResumeWorkTask(_ map[string]any, ctx *BuiltinToolContext) (string, error) {
	if r.psycheProvider == nil {
		return "心灵模块未启用。", nil
	}
	groupID := taskScope(ctx)
	id, err := r.psycheProvider.ResumeWorkTask(groupID)
	if err != nil {
		return "没能接着做：" + err.Error(), nil
	}
	if id == 0 {
		return "当前会话最近没有没做完的办公任务，要不要说清楚要做什么，我重新开一件。", nil
	}
	return "已经接着做了；做完会自动回到当前会话说结果。", nil
}

// psycheBudgetDormant 今日心灵额度是否已经用完（办公任务只能排队等重置）。
func (r *BuiltinToolRegistry) psycheBudgetDormant() bool {
	if r == nil || r.psycheProvider == nil {
		return false
	}
	budget, ok := r.psycheProvider.StatusJSON()["budget"].(map[string]any)
	if !ok {
		return false
	}
	dormant, _ := budget["dormant"].(bool)
	return dormant
}

func (r *BuiltinToolRegistry) handleWorkTask(args map[string]any, ctx *BuiltinToolContext) (string, error) {
	if r.psycheProvider == nil {
		return "心灵模块未启用。", nil
	}
	goal, _ := args["goal"].(string)
	goal = strings.TrimSpace(goal)
	if goal == "" {
		return "要说清楚让你做什么。", nil
	}
	// L5：超长目标不再静默截断——截断会让验收条件消失，模型和用户都不知道少了什么。
	if n := len([]rune(goal)); n > 300 {
		return fmt.Sprintf("目标太长（%d 字，限制 300 字）。", n), nil
	}
	mode := "async"
	if v, ok := args["mode"].(string); ok && strings.TrimSpace(v) != "" {
		mode = strings.TrimSpace(v)
	}
	if mode != "async" && mode != "wait" {
		return "mode 只能是 async 或 wait。", nil
	}
	deadline := 30
	if v, ok := args["deadline_sec"].(float64); ok {
		deadline = int(v)
	}
	if deadline < 5 {
		deadline = 5
	}
	if deadline > 60 {
		deadline = 60
	}
	scope := taskScope(ctx)
	requester := ""
	if ctx != nil {
		requester = ctx.SenderName
	}
	workspace := ""
	if ctx != nil {
		workspace = strings.TrimSpace(ctx.OfficeWorkspace)
	}
	// 把聊天里的图片一起交给办公：她看不到聊天上下文，只给编号找不到图，
	// 之前就会 glob 满目录找图，白跑好几轮（#96）。这里解析成真实 URL 传下去。
	var attachments []string
	if ctx != nil {
		indices := parseImageIndices(args["image_indices"])
		for _, idx := range indices {
			if idx <= 0 || idx > len(ctx.ImageURLs) {
				return fmt.Sprintf("图片编号 %d 超出范围（当前会话共 %d 张图）。", idx, len(ctx.ImageURLs)), nil
			}
			if u := strings.TrimSpace(ctx.ImageURLs[idx-1]); u != "" {
				attachments = append(attachments, u)
			}
		}
	}
	id, err := r.psycheProvider.StartWorkTask(scope, goal, requester, workspace, attachments)
	if err != nil {
		return "没能开始：" + err.Error(), nil
	}
	// 今天额度已经用完了：任务只会排队等重置。不能回"正在做"，否则群里等一晚上也等不到。
	if r.psycheBudgetDormant() {
		return "已经排上了，不过今天的额度用完了，要等重置之后才轮得到它；做完会回到当前会话。", nil
	}
	if mode == "wait" {
		summary, arts, werr := r.psycheProvider.WaitTask(id, deadline)
		if werr != nil {
			return werr.Error(), nil
		}
		msg := "做完了：" + summary
		if len(arts) > 0 {
			msg += fmt.Sprintf("；产物：%s", strings.Join(arts, "、"))
		}
		return msg, nil
	}
	return "已经在做了。做完会自动回到当前会话告诉她结果。", nil
}

func (r *BuiltinToolRegistry) registerScanInterest() {
	r.addTool("scan_interest", builtinToolEntry{
		Def: config.ToolDefData{
			Name: "scan_interest",
			Description: "带着你自己的人设，回看刚才这段群聊，判断有没有你真正感兴趣、想记下来回头看看的东西；有就记进待看池，没有就什么都不记。" +
				"USE WHEN: 聊天里出现了让你感兴趣的东西（话题、链接、BV 号），你想自己留一笔；或有人问你刚才聊的有没有你感兴趣的。" +
				"DO NOT use for: 让用户明确指定记某条内容（直接说明即可）；也不是网页搜索，不要拿它查资料。",
			Parameters: []config.ToolParamData{},
			Visibility: "visible",
			ToolType:   "core",
		},
		Handler: r.handleScanInterest,
	})
}

func (r *BuiltinToolRegistry) handleScanInterest(_ map[string]any, ctx *BuiltinToolContext) (string, error) {
	if r.psycheProvider == nil {
		return "心灵模块未启用。", nil
	}
	if ctx == nil || strings.TrimSpace(ctx.GroupID) == "" {
		return "这个只能回看群聊。", nil
	}
	recorded, err := r.psycheProvider.ScanInterest(ctx.GroupID)
	if err != nil {
		return "", err
	}
	if len(recorded) == 0 {
		return "这次聊天里没发现我特别感兴趣的。", nil
	}
	return "我记下了：" + strings.Join(recorded, "；"), nil
}

func (r *BuiltinToolRegistry) registerLifeStatus() {
	r.addTool("life_status", builtinToolEntry{
		Def: config.ToolDefData{
			Name: "life_status",
			Description: "查询助手自己此刻在做什么，以及最近的活动记录（发生了什么、内容摘要与要点）。" +
				"USE WHEN: 用户问起你正在做什么、最近做了什么，或追问某次活动的具体内容时。" +
				"DO NOT use for: 查询用户信息、群聊记录或记忆事实（那些用 query_facts / search_messages）。",
			Parameters: []config.ToolParamData{},
			Visibility: "visible",
			ToolType:   "core",
		},
		Handler: r.handleLifeStatus,
	})
}

func (r *BuiltinToolRegistry) handleLifeStatus(_ map[string]any, _ *BuiltinToolContext) (string, error) {
	if r.psycheProvider == nil {
		return "心灵模块未启用。", nil
	}
	data, err := json.Marshal(r.psycheProvider.StatusJSON())
	if err != nil {
		return "", fmt.Errorf("读取心灵状态失败: %w", err)
	}
	s := string(data)
	if runes := []rune(s); len(runes) > 3000 {
		s = string(runes[:3000]) + "…"
	}
	return s, nil
}

func (r *BuiltinToolRegistry) registerLifeRecent() {
	r.addTool("life_recent", builtinToolEntry{
		Def: config.ToolDefData{
			Name: "life_recent",
			Description: "翻看助手自己最近写过的日记和生活记录（第一人称，属于她自己的经历）。" +
				"USE WHEN: 用户问起更早的生活、最近过得怎么样、最近在想什么，或 life_status 的时间范围不够时。" +
				"DO NOT use for: 查询用户信息、群聊记录或事实账本（那些用 query_facts / search_messages）。",
			Parameters: []config.ToolParamData{
				{Name: "limit", Type: "integer", Description: "最多返回几篇日记/几条活动，默认 5，最多 20", Required: false},
			},
			Visibility: "visible",
			ToolType:   "core",
		},
		Handler: r.handleLifeRecent,
	})
}

func (r *BuiltinToolRegistry) handleLifeRecent(args map[string]any, _ *BuiltinToolContext) (string, error) {
	if r.psycheProvider == nil {
		return "心灵模块未启用。", nil
	}
	limit := parseLimitArg(args, 5, 20)
	data, err := json.Marshal(r.psycheProvider.RecentJSON(limit))
	if err != nil {
		return "", fmt.Errorf("读取生活记录失败: %w", err)
	}
	s := string(data)
	if runes := []rune(s); len(runes) > 4000 {
		s = string(runes[:4000]) + "…"
	}
	return s, nil
}

func (r *BuiltinToolRegistry) registerToolSearch() {
	r.addTool("tool_search", builtinToolEntry{
		Def: config.ToolDefData{
			Name: "tool_search",
			Description: "【仅用于发现隐藏工具，不是信息搜索引擎】" +
				"搜索当前未直接暴露的工具，找到的工具会自动注册、后续轮次可直接调用。" +
				"支持按工具名、工具简介/用途关键词搜索，可用自然语言描述你要做什么（如\"分析图片\"\"画图\"），会自动匹配到多个相关工具并全部注册。" +
				"也可用分组关键词一次启用整组（隐藏工具分组关键词已在上方 &lt;system-reminder&gt; 中列出）。" +
				"此工具只能查找工具，不能用于搜索网页、知识、新闻、百科等任何信息。",
			Parameters: []config.ToolParamData{
				{Name: "query", Type: "string", Description: "要查找的工具名称、简介关键词，或简短的自然语言描述（如\"分析图片\"\"画图\"），不必太长，几个词即可", Required: true},
				{Name: "limit", Type: "integer", Description: "最多返回多少个匹配工具，默认5", Required: false},
			},
			// tool_search 不再对 Planner 暴露：工具总量已经很小，全部按归属直接可见，
			// 再留一个"发现隐藏工具"的入口只会多一种绕路方式。
			Visibility: "hidden",
			ToolType:   "core",
		},
		Handler: r.handleToolSearch,
	})
}

func (r *BuiltinToolRegistry) handleToolSearch(args map[string]any, ctx *BuiltinToolContext) (string, error) {
	query, _ := args["query"].(string)
	if query == "" {
		return "", fmt.Errorf("tool_search 需要提供 query 参数")
	}

	limit := parseLimitArg(args, 5, 20)

	logger.Sugar.Infow("[内置工具] tool_search", "query", query, "limit", limit)

	r.toolsMu.RLock()
	defer r.toolsMu.RUnlock()

	var matched []config.ToolDefData
	queryLower := strings.ToLower(query)

	// 先按组名命中（与决策层 findDeferredToolsByQuery 的注入规则保持一致，
	// 避免 tool_search 返回"未找到"、注入侧却已把整组工具注进去的跳坑矛盾）。
	// 命中组时整组注册，返回精简的组说明，不再逐个铺开占用上下文。
	var groups []string
	seenGroup := map[string]bool{}
	for _, def := range r.registry.AllDefinitions() {
		if def.Visibility != "deferred" || def.Group == "" {
			continue
		}
		g := strings.ToLower(def.Group)
		if seenGroup[g] {
			continue
		}
		if strings.Contains(g, queryLower) || (queryLower != "" && strings.Contains(queryLower, g)) {
			groups = append(groups, def.Group)
			seenGroup[g] = true
		}
	}
	if len(groups) > 0 {
		matchedGroups := map[string]bool{}
		for _, g := range groups {
			matchedGroups[g] = true
		}
		for _, def := range r.registry.AllDefinitions() {
			if def.Visibility != "deferred" || !matchedGroups[def.Group] {
				continue
			}
			matched = append(matched, def)
		}
		if len(matched) == 0 {
			return r.noMatchToolResponse(query), nil
		}
		names := make([]string, 0, len(matched))
		for _, t := range matched {
			names = append(names, t.Name)
		}
		return fmt.Sprintf("已发现隐藏工具组「%s」（共 %d 个工具：%s）。这些工具的用法见系统提示中的工具指南，已在本轮注册，可直接调用。",
			groups[0], len(matched), strings.Join(names, ",")), nil
	}

	// 无组命中，退化为按单个工具 name/描述匹配
	for _, def := range r.registry.AllDefinitions() {
		if def.Visibility != "deferred" {
			continue
		}
		if strings.Contains(strings.ToLower(def.Name), queryLower) ||
			strings.Contains(queryLower, strings.ToLower(def.Name)) ||
			strings.Contains(strings.ToLower(def.Description), queryLower) {
			matched = append(matched, def)
			if len(matched) >= limit {
				break
			}
		}
	}

	if len(matched) == 0 {
		return r.noMatchToolResponse(query), nil
	}

	return config.FormatToolsForPrompt(matched), nil
}

// noMatchToolResponse 未找到工具时的回执。
// 注意：这里不再用"看起来像信息查询"去拦截并转向 web_search——那套守卫与自然语言工具检索
// 直接冲突（tool_search 已支持按功能关键词/自然语言描述匹配），实测会把
// "relay_task 定时提醒 转达" 这种正当查询误判成信息检索，反过来误导模型。
func (r *BuiltinToolRegistry) noMatchToolResponse(query string) string {
	return fmt.Sprintf("未找到与 \"%s\" 匹配的工具。可再试一次：用它的大致名称或功能关键词搜索。", query)
}

// registerDescribeImage 注册 describe_image 工具，让 Planner 可以自定义提示词重新分析图片
func (r *BuiltinToolRegistry) registerDescribeImage() {
	params := []config.ToolParamData{
		{
			Name:        "image_indices",
			Type:        "string",
			Description: "要看/处理的图片在聊天记录中的全局序号，多张用英文逗号分隔（如 \"1,3\"），单张就填一个数字。多张适合对比差异、找不同、看一组图的连贯内容。",
			Required:    true,
		},
		{
			Name:        "prompt",
			Type:        "string",
			Description: "告诉VLM要对图片做什么，例如对比两张图的区别、找不同、解答题目、提取文字、识别物体等。多图时说明按什么维度对比。",
			Required:    true,
		},
	}
	if config.AppConfig.TongShadow.Enabled {
		params = append(params, config.ToolParamData{
			Name:        "check_self",
			Type:        "boolean",
			Description: "是否判断图中的人物是不是你自己。为 true 时会把自画像与外貌描述一起交给VLM对照；遇到\"这是我吗/这是你吗\"这类问题时可开启。",
			Required:    false,
		})
	}

	r.addTool("describe_image", builtinToolEntry{
		Def: config.ToolDefData{
			Name: "describe_image",
			Description: "对聊天记录中的指定图片进行深度处理，可以一次传入多张图。" +
				"聊天记录里的图片描述只是粗略概括，你可以直接告诉VLM要做什么——对比两张图的区别、找不同、解答题目、提取细节、OCR识别、翻译文字等。" +
				"图片序号对应聊天记录中的全局编号 [图片1]、[图片2] 等。",
			Parameters: params,
			Visibility: "visible",
			ToolType:   "core",
			Group:      "core",
		},
		Handler: r.handleDescribeImage,
	})
}

// parseImageIndices 解析图片序号参数：支持 "1,3"、数字、或数组
func parseImageIndices(raw any) []int {
	var indices []int
	add := func(v int) {
		if v < 1 {
			return
		}
		for _, existing := range indices {
			if existing == v {
				return
			}
		}
		indices = append(indices, v)
	}

	switch v := raw.(type) {
	case string:
		for _, part := range strings.FieldsFunc(v, func(r rune) bool {
			return r == ',' || r == '，' || r == '、' || r == ' ' || r == '\n' || r == '\t'
		}) {
			if n, err := strconv.Atoi(strings.TrimSpace(part)); err == nil {
				add(n)
			}
		}
	case float64:
		add(int(v))
	case int:
		add(v)
	case []any:
		for _, item := range v {
			switch n := item.(type) {
			case float64:
				add(int(n))
			case int:
				add(n)
			case string:
				if parsed, err := strconv.Atoi(strings.TrimSpace(n)); err == nil {
					add(parsed)
				}
			}
		}
	}
	return indices
}

func (r *BuiltinToolRegistry) handleDescribeImage(args map[string]any, ctx *BuiltinToolContext) (string, error) {
	if r.visionProvider == nil {
		return "", fmt.Errorf("视觉分析服务不可用，请检查VLM配置")
	}

	indices := parseImageIndices(args["image_indices"])
	if len(indices) == 0 {
		return "", fmt.Errorf("请提供图片序号，多张用英文逗号分隔，例如 \"1,3\"")
	}

	const maxDescribeImages = 6
	if len(indices) > maxDescribeImages {
		return "", fmt.Errorf("一次最多处理 %d 张图片，收到 %d 张", maxDescribeImages, len(indices))
	}

	prompt, _ := args["prompt"].(string)
	if strings.TrimSpace(prompt) == "" {
		return "", fmt.Errorf("请提供自定义分析提示词")
	}

	if len(ctx.ImageURLs) == 0 {
		return "", fmt.Errorf("当前会话中没有图片")
	}
	for _, idx := range indices {
		if idx > len(ctx.ImageURLs) {
			return "", fmt.Errorf("图片序号 %d 超出范围，聊天记录中共 %d 张图片（全局编号 [图片1]~[图片%d]）", idx, len(ctx.ImageURLs), len(ctx.ImageURLs))
		}
		if strings.TrimSpace(ctx.ImageURLs[idx-1]) == "" {
			return "", fmt.Errorf("[图片%d] 是历史消息里的图片，没有缓存图片地址，无法重新分析", idx)
		}
	}

	checkSelf := false
	if raw, ok := args["check_self"].(bool); ok && raw {
		if !config.AppConfig.TongShadow.Enabled {
			return "", fmt.Errorf("自画像未启用，无法判断图片是不是自己")
		}
		checkSelf = true
	}

	logger.Sugar.Infow("[describe_image] 开始自定义图片分析",
		"image_indices", indices,
		"check_self", checkSelf,
		"prompt_len", len(prompt),
	)

	// 逐张下载并预处理，记录每张图对应的帧（动图会拆成多帧）
	targets := make([]describeImageTarget, 0, len(indices))
	var allFrames [][]byte
	for _, idx := range indices {
		data, err := DownloadImageBytes(ctx.ImageURLs[idx-1])
		if err != nil {
			return "", fmt.Errorf("下载 [图片%d] 失败: %w", idx, err)
		}
		frames, ferr := ExtractAnimationFrames(data)
		if ferr != nil {
			logger.Sugar.Warnw("[describe_image] 图片预处理失败，使用原始数据", "image_index", idx, "error", ferr)
			frames = [][]byte{data}
		}
		targets = append(targets, describeImageTarget{index: idx, frames: frames})
		allFrames = append(allFrames, frames...)
	}

	var refImages [][]byte
	var refDescs []string
	if checkSelf {
		mgr := tongshadow.DefaultManager
		if mgr == nil {
			return "", fmt.Errorf("自画像未初始化，无法判断图片是不是自己")
		}
		images, descs, err := mgr.GetPortraitReferences()
		if err != nil {
			return "", fmt.Errorf("读取自画像失败: %w", err)
		}
		if len(images) == 0 {
			return "", fmt.Errorf("自画像里还没有图片，无法判断")
		}
		refImages = images
		refDescs = descs
		allFrames = append(allFrames, images...)
	}

	finalPrompt := buildDescribePrompt(prompt, targets, len(refImages), refDescs)

	description, err := r.visionProvider.AnalyzeImagesWithPrompt(allFrames, finalPrompt)
	if err != nil {
		return "", fmt.Errorf("图片分析失败: %w", err)
	}

	logger.Sugar.Infow("[describe_image] 分析完成",
		"image_indices", indices,
		"check_self", checkSelf,
		"result_len", len(description),
	)

	return description, nil
}

// describeImageTarget 传给 VLM 的一张源图片（动图会拆成多帧）
type describeImageTarget struct {
	index  int
	frames [][]byte
}

// buildDescribePrompt 拼接最终提示词：多图顺序说明 + 瞳影自我判断要求
func buildDescribePrompt(prompt string, targets []describeImageTarget, refCount int, refDescs []string) string {
	var b strings.Builder
	b.WriteString(prompt)

	var totalFrames int
	for _, t := range targets {
		totalFrames += len(t.frames)
	}

	// 单张动图拆帧时提示按动画理解，避免模型把连续帧当成多张无关图片
	if len(targets) == 1 && len(targets[0].frames) > 1 {
		b.WriteString("\n\n提示：以上多张图是同一张动图的关键帧，请当作一个动画来理解画面内容和动作，不要当成多张不相关图片。")
	}

	// 多张独立图片时说明顺序，避免VLM把不同图片当成同一组内容
	if len(targets) > 1 {
		b.WriteString("\n\n图片顺序：")
		offset := 1
		for _, t := range targets {
			if len(t.frames) == 1 {
				fmt.Fprintf(&b, "第%d张=[图片%d]；", offset, t.index)
			} else {
				fmt.Fprintf(&b, "第%d-%d张=[图片%d]（动图关键帧）；", offset, offset+len(t.frames)-1, t.index)
			}
			offset += len(t.frames)
		}
		b.WriteString("这些图片相互独立，请按上面的编号对应理解，不要当成同一张图。")
	}

	if refCount > 0 {
		refStart := totalFrames + 1
		b.WriteString("\n\n【附加任务：判断是不是你自己】")
		b.WriteString("\n你自己的外貌设定：")
		if len(refDescs) > 0 {
			for i, d := range refDescs {
				if strings.TrimSpace(d) == "" {
					continue
				}
				fmt.Fprintf(&b, "\n%d. %s", i+1, d)
			}
		}
		fmt.Fprintf(&b, "\n从第%d张开始依次是你的自画像参考图。请对照自画像和上面的外貌设定，判断待分析图片中的人物是否就是你本人（重点看脸型、发型发色、瞳色、体型等身份特征，服装动作不作为身份依据），并在回答最后明确写一句\"是/不是你自己\"及判断依据。前面的分析任务照常完成。", refStart)
	}

	return b.String()
}
