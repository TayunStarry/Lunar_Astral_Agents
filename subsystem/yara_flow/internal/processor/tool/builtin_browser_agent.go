package tool

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	_ "image/png" // 注册 PNG 解码器（截图是 PNG 格式）
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"YaraFlow/internal/browser"
	"YaraFlow/internal/config"
	"YaraFlow/internal/llm"
	websearch "YaraFlow/internal/search"

	"golang.org/x/image/draw"
)

// maxScreenshotPerTask 单个任务允许的识图类操作次数上限（screenshot 截图 + locate_click 视觉定位）。
// 两者都要调用识图模型，单次约 20~30 秒，模型容易反复截图空转，必须设硬上限逼它改用元素操作。
const maxScreenshotPerTask = 2

// registerBrowserOperate 注册 browser_operate 工具（浏览器 Agent 代理）
// 仅在 config.browser_agent.enabled=true 时由 builtin.go 调用注册，关闭则不注册
func (r *BuiltinToolRegistry) registerBrowserOperate() {
	r.addTool("browser_operate", builtinToolEntry{
		Def: config.ToolDefData{
			Name: "browser_operate",
			Description: "像人一样操作真实浏览器完成复杂任务：打开网页、点击按钮、填写输入框、下拉选择、按键、滚动、翻页、截图、提取内容。" +
				"适用于需要登录、点击、填表、翻页、多步骤交互才能拿到的信息（例如查订单、查账户、填表单、走完一个网页流程）。" +
				"任务会一步步执行，完成后返回最终结果。",
			Parameters: []config.ToolParamData{
				{Name: "task", Type: "string", Description: "要完成的任务描述，描述得越具体越好，例如「打开百度，搜索'天气预报 北京'，返回第一条结果标题和链接」", Required: true},
				{Name: "url", Type: "string", Description: "起始网址（可选）。不给则从空白页开始，由你决定先打开哪个网站", Required: false},
				{Name: "max_steps", Type: "integer", Description: "最多执行多少步操作（可选，默认15，防止无限循环）", Required: false},
			},
			// 近 1KB schema、单次调用几十秒：绝不能每轮常驻，按需发现即可。
			Visibility: "deferred",
			ToolType:   "core",
		},
		Handler: r.handleBrowserOperate,
	})
}

// browserActionTools 动作工具集：模型每一步只能选一个动作
func browserActionTools() []llm.ToolDefinition {
	return []llm.ToolDefinition{
		{
			Type: "function",
			Function: llm.ToolFunctionSchema{
				Name:        "navigate",
				Description: "导航到指定网址。相当于在地址栏输入网址并回车。任务刚开始或需要跳转新页面时用。",
				Parameters: llm.ToolParameters{
					Type: "object",
					Properties: map[string]llm.ToolParamProp{
						"url": {Type: "string", Description: "完整网址，如 https://www.example.com"},
					},
					Required: []string{"url"},
				},
			},
		},
		{
			Type: "function",
			Function: llm.ToolFunctionSchema{
				Name:        "click",
				Description: "点击页面里的某个可交互元素（按序号）。技巧：输入框/下拉框等控件，先 click 聚焦到它，下一步再 type 输入文本或 select 选择。",
				Parameters: llm.ToolParameters{
					Type: "object",
					Properties: map[string]llm.ToolParamProp{
						"ref": {Type: "integer", Description: "可交互元素清单里的序号（从0开始）"},
					},
					Required: []string{"ref"},
				},
			},
		},
		{
			Type: "function",
			Function: llm.ToolFunctionSchema{
				Name:        "locate_click",
				Description: "视觉定位点击。当你要点的目标在元素清单里没有、且光靠猜坐标点不准时（canvas 绘图、图片按钮、验证码、地图、按视觉布局点击），调用这个，我会截图让识图模型精确找出目标中心坐标并直接点击。只有一个参数：描述你要点的东西。",
				Parameters: llm.ToolParameters{
					Type: "object",
					Properties: map[string]llm.ToolParamProp{
						"what": {Type: "string", Description: "在屏幕上要点什么，描述清楚，如「左上角登录按钮」「弹窗里的确定按钮」「图片中间的播放键」"},
					},
					Required: []string{"what"},
				},
			},
		},
		{
			Type: "function",
			Function: llm.ToolFunctionSchema{
				Name:        "type",
				Description: "在输入框里输入文本。注意：通常需要先用 click 聚焦到目标输入框，下一步再 type 输入。",
				Parameters: llm.ToolParameters{
					Type: "object",
					Properties: map[string]llm.ToolParamProp{
						"ref":  {Type: "integer", Description: "输入框在可交互元素清单里的序号"},
						"text": {Type: "string", Description: "要输入的文本内容"},
					},
					Required: []string{"ref", "text"},
				},
			},
		},
		{
			Type: "function",
			Function: llm.ToolFunctionSchema{
				Name:        "press_key",
				Description: "按键盘按键（单键或组合键）。单键可选值：enter、esc、tab、pagedown、pageup、down、up、left、right、home、end、backspace、delete、space。组合键用 + 连接修饰键与主键，如 ctrl+a（全选）、ctrl+c、alt+enter（提交）、shift+tab。点击/点击不到目标时，用键盘导航兜底：tab 移焦点、down/space 展开选中、enter 确认。",
				Parameters: llm.ToolParameters{
					Type: "object",
					Properties: map[string]llm.ToolParamProp{
						"key": {Type: "string", Description: "按键名。单键如 enter / esc / tab / pagedown；组合键如 ctrl+a / alt+enter / shift+tab"},
					},
					Required: []string{"key"},
				},
			},
		},
		{
			Type: "function",
			Function: llm.ToolFunctionSchema{
				Name:        "select",
				Description: "在下拉框（select）里选择一项。value 填下拉项的显示文字或选项值。",
				Parameters: llm.ToolParameters{
					Type: "object",
					Properties: map[string]llm.ToolParamProp{
						"ref":   {Type: "integer", Description: "下拉框在可交互元素清单里的序号"},
						"value": {Type: "string", Description: "要选择的选项值或显示文字"},
					},
					Required: []string{"ref", "value"},
				},
			},
		},
		{
			Type: "function",
			Function: llm.ToolFunctionSchema{
				Name:        "get_dropdown_options",
				Description: "查看某个下拉框（序号 ref）里有哪些可选选项。在你需要 select 一个下拉框、但不知道里面有什么选项时，先调用这个获取选项列表，再 select。",
				Parameters: llm.ToolParameters{
					Type: "object",
					Properties: map[string]llm.ToolParamProp{
						"ref": {Type: "integer", Description: "下拉框在可交互元素清单里的序号"},
					},
					Required: []string{"ref"},
				},
			},
		},
		{
			Type: "function",
			Function: llm.ToolFunctionSchema{
				Name:        "scroll",
				Description: "滚动页面。方向：up（向上滚）、down（向下滚）、top（回到顶部）、bottom（滚到底部）。页面内容很长、元素清单里看不到目标时用。",
				Parameters: llm.ToolParameters{
					Type: "object",
					Properties: map[string]llm.ToolParamProp{
						"dir": {Type: "string", Description: "滚动方向：up / down / top / bottom"},
					},
					Required: []string{"dir"},
				},
			},
		},
		{
			Type: "function",
			Function: llm.ToolFunctionSchema{
				Name:        "scroll_to_text",
				Description: "直接滚动到页面上包含特定文字的某个位置并让它显示在屏幕中央。当你要找的内容藏在长页面下面、用 scroll up/down 一屏屏翻太费劲时，用它一步到位。例如 scroll_to_text(text=\"关于我们\")。文字不一定要完全一致，含关键词即可。",
				Parameters: llm.ToolParameters{
					Type: "object",
					Properties: map[string]llm.ToolParamProp{
						"text": {Type: "string", Description: "要找的文字/关键词，如「新闻」「关于我们」「价格」「联系客服」"},
					},
					Required: []string{"text"},
				},
			},
		},
		{
			Type: "function",
			Function: llm.ToolFunctionSchema{
				Name:        "back",
				Description: "后退到上一个页面。",
				Parameters:  llm.ToolParameters{Type: "object"},
			},
		},
		{
			Type: "function",
			Function: llm.ToolFunctionSchema{
				Name:        "reload",
				Description: "重新加载当前页面。用于页面空白、加载失败、内容没刷出来、或上一步跳转后卡住的情况。",
				Parameters:  llm.ToolParameters{Type: "object"},
			},
		},
		{
			Type: "function",
			Function: llm.ToolFunctionSchema{
				Name:        "wait",
				Description: "等待指定毫秒。页面在加载、跳转、弹窗出现、数据刷新时用（比如等待搜索结果出来）。",
				Parameters: llm.ToolParameters{
					Type: "object",
					Properties: map[string]llm.ToolParamProp{
						"ms": {Type: "integer", Description: "等待毫秒数，如 2000 表示等2秒"},
					},
					Required: []string{"ms"},
				},
			},
		},
		{
			Type: "function",
			Function: llm.ToolFunctionSchema{
				Name:        "screenshot",
				Description: "截取当前屏幕画面。当你对页面状态不确定、元素清单为空（动态页面/图片/验证码）、或需要看清页面长什么样时调用。截屏后我会用识图模型分析画面内容给你。",
				Parameters:  llm.ToolParameters{Type: "object"},
			},
		},
		{
			Type: "function",
			Function: llm.ToolFunctionSchema{
				Name:        "extract",
				Description: "提取当前页面可见的正文文本内容回来（不滚动）。用于把页面内容拿回来给用户。",
				Parameters:  llm.ToolParameters{Type: "object"},
			},
		},
		{
			Type: "function",
			Function: llm.ToolFunctionSchema{
				Name:        "finish",
				Description: "任务完成，把最终答案返回给用户并结束。只有当任务目标已经达成（拿到了想要的信息、完成了要的操作）时才调用。",
				Parameters: llm.ToolParameters{
					Type: "object",
					Properties: map[string]llm.ToolParamProp{
						"answer": {Type: "string", Description: "给用户的最终回答，整理好的结果"},
					},
					Required: []string{"answer"},
				},
			},
		},
	}
}

// handleBrowserOperate 浏览器 Agent 内循环：快照 → 模型选动作 → 执行 → 直到 finish
// RunBrowserTask 供办公循环等内部模块复用浏览器代理：不经过工具 schema，
// 直接把一段任务交给同一套浏览器子循环，返回最终结果文本。
func (r *BuiltinToolRegistry) RunBrowserTask(ctx context.Context, task, url string, maxSteps int) (string, error) {
	if !config.AppConfig.BrowserAgent.Enabled {
		return "", fmt.Errorf("浏览器代理未启用")
	}
	args := map[string]any{"task": task}
	if strings.TrimSpace(url) != "" {
		args["url"] = url
	}
	if maxSteps > 0 {
		args["max_steps"] = float64(maxSteps)
	}
	return r.handleBrowserOperate(args, &BuiltinToolContext{Ctx: ctx})
}

// browserTaskMu 真实浏览器窗口是全局共享的：聊天侧与办公循环不能同时驱动它。
var browserTaskMu sync.Mutex

func (r *BuiltinToolRegistry) handleBrowserOperate(args map[string]any, ctx *BuiltinToolContext) (string, error) {
	if !browserTaskMu.TryLock() {
		return "", fmt.Errorf("浏览器正在被另一个任务使用，等它跑完再试")
	}
	defer browserTaskMu.Unlock()
	if r.webSearchSystem == nil {
		return "", fmt.Errorf("联网搜索子系统未初始化，无法使用浏览器代理")
	}

	task, _ := args["task"].(string)
	if strings.TrimSpace(task) == "" {
		return "", fmt.Errorf("browser_operate 需要提供 task 参数")
	}
	url, _ := args["url"].(string)

	maxSteps := config.AppConfig.BrowserAgent.MaxSteps
	if ms, ok := args["max_steps"].(float64); ok && int(ms) > 0 {
		maxSteps = int(ms)
	}
	timeoutSec := config.AppConfig.BrowserAgent.TimeoutSec
	maxPageLen := config.AppConfig.BrowserAgent.MaxPageLen

	// 决策模型名（工具模型池最近一次选择，用于 WebUI 展示）
	modelName := "tool_use"
	if sel := llm.GetLastModelSelections()["tool_use"]; sel != nil && sel.ModelName != "" {
		modelName = sel.ModelName
	}

	StartBrowserAgentTask(task, modelName)
	AppendBrowserAgentStep(BrowserAgentStep{Type: "action", Detail: fmt.Sprintf("开始处理任务：%s", task)})
	// 注意：不要在这里 defer ResetBrowserAgentState()。
	// 每次任务开始（StartBrowserAgentTask）都会重置状态，任务结束时应保留
	// done 状态和步骤日志供 WebUI 查看，直到下一次任务开始才会被覆盖。

	// 总超时
	baseCtx := context.Background()
	if ctx != nil && ctx.Ctx != nil {
		baseCtx = ctx.Ctx
	}
	actCtx, cancel := context.WithTimeout(baseCtx, time.Duration(timeoutSec)*time.Second)
	defer cancel()

	page, err := r.webSearchSystem.NewAgentPage()
	if err != nil {
		FinishBrowserAgentTask("error", "浏览器不可用："+err.Error())
		AppendBrowserAgentStep(BrowserAgentStep{Type: "error", Detail: "浏览器不可用：" + err.Error()})
		return "", fmt.Errorf("浏览器不可用: %w", err)
	}
	defer page.Close()

	// 后台持续监测用户是否正在手动操作右侧真浏览器浮层。
	// 关键：模型决策（ChatWithTools）耗时 3~13 秒，用户常常趁这个空档在浮层里
	// 点/滚/输，若只在"每轮循环开始/动作前"检测，等决策返回时用户已停手、
	// idle 超过阈值，就会漏掉接管。这里用一个常驻协程高频轮询真实输入时间戳，
	// 一旦发现用户在操作（idle<3s）立即标记 userActive=true，模型返回后任意检测
	// 点都能看到"用户正在操作"并让位；用户停止操作满 5 秒自动清除（交还）。
	stopUserWatch := make(chan struct{})
	go func() {
		ticker := time.NewTicker(300 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stopUserWatch:
				return
			case <-ticker.C:
				idle := browser.BrowserUserIdleMs()
				if idle >= 0 && idle < 3000 {
					r.userActive.Store(true)
				} else if idle >= 5000 {
					r.userActive.Store(false)
				}
			}
		}
	}()
	defer close(stopUserWatch)

	// 起始页导航
	if url != "" {
		if !strings.Contains(url, "://") {
			url = "https://" + url
		}
		AppendBrowserAgentStep(BrowserAgentStep{Type: "navigate", Detail: "导航到 " + url, URL: url})
		if err := page.Navigate(url); err != nil {
			FinishBrowserAgentTask("error", "导航失败："+err.Error())
			AppendBrowserAgentStep(BrowserAgentStep{Type: "error", Detail: "导航失败：" + err.Error(), URL: url})
			return "", fmt.Errorf("导航失败: %w", err)
		}
	}

	// 记录已执行的步骤，供模型参考（避免重复动作）
	var history []string
	var lastAction string // 上一步动作的规范形式（用于去重）
	var screenshotCount int
	var prevSig string    // 上一次快照的特征值，用于检测"上一步操作后页面没变化"
	var stagnantCount int // 页面无实质变化的连续步数，用于多步循环保护（停滞检测）
	messages := []llm.ChatMessage{
		{Role: "system", Content: buildBrowserAgentSystemPrompt(task)},
		{Role: "user", Content: "请开始执行任务。"},
	}

	fcProvider, ok := r.searchLLMProvider.(llm.ToolCallingProvider)
	if !ok {
		FinishBrowserAgentTask("error", "工具模型池不支持函数调用")
		AppendBrowserAgentStep(BrowserAgentStep{Type: "error", Detail: "工具模型池不支持函数调用"})
		return "", fmt.Errorf("工具模型池不支持函数调用，无法执行浏览器代理")
	}

	for step := 1; step <= maxSteps; step++ {
		if actCtx.Err() != nil {
			FinishBrowserAgentTask("done", "任务超时，返回已获取的内容")
			AppendBrowserAgentStep(BrowserAgentStep{Type: "error", Detail: "任务超时，返回已获取的内容"})
			break
		}

		// 用户接管"让位"：暂停内循环，等用户停止操作右侧真浏览器后继续。
		// 判据：browser.BrowserUserIdleMs() < 3s —— 用户在右侧真浏览器浮层里直接
		// 点击/输入（最常见场景：用户看智能体跑得不对，直接在真浏览器上手点）。
		// CDP 注入的输入不经过 Win32 消息循环，所以这个时间戳只统计真人操作，
		// 不会误判智能体自己的点击。
		r.yieldIfUserActive(actCtx, "准备执行下一步前")

		// 1. 快照当前页面
		elements, text, err := page.Snapshot(maxPageLen)
		if err != nil {
			// 页面可能刚跳转/在加载，稍等重试一次
			_ = page.Wait(1500)
			elements, text, err = page.Snapshot(maxPageLen)
			if err != nil {
				AppendBrowserAgentStep(BrowserAgentStep{Type: "error", Detail: "页面快照失败：" + err.Error()})
				continue
			}
		}
		UpdateBrowserAgentURL(page.URL(), page.Title(), 0)

		// 2. 组装当前状态给模型
		stateMsg := formatPageState(task, step, page.URL(), page.Title(), elements, text, history)

		// 检测"页面无实质变化"：地址、元素数、文本长度都一致 → 上一步多半没生效。
		// 用 stagnantCount 做多步循环保护（停滞检测）：连续多步都没变化时逐级加码，
		// 逼模型换路径或收敛，避免在同一个死局里空转浪费步数（"莫名其妙反复操作"的根治）。
		curSig := fmt.Sprintf("%d|%d|%s|%s", len(elements), len([]rune(text)), page.URL(), page.Title())
		if prevSig != "" && curSig == prevSig {
			stagnantCount++
		} else {
			stagnantCount = 0
		}
		prevSig = curSig

		switch {
		case stagnantCount >= 4:
			stateMsg += "\n\n【停滞警告】页面已连续 4 步没有任何变化，说明当前路径走不通。下一步不要再对着同一画面点/滚：" +
				"必须换一条路（navigate 换站 / back 退回上一步再重新规划 / reload 重载），若仍无进展，直接 finish 并如实说明现状，不要继续空转。"
		case stagnantCount >= 2:
			stateMsg += "\n\n【停滞提示】页面已连续 " + fmt.Sprintf("%d", stagnantCount) +
				" 步没有变化（地址/元素/文本均未变），上一步操作很可能没生效。不要重复它，换成能真正推进任务的动作" +
				"（navigate / back / click 新元素 / type 输入 / scroll 滚动 / extract 提取），或已拿到结果就 finish。"
		}

		// 截图已达上限时再强调一次，逼模型改用元素操作
		if screenshotCount >= maxScreenshotPerTask {
			stateMsg += fmt.Sprintf("\n\n【注意】本任务截图次数已达上限（%d 次）。请勿再调用 screenshot，改用 click/type/scroll/extract 完成剩余步骤。", maxScreenshotPerTask)
		}

		// 3. 调工具模型选动作
		resp, err := fcProvider.ChatWithTools(append(messages, llm.ChatMessage{Role: "user", Content: stateMsg}), browserActionTools())
		if err != nil {
			AppendBrowserAgentStep(BrowserAgentStep{Type: "error", Detail: "模型决策失败：" + err.Error()})
			continue
		}

		// 模型直接输出答案（没调用动作）→ 视为完成
		if len(resp.ToolCalls) == 0 {
			answer := strings.TrimSpace(resp.Content)
			if answer == "" {
				answer = "任务处理完成，但模型未返回具体内容。"
			}
			FinishBrowserAgentTask("done", "任务完成")
			AppendBrowserAgentStep(BrowserAgentStep{Type: "finish", Detail: "任务完成"})
			return answer, nil
		}

		// 4. 执行动作（执行前再让位一次：用户此刻正在操作浏览器就停下，不跟用户抢着点）
		r.yieldIfUserActive(actCtx, "执行动作前")
		for _, tc := range resp.ToolCalls {
			var aArgs map[string]any
			_ = json.Unmarshal([]byte(tc.Function.Arguments), &aArgs)
			// 先把"模型打算做什么"记进步骤日志，让前端看得懂它在干嘛，而不是只有结果
			AppendBrowserAgentStep(BrowserAgentStep{Type: "thought", Detail: "决定执行 " + describeToolCall(tc.Function.Name, aArgs)})
			result, stepRec, done := r.execBrowserAction(page, tc.Function.Name, aArgs, task, lastAction, screenshotCount)
			if tc.Function.Name == "screenshot" || tc.Function.Name == "locate_click" {
				screenshotCount++
			}
			lastAction = normalizeAction(tc.Function.Name, aArgs)
			AppendBrowserAgentStep(stepRec)
			history = append(history, stepRec.Detail)
			// 历史只保留最近 N 条，避免给模型的上下文越滚越长
			if len(history) > 10 {
				history = history[len(history)-10:]
			}

			// 把动作结果回填到对话历史（Function Calling 标准协议）
			messages = append(messages,
				llm.NewAssistantToolCalls("", []llm.ToolCall{tc}),
				llm.NewToolMessage(tc.ID, tc.Function.Name, result),
			)
			// 控制消息历史长度：从头部删除最早的独立 user 状态消息（保留 system 与工具调用配对）
			messages = trimMessages(messages)

			if done {
				FinishBrowserAgentTask("done", "任务完成")
				return result, nil
			}
		}
	}

	// 步数用尽：返回已拿到的内容
	text, _ := page.ExtractText(2000)
	FinishBrowserAgentTask("done", "已用尽最大步数")
	AppendBrowserAgentStep(BrowserAgentStep{Type: "finish", Detail: "已用尽最大步数"})
	if strings.TrimSpace(text) == "" {
		return "已达到最大操作步数仍未完成任务，当前页面未提取到可见内容。", nil
	}
	return "已达到最大操作步数，以下是当前页面可见内容：\n" + text, nil
}

// yieldIfUserActive 用户接管"让位"：若用户此刻正在操作浏览器（后台监测到用户在真浏览器浮层
// 内的真实输入），暂停内循环等用户操作完（停止操作满 5 秒）后再继续。
// 在每轮循环开始与执行动作前调用，避免智能体跟用户抢着操作导致点击失败。
// 注：前端"显式接管"按钮（userControl）已随旧接管逻辑移除；此处仅保留后台自动让位（userActive）。
func (r *BuiltinToolRegistry) yieldIfUserActive(actCtx context.Context, where string) {
	if !r.userActive.Load() {
		return
	}
	AppendBrowserAgentStep(BrowserAgentStep{Type: "wait", Detail: "检测到您正在操作浏览器（" + where + "），智能体已暂停，等您操作完继续…"})
	for actCtx.Err() == nil && r.userActive.Load() {
		time.Sleep(500 * time.Millisecond)
	}
	if actCtx.Err() == nil {
		AppendBrowserAgentStep(BrowserAgentStep{Type: "action", Detail: "用户已停止操作，智能体继续执行"})
	}
}

// execBrowserAction 执行单个动作，返回（动作结果文本, 步骤记录, 是否结束任务）
func (r *BuiltinToolRegistry) execBrowserAction(page *websearch.AgentPage, name string, args map[string]any, task string, lastAction string, screenshotCount int) (string, BrowserAgentStep, bool) {
	getStr := func(k string) string { v, _ := args[k].(string); return v }
	getInt := func(k string) int {
		switch v := args[k].(type) {
		case float64:
			return int(v)
		case int:
			return v
		}
		return 0
	}

	step := func(typ, detail string) BrowserAgentStep {
		return BrowserAgentStep{Type: typ, Detail: detail}
	}

	// 动作去重：与上一步完全相同的动作直接拦下，避免模型反复执行无意义操作
	if lastAction != "" && lastAction == normalizeAction(name, args) {
		switch name {
		case "wait", "type", "press_key":
			// wait/连续输入/连续按键可能是故意的，不去重
		default:
			return "该动作与上一步相同（" + name + "），页面状态未变化，请勿重复执行。若页面未加载完请用 wait，否则应换其他动作（click/type/extract/navigate）",
				step("skip", "拦截了重复动作 "+name), false
		}
	}

	switch name {
	case "navigate":
		u := getStr("url")
		if u == "" {
			return "错误：缺少 url 参数", step("error", "navigate 缺少 url 参数"), false
		}
		if !strings.Contains(u, "://") {
			u = "https://" + u
		}
		// 导航去重：当前已在该页面则跳过
		if cur := page.URL(); cur != "" && strings.EqualFold(strings.TrimRight(cur, "/"), strings.TrimRight(u, "/")) {
			return "当前已在 " + u + " 页面，无需重复导航；请用 click / extract / scroll 查看页面内容",
				step("skip", "已在 "+u+" 页面，跳过重复导航"), false
		}
		AppendBrowserAgentStep(BrowserAgentStep{Type: "navigate", Detail: "导航到 " + u, URL: u})
		if err := page.Navigate(u); err != nil {
			return "导航失败：" + err.Error(), step("error", "导航失败："+err.Error()), false
		}
		return "已导航到 " + u, step("navigate", "导航到 "+u), false

	case "click":
		ref := getInt("ref")
		label := page.ElementLabel(ref)
		if err := page.Click(ref); err != nil {
			return "点击失败：" + err.Error(), step("error", "点击元素 "+itoa(ref)+" 失败："+err.Error()), false
		}
		return "已点击元素 " + itoa(ref) + "（" + label + "）", step("click", "点击了元素 "+itoa(ref)+"（"+label+"）"), false

	case "locate_click":
		// 视觉定位点击：两阶段"由粗到细"精确定位。
		// 阶段1在整屏上粗定位目标大概位置；阶段2以粗定位为中心裁剪放大一块高清局部图，
		// 让识图模型在放大的目标上精确对准中心，再把局部坐标映射回全局像素。相比
		// "直接在压缩后的整屏图上目测 0~1000 相对坐标"（压缩降分辨率 + 单次目测 + 取整放大误差），
		// 点位精度显著提升——这是网上视觉 grounding 的标准做法。走识图模型，计入限额。
		if screenshotCount >= maxScreenshotPerTask {
			return fmt.Sprintf("识图定位次数已达上限（%d次），请改用 click/type/scroll/extract 操作。", maxScreenshotPerTask),
				step("skip", "识图定位次数已达上限，跳过"), false
		}
		what := getStr("what")
		if strings.TrimSpace(what) == "" {
			return "视觉定位点击需要提供 what 参数（描述要点什么）", step("error", "locate_click 缺少 what 参数"), false
		}
		if r.visionProvider == nil {
			return "视觉定位不可用：识图模型池未配置", step("error", "识图模型池未配置，无法视觉定位"), false
		}
		buf, err := page.Screenshot()
		if err != nil {
			return "截图失败：" + err.Error(), step("error", "视觉定位截图失败："+err.Error()), false
		}
		w, h, sizeErr := page.Size()
		if sizeErr != nil {
			return "获取视口尺寸失败：" + sizeErr.Error(), step("error", "获取视口尺寸失败："+sizeErr.Error()), false
		}

		// ---- 阶段1：整屏粗定位（用高清压缩，保留足够分辨率便于粗定位）----
		gross := buf
		if cbuf, cErr := compressImageTo(buf, 1280, 82); cErr == nil {
			gross = cbuf
		}
		p1 := fmt.Sprintf(`这是浏览器当前整屏截图。请找到「%s」的大致中心位置，只看这张图不要臆测。
用 JSON 格式返回，只输出类似 {"x":520,"y":300} 这样一行。
x、y 都是 0~1000 的相对坐标：x 表示横向（0=最左，1000=最右），y 表示纵向（0=最上，1000=最下）。
如果图上确实找不到目标，返回 {"x":-1,"y":-1}。`, what)
		d1, dErr := r.visionProvider.DescribeImage(gross, p1)
		if dErr != nil {
			return "视觉定位失败：" + dErr.Error(), step("error", "视觉定位失败："+dErr.Error()), false
		}
		cp, cErr := parseGroundingXY(d1)
		if cErr != nil || cp.X < 0 || cp.Y < 0 {
			return fmt.Sprintf("识图模型未能定位「%s」：%s", what, d1), step("error", "识图模型未定位到目标"), false
		}
		// 粗定位中心 → 全局像素
		gx := int(cp.X / 1000 * float64(w))
		gy := int(cp.Y / 1000 * float64(h))

		// ---- 阶段2：以粗定位为中心裁剪放大，精确定位再映射回全局 ----
		half := w
		if h < half {
			half = h
		}
		half /= 2
		if half < 160 {
			half = 160
		}
		if patch, ox, oy, pw, ph, ppErr := cropZoomPatch(buf, gx, gy, half, 760); ppErr == nil {
			p2 := fmt.Sprintf(`这是从刚才整屏截图里、以「%s」为中心裁剪放大后的局部高分辨率图，目标元素应该就在画面里或边缘。
请在图上精确找到「%s」的中心（对准元素正中心，而不是边缘），只看这张图不要臆测。
用 JSON 格式返回，只输出类似 {"x":520,"y":300} 这样一行。x、y 都是 0~1000 相对坐标（0=最左/最上，1000=最右/最下）。
如果图上确实没有目标，返回 {"x":-1,"y":-1}。`, what, what)
			if d2, dErr2 := r.visionProvider.DescribeImage(patch, p2); dErr2 == nil {
				if fp, fErr := parseGroundingXY(d2); fErr == nil && fp.X >= 0 && fp.Y >= 0 {
					// 局部相对坐标 → 全局像素（pw/ph 为裁剪块在源图里的像素尺寸）
					gx = ox + int(fp.X/1000*float64(pw))
					gy = oy + int(fp.Y/1000*float64(ph))
				}
			}
		}

		x, y := gx, gy
		if err := page.ClickXY(x, y); err != nil {
			return "点击失败：" + err.Error(), step("error", fmt.Sprintf("视觉定位点击 (%d,%d) 失败", x, y)), false
		}
		return fmt.Sprintf("已视觉定位点击「%s」（坐标 %d,%d）", what, x, y),
			step("click", fmt.Sprintf("视觉定位点击「%s」（坐标 %d,%d）", what, x, y)), false

	case "type":
		ref, text := getInt("ref"), getStr("text")
		label := page.ElementLabel(ref)
		// 防御：模型偶尔把"输入后按回车提交"表达成 type "enter"/"回车" 或文本带结尾换行，
		// 此时应发送真实回车键，而不能把字母 "enter" 一字字打进输入框。
		trimmed := strings.TrimSpace(text)
		isEnterOnly := strings.EqualFold(trimmed, "enter") || trimmed == "回车"
		hasTrailingNewline := strings.HasSuffix(text, "\n")
		if isEnterOnly || hasTrailingNewline {
			body := text
			if hasTrailingNewline {
				body = strings.TrimSuffix(text, "\n")
			}
			if body != "" && body != trimmed {
				if err := page.Type(ref, body); err != nil {
					return "输入失败：" + err.Error(), step("error", "输入失败："+err.Error()), false
				}
			}
			if err := page.PressKey("enter"); err != nil {
				return "按键失败：" + err.Error(), step("error", "输入后回车上键失败："+err.Error()), false
			}
			return "已在元素 " + itoa(ref) + "（" + label + "）输入并按下回车", step("type", "在元素 "+itoa(ref)+"（"+label+"）输入并按下回车"), false
		}
		if err := page.Type(ref, text); err != nil {
			return "输入失败：" + err.Error(), step("error", "输入失败："+err.Error()), false
		}
		return "已在元素 " + itoa(ref) + "（" + label + "）输入文本", step("type", "在元素 "+itoa(ref)+"（"+label+"）输入了文本"), false

	case "press_key":
		key := getStr("key")
		if err := page.PressKey(key); err != nil {
			return "按键失败：" + err.Error(), step("error", "按键 "+key+" 失败"), false
		}
		return "已按键 " + key, step("key", "按下了 "+key+" 键"), false

	case "select":
		ref, val := getInt("ref"), getStr("value")
		label := page.ElementLabel(ref)
		if err := page.Select(ref, val); err != nil {
			return "选择失败：" + err.Error(), step("error", "下拉选择失败："+err.Error()), false
		}
		return "已在元素 " + itoa(ref) + "（" + label + "）选择 " + val, step("select", "在元素 "+itoa(ref)+"（"+label+"）选择了 "+val), false

	case "get_dropdown_options":
		ref := getInt("ref")
		label := page.ElementLabel(ref)
		opts, err := page.DropdownOptions(ref)
		if err != nil {
			return "读取下拉选项失败：" + err.Error(), step("error", "读取下拉选项失败："+err.Error()), false
		}
		return "下拉框 " + itoa(ref) + "（" + label + "）的选项：\n" + opts, step("action", "读取了下拉框 "+itoa(ref)+"（"+label+"）的选项"), false

	case "scroll":
		dir := getStr("dir")
		if err := page.Scroll(dir); err != nil {
			return "滚动失败：" + err.Error(), step("error", "滚动失败："+err.Error()), false
		}
		return "已滚动 " + dir, step("scroll", "页面滚动了（"+dir+"）"), false

	case "scroll_to_text":
		text := getStr("text")
		if strings.TrimSpace(text) == "" {
			return "scroll_to_text 需要提供 text 参数", step("error", "scroll_to_text 缺少 text 参数"), false
		}
		if err := page.ScrollToText(text); err != nil {
			return "滚动到文字失败：" + err.Error(), step("error", "滚动到「"+text+"」失败"), false
		}
		return "已滚动到包含「" + text + "」的内容", step("scroll", "滚动到「"+text+"」处"), false

	case "back":
		if err := page.Back(); err != nil {
			return "后退失败：" + err.Error(), step("error", "后退失败："+err.Error()), false
		}
		return "已后退一页", step("action", "后退了一页"), false

	case "reload":
		if err := page.Reload(); err != nil {
			return "重新加载失败：" + err.Error(), step("error", "重新加载失败："+err.Error()), false
		}
		return "已重新加载页面", step("action", "重新加载了页面"), false

	case "wait":
		ms := getInt("ms")
		if ms <= 0 {
			ms = 500
		}
		_ = page.Wait(ms)
		return fmt.Sprintf("已等待 %d 毫秒", ms), step("wait", fmt.Sprintf("等待了 %d 毫秒", ms)), false

	case "screenshot":
		// 截图次数硬上限：超过则拒绝，逼模型改用元素操作
		if screenshotCount >= maxScreenshotPerTask {
			return fmt.Sprintf("截图次数已达上限（%d次），请改用 click/type/scroll/extract 操作，不要再调用 screenshot。", maxScreenshotPerTask),
				step("skip", "截图次数已达上限，跳过"), false
		}
		buf, err := page.Screenshot()
		if err != nil {
			return "截图失败：" + err.Error(), step("error", "截图失败："+err.Error()), false
		}
		// 压缩：原始 2MB PNG 传给识图模型又慢又贵，先压成 ~200KB JPEG
		compressed := buf
		if cbuf, cErr := compressImage(buf); cErr == nil {
			compressed = cbuf
		}
		dataURL := "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(compressed)
		// 仅 screenshot 步骤保留该帧小图（步骤日志缩略图）
		rec := BrowserAgentStep{Type: "screenshot", Detail: "截取了屏幕截图", Thumb: dataURL}
		// 用识图模型池理解画面。
		// 关键是给识图模型一个"面向网页操作决策"的定制 prompt，而不是把原任务原样丢给它。
		// 否则识图模型会自由发散地描述画面（啰嗦、跑偏），对决策模型的下一步决策帮助有限。
		if r.visionProvider != nil {
			desc, dErr := r.visionProvider.DescribeImage(compressed, buildScreenshotVisionPrompt(task))
			if dErr == nil && strings.TrimSpace(desc) != "" {
				return "已截屏，画面识别结果：\n" + desc, rec, false
			}
		}
		return "已截取屏幕截图（画面未做识别分析）", rec, false

	case "extract":
		text, err := page.ExtractText(3000)
		if err != nil {
			return "提取失败：" + err.Error(), step("error", "提取失败："+err.Error()), false
		}
		if strings.TrimSpace(text) == "" {
			return "当前页面没有可见文本内容", step("action", "提取了页面内容（为空）"), false
		}
		return "当前页面可见内容：\n" + text, step("action", "提取了页面内容"), false

	case "finish":
		answer := getStr("answer")
		if strings.TrimSpace(answer) == "" {
			answer = "任务完成。"
		}
		return answer, step("finish", "任务完成"), true

	default:
		return "未知动作：" + name, step("error", "未知动作："+name), false
	}
}

// buildBrowserAgentSystemPrompt 浏览器操作助手系统提示
func buildBrowserAgentSystemPrompt(task string) string {
	return fmt.Sprintf(`你是浏览器操作助手，你会像人一样在一个真实浏览器里一步步完成用户交给的任务。

当前任务：%s

行动规则：
0. **决策顺序（最重要）：先试元素、再视觉。** 凡是「可交互元素清单」里能找到的目标，一律用 click / type / select 按序号操作。只有清单里确实没有该目标、且它明显属于图片/canvas/验证码/动态绘制这类 DOM 拿不到的内容时，才允许用 locate_click 或 screenshot。能用 ref 点到的，绝不走识图。
1. 每一步只调用一个动作，动作执行后我会把页面最新状态发给你，你再决定下一步。
2. 页面状态里会给出「可交互元素清单」，每个元素带序号 ref。大多数可点元素（包括普通 div/span 做成的按钮）都在清单里，直接用 click / type / select 操作。
3. 需要往输入框里输入时：先用 click 聚焦目标输入框，下一步再用 type 输入文本；提交表单、确认时用 press_key(enter)。
3b. **点不到时用键盘兜底**：click/select 点不到或点了没反应的控件（被遮挡、浮层菜单、对话框里的按钮），改用键盘导航——press_key(tab) 把焦点移过去、press_key(down/space) 展开或选中、press_key(enter) 确认/提交。表单类操作优先用 tab/enter 走通，别死磕鼠标点击。
4. 页面内容很多、目标不在当前视野时：**优先用 scroll_to_text 直接滚到要找的关键字**（一步到位），找不到再用 scroll 一屏屏翻，然后 extract 提取正文。
4b. 页面空白/加载失败/内容没出来：先 wait 等加载，还不行 reload 一次。若 reload 仍无效、或持续看到验证码/反爬拦截/目标始终不在：**别原地 reload/scroll 死磕**，用 back 退回上一步、或 navigate 改走一个可行入口（如先到搜索引擎搜到目标再点进），换一条路径。
4c. 长任务自动拆解推进：心里先想清达成目标要几步（搜→进→点→提取），每步都要有进展；某步卡住就立即按 3b / 4b 换法，不要连续 5 步以上零进展还硬耗。
4d. 用好工具减少返工：下拉框先用 get_dropdown_options(ref) 看有哪些选项，再 select(ref, value) 选择；需要多键/组合操作（全选、复制、提交）用 press_key 传组合键（ctrl+a、ctrl+c、alt+enter，用 + 连接）；scroll 滚到顶/底是正常到达画面尽头，不是失败，可继续 extract 或换动作。
5. **screenshot（截图）非常慢**：它要走识图模型，单次约 20~30 秒，**整个任务最多只能用 2 次**。只在元素清单确实为空、页面是纯图片/canvas/验证码、或必须看清视觉布局时才用。**locate_click（视觉定位点击）同样算入这 2 次限额**，且只在 canvas/验证码等完全没有元素可点时才用；元素清单里能找到的目标一律用 click / type。
6. 不要反复做同一个或无效动作。如果某动作执行后页面状态没变化，先 wait 等加载，或换 extract / click，不要原地打转。若我给出了【停滞提示】或【停滞警告】，说明你已在原地转圈，必须按警告内容换路径或 finish，别再重复无效动作。
7. 任务目标是「获取页面内容」这类时：导航到位后直接 extract 提取正文即可，通常不需要点击或截图，拿到内容就 finish。
8. 只有真正拿到用户要的信息、或完成了要的操作，才调用 finish 并给出整理好的答案，答案要**紧扣原任务**、把用户要的内容讲清楚。发现当前网站做不了时，也调用 finish 说明情况和已拿到的内容；若被验证码/反爬拦截、或关键步骤确实没做成，如实说明原因，**严禁谎称成功**。`, task)
}

// buildScreenshotVisionPrompt 生成"截图识图"时的识别指令。
// 识图模型是决策模型的"眼睛"，输出必须是对决策最有用的结构化画面信息（含可点目标），
// 且限字约束避免发散，让视觉输出服务于"下一步点/看哪里"。
func buildScreenshotVisionPrompt(task string) string {
	return fmt.Sprintf(`你是网页操作助手的眼睛，负责看清浏览器屏幕截图并把画面转成可操作的文字说明。

当前任务目标：%s

请用简短中文，仅输出对"下一步操作决策"最有用的三类信息：
1. 【页面是什么】一句话说明当前页面属于什么网站/什么界面。
2. 【关键文字】画面中看得见的标题、按钮文字、帮助信息、数字等；尤其留意是否包含任务想要的关键词，有就尽量原样读出。
3. 【可点击目标】画面里可见的按钮、输入框、链接、选项卡等，按「文字 - 大约在屏幕的哪个方位（左上/右上/中间/底部等）」逐条列出，方便助手判断该点哪里。

不要分析、不要给操作建议、不要臆测画面外的内容，只描述你实际看到的东西。总字数控制在 150 字以内。`, task)
}

// formatPageState 组装当前页面状态文本（任务目标 + 当前URL/标题 + 元素清单 + 可见文本 + 历史步骤）
// 特别注意：一定要带上页面标题 title —— 很多网站的核心信息（版本号、活动名、公告名）写在 <title>
// 里而不在正文，模型看不到 title 就找不到关键信息，转而乱滚动/反复操作（"奇怪动作"的常见根因）。
func formatPageState(task string, step int, curURL, title string, elements []websearch.AgentElement, text string, history []string) string {
	var sb strings.Builder
	sb.WriteString("【任务目标】")
	sb.WriteString(task)
	sb.WriteString("\n")
	sb.WriteString(fmt.Sprintf("（你已进行到第 %d 步。请尽快收敛：能回答就 finish；需要页面内容就直接用 extract 提取后 finish，不要盲目滚动/截图。）\n", step))
	sb.WriteString("【当前页面】")
	sb.WriteString(curURL)
	sb.WriteString("\n")
	sb.WriteString("地址: ")
	sb.WriteString(curURL)
	sb.WriteString("\n")
	sb.WriteString("标题: ")
	sb.WriteString(title)
	sb.WriteString("\n")
	sb.WriteString("（页面标题常包含版本号/活动名等关键信息，优先从标题提取；需要看正文再 extract）\n")
	sb.WriteString("【当前页面状态】\n")
	sb.WriteString("可交互元素清单（序号: 标签 文字 链接）:\n")
	if len(elements) == 0 {
		sb.WriteString("（当前没有识别到可交互元素。可能原因依次排查：1) 页面还在加载，先 wait 几百毫秒再看；2) 目标是下方内容，先 scroll 翻页；3) 页面确实是纯图片/canvas/动态绘制，这时才用 locate_click 视觉定位或 screenshot。不要一上来就 screenshot，它很慢且全任务限 2 次）\n")
	} else {
		for _, e := range elements {
			line := fmt.Sprintf("[%d] <%s> %s", e.Ref, e.Tag, strings.TrimSpace(e.Text))
			if e.Href != "" {
				line += " " + e.Href
			}
			if e.Placeholder != "" {
				line += " (占位:" + e.Placeholder + ")"
			}
			if e.Value != "" {
				line += " (值:" + e.Value + ")"
			}
			sb.WriteString(line)
			sb.WriteString("\n")
		}
	}
	if strings.TrimSpace(text) != "" {
		sb.WriteString("\n页面可见文本（截断）:\n")
		sb.WriteString(text)
		sb.WriteString("\n")
	}
	if len(history) > 0 {
		sb.WriteString("\n【已执行步骤】\n")
		for i, h := range history {
			fmt.Fprintf(&sb, "%d. %s\n", i+1, h)
		}
	}
	sb.WriteString("\n请决定下一步动作。")
	return sb.String()
}

func itoa(n int) string {
	return fmt.Sprintf("%d", n)
}

// describeToolCall 把工具调用转成简短自然语言描述，用于步骤日志"决定执行 xxx"
func describeToolCall(name string, args map[string]any) string {
	getStr := func(k string) string { v, _ := args[k].(string); return v }
	getInt := func(k string) int {
		switch v := args[k].(type) {
		case float64:
			return int(v)
		case int:
			return v
		}
		return 0
	}
	switch name {
	case "navigate":
		u := getStr("url")
		return "导航到 " + u
	case "click":
		return "点击元素 #" + itoa(getInt("ref"))
	case "type":
		return "在元素 #" + itoa(getInt("ref")) + " 输入文本"
	case "press_key":
		return "按 " + getStr("key") + " 键"
	case "select":
		return "选择 " + getStr("value")
	case "get_dropdown_options":
		return "查看下拉框选项 (#" + itoa(getInt("ref")) + ")"
	case "scroll":
		return "向" + getStr("dir") + "滚动"
	case "back":
		return "后退一页"
	case "wait":
		return "等待 " + itoa(getInt("ms")) + " 毫秒"
	case "screenshot":
		return "截图并用识图模型分析"
	case "locate_click":
		return "视觉定位点击「" + getStr("what") + "」"
	case "extract":
		return "提取页面文本"
	case "finish":
		answer := getStr("answer")
		if r := []rune(answer); len(r) > 200 {
			answer = string(r[:200]) + "…"
		}
		return "完成任务，结果：" + answer
	default:
		return name
	}
}

// compressImage 缩放并压缩图片为 JPEG：最大宽度 800px、质量 60%，
// 把浏览器整页 2MB 的 PNG 截图压到 ~80KB，供识图模型与前端实时画面使用
// 使用 ApproxBiLinear（比 CatmullRom 快 3~5 倍，质量够用）
func compressImage(imageData []byte) ([]byte, error) {
	return compressImageTo(imageData, 800, 60)
}

// compressImageTo 按指定最大宽度/质量压缩图片为 JPEG。
// 定位识图需要更高分辨率时用更大的 maxW（如视觉定位阶段1用 1280、质量 82），
// 通吃"省 token 压缩"与"高保真定位"两种诉求。
func compressImageTo(imageData []byte, maxW int, quality int) ([]byte, error) {
	if maxW <= 0 {
		maxW = 800
	}
	if quality <= 0 {
		quality = 60
	}
	img, _, err := image.Decode(bytes.NewReader(imageData))
	if err != nil {
		return nil, err
	}
	bounds := img.Bounds()
	width, height := bounds.Max.X, bounds.Max.Y
	if width > maxW {
		ratio := float64(maxW) / float64(width)
		width = maxW
		height = int(float64(height) * ratio)
	}
	dst := image.NewRGBA(image.Rect(0, 0, width, height))
	draw.ApproxBiLinear.Scale(dst, dst.Bounds(), img, bounds, draw.Over, nil)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: quality}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// cropZoomPatch 以 (cx,cy) 为中心从原图裁剪一个 half 半径的正方形窗口，
// 再缩放放大为 width=outW 的高清局部 JPEG。返回局部图字节，以及裁剪块在
// 源图里的偏移量 ox/oy 与像素尺寸 pw/ph，调用方据此把局部相对坐标映射回全局像素。
// 用于视觉定位"由粗到细"的第二阶段：让识图模型在放大的目标上精确对准中心。
func cropZoomPatch(src []byte, cx, cy, half, outW int) (patch []byte, ox, oy, pw, ph int, err error) {
	img, _, derr := image.Decode(bytes.NewReader(src))
	if derr != nil {
		return nil, 0, 0, 0, 0, derr
	}
	b := img.Bounds()
	x0, x1 := cx-half, cx+half
	y0, y1 := cy-half, cy+half
	if x0 < b.Min.X {
		x0 = b.Min.X
	}
	if x1 > b.Max.X {
		x1 = b.Max.X
	}
	if y0 < b.Min.Y {
		y0 = b.Min.Y
	}
	if y1 > b.Max.Y {
		y1 = b.Max.Y
	}
	if x1-x0 < 8 || y1-y0 < 8 {
		return nil, 0, 0, 0, 0, fmt.Errorf("裁剪区域过小")
	}
	subI, ok := img.(interface {
		SubImage(r image.Rectangle) image.Image
	})
	if !ok {
		return nil, 0, 0, 0, 0, fmt.Errorf("截图类型不支持裁剪")
	}
	crop := subI.SubImage(image.Rect(x0, y0, x1, y1))
	srcW, srcH := crop.Bounds().Dx(), crop.Bounds().Dy()
	dstH := int(float64(srcH) / float64(srcW) * float64(outW))
	if dstH < 1 {
		dstH = 1
	}
	dst := image.NewRGBA(image.Rect(0, 0, outW, dstH))
	draw.ApproxBiLinear.Scale(dst, dst.Bounds(), crop, crop.Bounds(), draw.Over, nil)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: 86}); err != nil {
		return nil, 0, 0, 0, 0, err
	}
	return buf.Bytes(), x0, y0, x1 - x0, y1 - y0, nil
}

// normalizeAction 把动作转成可比较的规范形式（用于动作去重）
func normalizeAction(name string, args map[string]any) string {
	getStr := func(k string) string { v, _ := args[k].(string); return v }
	getInt := func(k string) int {
		switch v := args[k].(type) {
		case float64:
			return int(v)
		case int:
			return v
		}
		return 0
	}
	switch name {
	case "navigate":
		return "navigate:" + getStr("url")
	case "click":
		return "click:" + itoa(getInt("ref"))
	case "type":
		return "type:" + itoa(getInt("ref"))
	case "select":
		return "select:" + itoa(getInt("ref"))
	case "get_dropdown_options":
		return "get_dropdown_options:" + itoa(getInt("ref"))
	case "press_key":
		return "press_key:" + getStr("key")
	case "scroll":
		return "scroll:" + getStr("dir")
	case "screenshot":
		return "screenshot"
	case "locate_click":
		return "locate_click:" + getStr("what")
	case "back":
		return "back"
	case "wait":
		return "wait:" + itoa(getInt("ms"))
	case "extract":
		return "extract"
	default:
		return name
	}
}

// parseGroundingXY 从识图模型的返回文本里解析出 0~1000 相对坐标。
// 模型可能返回纯 JSON、带 markdown 代码块、或夹带前后文，这里用正则兜底抓出 {x..,y..}，
// 同时兼容 {"x":-1,"y":-1}（未定位）与 integer/float 值。
func parseGroundingXY(desc string) (struct{ X, Y float64 }, error) {
	var out struct{ X, Y float64 }

	// 优先直接按完整 JSON 解
	// 模型偶尔会包在 ```json 代码块里，或前后有说明文字，需先裁剪
	txt := strings.TrimSpace(desc)
	start := strings.Index(txt, "{")
	end := strings.LastIndex(txt, "}")
	if start >= 0 && end > start {
		candidate := txt[start : end+1]
		var raw struct {
			X float64 `json:"x"`
			Y float64 `json:"y"`
		}
		if err := json.Unmarshal([]byte(candidate), &raw); err == nil {
			out.X, out.Y = raw.X, raw.Y
			return out, nil
		}
	}

	// 正则兜底：匹配 x 与 y 的数字（支持 -1、520、0.5 等）
	rex := regexp.MustCompile(`(?i)["']?x["']?\s*[:＝=]\s*([-+]?[0-9]*\.?[0-9]+)`)
	rey := regexp.MustCompile(`(?i)["']?y["']?\s*[:＝=]\s*([-+]?[0-9]*\.?[0-9]+)`)
	var xStr, yStr string
	if m := rex.FindStringSubmatch(txt); len(m) > 1 {
		xStr = m[1]
	}
	if m := rey.FindStringSubmatch(txt); len(m) > 1 {
		yStr = m[1]
	}
	if xStr == "" || yStr == "" {
		return out, fmt.Errorf("无法从返回中解析坐标: %s", desc)
	}
	fx, errX := strconv.ParseFloat(xStr, 64)
	fy, errY := strconv.ParseFloat(yStr, 64)
	if errX != nil || errY != nil {
		return out, fmt.Errorf("坐标数值解析失败: %s", desc)
	}
	out.X, out.Y = fx, fy
	return out, nil
}

// trimMessages 控制消息历史长度：只从头部删除最早的独立 user 状态消息，
// 保留 system 与 assistant/tool 配对，避免函数调用协议被破坏
func trimMessages(messages []llm.ChatMessage) []llm.ChatMessage {
	const maxMessages = 28
	if len(messages) <= maxMessages {
		return messages
	}
	drop := len(messages) - maxMessages
	kept := []llm.ChatMessage{messages[0]} // system
	dropped := 0
	for _, m := range messages[1:] {
		if dropped < drop && m.Role == "user" && strings.HasPrefix(m.Content, "【当前页面状态】") {
			dropped++
			continue
		}
		kept = append(kept, m)
	}
	return kept
}
