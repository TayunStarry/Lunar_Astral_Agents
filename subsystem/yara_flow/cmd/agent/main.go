package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"YaraFlow/internal/bridge"
	"YaraFlow/internal/browser"
	"YaraFlow/internal/bus"
	"YaraFlow/internal/chat"
	"YaraFlow/internal/clock"
	"YaraFlow/internal/computeruse"
	"YaraFlow/internal/config"
	"YaraFlow/internal/embedding"
	"YaraFlow/internal/emoji"
	"YaraFlow/internal/eventlog"
	"YaraFlow/internal/extension"
	"YaraFlow/internal/hook"
	"YaraFlow/internal/instanceguard"
	"YaraFlow/internal/knowledge"
	"YaraFlow/internal/llm"
	"YaraFlow/internal/logger"
	"YaraFlow/internal/mcp"
	"YaraFlow/internal/memory"
	"YaraFlow/internal/metrics"
	"YaraFlow/internal/monitor"
	"YaraFlow/internal/outbound"
	"YaraFlow/internal/paths"
	"YaraFlow/internal/platform"
	"YaraFlow/internal/plugin"
	"YaraFlow/internal/pool"
	"YaraFlow/internal/processor"
	"YaraFlow/internal/processor/tool"
	"YaraFlow/internal/psyche"
	websearch "YaraFlow/internal/search"
	"YaraFlow/internal/spill"
	"YaraFlow/internal/storage"
	"YaraFlow/internal/tongshadow"
	"YaraFlow/internal/tracing"
	"YaraFlow/internal/webui"
)

var llmProvider llm.LLMProvider

// loadRecentMessages 跨群取最近的聊天记录，供办公循环参考。
// 不按群隔离，按时间顺序返回，每条带群名/群号，方便她决定写什么、发到哪个群。
func loadRecentMessages(limit int, sinceMs int64, keyword string) ([]psyche.RecentMessage, error) {
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	records, err := storage.MessagesInTimeRange("", "", sinceMs, 0, limit*4)
	if err != nil {
		return nil, err
	}
	kw := strings.ToLower(strings.TrimSpace(keyword))
	out := make([]psyche.RecentMessage, 0, limit)
	for i := len(records) - 1; i >= 0 && len(out) < limit; i-- {
		r := records[i]
		content := strings.TrimSpace(r.Content)
		if content == "" || strings.HasPrefix(content, "[系统]") {
			continue
		}
		if kw != "" && !strings.Contains(strings.ToLower(content), kw) {
			continue
		}
		out = append(out, psyche.RecentMessage{
			GroupID: r.GroupID, GroupName: r.GroupName,
			SenderName: r.SenderName, Content: content,
			Timestamp: r.Timestamp, Outgoing: r.Direction == "out",
		})
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, nil
}

var visionProvider llm.VisionProvider
var chatBot *processor.ChatBot
var embedder *embedding.Embedder // 公共文本向量嵌入器（记忆模块/备忘录共用）
var pluginManager *plugin.PluginManager
var memoryModule *memory.Memory // 新记忆模块（唯一读写路径）
var groupProcessor *processor.GroupProcessor
var extMgr *extension.Manager // 扩展模块管理器（全局访问：工具注入/命令/中断拦截共用）
var psycheWatcher *psyche.Watcher
var clockCancel context.CancelFunc
var clockHub *clock.Hub
var clockDispatcher clock.Dispatcher

type MessageCounter struct {
	count atomic.Int64
}

func (mc *MessageCounter) HandleEvent(event bus.Event) {
	mc.count.Add(1)
}

type busEventLogger struct {
}

func (l *busEventLogger) HandleEvent(event bus.Event) {
	logger.Sugar.Debugw("[事件总线] 事件到达", "topic", event.Topic)
}

type ConfigReloader struct{}

func (cr *ConfigReloader) HandleEvent(event bus.Event) {
	logger.Info("收到配置重载事件，正在重载各模块配置...")

	if chatBot != nil {
		chatBot.ReloadConfig()
	}

	if err := chat.DefaultMessageFilter.LoadConfig(&config.AppConfig); err != nil {
		logger.Sugar.Warnw("消息过滤器配置重载失败", "error", err)
	} else {
		logger.Info("消息过滤器配置已重载")
	}

	hook.DefaultHookManager.LoadConfig(&hook.Config{
		RateLimit: hook.RateLimitConfig{
			Enabled:    config.AppConfig.Hook.RateLimit.Enabled,
			MaxPerMin:  config.AppConfig.Hook.RateLimit.MaxPerMin,
			MaxPerHour: config.AppConfig.Hook.RateLimit.MaxPerHour,
		},
	})
	logger.Info("Hook管理器配置已重载")

	if pluginManager != nil {
		pluginManager.LoadConfig(&config.AppConfig)
		pluginManager.ReloadAll()
		logger.Info("插件系统配置已重载")
	}

	if psycheWatcher != nil {
		psycheWatcher.ApplyConfig(config.AppConfig.Psyche)
		logger.Info("心灵驱力配置已重载")
	}
}

const (
	cReset   = "\033[0m"
	cBold    = "\033[1m"
	cDim     = "\033[2m"
	cItalic  = "\033[3m"
	cRed     = "\033[31m"
	cGreen   = "\033[32m"
	cYellow  = "\033[33m"
	cBlue    = "\033[34m"
	cMagenta = "\033[35m"
	cCyan    = "\033[36m"

	c256Orange = "\033[38;5;208m"
	c256Sky    = "\033[38;5;117m"
	c256Teal   = "\033[38;5;37m"
	c256Lime   = "\033[38;5;118m"
	c256Gold   = "\033[38;5;220m"
)

// padRight 右侧填充空格到指定显示宽度（兼容 CJK 双宽字符）
func padRight(s string, width int) string {
	displayLen := 0
	for _, r := range s {
		if r > 0x2E80 {
			displayLen += 2
		} else {
			displayLen++
		}
	}
	if displayLen >= width {
		return s
	}
	return s + strings.Repeat(" ", width-displayLen)
}

// startupPhase 启动阶段进度
var startupPhase struct {
	current int
	total   int
	label   string
}

func printStep(n, total int, label string) {
	startupPhase.current = n
	startupPhase.total = total
	startupPhase.label = label
	fmt.Printf("  %s┄%s %s%d%s%s/%s%d %s%s ",
		cDim, cReset,
		cCyan, n, cDim, cReset, cCyan, total,
		cReset, label)
}

func printOK()   { fmt.Printf("%s✓%s\n", cGreen+cBold, cReset) }
func printFail() { fmt.Printf("%s✗%s\n", cRed+cBold, cReset) }
func printWarn() { fmt.Printf("%s!%s\n", cYellow+cBold, cReset) }

// printKV 面板内键值对行
func printKV(key, value string, valueColor string) {
	fmt.Printf("  %s│%s  %s%s%s  %s%s%s\n", cDim, cReset, c256Teal, padRight(key, 8), cReset, valueColor, value, cReset)
}

func main() {
	// 兜底：无论正常退出还是 panic，都杀掉本地推理服务及其模型子进程
	defer llm.StopLocalServer()
	fmt.Println("")
	fmt.Printf("  %s", cBold+cCyan)
	fmt.Println("  ┌─────────────────────────────────────────────┐")
	fmt.Println("  │  ╦═╗┌─┐┌┐ ╔═╗╔═╗ ┬┌┐┌┌─┐┌┬┐              │")
	fmt.Println("  │  ╠╦╝├┤ ├┴┐║ ║╠═╝ ││││├┤  │                │")
	fmt.Println("  │  ╩╚═└─┘└─┘╚═╝╩   ┴┘└┘└─┘ ┴                │")
	fmt.Printf("  │%s                                             │\n", cReset+cDim+cItalic)
	fmt.Printf("  │%s  YaraFlow · Lunar Server  v2.0              %s│\n", cReset+cDim+cItalic, cCyan)
	fmt.Printf("  %s└─────────────────────────────────────────────┘%s\n", cBold+cCyan, cReset)
	fmt.Println("")

	printStep(1, 6, "配置与基础设施")
	if err := config.Init(""); err != nil {
		printFail()
		fmt.Printf("  %s│%s  %s✗ %v%s\n", cDim, cReset, cRed, err, cReset)
		panic(err)
	}
	browser.DeveloperEnabled = config.AppConfig.Browser.Developer
	if err := logger.Init(logger.Config{
		ConsoleLevel: config.AppConfig.Logger.ConsoleLevel,
		FileLevel:    config.AppConfig.Logger.FileLevel,
		FilePath:     config.AppConfig.Logger.FilePath,
		MaxLogDays:   config.AppConfig.Logger.MaxLogDays,
	}); err != nil {
		printFail()
		fmt.Printf("  %s│%s  %s✗ %v%s\n", cDim, cReset, cRed, err, cReset)
		panic(err)
	}
	monitor.SetPreviewRoot(paths.Join("logs"))
	// 统一时钟要在 storage.Init 之后启动：business tick 现在会落 agent_events，
	// 时钟先跑起来就只能丢事件。
	// 端口占用检查必须早于 storage.Init：默认不杀进程，直接提示并退出，避免第二个实例抢数据库。
	webuiPort, lunarPort := resolveStartupPorts()
	if err := ensureSingleInstance(webuiPort, lunarPort); err != nil {
		if !errors.Is(err, errAnotherInstance) {
			printFail()
			fmt.Printf("  %s│%s  %s✗ %v%s\n", cDim, cReset, cRed, err, cReset)
		}
		os.Exit(2)
	}
	metrics.Init()
	tracing.Init(tracing.Config{
		Logger:    logger.Sugar,
		TraceIDFn: logger.GenerateTraceID,
	})
	if err := storage.Init(""); err != nil {
		printFail()
		fmt.Printf("  %s│%s  %s✗ %v%s\n", cDim, cReset, cRed, err, cReset)
		panic(err)
	}
	// 大工具结果的全文仓库：事件日志只留 id + 预览，原文按天存盘。
	spill.SetDefault(spill.New(paths.Join("data", "spill")))
	startClock()
	if err := llm.LoadConfig(); err != nil {
		printWarn()
		fmt.Printf("  %s│%s  %s⚠ LLM配置加载失败，将使用默认回复%s\n", cDim, cReset, cYellow, cReset)
	}
	llm.GlobalStats.Init()
	// 启动时递归扫描整个本地模型目录并注册（只注册，不自动加入任务池）
	if added, removed, err := llm.ScanLocalModels(""); err != nil {
		logger.Sugar.Warnw("[本地模型] 启动扫描失败", "error", err)
	} else if len(added) > 0 || len(removed) > 0 {
		logger.Sugar.Infow("[本地模型] 启动扫描完成", "added", added, "removed", removed)
	}
	initProviders()
	// 办公池窗口太小会在第一个多轮任务里直接爆上下文：启动时就把风险写进日志，
	// 不再等到任务失败才发现（本地模型的窗口按 llama-server 实际 ctx-size 计算）。
	for _, warn := range llm.OfficePoolWarnings() {
		logger.Sugar.Warnw("[办公] 办公池模型上下文偏小", "warning", warn)
	}
	printOK()

	// ── 阶段 2: 记忆系统 ──
	printStep(2, 6, "记忆系统")
	initEmbedder()
	initMemoryModule()
	// 记忆模块注入 WebUI：记忆调试/画像页面直接读新记忆表。
	webui.SetMemoryModule(memoryModule)
	printOK()

	printStep(3, 6, "会话与Hook")
	hook.Init(hook.Config{
		RateLimit: hook.RateLimitConfig{
			Enabled:    config.AppConfig.Hook.RateLimit.Enabled,
			MaxPerMin:  config.AppConfig.Hook.RateLimit.MaxPerMin,
			MaxPerHour: config.AppConfig.Hook.RateLimit.MaxPerHour,
		},
	}, logger.Sugar)
	hook.DefaultHookManager.RegisterBuiltinHooks()
	hook.DefaultHookManager.LoadConfig(&hook.Config{
		RateLimit: hook.RateLimitConfig{
			Enabled:    config.AppConfig.Hook.RateLimit.Enabled,
			MaxPerMin:  config.AppConfig.Hook.RateLimit.MaxPerMin,
			MaxPerHour: config.AppConfig.Hook.RateLimit.MaxPerHour,
		},
	})
	chat.DefaultChatManager.SetSavePath(paths.Join("data", "sessions", "sessions.json"))
	if err := chat.DefaultChatManager.LoadSessions(); err != nil {
		printWarn()
		fmt.Printf("  %s│%s  %s⚠ 会话恢复失败: %v%s\n", cDim, cReset, cYellow, err, cReset)
	}
	chat.DefaultChatManager.StartCleanupTask(30 * time.Minute)
	chat.DefaultChatManager.StartAutoSave(5 * time.Minute)
	if err := chat.DefaultMessageFilter.LoadConfig(&config.AppConfig); err != nil {
		logger.Sugar.Warnw("Failed to load message filter config", "error", err)
	}
	printOK()

	// ── 阶段 4: 机器人核心 ──
	printStep(4, 6, "机器人核心")
	pluginManager = plugin.InitPluginManager(config.AppConfig.Goja.ScriptPath)
	pluginManager.LoadConfig(&config.AppConfig)
	// LTP9 引擎：权限密钥校验按 goja.developer_mode 决定（默认关闭开发模式 → 启动 permissions.key 校验）
	plugin.SetLTPDeveloperMode(config.AppConfig.Goja.DeveloperMode)
	// 模型池：优先用主程序模型池（检测可用则注入），否则由 LTP9 自带池/默认路径回退
	plugin.InjectLTPModelPool()
	// 平台能力：把主程序平台驱动接入 LTP9 engine.platform（禁言/撤回/昵称反查）
	plugin.InjectLTPPlatformResolver()
	// HTML→PNG 渲染：把系统无头浏览器接入 LTP9 engine.render.html（插件卡片图）
	plugin.InjectLTPHTMLRenderer()
	chatBot = processor.NewChatBot(&config.AppConfig, llmProvider, visionProvider)
	if clockHub != nil && clockDispatcher != nil {
		chatBot.SetClock(clockHub, clockDispatcher)
	}
	chatBot.StartEmotionDecay()
	chatBot.SetMemoryModule(memoryModule)
	// 同样避免 typed nil：embedder 不可用时不要注入空接口。
	if embedder != nil {
		chatBot.SetToolEmbedder(embedder)
	}

	// 办公执行器在下面的心灵初始化里创建；MCP 管理器稍后才初始化，
	// 先用这个变量接着，等 MCP 起来再把"办公环境"的工具注入办公循环。
	var officeWorkRunner *psyche.WorkRunner

	// 心灵 MVP：看 B 站、写总结、不说话。
	// 运行时开关以 psyche_state.enabled 为准，配置里的 enabled 只在首次建行时作为默认值。
	if st, err := psyche.NewStore(storage.GetDB(), config.AppConfig.Psyche.Enabled, config.AppConfig.Psyche.AutoWatch); err != nil {
		logger.Sugar.Warnw("[心灵] 初始化失败", "error", err)
		chatBot.SetPsycheEnabled(false)
	} else {
		// 自主循环统一走全模态模型池（omni）；未配置时回退工具模型池，保证功能不中断。
		psychePool := "tool_use"
		if llm.HasTaskModels("omni") {
			psychePool = "omni"
		} else {
			logger.Sugar.Warn("[心灵] 未配置全模态模型池 omni，自主循环回退 tool_use")
		}
		// 看片封面描述优先用 omni 池里的多模态模型；omni 未配置时沿用 vlm。
		psycheVision := visionProvider
		if psychePool == "omni" {
			psycheVision = llm.NewRandomVisionProvider("omni")
		}
		psycheWatcher = psyche.NewWatcher(
			st,
			config.AppConfig.Psyche.Bilibili,
			// 总结走自主循环模型池。
			llm.NewRandomModelProvider(psychePool),
			psycheVision,
		)
		if clockHub != nil && clockDispatcher != nil {
			psycheWatcher.SetClock(clockHub, clockDispatcher)
		}
		// 心灵侧所有模型调用（思考/日记/自我卡/发言/网页总结/看片总结）统一走自主循环模型池，
		// 它们都是"处理内容"的辅助调用，不占用 planner 决策模型。
		psycheWatcher.SetThinkProvider(llm.NewRandomModelProvider(psychePool))
		if memoryModule != nil {
			psycheWatcher.SetMemoryModule(memoryModule)
		}
		psycheWatcher.SetDiaryProvider(llm.NewRandomModelProvider(psychePool))
		psycheWatcher.SetSelfProvider(llm.NewRandomModelProvider(psychePool))
		psycheWatcher.SetSpeakProvider(llm.NewRandomModelProvider(psychePool))
		// 群聊侧的六维情绪只读注入：自主思考/主动发言会参考"现在心情如何"，
		// 让群聊里发生的事能自然地影响她自己的生活状态。
		psycheWatcher.SetEmotionState(chatBot.EmotionalState())
		psycheWatcher.SetInterestProvider(llm.NewRandomModelProvider(psychePool))
		// 文件生活：她自己的家目录 + 原生工具循环（下载/解压/翻目录/读文本）。
		// 下载和解压走 argv 直调 curl/7z/tar，不经过 shell；路径与体积都在沙箱里校验。
		psycheHome := psyche.NewSandbox(
			config.AppConfig.Psyche.Files.HomeDir,
			config.AppConfig.Psyche.Files.MaxDownloadMB,
			config.AppConfig.Psyche.Files.Terminal,
		)
		// 下载重定向逐跳校验默认开启；只有显式配置 skip_download_hop_validation: true 才回退。
		psycheHome.SetSkipDownloadHopValidation(config.AppConfig.Psyche.Files.SkipDownloadHopValidation)
		// 办公：只有配置了办公模型池才启用。空池 = 关闭办公——
		// 不建执行器（心灵侧所有办公入口都触发不了），聊天侧也不注册 work_task/resume_work_task。
		officeEnabled := llm.HasTaskModels("office")
		var workRunner *psyche.WorkRunner
		if officeEnabled {
			workRunner = psyche.NewWorkRunner(llm.NewRandomModelProvider("office"), psycheHome)
			officeWorkRunner = workRunner
			// 看图走专门的 vlm 视觉模型池；没配 vlm 时才退回心灵侧（omni）的多模态。
			imageVision := visionProvider
			if imageVision == nil {
				imageVision = psycheVision
			}
			if imageVision != nil {
				workRunner.SetVision(func(data []byte) (string, error) {
					return imageVision.AnalyzeImagesWithPrompt([][]byte{data},
						"用一两句话说明这张图里有什么；如果是界面截图，说明看到的元素、布局和文字。只描述看到的，不猜。")
				})
			}
			// 浏览器代理复用聊天侧同一套实现（WebView2 + 动作子循环），办公任务也能点网页。
			if te := chatBot.GetToolExecutor(); te != nil {
				if bt := te.GetBuiltinTools(); bt != nil {
					workRunner.SetBrowserAgent(bt.RunBrowserTask)
				}
			}
		} else {
			logger.Sugar.Warn("[办公] 未配置办公模型池 office，办公已关闭（不会触发办公任务，也不注册办公工具）")
		}
		// 办公池模型体检：上下文窗口太小会在几轮工具输出后爆掉，启动时直接提示。
		for _, warning := range llm.OfficePoolWarnings() {
			logger.Sugar.Warnw("[办公] 模型上下文不足", "warning", warning)
		}
		// 执行边界告警：run_project_check 以宿主完整权限运行，argv 白名单只是提示层。
		// 低完整性令牌已评估为不可行（Go/npm 构建需要写缓存和临时目录），不假装拦住了。
		projectCheckBoundary := "run_project_check 以宿主完整权限执行：argv 白名单只是提示层，项目脚本/测试注入的代码可读写沙箱外路径并联网；低完整性令牌不可行（构建需写缓存/临时目录）"
		logger.Sugar.Warnw("[办公] 项目检查不是安全沙箱", "hint", projectCheckBoundary)
		fmt.Printf("  %s│%s  %s⚠ %s%s\n", cDim, cReset, cYellow, projectCheckBoundary, cReset)
		psycheWatcher.SetWorkRunner(workRunner, psycheHome)
		// 聊天侧工具表同步开关：关闭后模型看不到办公入口。
		if te := chatBot.GetToolExecutor(); te != nil {
			if bt := te.GetBuiltinTools(); bt != nil {
				bt.SetOfficeEnabled(officeEnabled)
			}
		}
		// 办公循环写东西/决定发哪个群时，可以按时间看最近各群的消息（不按群隔离）。
		psycheWatcher.SetRecentMessages(loadRecentMessages)
		// 网页阅读/搜索复用内置 web_search 的抓取与召回链路，总结仍由心灵自己调模型。
		psycheWatcher.SetWebReader(chatBot.WebPageText)
		psycheWatcher.SetWebSearcher(chatBot.WebSearch)
		// 论坛：心灵与聊天工具共用同一个 Service（同一账号、同一浏览游标），
		// 心灵自己去看时只写进她的记忆，不向本地聊天回投。
		if te := chatBot.GetToolExecutor(); te != nil {
			if bt := te.GetBuiltinTools(); bt != nil && bt.ForumEnabled() {
				psycheWatcher.SetForumReader(bt.ForumBrowse)
				// 论坛执行智能体：自己看帖/回帖/发帖，不再只是 BrowseForum。
				if svc := bt.ForumService(); svc != nil {
					forumPool := "tool_use"
					if !llm.HasTaskModels(forumPool) {
						forumPool = psychePool
					}
					forumAgent := psyche.NewForumAgent(llm.NewRandomModelProvider(forumPool), svc)
					if accountFile := strings.TrimSpace(config.AppConfig.Psyche.Forum.AccountFile); accountFile != "" {
						forumAgent.SetHistoryFile(filepath.Join(filepath.Dir(accountFile), "forum_agent_history.json"))
					}
					psycheWatcher.SetForumAgent(forumAgent)
					// 论坛是独立子智能体：群聊/私聊都只看到 forum_agent 这一个委派入口，
					// 父模型不直接持有 forum_read / forum_write。
					runForumAgent := func(ctx context.Context, instruction string) (string, error) {
						res, err := forumAgent.Run(ctx, instruction)
						if err != nil {
							return "", err
						}
						return res.Answer, nil
					}
					bt.SetForumAgentRunner(runForumAgent)
					chatBot.SetPrivateForumRunner(runForumAgent)
				}
			}
		}
		chatBot.SetPsycheProvider(psycheWatcher)
		chatBot.SetPsycheReplyObserver(psycheWatcher.NoteChatFeedback)
		localOnly := os.Getenv("YARAFLOW_LOCAL_ONLY") == "1"
		if !localOnly {
			psycheWatcher.StartHeartbeat(config.AppConfig.Psyche)
			// B 站互动感知：账号登录成功才开始轮询；开关关着就什么都不做。
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				defer cancel()
				psycheWatcher.VerifyBiliAccount(ctx)
			}()
			psycheWatcher.StartBiliSocial()
		}
		// 心灵关闭时彻底移除生活工具；模型看不到，也就不会白调用。
		chatBot.SetPsycheEnabled(psycheWatcher.Enabled())
		if config.AppConfig.Psyche.Bilibili.CoverVision && visionProvider == nil {
			logger.Sugar.Warn("[心灵] 未配置视觉模型，封面描述将跳过；总结仍只用文字资料")
		}
		logger.Sugar.Infow("[心灵] 初始化完成", "enabled", psycheWatcher.Enabled(),
			"heartbeat_sec", config.AppConfig.Psyche.HeartbeatSec,
			"auto_watch", config.AppConfig.Psyche.AutoWatch)
	}

	knowledge.Init(logger.Sugar)
	// embedder 是 *embedding.Embedder；向量模型不可用时它为 nil。
	// 不能把 typed nil 直接传进接口：接口本身非 nil，备忘录会在 Embed 里解引用空指针导致整条消息崩溃。
	var knowledgeEmbedder knowledge.Embedder
	if embedder != nil {
		knowledgeEmbedder = embedder
	}
	km := knowledge.InitManager(storage.GetDB(), knowledgeEmbedder)
	chatBot.SetKnowledgeManager(km)
	_, total, _ := km.ListEntries(0, 1)
	logger.Sugar.Infow("[备忘录] 管理器初始化完成", "total", total, "semantic_enabled", knowledgeEmbedder != nil)

	// 瞳影：始终初始化，保证管理页面随时能查看已有自画像；
	// 开关只控制外貌描述注入与识图工具的自画像判断能力。
	if _, err := tongshadow.InitManager(visionProvider, config.AppConfig.TongShadow); err != nil {
		logger.Sugar.Errorw("[瞳影] 初始化失败", "error", err)
	} else {
		logger.Sugar.Info("[瞳影] 初始化完成")
		config.SetSelfAppearanceProvider(func() string {
			if tongshadow.DefaultManager == nil {
				return ""
			}
			return tongshadow.DefaultManager.GetSelfDescription()
		})
	}
	// 启动提示：本地私聊办公区默认拒绝任意目录。白名单为空时明确告诉用户怎么配置，
	// 避免"选不了办公区"被误判成故障。
	if config.AppConfig.LocalChat.Enabled && len(config.AppConfig.LocalChat.OfficeWhitelist) == 0 &&
		!config.AppConfig.LocalChat.OfficeAllowAnyWorkspace {
		officeHint := "未配置办公区白名单：默认拒绝选择任意办公区（系统临时目录仍允许）。如需选择，请在 config.yaml 的 local_chat.office_whitelist 显式配置根目录；要恢复旧行为请设置 local_chat.office_allow_any_workspace: true"
		logger.Sugar.Warnw("[本地私聊] 办公区默认安全策略生效", "hint", officeHint)
		fmt.Printf("  %s│%s  %s⚠ %s%s\n", cDim, cReset, cYellow, officeHint, cReset)
	}
	printOK()

	// ── 阶段 5: 事件总线 ──
	printStep(5, 6, "事件总线")
	bus.Init()
	messageCounter := &MessageCounter{}
	bus.DefaultBus.Subscribe("message.received", messageCounter)
	busEventLog := &busEventLogger{}
	bus.DefaultBus.Subscribe("message.processed", busEventLog)
	bus.DefaultBus.Subscribe("decision.made", busEventLog)
	bus.DefaultBus.Subscribe("reply.generated", busEventLog)
	configReloader := &ConfigReloader{}
	bus.DefaultBus.Subscribe("config.reloaded", configReloader)
	config.WatchConfig(func() {
		bus.DefaultBus.Publish("config.reloaded", nil)
	})
	printOK()

	// ── 阶段 6: 启动服务 ──
	printStep(6, 6, "启动服务")
	platform.Init(platform.Config{
		BufferSize: config.AppConfig.Bus.BufferSize,
		BotQQ:      config.AppConfig.Bot.QQ,
		Platform:   "qq",
	}, logger.Sugar)
	server := platform.NewLunarServer(lunarPort)
	platform.DefaultLunarServer = server
	platform.SetDefaultDriver(server)
	if localOnly := os.Getenv("YARAFLOW_LOCAL_ONLY") == "1"; localOnly {
		// 测试实例：只起 WebUI / 本地聊天 / 办公任务 worker，不连 QQ、不拉起扩展进程。
		if psycheWatcher != nil {
			psycheWatcher.SetFilesEnabled(config.AppConfig.Psyche.Files.Enabled)
			psycheWatcher.SetDailyTokenBudget(config.AppConfig.Psyche.DailyTokenBudget)
			psycheWatcher.SetLocalTaskNotifier(chatBot.InjectLocalSystemEvent)
			psycheWatcher.StartTaskWorker()
		}
	} else {
		if err := server.Start(); err != nil {
			printFail()
			fmt.Printf("  %s│%s  %s✗ %v%s\n", cDim, cReset, cRed, err, cReset)
			os.Exit(1)
		}
		go handlePlatformEvents(server)
		// 进程内 QQ 适配器：直连 NapCat，并通过本进程的 Lunar WebSocket 收发
		go bridge.Start()
	}

	// 插件系统（internal/plugin：原版宿主 + LTP9 引擎）
	pluginManager.SetTransport(chatBot.GetCommandProcessor(), server.SendMessage)

	if err := pluginManager.LoadAll(); err != nil {
		printWarn()
		fmt.Printf("  %s│%s  %s⚠ 插件加载失败: %v%s\n", cDim, cReset, cYellow, err, cReset)
	} else {
		if err := pluginManager.WatchPlugins(); err != nil {
			logger.Sugar.Warnw("插件热加载监听启动失败", "error", err)
		}
		cmdProc := chatBot.GetCommandProcessor()
		cmdProc.SetOnExecuteCommand(func(cmdMatch *processor.CommandMatch) (string, error) {
			instance := pluginManager.GetPlugin(cmdMatch.PluginID)
			if instance == nil || instance.Runtime == nil {
				return "", fmt.Errorf("plugin %s not found", cmdMatch.PluginID)
			}
			return instance.Runtime.ExecuteCommand(cmdMatch.CommandName, cmdMatch.Groups, cmdMatch.Platform, cmdMatch.GroupID, cmdMatch.SenderID)
		})
	}

	if _, err := emoji.NewEmojiManager(&config.AppConfig, visionProvider); err != nil {
		logger.Sugar.Warnw("Failed to initialize emoji manager", "error", err)
	} else {
		go func() {
			emoji.DefaultEmojiManager.PeriodicEmojiMaintenance()
			interval := time.Duration(config.AppConfig.Emoji.CheckInterval) * time.Second
			if interval <= 0 {
				interval = 30 * time.Minute
			}
			ticker := time.NewTicker(interval)
			defer ticker.Stop()
			for range ticker.C {
				emoji.DefaultEmojiManager.PeriodicEmojiMaintenance()
			}
		}()
	}

	// 图片缓存文件清理：启动时先清一次，之后每 24h 清理超过保留期(7天)的文件
	// 只删磁盘文件，数据库记录保留（沙箱/插件取图时会校验文件存在性，记录失效不影响使用）
	go tool.StartVisionCacheCleanup(0, 0)

	// 磁盘兜底清理：看视频/听歌的临时媒体、她自己家目录的 tmp、图片缓存按磁盘占用再扫一遍。
	// 这三类以前只在"下一次生成媒体"时才清，进程长期不重启就会一直堆着。
	go func() {
		home := strings.TrimSpace(config.AppConfig.Psyche.Files.HomeDir)
		if home == "" {
			home = paths.Join("data", "agent_home")
		}
		clean := func() {
			psyche.CleanupMediaTemp()
			psyche.CleanupDirOlderThan(filepath.Join(home, "tmp"), 24*time.Hour)
			tool.CleanupImageCacheFiles(7*24*time.Hour, 512<<20)
			if store := spill.Default(); store != nil {
				if n := store.Cleanup(7 * 24 * time.Hour); n > 0 {
					logger.Sugar.Infow("[Spill] 清理过期全文", "files", n, "retention_days", 7)
				}
			}
		}
		clean()
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		for range ticker.C {
			clean()
		}
	}()

	webuiServer := webui.NewServer(webuiPort)
	webuiServer.SetJargonManager(chatBot.GetJargonManager())
	webuiServer.SetLocalChatProvider(chatBot)
	webuiServer.SetEmotionProvider(chatBot)
	webuiServer.SetBrowserAgentProvider(chatBot)
	if psycheWatcher != nil {
		webuiServer.SetPsycheWatcher(psycheWatcher)
		webuiServer.SetPsycheEnabledHook(chatBot.SetPsycheEnabled)
	}

	// 初始化 MCP 管理器并加载已配置的服务器（工具注入决策链 + WebUI 管理）
	mcpMgr := mcp.NewManager(paths.Join("data", "mcp_servers.yaml"))
	mcpMgr.Load(context.Background())
	chatBot.SetMcpManager(mcpMgr)
	webuiServer.SetMcpManager(mcpMgr)
	// 办公环境 MCP 工具注入办公循环（群环境那批不会进来）。
	if officeWorkRunner != nil {
		officeWorkRunner.SetMCP(mcpMgr)
	}
	// 内置工具注册表注入 WebUI 工具目录页
	if te := chatBot.GetToolExecutor(); te != nil {
		if bt := te.GetBuiltinTools(); bt != nil {
			webuiServer.SetBuiltinToolProvider(bt)
		}
	}
	// 办公工具目录注入 WebUI 工具目录页（按工单动态授予，单独作为 work 场景展示）
	webuiServer.SetOfficeToolCatalog(psyche.OfficeToolCatalog)
	// 工具归属（常驻 Planner）注入工具页
	webuiServer.SetToolOwnershipProvider(toolOwnershipAdapter{})
	// 时钟只读快照：不再逐 tick 打日志，需要看"下一批什么时候动、最近发过什么"时查这里。
	webuiServer.SetClockDebugProvider(func() any {
		if clockDispatcher == nil {
			return map[string]any{"running": false}
		}
		return map[string]any{
			"running": true,
			"next":    clockDispatcher.Next(20),
			"recent":  clockDispatcher.Recent(20),
		}
	})
	// 新旧上下文对账：现有会话历史（只读快照）交给 WebUI 与事件投影比较。
	webuiServer.SetLegacyContextProvider(func(sessionID string, limit int) []eventlog.ContextEntry {
		session, ok := chat.DefaultChatManager.GetSession(sessionID)
		if !ok {
			return nil
		}
		msgs := session.SnapshotRecentMessages(limit)
		botQQ := config.AppConfig.Bot.QQ
		out := make([]eventlog.ContextEntry, 0, len(msgs))
		for _, m := range msgs {
			if m == nil {
				continue
			}
			role := "user"
			if botQQ != "" && m.OriginalMessage.SenderID == botQQ {
				role = "assistant"
			}
			out = append(out, eventlog.ContextEntry{
				Role:      role,
				Content:   m.Content,
				MessageID: m.OriginalMessage.ID,
				At:        time.UnixMilli(m.OriginalMessage.Timestamp),
			})
		}
		return out
	})

	// 初始化扩展模块管理器
	extMgr = extension.NewManager()
	// 加载已持久化的模块密钥
	knownKeys := extension.LoadSecretKeys()
	for moduleID, key := range knownKeys {
		logger.Sugar.Infow("[Extension] 加载已注册模块密钥", "module_id", moduleID)
		_ = key // 密钥已加载，等待模块重新注册
	}
	// 设置回调：扩展模块发送消息（解析会话 → SendService 真实发送并记录聊天历史）
	extMgr.SetSendMessageHandler(func(sessionID, groupID, msgType, content, filePath string) error {
		session, ok := chat.DefaultChatManager.GetSession(sessionID)
		if !ok {
			return fmt.Errorf("会话不存在，无法发送（session=%s）", sessionID)
		}
		svc := session.SendService(server)
		switch msgType {
		case "text":
			return svc.SendText(content, groupID)
		case "file":
			return svc.SendFile(filePath, filepath.Base(filePath), groupID)
		case "image":
			data, err := os.ReadFile(filePath)
			if err != nil {
				return fmt.Errorf("读取图片文件失败: %w", err)
			}
			return svc.SendImage("", []string{base64.StdEncoding.EncodeToString(data)}, groupID)
		default:
			return fmt.Errorf("不支持的消息类型: %s", msgType)
		}
	})
	// 设置回调：Planner 上下文通知（纯内存）
	extMgr.SetPlannerNotifyHandler(func(sessionID, content string) {
		if chatBot != nil {
			chatBot.InjectPlannerContext(sessionID, content)
		}
	})
	// 设置回调：Token 消耗上报
	extMgr.SetTokenReportHandler(func(moduleID, modelName string, promptTokens, completionTokens int) {
		logger.Sugar.Infow("[Extension] Token 消耗",
			"module_id", moduleID, "model", modelName,
			"prompt", promptTokens, "completion", completionTokens)
	})
	// 注入扩展模块管理器：工具注入决策链 + 命令动态注册（扩展命令由扩展声明，主程序不写死）
	chatBot.SetExtensionManager(extMgr)
	extMgr.SetCommandSyncHandler(func(moduleID string, online bool, commands []extension.CommandDef) {
		if chatBot != nil {
			chatBot.SyncExtensionCommands(moduleID, online, commands)
		}
	})
	webuiServer.SetExtensionManager(extMgr)

	// 确保扩展模块目录存在（首次启动时创建）
	os.MkdirAll(paths.Join("extensions"), 0755)

	// 初始化扩展模块进程管理器（扫描 extensions/ 目录，启动子进程，守护重启）
	extProcessMgr := extension.NewProcessManager(
		paths.Join("extensions"),                      // 扩展模块目录
		fmt.Sprintf("http://127.0.0.1:%d", webuiPort), // 主程序地址
		9800, // 起始端口号
	)
	extMgr.SetProcessManager(extProcessMgr)
	if os.Getenv("YARAFLOW_LOCAL_ONLY") == "1" {
		logger.Sugar.Infow("[Extension] 本地测试模式，跳过扩展子进程")
	} else if err := extProcessMgr.LoadAll(); err != nil {
		logger.Sugar.Warnw("[Extension] 装载失败", "error", err)
	} else {
		procList := extProcessMgr.ListProcesses()
		logger.Sugar.Infow("[Extension] 装载完成", "count", len(procList))
	}

	// 设置 Web 仪表盘访问令牌
	authToken := config.AppConfig.WebUI.AuthToken
	autoGenerated := false
	if authToken == "" {
		// 先尝试加载持久化的令牌（重启后复用）
		authToken = webui.LoadPersistedToken()
	}
	if authToken == "" {
		// 首次启动或无持久化令牌，生成新的并持久化
		autoGenerated = true
		authToken = webui.GenerateToken()
		webui.PersistToken(authToken)
		// 仅输出到控制台，不写入日志文件（避免通过日志流泄露令牌）
		fmt.Printf("  %s│%s  %s🔑 WebUI 访问令牌: %s%s\n", cDim, cReset, cCyan, authToken, cReset)
	} else {
		// 如果是从持久化文件加载的且不是手动配置的，也视为自动生成
		if config.AppConfig.WebUI.AuthToken == "" {
			autoGenerated = true
		}
		logger.Info("[WebUI] 使用已有访问令牌")
	}
	webui.SetAuthToken(authToken)
	webui.StartTokenRotation(autoGenerated)

	if err := webuiServer.Start(); err != nil {
		printFail()
		fmt.Printf("  %s│%s  %s✗ WebUI 启动失败: %v%s\n", cDim, cReset, cRed, err, cReset)
		os.Exit(1)
	}

	go func() {
		ticker := time.NewTicker(15 * time.Second)
		defer ticker.Stop()
		for range ticker.C {
			metrics.UpdateGoroutineCount()
			metrics.UpdatePipelinePercentiles()
			metrics.UpdateLLMLatencyPercentiles()
			if groupProcessor != nil {
				metrics.SetQueueDepth(int64(groupProcessor.QueueDepth()))
			}
			pool.UpdateExpvar()
		}
	}()
	printOK()

	loadedCount := pluginManager.LoadedCount()
	totalCount := pluginManager.PluginCount()
	extCount := len(extProcessMgr.ListProcesses())
	memStatus := "未启用"
	if memoryModule != nil {
		memStatus = fmt.Sprintf("dim=%d", config.AppConfig.Memory.EmbeddingDim)
	}
	emojiCount := 0
	if emoji.DefaultEmojiManager != nil {
		emojiCount = emoji.DefaultEmojiManager.GetEmojiCount()
	}

	fmt.Println("")
	fmt.Printf("  %s┌─────────────────────────────────────────────┐%s\n", cCyan, cReset)
	fmt.Printf("  %s│%s  %s%s YaraFlow 启动完成%s                       %s│%s\n", cCyan, cReset, cBold, c256Lime, cReset, cCyan, cReset)
	fmt.Printf("  %s├─────────────────────────────────────────────┤%s\n", cCyan, cReset)
	printKV("Lunar", fmt.Sprintf("http://127.0.0.1:%d", lunarPort), c256Sky)
	printKV("WebUI", fmt.Sprintf("http://localhost:%d", webuiPort), c256Sky)
	printKV("插件", fmt.Sprintf("%d / %d 已加载", loadedCount, totalCount), c256Gold)
	printKV("扩展模块", fmt.Sprintf("%d 个已装载", extCount), c256Orange)
	printKV("表情", fmt.Sprintf("%d 个", emojiCount), c256Orange)
	printKV("记忆", memStatus, c256Teal)
	fmt.Printf("  %s└─────────────────────────────────────────────┘%s\n", cCyan, cReset)
	fmt.Println("")

	sigChan := make(chan os.Signal, 1)
	// syscall.SIGINT 在 Windows 上对应 os.Interrupt，会捕获：
	//   Ctrl+C、Ctrl+Break、以及终端点叉关闭（CTRL_CLOSE_EVENT）
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)

	sig := <-sigChan
	_ = sig
	fmt.Printf("\n  %s⏳ 正在关闭所有服务...%s\n", cYellow, cReset)

	shutdownTimeout := 30 * time.Second
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer shutdownCancel()

	done := make(chan struct{})
	go func() {
		defer close(done)
		// 先停统一时钟：它只做对照，不应该拖慢关闭。
		if clockCancel != nil {
			clockCancel()
		}
		// 先停止扩展模块子进程（确保优雅关闭）
		if extProcessMgr != nil {
			logger.Sugar.Info("[Extension] 正在停止所有扩展模块...")
			extProcessMgr.StopAll()
		}
		// 停止 WebUI
		if webuiServer != nil {
			webuiServer.Stop()
		}
		// 停止 Lunar 服务
		if err := server.Stop(); err != nil {
			logger.Sugar.Errorw("Failed to stop server", "error", err)
		}
		// 停止事件总线
		bus.DefaultBus.Close()
		// 停止插件
		if pluginManager != nil {
			logger.Sugar.Info("[Plugin] 正在停止所有插件...")
			pluginManager.Shutdown()
		}
		// 停止本地推理服务（避免 llama-server 残留占用显存）
		llm.StopLocalServer()
		// 保存会话
		chat.DefaultChatManager.StopAutoSave()
		chat.DefaultChatManager.StopCleanupTask()
		if err := chat.DefaultChatManager.SaveSessions(); err != nil {
			logger.Sugar.Warnw("Failed to save sessions", "error", err)
		}
		// 关闭表情包管理器
		if emoji.DefaultEmojiManager != nil {
			if err := emoji.DefaultEmojiManager.Close(); err != nil {
				logger.Sugar.Warnw("Failed to close emoji manager", "error", err)
			}
		}
		// 关闭新记忆模块（停止后台向量化队列）
		if memoryModule != nil {
			if err := memoryModule.Close(); err != nil {
				logger.Sugar.Warnw("[记忆] 模块关闭失败", "error", err)
			}
		}
		// 关闭存储
		storage.Close()
		// 优雅关闭联网搜索常驻无头浏览器（杀进程树 + 删临时目录）
		if chatBot != nil {
			chatBot.CloseTools()
		}
		// 关闭插件卡片渲染用的常驻无头浏览器
		plugin.CloseHTMLRenderer()
		// 兜底清理残留的孤儿浏览器进程和临时数据（崩溃/强杀残留）
		websearch.CleanupOrphanBrowsers()
		// 保存 LLM 统计
		llm.GlobalStats.Save()
		logger.Sugar.Info("[Shutdown] 所有服务已停止，无残留进程")
	}()

	select {
	case <-done:
		fmt.Printf("  %s✓ 再见～%s\n\n", cGreen, cReset)
	case <-shutdownCtx.Done():
		fmt.Printf("  %s⚠ 清理超时，强制退出%s\n\n", cYellow, cReset)
	}

	logger.Close()
}

func initProviders() {
	llmProvider = llm.NewRandomModelProvider("replyer")
	// 检查是否配置了 VLM 模型，未配置则不创建 visionProvider
	// 避免下游（瞳影、表情包）因 visionProvider 非 nil 但无可用模型而静默失败
	if _, _, err := llm.GetModelConfig("vlm"); err != nil {
		logger.Sugar.Warn("[Provider] 未配置 VLM 视觉模型，瞳影/表情包功能将不可用")
		visionProvider = nil
	} else {
		visionProvider = llm.NewRandomVisionProvider("vlm")
	}
}

// initEmbedder 初始化公共嵌入器，供记忆模块与工具语义检索共用。
// 未配置向量模型时直接返回，记忆模块自动降级到 FTS。
func initEmbedder() {
	if !config.AppConfig.Memory.Enabled {
		return
	}

	modelCfg, provider, err := llm.GetModelConfig("embedding")
	if err != nil || modelCfg == nil || provider == nil {
		return
	}

	dim := config.AppConfig.Memory.EmbeddingDim
	if dim <= 0 {
		dim = 1024
	}

	e, err := embedding.NewEmbedder(embedding.Config{
		Primary: embedding.ProviderConfig{
			Type:         "openai",
			BaseURL:      provider.BaseURL,
			Model:        modelCfg.ModelIdentifier,
			APIKey:       provider.APIKey,
			Dim:          dim,
			ProviderName: provider.Name,
			StatsModel:   modelCfg.Name,
		},
	})
	if err != nil {
		printWarn()
		fmt.Printf("  %s│%s  %s⚠ 向量模型连接失败: %v%s\n", cDim, cReset, cYellow, err, cReset)
		return
	}
	embedder = e
}

// initMemoryModule 装配新记忆模块。
// 嵌入不可用时模块照常工作，召回自动降级到 FTS。
func initMemoryModule() {
	if !config.AppConfig.Memory.Enabled {
		return
	}
	db := storage.GetDB()
	if db == nil {
		return
	}

	cfg := memory.DefaultConfig()
	if dim := config.AppConfig.Memory.EmbeddingDim; dim > 0 {
		cfg.Embedding.Dim = dim
	}
	if embedder != nil {
		if d := embedder.Dim(); d > 0 {
			cfg.Embedding.Dim = d
		}
	}
	if modelCfg, _, err := llm.GetModelConfig("embedding"); err == nil && modelCfg != nil {
		cfg.Embedding.Model = modelCfg.ModelIdentifier
	}
	if tk := config.AppConfig.Memory.TopK; tk > 0 {
		cfg.Recall.TopK = tk
	}
	if v := config.AppConfig.Memory.EpisodeDecayDays; v > 0 {
		cfg.Recall.EpisodeDecayDays = v
	}
	applyMemoryInjectConfig(&cfg)

	var emb memory.Embedder
	if embedder != nil {
		emb = embedder
	}
	m, err := memory.Open(context.Background(), cfg, db, emb)
	if err != nil {
		logger.Sugar.Warnw("[记忆] 模块装配失败，读路径不注入", "error", err)
		return
	}
	if err := m.Start(context.Background()); err != nil {
		logger.Sugar.Warnw("[记忆] 模块启动失败", "error", err)
		_ = m.Close()
		return
	}
	// 写入流水线的抽取模型：与工具调用共用同一个模型池，只有配置了模型才启用。
	// 未配置时消息保留在 mem_ingest_pending，不会因为抽取失败被丢掉。
	const extractTask = "tool_use"
	if modelCfg, _, err := llm.GetModelConfig(extractTask); err == nil && modelCfg != nil {
		m.SetChatModel(llm.NewRandomModelProvider(extractTask))
	}
	if qq := strings.TrimSpace(config.AppConfig.Bot.QQ); qq != "" {
		m.SetBotIdentity(qq)
	}
	// 启动后后台补一次缺失的向量；已补过的行由 WHERE embedding IS NULL 跳过。
	if embedder != nil {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
			defer cancel()
			logger.Sugar.Infow("[记忆] 开始回填存量向量")
			res, err := m.BackfillEmbeddings(ctx, 32)
			if err != nil {
				logger.Sugar.Warnw("[记忆] 存量向量回填失败", "error", err)
				return
			}
			logger.Sugar.Infow("[记忆] 存量向量回填完成",
				"facts", res.Facts, "episodes", res.Episodes)
		}()
	}
	memoryModule = m
}

var errAnotherInstance = errors.New("another instance is running")

// resolveStartupPorts 读取 WebUI / Lunar 端口；Lunar 端口支持环境变量与配置覆盖。
func resolveStartupPorts() (int, int) {
	webuiPort := 8088
	if raw := strings.TrimSpace(os.Getenv("YARAFLOW_WEBUI_PORT")); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
			webuiPort = parsed
		}
	}
	lunarPort := config.AppConfig.WebUI.LunarPort
	if lunarPort <= 0 {
		lunarPort = 36789
	}
	if raw := strings.TrimSpace(os.Getenv("YARAFLOW_LUNAR_PORT")); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
			lunarPort = parsed
		}
	}
	return webuiPort, lunarPort
}

func takeoverRequested() bool {
	if os.Getenv("YARAFLOW_ALLOW_TAKEOVER") == "1" {
		return true
	}
	for _, arg := range os.Args[1:] {
		if arg == "--takeover" {
			return true
		}
	}
	return false
}

// ensureSingleInstance 先抢占命名互斥（全程持有），再保留端口探测用于提示/接管旧实例。
// 默认只检测并退出；只有 allow_takeover/--takeover 才终止旧实例。
func ensureSingleInstance(webuiPort, lunarPort int) error {
	allow := config.AppConfig.WebUI.AllowTakeover || takeoverRequested()

	acquired, err := instanceguard.Acquire(instanceguard.DefaultLockName)
	if err != nil {
		return fmt.Errorf("获取单实例锁失败: %w", err)
	}
	if !acquired {
		if !allow {
			// 端口探测只用于拿到占用者 PID/路径做提示，锁才是判定依据。
			result, checkErr := instanceguard.Check([]int{webuiPort, lunarPort}, false, instanceDeps())
			if checkErr != nil {
				return checkErr
			}
			if result.Blocked {
				reportPortOccupied(result.Occupants[0], webuiPort)
			} else {
				// 互斥被占用但默认端口没被占：旧实例可能用了别的端口。
				fmt.Printf("\n  YaraFlow 已在运行（未检测到 %d 端口占用，可能改过端口）。\n  如需替换旧实例，请使用 --takeover 启动。\n\n", webuiPort)
			}
			return errAnotherInstance
		}

		// 允许接管：先终止旧实例，再重试抢锁。
		result, checkErr := instanceguard.Check([]int{webuiPort, lunarPort}, true, instanceDeps())
		if checkErr != nil {
			return checkErr
		}
		for _, occupant := range result.Occupants {
			logger.Sugar.Infow("[启动] 已接管旧实例",
				"port", occupant.Port, "pid", occupant.PID, "path", occupant.Path)
		}
		for i := 0; i < 5 && !acquired; i++ {
			acquired, err = instanceguard.Acquire(instanceguard.DefaultLockName)
			if err != nil {
				return fmt.Errorf("获取单实例锁失败: %w", err)
			}
			if !acquired {
				time.Sleep(200 * time.Millisecond)
			}
		}
		if !acquired {
			return fmt.Errorf("旧实例已终止，但单实例锁仍被占用")
		}
	}

	result, err := instanceguard.Check([]int{webuiPort, lunarPort}, allow, instanceDeps())
	if err != nil {
		return err
	}
	if result.Blocked {
		reportPortOccupied(result.Occupants[0], webuiPort)
		return errAnotherInstance
	}
	for _, occupant := range result.Occupants {
		logger.Sugar.Infow("[启动] 已接管旧实例",
			"port", occupant.Port, "pid", occupant.PID, "path", occupant.Path)
	}
	return nil
}

// reportPortOccupied 用中文说明占用情况，并弹系统消息框，避免双击启动时静默退出。
func reportPortOccupied(occupant instanceguard.Occupant, webuiPort int) {
	url := fmt.Sprintf("http://127.0.0.1:%d", webuiPort)
	yaraRunning := isYaraFlowProcess(occupant.Path)
	pidText := "PID 未知"
	if occupant.PID > 0 {
		pidText = fmt.Sprintf("PID %d", occupant.PID)
	}
	pathText := occupant.Path
	if pathText == "" {
		pathText = "路径未知"
	}

	title := "YaraFlow 启动提示"
	var lines []string
	if yaraRunning {
		title = "YaraFlow 已在运行"
		lines = []string{
			fmt.Sprintf("检测到 YaraFlow 已在运行（%s）。", pidText),
			fmt.Sprintf("地址：%s", url),
			"如需替换旧实例，请使用 --takeover 启动。",
			"点击“是”打开管理页面，点击“否”退出。",
		}
	} else {
		lines = []string{
			fmt.Sprintf("端口 %d 被其他程序占用（%s）。", occupant.Port, pidText),
			fmt.Sprintf("占用程序：%s", pathText),
			"请关闭该程序后重试；确认可关闭后也可使用 --takeover 强制接管。",
			"点击“是”打开 YaraFlow 管理页面，点击“否”退出。",
		}
	}

	fmt.Println()
	for _, line := range lines {
		fmt.Printf("  %s\n", line)
	}
	fmt.Println()
	logger.Sugar.Warnw("[启动] 端口被占用",
		"port", occupant.Port, "pid", occupant.PID, "path", occupant.Path, "is_yaraflow", yaraRunning)

	notice := notifyPortOccupied(title, strings.Join(lines, "\n"))
	if notice.openBrowser {
		openInSystemBrowser(url)
	}
	if !notice.shown {
		// 消息框弹不出来时至少让终端停留 3 秒，避免双击启动只闪一下。
		logger.Sugar.Warnw("[启动] 系统消息框不可用，终端停留 3 秒")
		time.Sleep(3 * time.Second)
	}
}

// isYaraFlowProcess 判断占用者是不是同款程序（允许 YaraFlow.localchat / YaraFlow.guardfix 等变体名）。
func isYaraFlowProcess(path string) bool {
	base := strings.ToLower(filepath.Base(strings.TrimSpace(path)))
	if base == "" || base == "." {
		return false
	}
	if strings.HasPrefix(base, "yaraflow") && strings.HasSuffix(base, ".exe") {
		return true
	}
	self, err := os.Executable()
	if err != nil {
		return false
	}
	return strings.EqualFold(base, strings.ToLower(filepath.Base(self)))
}

func instanceDeps() instanceguard.Deps {
	return instanceguard.Deps{
		Listening:   portListening,
		OwnerPID:    portOwnerPID,
		ProcessPath: processPathByPID,
		Kill:        terminatePID,
		BeforeKill: func(occupant instanceguard.Occupant) {
			logger.Sugar.Warnw("[启动] 准备接管旧实例",
				"port", occupant.Port, "pid", occupant.PID, "path", occupant.Path)
			fmt.Printf("  [接管] 终止旧实例 PID=%d，路径=%s\n", occupant.PID, occupant.Path)
		},
	}
}

func portListening(port int) bool {
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 300*time.Millisecond)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func portOwnerPID(port int) (int, bool) {
	if runtime.GOOS != "windows" {
		return 0, false
	}
	out, err := exec.Command("netstat", "-ano").Output()
	if err != nil {
		return 0, false
	}
	suffix := fmt.Sprintf(":%d", port)
	for _, line := range strings.Split(string(out), "\n") {
		if !strings.Contains(line, "LISTENING") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 5 || !strings.HasSuffix(fields[1], suffix) {
			continue
		}
		pid, err := strconv.Atoi(fields[len(fields)-1])
		if err == nil && pid > 0 {
			return pid, true
		}
	}
	return 0, false
}

func processPathByPID(pid int) string {
	if pid <= 0 {
		return ""
	}
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.Command("powershell.exe", "-NoProfile", "-Command",
			fmt.Sprintf("(Get-Process -Id %d -ErrorAction SilentlyContinue).Path", pid))
	} else {
		cmd = exec.Command("ps", "-p", strconv.Itoa(pid), "-o", "comm=")
	}
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func terminatePID(pid int) error {
	if pid <= 0 || pid == os.Getpid() {
		return nil
	}
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.Command("taskkill", "/PID", strconv.Itoa(pid), "/T", "/F")
	} else {
		cmd = exec.Command("kill", "-TERM", strconv.Itoa(pid))
	}
	return cmd.Run()
}

func handlePlatformEvents(driver platform.PlatformDriver) {
	// 使用群级消息处理控制器：
	// 每个群独立串行处理，不同群完全并行
	// 同一群内一次只处理一个回复流程，消息截止到触发那一刻
	groupProcessor = processor.NewGroupProcessor(chatBot, driver)
	if clockHub != nil && clockDispatcher != nil {
		groupProcessor.SetClock(clockHub, clockDispatcher)
	}
	groupProcessor.StartCleanup()
	if psycheWatcher != nil {
		// 群聊里出现 B 站链接时只入待看队列，不自动观看、不说话。
		groupProcessor.SetMessageObserver(psycheWatcher.ObserveGroupMessage)
		// 群里说"继续"时，把本群最近没做完的办公任务接着做。
		groupProcessor.SetTaskResumer(psycheWatcher.ResumeWorkTask)
		// 群文件新鲜直链：走适配器 → NapCat get_group_file_url。
		if resolver, ok := driver.(interface {
			GetGroupFileURL(groupID, fileID, fileName string) (string, error)
		}); ok {
			psycheWatcher.SetFileURLResolver(resolver.GetGroupFileURL)
		}
		// 主动说话复用 GroupProcessor 的发送路径（Hook / 过滤 / 分句都生效）。
		psycheWatcher.SetSpeaker(groupProcessor.AutonomousSpeak)
		// 主动发言成功后也参与心情判断（不算对方说的话，只看她自己的语气）。
		psycheWatcher.SetSelfSpeakObserver(chatBot.ObserveSelfSpeak)
		psycheWatcher.SetFileSender(groupProcessor.AutonomousSendFile)
		// 办公任务完成：跳过 planner，直接让回复器用她的口吻把结果说出来（省一轮决策）。
		psycheWatcher.SetTaskNotifier(func(groupID, text string) {
			groupProcessor.InjectDirectReply(groupID, text)
		})
		// 本地私聊任务完成：结果直接回到本地会话，不走群投递。
		psycheWatcher.SetLocalTaskNotifier(chatBot.InjectLocalSystemEvent)
		// 发送通道、通知通道都接好之后再启动任务 worker，启动时会自动恢复上次没跑完的任务。
		psycheWatcher.StartTaskWorker()
	}
	// 注册插件异步结果通报接收：插件后台任务（如生图）完成后经 engine.signal 上报，
	// 成功只记知悉通知、失败主动唤醒一轮规划（与异步下载回调同一分层）
	if pluginManager != nil {
		pluginManager.SetPluginNotificationHandler(groupProcessor.HandlePluginNotification)
	}
	// 注册跨群带话回调：relay_task 工具调用时把任务注入目标群规划器
	if te := chatBot.GetToolExecutor(); te != nil {
		if bt := te.GetBuiltinTools(); bt != nil {
			bt.SetCrossGroupRelayFunc(groupProcessor.RelayToGroup)
			// 直发消息：relay_task 带 message 参数时逐字发到目标群，不触发目标群的规划器与回复器
			bt.SetDirectSendFunc(func(targetGroupID, text string) error {
				return outbound.New(driver).Send(platform.Message{
					ID:        fmt.Sprintf("direct_%d", time.Now().UnixNano()),
					Platform:  "qq",
					GroupID:   targetGroupID,
					Content:   text,
					Timestamp: time.Now().UnixMilli(),
				})
			})
		}
	}
	// 注册发图统一识图闸口：所有发出的图片先统一识图再发出
	chatBot.RegisterOutgoingImageGate(driver)

	for event := range driver.Events() {
		switch event.Type {
		case "message.received":
			// 过滤自己发送的消息，避免重复处理
			if config.AppConfig.Bot.QQ != "" && event.Message.SenderID == config.AppConfig.Bot.QQ {
				continue
			}

			// 电脑操作中断前置拦截：该群有活跃电脑任务 + 消息命中停止关键词 + 发送者在白名单内
			// → 不进入群串行队列（否则会被 pending 缓存、等任务自己结束才被看到），直接中断 + 回复
			if aborted := tryAbortComputerUse(&event.Message, driver); aborted {
				continue
			}

			groupProcessor.Submit(event.Message)
		}
	}
}

// startClock 启动统一时钟。
//
// 统一时钟是唯一的时间来源：所有业务调度都注册到这里，
// 旧 ticker 兜底和兼容开关已经删除，不再提供第二条时间路径。
func startClock() {
	clockHub = clock.NewHub()
	// 不逐 tick 打应用日志：business tick 已经落 agent_events，日志里再刷一遍
	// 只会把真正的错误淹掉。需要看最近触发时用 clock.Recent() / 事件表。
	// 影子写入：business tick 落到 agent_events 再转发给 Hub。
	// 现在只写不读，排障时可以回答"当时时钟到底发过哪几条"。
	evLog := eventlog.NewSQLStore(storage.GetDB())
	eventlog.SetDefault(evLog)
	eventSink := &clockEventSink{
		hub: clockHub,
		log: evLog,
	}
	clockDispatcher = clock.New(
		clock.WithSink(eventSink),
		clock.WithStore(clock.NewFileStore(paths.Join("data", "clock_schedules.json"))),
		clock.WithOnError(func(err error) {
			logger.Sugar.Warnw("[Clock] 持久化失败", "error", err)
		}),
	)
	if err := clockDispatcher.Restore(); err != nil {
		logger.Sugar.Warnw("[Clock] 恢复调度失败，从默认计划开始", "error", err)
	}
	// 清理历史影子调度：它们已经迁成真实调度或不复存在。
	// 持久化文件只增不删，不显式清掉会一直跟着跑。
	for _, legacy := range []string{
		"shadow.psyche.heartbeat",
		"shadow.psyche.intent",
		"shadow.chat.emotion_decay",
		"shadow.group.gc",
		"shadow.plugin.reconcile",
	} {
		_ = clockDispatcher.Unregister(legacy)
	}

	schedules := clock.MaintenanceSchedules()
	if err := clockDispatcher.Register(schedules...); err != nil {
		logger.Sugar.Warnw("[Clock] 注册调度失败，统一时钟不启动", "error", err)
		clockHub = nil
		clockDispatcher = nil
		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	clockCancel = cancel
	go func() {
		if err := clockDispatcher.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
			logger.Sugar.Warnw("[Clock] 退出", "error", err)
		}
	}()
	logger.Sugar.Infow("[Clock] 统一时钟已启动",
		"schedules", len(schedules),
		"note", "唯一时间来源；business tick 影子写入 agent_events")
}

// clockEventSink 先落事件日志，再转发给 Hub。
//
// 落盘失败只告警，不阻断派发：事件日志是观测，不是业务前置条件。
type clockEventSink struct {
	hub clock.Sink
	log eventlog.Log
}

func (s *clockEventSink) Emit(ctx context.Context, t clock.Tick) error {
	if s.log != nil && t.Class == clock.Business {
		payload, err := json.Marshal(map[string]any{
			"id":       t.ID,
			"scope":    t.Scope,
			"class":    t.Class.String(),
			"reason":   t.Reason,
			"due_at":   t.DueAt.UnixMilli(),
			"fired_at": t.FiredAt.UnixMilli(),
		})
		if err == nil {
			if _, err := s.log.Append(ctx, eventlog.Event{
				SessionID: t.Scope,
				Type:      "tick",
				Payload:   payload,
				CreatedAt: t.FiredAt,
			}); err != nil {
				logger.Sugar.Warnw("[EventLog] tick 落盘失败", "id", t.ID, "error", err)
			}
		}
	}
	if s.hub == nil {
		return nil
	}
	return s.hub.Emit(ctx, t)
}

// tryAbortComputerUse 检查并中断活跃的电脑操作任务。
// 命中条件：该群有活跃任务 + 消息匹配扩展注册的停止词 + 发送者是授权用户。
// 返回 true 表示已中断并发送"已停止"提示，本消息不再进入正常处理链。
func tryAbortComputerUse(msg *platform.Message, driver platform.PlatformDriver) bool {
	active := computeruse.Get()
	if active == nil || active.GroupID != msg.GroupID {
		return false
	}

	// 匹配停止关键词（扩展注册时上报）
	stopWords := []string{"停止", "停下", "stop"}
	if mod, err := extMgr.GetModule(active.ModuleID); err == nil && len(mod.StopKeywords) > 0 {
		stopWords = mod.StopKeywords
	}
	matched := false
	lower := strings.ToLower(strings.TrimSpace(msg.Content))
	for _, kw := range stopWords {
		if strings.ToLower(strings.TrimSpace(kw)) != "" && strings.Contains(lower, strings.ToLower(strings.TrimSpace(kw))) {
			matched = true
			break
		}
	}
	if !matched {
		return false
	}

	// 发送者资格校验：群聊必须在白名单内（只有授权用户能喊停）
	allowed := false
	if mod, err := extMgr.GetModule(active.ModuleID); err == nil {
		for _, g := range mod.AllowedGroups {
			if strings.TrimSpace(g) == strings.TrimSpace(msg.Platform+":"+msg.GroupID) || strings.TrimSpace(g) == strings.TrimSpace(msg.GroupID) {
				allowed = true
				break
			}
		}
	}
	if !allowed {
		logger.Sugar.Warnw("[电脑操作] 非授权用户尝试中断，忽略", "group", msg.GroupID, "sender", msg.SenderID)
		return false
	}

	// 调扩展 abort 端点
	if err := abortComputerUse(active); err != nil {
		logger.Sugar.Warnw("[电脑操作] 中断请求失败", "error", err)
		// 失败也直接回复，避免用户以为生效
	}
	// 直接回复（不占用 Planner/回复器）
	if driver != nil {
		reply := platform.Message{
			ID:        platform.GenerateMessageID(),
			Platform:  driver.Name(),
			SenderID:  "lunar",
			GroupID:   msg.GroupID,
			Content:   "已停止电脑操作任务",
			Timestamp: platform.NowMilliseconds(),
		}
		_ = outbound.New(driver).Send(reply)
	}
	logger.Sugar.Infow("[电脑操作] 群消息中断", "group", msg.GroupID, "sender", msg.SenderID)
	return true
}

// abortComputerUse 调用扩展 abort 端点
func abortComputerUse(active *computeruse.ActiveTask) error {
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Post(
		fmt.Sprintf("http://127.0.0.1:%d/api/abort", active.Port),
		"application/json", nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return nil
}

// toolOwnershipAdapter 把工具归属视图接到 WebUI 工具目录页。
// webui 不能反向依赖工具执行链（tool 包会导入 webui），因此在主程序里做这层适配。
type toolOwnershipAdapter struct{}

func (toolOwnershipAdapter) DescribeOwnership(def config.ToolDefData) string {
	return tool.DescribeOwnership(def)
}

// applyMemoryInjectConfig 把 config.yaml 的 memory.inject 覆盖到记忆模块配置。
// 零值沿用 internal/memory 的默认值；启发式印象召回需显式 enabled: true。
func applyMemoryInjectConfig(cfg *memory.Config) {
	in := config.AppConfig.Memory.Inject
	if in.MaxChars > 0 {
		cfg.Inject.MaxChars = in.MaxChars
	}
	if in.MaxFacts > 0 {
		cfg.Inject.MaxFacts = in.MaxFacts
	}
	if in.MaxEpisodes > 0 {
		cfg.Inject.MaxEpisodes = in.MaxEpisodes
	}
	if in.DedupeTurns > 0 {
		cfg.Inject.DedupeTurns = in.DedupeTurns
	}
	h := in.Heuristic
	cfg.Inject.Heuristic.Enabled = h.Enabled
	if h.WindowSize > 0 {
		cfg.Inject.Heuristic.WindowSize = h.WindowSize
	}
	if h.Limit > 0 {
		cfg.Inject.Heuristic.Limit = h.Limit
	}
	if h.MaxChars > 0 {
		cfg.Inject.Heuristic.MaxChars = h.MaxChars
	}
	if h.MinIntervalSeconds > 0 {
		cfg.Inject.Heuristic.MinIntervalSeconds = h.MinIntervalSeconds
	}
	if h.MinNewMessages > 0 {
		cfg.Inject.Heuristic.MinNewMessages = h.MinNewMessages
	}
	if h.CacheTTLSeconds > 0 {
		cfg.Inject.Heuristic.CacheTTLSeconds = h.CacheTTLSeconds
	}
}
