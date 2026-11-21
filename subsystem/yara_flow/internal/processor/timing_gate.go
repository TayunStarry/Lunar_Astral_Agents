package processor

import (
	"math"
	"math/rand"
	"strings"
	"sync"
	"time"

	"YaraFlow/internal/config"
	"YaraFlow/internal/logger"
	"YaraFlow/internal/platform"
)

// GateStrategy 门控决策策略类型
type GateStrategy string

const (
	GateRespondNow GateStrategy = "respond_now" // 立即回应：消息明确需要回复
	GateSkip       GateStrategy = "skip"        // 跳过：消息不需要回复
	GateObserve    GateStrategy = "observe"     // 观望：暂不回应，积累更多消息后再评估
)

// TimingGateResult 门控评估结果
type TimingGateResult struct {
	ShouldRespond bool         `json:"should_respond"`
	Strategy      GateStrategy `json:"strategy"` // 决策策略
	Reason        string       `json:"reason"`
	Intent        string       `json:"intent"`
	NeedTools     bool         `json:"need_tools"`
	NeedMemory    bool         `json:"need_memory"`
	NeedKnowledge bool         `json:"need_knowledge"` // 是否需要查询知识库/备忘录
	Urgency       float64      `json:"urgency"`        // 紧急度 0-1，越高越需要立即回应
	ObserveCount  int          `json:"observe_count"`  // 观望时需要再观察几条消息
}

// groupGateState 群级门控状态，追踪每个群的历史门控决策
// 用于防止过度活跃或过度沉默
type groupGateState struct {
	lastRespondTime  time.Time // 上次回应时间
	recentResponds   int       // 近期回应次数（滑动窗口内）
	consecutiveSkips int       // 连续跳过次数
}

type TimingGate struct {
	config      *config.Config
	mu          sync.Mutex
	groupStates map[string]*groupGateState // groupID -> 群级门控状态
}

func NewTimingGate(cfg *config.Config) *TimingGate {
	return &TimingGate{
		config:      cfg,
		groupStates: make(map[string]*groupGateState),
	}
}

func (tg *TimingGate) Evaluate(processedMsg *platform.ProcessedMessage, context string) (*TimingGateResult, error) {
	isMentioned := processedMsg.IsAtMe || processedMsg.IsMentioned
	cfg := tg.config.TimingGate

	// 获取群级门控状态
	groupID := processedMsg.OriginalMessage.GroupID
	if groupID == "" {
		groupID = "private_" + processedMsg.OriginalMessage.SenderID
	}
	state := tg.getOrCreateGroupState(groupID)

	// 平台私聊是一对一：每句话都是对你说，跳过观望/克制规则。
	if strings.TrimSpace(processedMsg.OriginalMessage.GroupID) == "" {
		tg.recordRespond(state)
		return &TimingGateResult{
			ShouldRespond: true,
			Strategy:      GateRespondNow,
			Reason:        "私聊消息，直接回应",
			Intent:        "private",
			Urgency:       0.9,
		}, nil
	}

	if processedMsg.IsPureEmoji && len(processedMsg.Images) == 0 {
		if isMentioned {
			tg.recordRespond(state)
			return &TimingGateResult{
				ShouldRespond: true,
				Strategy:      GateRespondNow,
				Reason:        "被提及的纯表情消息",
				Intent:        "emoji",
				Urgency:       0.8,
			}, nil
		}
		rng := rand.New(rand.NewSource(time.Now().UnixNano()))
		if rng.Float64() < 0.3 {
			tg.recordRespond(state)
			return &TimingGateResult{
				ShouldRespond: true,
				Strategy:      GateRespondNow,
				Reason:        "偶尔也用表情互动一下",
				Intent:        "emoji",
				Urgency:       0.3,
			}, nil
		}
		tg.recordSkip(state)
		return &TimingGateResult{
			ShouldRespond: false,
			Strategy:      GateSkip,
			Reason:        "纯表情消息，不回应",
			Intent:        "emoji",
		}, nil
	}

	if !tg.config.Trigger.AutoReply && !isMentioned {
		return &TimingGateResult{
			ShouldRespond: false,
			Strategy:      GateSkip,
			Reason:        "自动回复已禁用",
		}, nil
	}

	// 系统内部合成事件（如跨群带话任务、下载结果通知）：程序主动注入、本应执行，
	// 跳过真人回复的观望/克制规则，直接强制回应，让规划器真正处理。
	if processedMsg.OriginalMessage.IsSystemEvent {
		tg.recordRespond(state)
		return &TimingGateResult{
			ShouldRespond: true,
			Strategy:      GateRespondNow,
			Reason:        "系统事件，必须处理",
			Intent:        "system_event",
			Urgency:       1.0,
		}, nil
	}

	result, err := tg.fallbackEvaluate(processedMsg)
	if err != nil {
		return result, err
	}

	// 强制触发（被@或提及）：无论如何都回应
	if isMentioned {
		result.ShouldRespond = true
		result.Strategy = GateRespondNow
		result.Urgency = math.Max(result.Urgency, 0.9)
		if result.Intent == "" {
			result.Intent = "mentioned"
		}
		if result.Reason == "" {
			result.Reason = "被@或提及，必须回应"
		}
		tg.recordRespond(state)
		return result, nil
	}

	// 后处理：根据群级状态和策略调整决策
	result = tg.applyGroupState(result, state, cfg)

	return result, nil
}

// applyGroupState 根据群级门控状态调整决策
func (tg *TimingGate) applyGroupState(result *TimingGateResult, state *groupGateState, cfg config.TimingGateConfig) *TimingGateResult {
	now := time.Now()

	// 规则1：冷却期检查
	respondCooldown := time.Duration(cfg.RespondCooldownSec) * time.Second
	if !state.lastRespondTime.IsZero() && now.Sub(state.lastRespondTime) < respondCooldown {
		if result.Urgency < 0.85 {
			result.ShouldRespond = false
			result.Strategy = GateObserve
			result.Reason = "冷却期内，暂缓回应"
			result.ObserveCount = 1
			return result
		}
		result.Reason = result.Reason + "（打破冷却期）"
	}

	// 规则2：近期回应频率检查
	if state.recentResponds >= cfg.MaxRecentResponds && result.Strategy == GateRespondNow && result.Urgency < 0.7 {
		result.Strategy = GateObserve
		result.ShouldRespond = false
		result.ObserveCount = 1
		result.Reason = "近期回应较多，先观望一下"
		return result
	}

	// 规则3：连续跳过过多，降低门槛
	if state.consecutiveSkips >= cfg.MaxConsecutiveSkips && result.Strategy == GateSkip {
		result.Strategy = GateObserve
		result.Reason = "沉默有点久了，再看看情况"
		result.ObserveCount = 2
		return result
	}
	if state.consecutiveSkips >= cfg.MaxConsecutiveSkips && result.Strategy == GateObserve {
		result.Strategy = GateRespondNow
		result.ShouldRespond = true
		result.Reason = "沉默太久，主动参与"
		result.Urgency = math.Max(result.Urgency, 0.5)
	}

	// 记录状态
	if result.ShouldRespond && result.Strategy == GateRespondNow {
		tg.recordRespond(state)
	} else {
		tg.recordSkip(state)
	}

	return result
}

// getOrCreateGroupState 获取或创建群级门控状态
func (tg *TimingGate) getOrCreateGroupState(groupID string) *groupGateState {
	tg.mu.Lock()
	defer tg.mu.Unlock()

	if s, ok := tg.groupStates[groupID]; ok {
		return s
	}
	s := &groupGateState{}
	tg.groupStates[groupID] = s
	return s
}

// recordRespond 记录一次回应
func (tg *TimingGate) recordRespond(state *groupGateState) {
	tg.mu.Lock()
	defer tg.mu.Unlock()

	state.lastRespondTime = time.Now()
	state.consecutiveSkips = 0
	state.recentResponds++
	ws := tg.config.TimingGate.RecentWindowSize
	if state.recentResponds > ws*2 {
		state.recentResponds = ws
	}
}

// recordSkip 记录一次跳过
func (tg *TimingGate) recordSkip(state *groupGateState) {
	tg.mu.Lock()
	defer tg.mu.Unlock()
	state.consecutiveSkips++
}

// ResetGroupState 重置指定群的门控状态（例如手动触发回复后）
func (tg *TimingGate) ResetGroupState(groupID string) {
	tg.mu.Lock()
	defer tg.mu.Unlock()
	delete(tg.groupStates, groupID)
}

// CleanupStaleStates 清理长时间未使用的群状态，防止内存泄漏
func (tg *TimingGate) CleanupStaleStates(maxAge time.Duration) {
	tg.mu.Lock()
	defer tg.mu.Unlock()

	now := time.Now()
	for id, state := range tg.groupStates {
		if now.Sub(state.lastRespondTime) > maxAge && state.consecutiveSkips > 50 {
			delete(tg.groupStates, id)
		}
	}
}

// StartPeriodicCleanup 启动定时清理过期群状态，建议每10分钟执行一次
func (tg *TimingGate) StartPeriodicCleanup(interval, maxAge time.Duration) {
	go func() {
		defer func() {
			if r := recover(); r != nil {
				logger.Sugar.Errorw("[PANIC] TimingGate 定期清理崩溃，已恢复", "panic", r)
			}
		}()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for range ticker.C {
			tg.CleanupStaleStates(maxAge)
		}
	}()
}

// ── 规则评估 ──

// fallbackEvaluate 纯规则评估，不再走 LLM 分支
func (tg *TimingGate) fallbackEvaluate(processedMsg *platform.ProcessedMessage) (*TimingGateResult, error) {
	if processedMsg.IsAtMe || processedMsg.IsMentioned {
		return &TimingGateResult{
			ShouldRespond: true,
			Strategy:      GateRespondNow,
			Reason:        "被@或提及",
			Intent:        "mentioned",
			Urgency:       0.95,
			NeedKnowledge: tg.detectKnowledgeNeed(processedMsg.Content),
		}, nil
	}

	if hasQuestion(processedMsg.Content) {
		return &TimingGateResult{
			ShouldRespond: true,
			Strategy:      GateRespondNow,
			Reason:        "检测到提问",
			Intent:        "question",
			NeedTools:     tg.detectToolNeed(processedMsg),
			NeedKnowledge: tg.detectKnowledgeNeed(processedMsg.Content),
			Urgency:       0.9,
		}, nil
	}

	if processedMsg.HasImage && !processedMsg.HasSticker {
		return &TimingGateResult{
			ShouldRespond: true,
			Strategy:      GateRespondNow,
			Reason:        "包含图片",
			Intent:        "question",
			NeedTools:     true,
			Urgency:       0.75,
		}, nil
	}

	if processedMsg.HasSticker {
		return &TimingGateResult{
			ShouldRespond: true,
			Strategy:      GateRespondNow,
			Reason:        "表情包互动",
			Intent:        "emoji_reaction",
			Urgency:       0.5,
		}, nil
	}

	// 标准红包消息（适配器产出的 [红包: ...]/[拼手气红包: ...]/[专属红包: ...]/[口令红包: ...]）
	// 不专门拦截，让机器人正常进入决策回复（道谢/互动）
	if isRedbagMessage(processedMsg.Content) {
		return &TimingGateResult{
			ShouldRespond: true,
			Strategy:      GateRespondNow,
			Reason:        "收到红包",
			Intent:        "redbag",
			Urgency:       0.8,
		}, nil
	}

	contentLen := len([]rune(processedMsg.Content))
	if contentLen >= 8 {
		return &TimingGateResult{
			ShouldRespond: false,
			Strategy:      GateObserve,
			Reason:        "有内容但不确定意图，观望一下",
			Intent:        "statement",
			Urgency:       0.35,
			ObserveCount:  2,
		}, nil
	}

	return &TimingGateResult{
		ShouldRespond: false,
		Strategy:      GateSkip,
		Reason:        "未匹配触发条件",
		Intent:        "statement",
	}, nil
}

// ── 检测函数 ──

// isRedbagMessage 判断是否为适配器产出的标准红包消息。
// 格式：[红包: ...] / [拼手气红包: ...] / [专属红包: ...] / [口令红包: ...]
func isRedbagMessage(content string) bool {
	content = strings.TrimSpace(content)
	return strings.HasPrefix(content, "[") &&
		strings.Contains(content, "红包") &&
		(strings.Contains(content, "红包:") || strings.Contains(content, "红包："))
}

func (tg *TimingGate) detectToolNeed(processedMsg *platform.ProcessedMessage) bool {
	if processedMsg.HasImage && !processedMsg.HasSticker {
		return true
	}
	toolKeywords := []string{"天气", "搜索", "查一下", "帮我查", "帮我搜", "百度", "新闻", "翻译"}
	for _, kw := range toolKeywords {
		if strings.Contains(processedMsg.Content, kw) {
			return true
		}
	}
	return false
}

func (tg *TimingGate) detectKnowledgeNeed(content string) bool {
	knowledgePatterns := []string{
		"是什么", "什么是", "是谁", "谁是",
		"怎么", "如何", "怎样",
		"为什么", "为啥",
		"哪里", "在哪", "什么时候",
		"多少", "哪些", "哪个",
		"教程", "方法", "步骤", "怎么做",
		"定义", "解释", "介绍一下",
		"知道", "了解", "听说过",
		"百科", "维基", "wiki",
	}
	for _, kw := range knowledgePatterns {
		if strings.Contains(content, kw) {
			return true
		}
	}
	if (strings.Contains(content, "?") || strings.Contains(content, "？")) && len([]rune(content)) > 15 {
		return true
	}
	return false
}

func hasQuestion(content string) bool {
	questionKeywords := []string{"?", "？", "什么", "怎么", "如何", "为什么", "吗", "能否", "可以吗", "能不能"}
	for _, keyword := range questionKeywords {
		if strings.Contains(content, keyword) {
			return true
		}
	}
	return false
}

// findSentenceStart 在文本中找到最近的完整句子起始位置
func findSentenceStart(text string) int {
	sentenceDelimiters := []string{"\n", "。", "！", "？", "；"}
	for _, delim := range sentenceDelimiters {
		idx := strings.Index(text, delim)
		if idx >= 0 && idx < 100 {
			return idx + len(delim)
		}
	}
	return 0
}
