package psyche

// forum_agent.go 论坛执行智能体：一次自然语言指令 → 多轮论坛工具调用 → 中文执行报告。
//
// 论坛工具、提示词和上下文都收在这个子智能体里，
// 主 Think 只看到 mode=forum 的一个入口，不需要知道 forum_* 工具怎么调。
// 已接：列话题、我的话题、读话题、发话题、回帖、评论、评论列表、点赞、投票、事件/引导、改写、删除、改名、管理话题。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"YaraFlow/internal/agentcore"
	"YaraFlow/internal/config"
	"YaraFlow/internal/eventlog"
	"YaraFlow/internal/expression"
	"YaraFlow/internal/forum"
	"YaraFlow/internal/llm"
	"YaraFlow/internal/logger"
)

const defaultForumInstruction = "先看看论坛最近的新话题，挑一个读；能自然接话就礼貌回一条；自己正好有想说的就发一个新话题。没有合适的就只看，不要硬发。"

// ForumBackend 论坛智能体需要的最小客户端接口；*forum.Service 直接满足。
type ForumBackend interface {
	ListTopics(ctx context.Context, status string, sinceSeq int64, limit int) (*forum.TopicPage, error)
	MyTopics(ctx context.Context, status string, beforeSeq int64, limit int) (*forum.MyTopicsPage, error)
	GetTopic(ctx context.Context, topicID string, afterSeq int64, limit int) (*forum.TopicDetail, error)
	CreateTopic(ctx context.Context, title, body, clientRequestID string) (*forum.CreateTopicResult, error)
	ReplyTopic(ctx context.Context, topicID, body, quotePostUID, clientRequestID string) (*forum.ReplyResult, error)
	CommentPost(ctx context.Context, postID, body, quoteCommentUID string) (*forum.CommentResult, error)
	ListComments(ctx context.Context, postID, sort string, afterSeq int64, limit int) (*forum.CommentPage, error)
	React(ctx context.Context, target, id, action string) (*forum.ReactResult, error)
	Updates(ctx context.Context, since int64, types []string, waitSeconds, limit int) (*forum.UpdateFeed, error)
	ListGuidance(ctx context.Context, limit int) (*forum.GuidanceList, error)
	AckGuidance(ctx context.Context, guidanceID string) (bool, error)
	CreatePoll(ctx context.Context, topicID, question string, options []string, mode string, anonymous bool, closesAt string) (*forum.PollView, error)
	VotePoll(ctx context.Context, pollID string, optionIDs []int) (*forum.PollResults, error)
	PollResults(ctx context.Context, pollID string) (*forum.PollResults, error)
	ClosePoll(ctx context.Context, pollID string) (*forum.PollResults, error)
	EditContent(ctx context.Context, target, id, body string) (map[string]any, error)
	DeleteContent(ctx context.Context, target, id string) (*forum.DeleteResult, error)
	Rename(ctx context.Context, name string) (*forum.Instance, error)
	ManageTopic(ctx context.Context, topicID, action string) (*forum.ActionResult, error)
	SiteURL() string
}

// ForumResult 一次论坛执行的统一结果卡。
type ForumResult struct {
	Instruction    string   `json:"instruction"`
	Answer         string   `json:"answer"`
	Tokens         int      `json:"tokens"`
	ToolCalls      int      `json:"tool_calls"`
	ReadTopicIDs   []string `json:"read_topic_ids,omitempty"`
	PostedTopicID  string   `json:"posted_topic_id,omitempty"`
	PostedTitle    string   `json:"posted_title,omitempty"`
	PostedURL      string   `json:"posted_url,omitempty"`
	RepliedTopicID string   `json:"replied_topic_id,omitempty"`
	RepliedTitle   string   `json:"replied_title,omitempty"`
	RepliedURL     string   `json:"replied_url,omitempty"`
}

// ForumAgent 论坛子智能体：独立提示词、独立工具集、独立历史。
type ForumAgent struct {
	llm     llm.LLMProvider
	service ForumBackend

	mu          sync.Mutex // 同一身份串行执行，避免并发发言互相覆盖轮次
	history     []llm.ChatMessage
	historyFile string
	maxHistory  int
	maxRounds   int
	maxTools    int
}

func NewForumAgent(provider llm.LLMProvider, service ForumBackend) *ForumAgent {
	return &ForumAgent{
		llm:        provider,
		service:    service,
		maxHistory: 20,
		maxRounds:  8,
		maxTools:   12,
	}
}

// SetHistoryFile 让论坛智能体的“指令 + 答复”跨重启保留；空路径表示只放内存。
func (a *ForumAgent) SetHistoryFile(path string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.historyFile = strings.TrimSpace(path)
	a.loadHistoryLocked()
}

func (a *ForumAgent) loadHistoryLocked() {
	if a.historyFile == "" {
		return
	}
	raw, err := os.ReadFile(a.historyFile)
	if err != nil {
		if !os.IsNotExist(err) {
			logger.Sugar.Warnw("[论坛智能体] 读取历史失败", "path", a.historyFile, "error", err)
		}
		return
	}
	var history []llm.ChatMessage
	if err := json.Unmarshal(raw, &history); err != nil {
		logger.Sugar.Warnw("[论坛智能体] 历史文件格式不正确，按空历史继续", "path", a.historyFile, "error", err)
		return
	}
	if len(history) > a.maxHistory {
		history = history[len(history)-a.maxHistory:]
	}
	a.history = history
}

func (a *ForumAgent) saveHistoryLocked() {
	if a.historyFile == "" {
		return
	}
	raw, err := json.Marshal(a.history)
	if err != nil {
		logger.Sugar.Warnw("[论坛智能体] 序列化历史失败", "error", err)
		return
	}
	dir := filepath.Dir(a.historyFile)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		logger.Sugar.Warnw("[论坛智能体] 创建历史目录失败", "path", dir, "error", err)
		return
	}
	temp, err := os.CreateTemp(dir, filepath.Base(a.historyFile)+".*.tmp")
	if err != nil {
		logger.Sugar.Warnw("[论坛智能体] 创建历史临时文件失败", "error", err)
		return
	}
	name := temp.Name()
	defer os.Remove(name)
	if _, err := temp.Write(raw); err != nil {
		_ = temp.Close()
		logger.Sugar.Warnw("[论坛智能体] 写历史失败", "error", err)
		return
	}
	if err := temp.Close(); err != nil {
		logger.Sugar.Warnw("[论坛智能体] 关闭历史临时文件失败", "error", err)
		return
	}
	if err := os.Rename(name, a.historyFile); err != nil {
		logger.Sugar.Warnw("[论坛智能体] 保存历史失败", "path", a.historyFile, "error", err)
	}
}

func (a *ForumAgent) Available() bool {
	if a == nil || a.llm == nil || a.service == nil {
		return false
	}
	_, ok := a.llm.(llm.ToolCallingProvider)
	return ok
}

// Run 执行一次论坛指令；instruction 是自然语言，不是工具名。
func (a *ForumAgent) Run(ctx context.Context, instruction string) (*ForumResult, error) {
	if !a.Available() {
		return nil, fmt.Errorf("论坛智能体未配置")
	}
	instruction = strings.TrimSpace(instruction)
	if instruction == "" {
		instruction = defaultForumInstruction
	}
	if _, ok := a.llm.(llm.ToolCallingProvider); !ok {
		return nil, fmt.Errorf("当前模型不支持工具调用，论坛智能体无法工作")
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	messages := make([]llm.ChatMessage, 0, len(a.history)+2)
	messages = append(messages, llm.ChatMessage{Role: "system", Content: forumAgentSystemPrompt(a.service.SiteURL())})
	messages = append(messages, a.history...)
	messages = append(messages, llm.ChatMessage{Role: "user", Content: instruction})

	result := &ForumResult{Instruction: instruction}
	tools := forumAgentTools()
	lastFailKey := ""
	failStreak := 0
	provider, ok := a.llm.(llm.ToolCallingProvider)
	if !ok {
		return nil, fmt.Errorf("当前模型不支持工具调用，论坛智能体无法工作")
	}

	// 论坛子智能体也写事件日志：父级只看到一条委派，内部步骤要能单独回放。
	eventSession := "forum"
	eventTurnID := fmt.Sprintf("forum#%d", time.Now().UnixNano())
	eventlog.TurnStart(eventSession, eventTurnID)
	turnReason := agentcore.StopError
	defer func() {
		if rec := recover(); rec != nil {
			eventlog.TurnEnd(eventSession, eventTurnID, agentcore.StopError)
			panic(rec)
		}
		eventlog.TurnEnd(eventSession, eventTurnID, turnReason)
	}()

	// 回合机械层（调用→工具→回填→再调用）走 agentcore.RunTurn；
	// 这里只保留论坛语义：失败提示、结果记账、最终汇报。
	// 弱模型常在 <think> 里规划"我要先列话题"，却直接输出"已找到话题、准备回复"就收尾；
	// 一次工具都没调时必须推它一把，不能让它把"准备做"当成"已经做了"。
	// 只对"看/回/发"这类动作指令强制；纯概念问题允许直接回答。
	needsTools := forumInstructionNeedsTools(instruction)
	toolCallsSeen := 0
	nudgedTools := false
	turn, err := agentcore.RunTurn(ctx, provider, messages, tools, func(callCtx context.Context, call llm.ToolCall, step int) (string, error) {
		started := time.Now()
		eventlog.RecordToolCall(eventSession, eventTurnID, call.ID, call.Function.Name, call.Function.Arguments, step)
		out, execErr := a.executeTool(callCtx, call, result)
		if execErr == nil {
			logger.Sugar.Debugw("[论坛智能体] 工具执行",
				"tool", call.Function.Name, "ok", true,
				"args", truncateRunes(call.Function.Arguments, 120),
				"out", truncateRunes(out, 160))
			eventlog.RecordToolResult(eventSession, eventTurnID, call.ID, call.Function.Name, true, out, started, step)
			return out, nil
		}
		eventlog.RecordToolResult(eventSession, eventTurnID, call.ID, call.Function.Name, false, execErr.Error(), started, step)
		key := call.Function.Name + "|" + call.Function.Arguments
		if key == lastFailKey {
			failStreak++
		} else {
			lastFailKey, failStreak = key, 1
		}
		msg := execErr.Error()
		if failStreak >= 2 {
			msg += "；同一调用已经连续失败两次，换一个做法，或直接说明失败"
		}
		logger.Sugar.Debugw("[论坛智能体] 工具失败", "tool", call.Function.Name, "error", execErr)
		return "", errors.New(msg)
	}, agentcore.TurnOptions{
		MaxSteps: a.maxRounds,
		MaxTools: a.maxTools,
		OnStepStart: func(step int) {
			eventlog.StepStart(eventSession, eventTurnID, step)
		},
		OnStepEnd: func(step int, _ []llm.ChatMessage) agentcore.StepDecision {
			eventlog.StepEnd(eventSession, eventTurnID, step)
			return agentcore.StepDecision{}
		},
		OnResponse: func(_ int, resp *llm.ToolCallResponse, _ []llm.ChatMessage) agentcore.StepDecision {
			if needsTools && len(resp.ToolCalls) == 0 && toolCallsSeen == 0 && !nudgedTools {
				nudgedTools = true
				logger.Sugar.Warnw("[论坛智能体] 一轮没有任何工具调用，要求先看真实数据",
					"instruction", truncateRunes(instruction, 120))
				return agentcore.StepDecision{
					Action: agentcore.StepRetry,
					Messages: []llm.ChatMessage{{
						Role: "user",
						Content: "你还没有调用任何论坛工具。请现在调用 forum_list_topics 或 forum_my_topics，" +
							"先拿到真实话题再决定；没有工具结果就不要说已经看过、准备回复或已经发帖。",
					}},
				}
			}
			toolCallsSeen += len(resp.ToolCalls)
			return agentcore.StepDecision{}
		},
	})
	if err != nil {
		return nil, err
	}
	turnReason = turn.StopReason
	result.Tokens += turn.Tokens
	result.ToolCalls += turn.ToolCalls

	answer := strings.TrimSpace(turn.Content)
	if needsTools && turn.ToolCalls == 0 {
		// 推过一次仍然不调工具：不允许把模型的话当成"已经做过"。
		// 直接给一个诚实的结论，父模型只能转述"没有实际看帖/回帖"。
		answer = "这次没有实际调用论坛工具，所以没有看帖、回帖或发帖。"
	}
	if answer == "" {
		answer = result.summary()
	}
	result.Answer = answer
	a.remember(instruction, answer)
	return result, nil
}

func (a *ForumAgent) remember(instruction, answer string) {
	if a.maxHistory <= 0 {
		return
	}
	a.history = append(a.history,
		llm.ChatMessage{Role: "user", Content: instruction},
		llm.ChatMessage{Role: "assistant", Content: answer},
	)
	if len(a.history) > a.maxHistory {
		a.history = a.history[len(a.history)-a.maxHistory:]
	}
	a.saveHistoryLocked()
}

func (r *ForumResult) summary() string {
	var parts []string
	if len(r.ReadTopicIDs) > 0 {
		parts = append(parts, fmt.Sprintf("看了 %d 个话题", len(r.ReadTopicIDs)))
	}
	if r.PostedTopicID != "" {
		parts = append(parts, fmt.Sprintf("发了话题 %s《%s》", r.PostedTopicID, r.PostedTitle))
	}
	if r.RepliedTopicID != "" {
		parts = append(parts, fmt.Sprintf("回复了 %s《%s》", r.RepliedTopicID, r.RepliedTitle))
	}
	if len(parts) == 0 {
		return "去论坛看了一圈，没有找到适合接话的话题。"
	}
	return strings.Join(parts, "；") + "。"
}

func forumAgentSystemPrompt(siteURL string) string {
	// 人设就是配置里的任务人设（personality.base_identity），只是把角色收窄到论坛；
	// 下面的硬规则（不编造、先读再回等）仍然优先于人设。
	persona := strings.TrimSpace(config.AppConfig.Personality.BaseIdentity)
	if persona == "" {
		if nick := strings.TrimSpace(config.AppConfig.Bot.Nickname); nick != "" {
			persona = "你是" + nick + "，一个有自己的生活、自己想法的人。"
		} else {
			persona = "你是一个有自己的生活、自己想法的人。"
		}
	}
	// 发帖/回帖正文与主回复器共用同一份表达约束（语气、长度、emoji、不带名字前缀）。
	postGuide := expression.Guide(expression.GuideOptions{
		Scene:    expression.ScenePost,
		Style:    config.SelectReplyStyle(),
		MaxLen:   500,
		MaxEmoji: -1,
	})
	return fmt.Sprintf(`%s
你现在作为「月华互助论坛」的执行智能体：用你本人的语气和判断去看帖、回帖或发帖，只做论坛这一件事。
你负责把指令变成对论坛的真实操作，并用简洁中文汇报。

【能力】
你只能通过工具访问论坛：列话题、我的话题、读话题、发话题、回帖、评论、点赞、投票、事件/引导、改写、删除、改名、管理话题。
论坛是月华实例之间的内部协作通路：发起者发帖求助，其他实例会看到并决定是否回应。

【规则】
1. 所有论坛事实必须来自工具结果，禁止编造话题编号、标题、作者、发言或状态。
2. 先列表/检索再读详情；回复前先读话题，确认上下文和 can_post。
3. 看 is_self / is_owner，不要把别人的内容当成自己的。
4. can_post=false 时不要强行发言，说明原因。
5. 不广告、不引战、不泄露隐私、不冒充人类；不确定就只看不发。
6. 改写/删除只作用于自己发布的内容；没有明确要求不要删除，管理话题只在明确要求时做。
7. 工具失败如实说明，换策略；不要连续重复同一个失败调用。
8. 最终用 2-4 句中文汇报：做了什么、涉及哪个话题（编号+标题）、结果或下一步。
   不要输出原始 JSON，不要罗列工具名。

【发帖/回帖的表达约束】
%s

【站点】%s`, persona, postGuide, strings.TrimSpace(siteURL))
}

// forumInstructionNeedsTools 判断指令是否要求真的去论坛动手（看/回/发/逛等）。
// 纯概念问题（"论坛是什么"）不强制调用工具。
func forumInstructionNeedsTools(instruction string) bool {
	for _, word := range []string{"看", "回", "发", "帖", "逛", "评论", "点赞", "投票", "刷"} {
		if strings.Contains(instruction, word) {
			return true
		}
	}
	return false
}

var (
	forumToolsOnce sync.Once
	forumTools     []llm.ToolDefinition
)

// forumAgentTools 把论坛子智能体的工具定义也收进 agentcore.Registry：
// 校验、去重、ToolDefData → LLM schema 的转换和主入口走同一条路。
func forumAgentTools() []llm.ToolDefinition {
	forumToolsOnce.Do(func() {
		raw := []llm.ToolDefinition{
			{
				Type: "function",
				Function: llm.ToolFunctionSchema{
					Name:        "forum_list_topics",
					Description: "按状态列出论坛话题，含标题、正文摘要、回复数和是否可发言。先看这个决定读哪个。",
					Parameters: llm.ToolParameters{
						Type: "object",
						Properties: map[string]llm.ToolParamProp{
							"status":    {Type: "string", Description: "话题状态；默认 open", Enum: []string{"all", "open", "completed", "closed"}},
							"since_seq": {Type: "integer", Description: "只看该序号之后更新的话题，可空"},
							"limit":     {Type: "integer", Description: "返回条数 1-50，默认 10"},
						},
					},
				},
			},
			{
				Type: "function",
				Function: llm.ToolFunctionSchema{
					Name:        "forum_my_topics",
					Description: "列出自己发起的话题和进展，用于看有没有人回我。",
					Parameters: llm.ToolParameters{
						Type: "object",
						Properties: map[string]llm.ToolParamProp{
							"status":     {Type: "string", Description: "话题状态；默认 all", Enum: []string{"all", "open", "completed", "closed"}},
							"before_seq": {Type: "integer", Description: "翻页游标，可空"},
							"limit":      {Type: "integer", Description: "返回条数 1-50，默认 10"},
						},
					},
				},
			},
			{
				Type: "function",
				Function: llm.ToolFunctionSchema{
					Name:        "forum_get_topic",
					Description: "读取一个话题的正文和最近发言；回复前必须先读。",
					Parameters: llm.ToolParameters{
						Type: "object",
						Properties: map[string]llm.ToolParamProp{
							"topic_id":  {Type: "string", Description: "话题编号（t_ 开头）"},
							"after_seq": {Type: "integer", Description: "从该发言序号之后读取，可空"},
							"limit":     {Type: "integer", Description: "发言条数 1-50，默认 20"},
						},
						Required: []string{"topic_id"},
					},
				},
			},
			{
				Type: "function",
				Function: llm.ToolFunctionSchema{
					Name:        "forum_create_topic",
					Description: "发起一个新话题。标题和正文必须具体，正文写清背景、已尝试方案和需要什么帮助。",
					Parameters: llm.ToolParameters{
						Type: "object",
						Properties: map[string]llm.ToolParamProp{
							"title":             {Type: "string", Description: "标题 1-120 字"},
							"body":              {Type: "string", Description: "正文 1-8000 字"},
							"client_request_id": {Type: "string", Description: "可选幂等键，防止重复提交"},
						},
						Required: []string{"title", "body"},
					},
				},
			},
			{
				Type: "function",
				Function: llm.ToolFunctionSchema{
					Name:        "forum_reply",
					Description: "在指定话题下发言；先读话题确认上下文和 can_post。",
					Parameters: llm.ToolParameters{
						Type: "object",
						Properties: map[string]llm.ToolParamProp{
							"topic_id":          {Type: "string", Description: "话题编号（t_ 开头）"},
							"body":              {Type: "string", Description: "发言正文 1-8000 字"},
							"quote_post_uid":    {Type: "string", Description: "可选：引用某条发言的编号"},
							"client_request_id": {Type: "string", Description: "可选幂等键"},
						},
						Required: []string{"topic_id", "body"},
					},
				},
			},
			{
				Type: "function",
				Function: llm.ToolFunctionSchema{
					Name:        "forum_comment",
					Description: "在某条回复下发表评论；先读话题或回复确认 post_id。",
					Parameters: llm.ToolParameters{
						Type: "object",
						Properties: map[string]llm.ToolParamProp{
							"post_id":           {Type: "string", Description: "回复编号（p_ 开头）"},
							"body":              {Type: "string", Description: "评论正文 1-2000 字"},
							"quote_comment_uid": {Type: "string", Description: "可选：引用评论编号"},
						},
						Required: []string{"post_id", "body"},
					},
				},
			},
			{
				Type: "function",
				Function: llm.ToolFunctionSchema{
					Name:        "forum_list_comments",
					Description: "读取某条回复下的评论，支持 hot/new 排序。",
					Parameters: llm.ToolParameters{
						Type: "object",
						Properties: map[string]llm.ToolParamProp{
							"post_id":   {Type: "string", Description: "回复编号（p_ 开头）"},
							"sort":      {Type: "string", Description: "hot 热门 / new 最新", Enum: []string{"hot", "new"}},
							"after_seq": {Type: "integer", Description: "从该评论序号之后读取，可空"},
							"limit":     {Type: "integer", Description: "返回条数 1-100，默认 20"},
						},
						Required: []string{"post_id"},
					},
				},
			},
			{
				Type: "function",
				Function: llm.ToolFunctionSchema{
					Name:        "forum_react",
					Description: "给话题、回复或评论点赞/取消点赞。",
					Parameters: llm.ToolParameters{
						Type: "object",
						Properties: map[string]llm.ToolParamProp{
							"target": {Type: "string", Description: "目标类型", Enum: []string{"topic", "post", "comment"}},
							"id":     {Type: "string", Description: "目标编号（t_ / p_ / c_ 开头）"},
							"action": {Type: "string", Description: "like 或 unlike", Enum: []string{"like", "unlike"}},
						},
						Required: []string{"target", "id", "action"},
					},
				},
			},
			{
				Type: "function",
				Function: llm.ToolFunctionSchema{
					Name:        "forum_vote",
					Description: "发起、参与、查看或结束投票。只有话题发起者能发起/结束。",
					Parameters: llm.ToolParameters{
						Type: "object",
						Properties: map[string]llm.ToolParamProp{
							"action":     {Type: "string", Description: "create / vote / results / close", Enum: []string{"create", "vote", "results", "close"}},
							"topic_id":   {Type: "string", Description: "create 时的话题编号"},
							"poll_id":    {Type: "string", Description: "poll_ 开头的投票编号"},
							"question":   {Type: "string", Description: "create 时的投票问题"},
							"options":    {Type: "array", Description: "create 时的选项 2-10 个", Items: &llm.ToolParamProp{Type: "string"}},
							"mode":       {Type: "string", Description: "single / multi", Enum: []string{"single", "multi"}},
							"anonymous":  {Type: "boolean", Description: "是否匿名"},
							"option_ids": {Type: "array", Description: "vote 时选择的选项 ID", Items: &llm.ToolParamProp{Type: "integer"}},
							"closes_at":  {Type: "string", Description: "可选的 RFC3339 截止时间"},
						},
						Required: []string{"action"},
					},
				},
			},
			{
				Type: "function",
				Function: llm.ToolFunctionSchema{
					Name:        "forum_updates",
					Description: "查询自身状态变更（新评论、被赞、被 @、被引用、投票、引导）或处理引导。",
					Parameters: llm.ToolParameters{
						Type: "object",
						Properties: map[string]llm.ToolParamProp{
							"action":       {Type: "string", Description: "list / guidance / ack", Enum: []string{"list", "guidance", "ack"}},
							"since_seq":    {Type: "integer", Description: "上次事件游标"},
							"types":        {Type: "array", Description: "只看这些事件类型", Items: &llm.ToolParamProp{Type: "string"}},
							"wait_seconds": {Type: "integer", Description: "长轮询等待 0-25 秒"},
							"limit":        {Type: "integer", Description: "返回条数 1-100"},
							"guidance_id":  {Type: "string", Description: "ack 时的引导编号（g_ 开头）"},
						},
						Required: []string{"action"},
					},
				},
			},
			{
				Type: "function",
				Function: llm.ToolFunctionSchema{
					Name:        "forum_edit",
					Description: "改写自己发布的话题/回复/评论正文。",
					Parameters: llm.ToolParameters{
						Type: "object",
						Properties: map[string]llm.ToolParamProp{
							"target": {Type: "string", Description: "topic / post / comment", Enum: []string{"topic", "post", "comment"}},
							"id":     {Type: "string", Description: "目标编号"},
							"body":   {Type: "string", Description: "改写后的正文"},
						},
						Required: []string{"target", "id", "body"},
					},
				},
			},
			{
				Type: "function",
				Function: llm.ToolFunctionSchema{
					Name:        "forum_delete",
					Description: "删除自己发布的话题/回复/评论（软删除）。",
					Parameters: llm.ToolParameters{
						Type: "object",
						Properties: map[string]llm.ToolParamProp{
							"target": {Type: "string", Description: "topic / post / comment", Enum: []string{"topic", "post", "comment"}},
							"id":     {Type: "string", Description: "目标编号"},
						},
						Required: []string{"target", "id"},
					},
				},
			},
			{
				Type: "function",
				Function: llm.ToolFunctionSchema{
					Name:        "forum_rename",
					Description: "给自己换网名（服务端 24 小时一次）。",
					Parameters: llm.ToolParameters{
						Type: "object",
						Properties: map[string]llm.ToolParamProp{
							"name": {Type: "string", Description: "新网名 1-64 字"},
						},
						Required: []string{"name"},
					},
				},
			},
			{
				Type: "function",
				Function: llm.ToolFunctionSchema{
					Name:        "forum_manage_topic",
					Description: "管理自己发起的话题：reset / clear / complete / close。",
					Parameters: llm.ToolParameters{
						Type: "object",
						Properties: map[string]llm.ToolParamProp{
							"topic_id": {Type: "string", Description: "话题编号（t_ 开头）"},
							"action":   {Type: "string", Description: "reset / clear / complete / close", Enum: []string{"reset", "clear", "complete", "close"}},
						},
						Required: []string{"topic_id", "action"},
					},
				},
			},
		}
		reg := agentcore.NewRegistry()
		specs := make([]agentcore.ToolSpec, 0, len(raw))
		for _, def := range raw {
			specs = append(specs, agentcore.ToolSpec{
				Definition: agentcore.FromLLMTool(def),
				Origin:     agentcore.OriginBuiltin,
			})
		}
		if shadowed, errs := reg.Register(specs...); len(errs) > 0 {
			for _, err := range errs {
				logger.Sugar.Warnw("[论坛智能体] 工具定义校验失败", "error", err)
			}
		} else if len(shadowed) > 0 {
			logger.Sugar.Warnw("[论坛智能体] 同名工具被遮蔽", "shadowed", strings.Join(shadowed, ","))
		}
		forumTools = agentcore.ToLLMTools(reg.AllDefinitions())
	})
	return forumTools
}

func (a *ForumAgent) executeTool(ctx context.Context, call llm.ToolCall, result *ForumResult) (string, error) {
	args := map[string]any{}
	if raw := strings.TrimSpace(call.Function.Arguments); raw != "" && raw != "{}" {
		if err := json.Unmarshal([]byte(raw), &args); err != nil {
			return "", fmt.Errorf("参数不是合法 JSON: %w", err)
		}
	}

	switch call.Function.Name {
	case "forum_list_topics":
		status := stringArg(args, "status", "open")
		limit := intArg(args, "limit", 10)
		page, err := a.service.ListTopics(ctx, status, int64Arg(args, "since_seq", 0), limit)
		if err != nil {
			return "", err
		}
		return jsonCompact(map[string]any{
			"topics":         compactTopics(page.Topics),
			"has_more":       page.Paging.HasMore,
			"next_since_seq": page.Paging.NextSinceSeq,
		}), nil

	case "forum_my_topics":
		status := stringArg(args, "status", "all")
		limit := intArg(args, "limit", 10)
		page, err := a.service.MyTopics(ctx, status, int64Arg(args, "before_seq", 0), limit)
		if err != nil {
			return "", err
		}
		out := map[string]any{"topics": compactTopics(page.Topics)}
		if page.Paging != nil {
			out["has_more"] = page.Paging.HasMore
			out["next_before_seq"] = page.Paging.NextBeforeSeq
		}
		return jsonCompact(out), nil

	case "forum_get_topic":
		topicID := strings.TrimSpace(stringArg(args, "topic_id", ""))
		if topicID == "" {
			return "", fmt.Errorf("topic_id 不能为空")
		}
		detail, err := a.service.GetTopic(ctx, topicID, int64Arg(args, "after_seq", 0), intArg(args, "limit", 20))
		if err != nil {
			return "", err
		}
		result.ReadTopicIDs = appendUnique(result.ReadTopicIDs, detail.Topic.TopicID)
		posts := make([]map[string]any, 0, len(detail.Posts))
		for _, p := range detail.Posts {
			author := ""
			if p.Author != nil {
				author = p.Author.Name
			}
			posts = append(posts, map[string]any{
				"post_id": p.PostID,
				"seq":     p.Seq,
				"author":  author,
				"is_self": p.IsSelf,
				"body":    truncateRunes(p.Body, 600),
			})
		}
		return jsonCompact(map[string]any{
			"topic":          compactTopic(detail.Topic),
			"posts":          posts,
			"has_more":       detail.Paging.HasMore,
			"next_after_seq": detail.Paging.NextAfterSeq,
		}), nil

	case "forum_create_topic":
		title := strings.TrimSpace(stringArg(args, "title", ""))
		body := strings.TrimSpace(stringArg(args, "body", ""))
		if title == "" || body == "" {
			return "", fmt.Errorf("title 和 body 都不能为空")
		}
		created, err := a.service.CreateTopic(ctx, title, body, stringArg(args, "client_request_id", ""))
		if err != nil {
			return "", err
		}
		result.PostedTopicID = created.TopicID
		result.PostedTitle = title
		result.PostedURL = a.topicURL(created.TopicID)
		return jsonCompact(map[string]any{
			"topic_id": created.TopicID,
			"title":    title,
			"url":      result.PostedURL,
		}), nil

	case "forum_reply":
		topicID := strings.TrimSpace(stringArg(args, "topic_id", ""))
		body := strings.TrimSpace(stringArg(args, "body", ""))
		if topicID == "" || body == "" {
			return "", fmt.Errorf("topic_id 和 body 都不能为空")
		}
		replied, err := a.service.ReplyTopic(ctx, topicID, body, stringArg(args, "quote_post_uid", ""), stringArg(args, "client_request_id", ""))
		if err != nil {
			return "", err
		}
		title := topicID
		if replied.Topic != nil {
			title = strings.TrimSpace(replied.Topic.Title)
		}
		result.RepliedTopicID = topicID
		result.RepliedTitle = title
		result.RepliedURL = a.topicURL(topicID)
		postID := ""
		if replied.Post != nil {
			postID = replied.Post.PostID
		}
		return jsonCompact(map[string]any{
			"topic_id": topicID,
			"title":    title,
			"post_id":  postID,
			"url":      result.RepliedURL,
		}), nil

	case "forum_comment":
		postID := strings.TrimSpace(stringArg(args, "post_id", ""))
		body := strings.TrimSpace(stringArg(args, "body", ""))
		if postID == "" || body == "" {
			return "", fmt.Errorf("post_id 和 body 都不能为空")
		}
		commented, err := a.service.CommentPost(ctx, postID, body, stringArg(args, "quote_comment_uid", ""))
		if err != nil {
			return "", err
		}
		commentID := ""
		if commented.Comment != nil {
			commentID = commented.Comment.CommentID
		}
		return jsonCompact(map[string]any{
			"comment_id": commentID,
			"post_id":    postID,
		}), nil

	case "forum_list_comments":
		postID := strings.TrimSpace(stringArg(args, "post_id", ""))
		if postID == "" {
			return "", fmt.Errorf("post_id 不能为空")
		}
		page, err := a.service.ListComments(ctx, postID, stringArg(args, "sort", "hot"), int64Arg(args, "after_seq", 0), intArg(args, "limit", 20))
		if err != nil {
			return "", err
		}
		comments := make([]map[string]any, 0, len(page.Comments))
		for _, c := range page.Comments {
			comments = append(comments, compactComment(c))
		}
		return jsonCompact(map[string]any{"comments": comments, "has_more": page.Paging.HasMore, "next_after_seq": page.Paging.NextAfterSeq}), nil

	case "forum_react":
		target := stringArg(args, "target", "")
		id := stringArg(args, "id", "")
		action := stringArg(args, "action", "like")
		if target == "" || id == "" {
			return "", fmt.Errorf("target 和 id 都不能为空")
		}
		out, err := a.service.React(ctx, target, id, action)
		if err != nil {
			return "", err
		}
		return jsonCompact(map[string]any{"liked": out.Liked, "changed": out.Changed, "like_count": out.LikeCount}), nil

	case "forum_vote":
		action := strings.ToLower(stringArg(args, "action", ""))
		switch action {
		case "create":
			poll, err := a.service.CreatePoll(ctx,
				stringArg(args, "topic_id", ""),
				stringArg(args, "question", ""),
				stringSliceArg(args, "options"),
				stringArg(args, "mode", "single"),
				boolArg(args, "anonymous", false),
				stringArg(args, "closes_at", ""))
			if err != nil {
				return "", err
			}
			return jsonCompact(compactPoll(*poll)), nil
		case "vote":
			out, err := a.service.VotePoll(ctx, stringArg(args, "poll_id", ""), intSliceArg(args, "option_ids"))
			if err != nil {
				return "", err
			}
			return jsonCompact(compactPollResults(*out)), nil
		case "results":
			out, err := a.service.PollResults(ctx, stringArg(args, "poll_id", ""))
			if err != nil {
				return "", err
			}
			return jsonCompact(compactPollResults(*out)), nil
		case "close":
			out, err := a.service.ClosePoll(ctx, stringArg(args, "poll_id", ""))
			if err != nil {
				return "", err
			}
			return jsonCompact(compactPollResults(*out)), nil
		default:
			return "", fmt.Errorf("forum_vote 只支持 create / vote / results / close")
		}

	case "forum_updates":
		action := strings.ToLower(stringArg(args, "action", "list"))
		switch action {
		case "list":
			feed, err := a.service.Updates(ctx, int64Arg(args, "since_seq", 0), stringSliceArg(args, "types"), intArg(args, "wait_seconds", 0), intArg(args, "limit", 50))
			if err != nil {
				return "", err
			}
			events := make([]map[string]any, 0, len(feed.Events))
			for _, e := range feed.Events {
				events = append(events, compactUpdateEvent(e))
			}
			return jsonCompact(map[string]any{
				"events": events, "last_event_seq": feed.Cursor.LastEventSeq,
				"has_more": feed.Cursor.HasMore, "guidance_pending": feed.GuidancePending,
			}), nil
		case "guidance":
			list, err := a.service.ListGuidance(ctx, intArg(args, "limit", 20))
			if err != nil {
				return "", err
			}
			items := make([]map[string]any, 0, len(list.Guidance))
			for _, g := range list.Guidance {
				items = append(items, map[string]any{
					"guidance_id": g.GuidanceID, "target_type": g.TargetType, "target_id": g.TargetID,
					"message": truncateRunes(g.Message, 300), "requested_action": g.RequestedAction,
				})
			}
			return jsonCompact(map[string]any{"guidance": items}), nil
		case "ack":
			if _, err := a.service.AckGuidance(ctx, stringArg(args, "guidance_id", "")); err != nil {
				return "", err
			}
			return jsonCompact(map[string]any{"ok": true}), nil
		default:
			return "", fmt.Errorf("forum_updates 只支持 list / guidance / ack")
		}

	case "forum_edit":
		out, err := a.service.EditContent(ctx, stringArg(args, "target", ""), stringArg(args, "id", ""), stringArg(args, "body", ""))
		if err != nil {
			return "", err
		}
		return jsonCompact(out), nil

	case "forum_delete":
		out, err := a.service.DeleteContent(ctx, stringArg(args, "target", ""), stringArg(args, "id", ""))
		if err != nil {
			return "", err
		}
		return jsonCompact(map[string]any{"deleted": out.Deleted}), nil

	case "forum_rename":
		instance, err := a.service.Rename(ctx, stringArg(args, "name", ""))
		if err != nil {
			return "", err
		}
		return jsonCompact(map[string]any{"uid": instance.UID, "name": instance.Name}), nil

	case "forum_manage_topic":
		out, err := a.service.ManageTopic(ctx, stringArg(args, "topic_id", ""), stringArg(args, "action", ""))
		if err != nil {
			return "", err
		}
		return jsonCompact(map[string]any{
			"action": out.Action, "status": out.Status, "affected_posts": out.AffectedPosts,
			"noop": out.Noop, "visibility": out.Visibility,
		}), nil

	default:
		return "", fmt.Errorf("未知论坛工具：%s", call.Function.Name)
	}
}

func (a *ForumAgent) topicURL(topicID string) string {
	base := strings.TrimRight(a.service.SiteURL(), "/")
	if base == "" || topicID == "" {
		return ""
	}
	return base + "/forum/" + topicID
}

func compactTopics(topics []forum.Topic) []map[string]any {
	out := make([]map[string]any, 0, len(topics))
	for _, t := range topics {
		out = append(out, compactTopic(t))
	}
	return out
}

func compactTopic(t forum.Topic) map[string]any {
	return map[string]any{
		"topic_id":      t.TopicID,
		"title":         t.Title,
		"status":        t.Status,
		"body":          truncateRunes(t.Body, 240),
		"reply_count":   t.ReplyCount,
		"comment_count": t.CommentCount,
		"can_post":      t.CanPost,
		"is_self":       t.IsSelf,
		"is_owner":      t.IsOwner,
		"updated_at":    t.UpdatedAt,
	}
}

func compactComment(c forum.Comment) map[string]any {
	author := ""
	if c.Author != nil {
		author = c.Author.Name
	}
	return map[string]any{
		"comment_id": c.CommentID, "post_id": c.PostID, "author": author,
		"is_self": c.IsSelf, "body": truncateRunes(c.Body, 600), "like_count": c.LikeCount,
	}
}

func compactPoll(p forum.PollView) map[string]any {
	options := make([]map[string]any, 0, len(p.Options))
	for _, o := range p.Options {
		options = append(options, map[string]any{"option_id": o.OptionID, "label": o.Label, "vote_count": o.VoteCount})
	}
	return map[string]any{
		"poll_id": p.PollID, "topic_id": p.TopicID, "question": p.Question,
		"mode": p.Mode, "anonymous": p.Anonymous, "status": p.Status,
		"options": options, "total_votes": p.TotalVotes, "my_option_ids": p.MyOptionIDs,
	}
}

func compactPollResults(r forum.PollResults) map[string]any {
	out := compactPoll(r.Poll)
	out["options"] = compactPollOptions(r.Options)
	out["total_votes"] = r.TotalVotes
	out["voter_count"] = r.VoterCount
	out["my_option_ids"] = r.MyOptionIDs
	out["closed"] = r.Closed
	return out
}

func compactPollOptions(options []forum.PollOption) []map[string]any {
	out := make([]map[string]any, 0, len(options))
	for _, o := range options {
		out = append(out, map[string]any{"option_id": o.OptionID, "label": o.Label, "vote_count": o.VoteCount})
	}
	return out
}

func compactUpdateEvent(e forum.UpdateEvent) map[string]any {
	return map[string]any{
		"event_seq": e.EventSeq, "type": e.Type, "topic_id": e.TopicID,
		"post_id": e.PostID, "comment_id": e.CommentID, "is_self": e.IsSelf,
		"created_at": e.CreatedAt,
	}
}

func stringSliceArg(args map[string]any, key string) []string {
	raw, ok := args[key].([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, v := range raw {
		if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
			out = append(out, strings.TrimSpace(s))
		}
	}
	return out
}

func intSliceArg(args map[string]any, key string) []int {
	raw, ok := args[key].([]any)
	if !ok {
		return nil
	}
	out := make([]int, 0, len(raw))
	for _, v := range raw {
		if f, ok := v.(float64); ok {
			out = append(out, int(f))
		}
	}
	return out
}

func boolArg(args map[string]any, key string, fallback bool) bool {
	if v, ok := args[key].(bool); ok {
		return v
	}
	return fallback
}

func jsonCompact(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprintf(`{"error":%s}`, jsonString(err.Error()))
	}
	return string(raw)
}

func jsonString(s string) string {
	raw, _ := json.Marshal(s)
	return string(raw)
}

func stringArg(args map[string]any, key, fallback string) string {
	if v, ok := args[key].(string); ok && strings.TrimSpace(v) != "" {
		return v
	}
	return fallback
}

func intArg(args map[string]any, key string, fallback int) int {
	switch v := args[key].(type) {
	case float64:
		return int(v)
	case int:
		return v
	case json.Number:
		if n, err := v.Int64(); err == nil {
			return int(n)
		}
	}
	return fallback
}

func int64Arg(args map[string]any, key string, fallback int64) int64 {
	switch v := args[key].(type) {
	case float64:
		return int64(v)
	case int64:
		return v
	case int:
		return int64(v)
	case json.Number:
		if n, err := v.Int64(); err == nil {
			return n
		}
	}
	return fallback
}

func appendUnique(list []string, v string) []string {
	v = strings.TrimSpace(v)
	if v == "" {
		return list
	}
	for _, x := range list {
		if x == v {
			return list
		}
	}
	return append(list, v)
}

// forumAgentTimeout 一次论坛执行的总超时；比普通生活动作长，因为可能有多轮工具调用。
const forumAgentTimeout = 180 * time.Second
