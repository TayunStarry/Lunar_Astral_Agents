package processor

import (
	"math"
	"math/rand"
	"regexp"
	"strings"
	"sync"

	"YaraFlow/internal/config"
	"YaraFlow/internal/platform"
)

const (
	// 连续未回复每多一轮加 0.02，最多加 0.15。
	silenceBonusStep = 0.02
	silenceBonusCap  = 0.15
)

// ReplyStats 是触发率计算需要的近期会话统计。
type ReplyStats struct {
	RecentSelfRatio float64 // 最近 5 分钟内机器人发言占全部消息的比例
}

type TriggerController struct {
	config *config.Config
	mu     sync.Mutex

	// selfBonusFn 返回语瞳当前情绪对触发率的偏移（-0.15..+0.15）。传 nil 表示关闭。
	selfBonusFn func() float64

	// replyStatsFn 返回指定会话的近期统计，没有会话时返回零值。
	replyStatsFn func(groupID, senderID string) ReplyStats

	// silenceStreak 按会话记录连续未回复的轮数，回复后清零。
	silenceStreak map[string]int
}

func NewTriggerController(cfg *config.Config) *TriggerController {
	return &TriggerController{
		config:        cfg,
		silenceStreak: make(map[string]int),
	}
}

// triggerSessionKey 群聊按群聚合，私聊按用户聚合，与群处理器的会话划分保持一致。
func triggerSessionKey(groupID, senderID string) string {
	if gid := strings.TrimSpace(groupID); gid != "" {
		return "group:" + gid
	}
	return "private:" + senderID
}

// RecordReply 记录该会话已经回复，连续未回复计数清零。
func (tc *TriggerController) RecordReply(groupID, senderID string) {
	tc.mu.Lock()
	defer tc.mu.Unlock()
	delete(tc.silenceStreak, triggerSessionKey(groupID, senderID))
}

// RecordSilence 记录该会话本轮没有回复，连续未回复计数 +1。
// 自动回复关闭或要求必须@时不累计。
func (tc *TriggerController) RecordSilence(groupID, senderID string) {
	tc.mu.Lock()
	defer tc.mu.Unlock()
	if !tc.config.Trigger.AutoReply || tc.config.Trigger.RequireMention {
		return
	}
	tc.silenceStreak[triggerSessionKey(groupID, senderID)]++
}

// SetSelfBonus 注入语瞳情绪对触发率的偏移来源。
func (tc *TriggerController) SetSelfBonus(fn func() float64) {
	tc.mu.Lock()
	defer tc.mu.Unlock()
	tc.selfBonusFn = fn
}

// SetReplyStats 注入会话近期统计的读取函数。传 nil 表示不参与计算。
func (tc *TriggerController) SetReplyStats(fn func(groupID, senderID string) ReplyStats) {
	tc.mu.Lock()
	defer tc.mu.Unlock()
	tc.replyStatsFn = fn
}

type TriggerResult struct {
	ShouldReply bool
	Reason      string
	ForceReply  bool
}

func (tc *TriggerController) CheckTrigger(processedMsg *platform.ProcessedMessage) *TriggerResult {
	return tc.checkTrigger(processedMsg, true)
}

// CheckForcedTrigger 只检查必回复条件，不做基础概率抽样。
// 用于批处理中查看前面消息是否 @ 或提及了机器人。
func (tc *TriggerController) CheckForcedTrigger(processedMsg *platform.ProcessedMessage) *TriggerResult {
	return tc.checkTrigger(processedMsg, false)
}

func (tc *TriggerController) checkTrigger(processedMsg *platform.ProcessedMessage, allowFrequency bool) *TriggerResult {
	tc.mu.Lock()
	defer tc.mu.Unlock()

	result := &TriggerResult{
		ShouldReply: false,
		ForceReply:  false,
	}

	if !tc.config.Trigger.AutoReply {
		result.Reason = "自动回复已禁用"
		return result
	}

	// 系统内部事件（如异步下载失败通知）始终触发回复
	if processedMsg.OriginalMessage.IsSystemEvent {
		result.ShouldReply = true
		result.ForceReply = true
		result.Reason = "系统事件必触发"
		return result
	}

	// 私聊没有群聊的插话判断，直接回复。
	if strings.TrimSpace(processedMsg.OriginalMessage.GroupID) == "" {
		result.ShouldReply = true
		result.ForceReply = true
		result.Reason = "私聊必回复"
		return result
	}

	// 批内前面的消息已经命中必回复条件，整批按命中处理。
	if processedMsg.OriginalMessage.BatchMentioned {
		result.ShouldReply = true
		result.ForceReply = true
		result.Reason = "批内消息命中触发条件"
		return result
	}

	if processedMsg.IsAtMe && tc.config.Trigger.AtReply {
		result.ShouldReply = true
		result.ForceReply = true
		result.Reason = "@必回复已开启"
		return result
	}

	if tc.config.Trigger.MentionReply && (processedMsg.IsMentioned || tc.containsMention(processedMsg.Content)) {
		result.ShouldReply = true
		result.ForceReply = true
		result.Reason = "提及必回复已开启，检测到昵称或别名"
		return result
	}

	if tc.config.Trigger.RequireMention && !processedMsg.IsAtMe && !processedMsg.IsMentioned {
		result.Reason = "需要@或提及才能触发"
		return result
	}

	if allowFrequency && tc.shouldReplyByFrequency(processedMsg) {
		result.ShouldReply = true
		result.ForceReply = false
		result.Reason = "基础触发率命中"
		return result
	}

	result.Reason = "未触发回复"
	return result
}

func (tc *TriggerController) containsMention(content string) bool {
	if content == "" {
		return false
	}

	lowerContent := strings.ToLower(content)

	nickname := tc.config.Bot.Nickname
	if nickname != "" && strings.Contains(lowerContent, strings.ToLower(nickname)) {
		return true
	}

	for _, alias := range tc.config.Bot.Aliases {
		if alias != "" && strings.Contains(lowerContent, strings.ToLower(alias)) {
			return true
		}
	}

	return false
}

func (tc *TriggerController) shouldReplyByFrequency(processedMsg *platform.ProcessedMessage) bool {
	baseProb := tc.config.Trigger.BaseFrequency
	if baseProb <= 0 {
		return false
	}

	// 基础频率上叠加消息特征、近期自身发言占比、连续未回复和情绪偏移。
	adjustedProb := baseProb

	if hasQuestionMark(processedMsg.Content) || processedMsg.OriginalMessage.BatchQuestion {
		adjustedProb += 0.10
	}
	if len(processedMsg.MentionedUsers) > 0 && tc.mentionsOther(processedMsg) {
		adjustedProb -= 0.25
	}
	// 纯表情保留基础概率，交给 Timing Gate 决定是否互动；纯媒体消息降低概率。
	if placeholderOnly(processedMsg) && !processedMsg.IsPureEmoji {
		adjustedProb -= 0.23
	}

	pending := processedMsg.OriginalMessage.UnreadCount
	if pending < 1 {
		pending = 1
	}
	adjustedProb += math.Min(float64(pending)*0.02, 0.30)

	if tc.replyStatsFn != nil {
		stats := tc.replyStatsFn(processedMsg.OriginalMessage.GroupID, processedMsg.OriginalMessage.SenderID)
		ratio := math.Min(math.Max(stats.RecentSelfRatio, 0), 1)
		adjustedProb += ratio * 0.15
	}

	// 连续多轮没有回复时逐步抬高触发率，回复后清零。
	streak := tc.silenceStreak[triggerSessionKey(processedMsg.OriginalMessage.GroupID, processedMsg.OriginalMessage.SenderID)]
	if streak > 0 {
		adjustedProb += math.Min(float64(streak)*silenceBonusStep, silenceBonusCap)
	}

	// 语瞳自己的情绪影响触发率：低落/无聊时提高，疲惫/焦躁时降低。
	if tc.selfBonusFn != nil {
		if selfBonus := tc.selfBonusFn(); selfBonus != 0 {
			adjustedProb += selfBonus
		}
	}
	if adjustedProb > 0.85 {
		adjustedProb = 0.85
	}
	if adjustedProb < 0 {
		adjustedProb = 0
	}

	return rand.Float64() < adjustedProb
}

// mentionsOther 判断消息是否 @ 了机器人以外的用户。
func (tc *TriggerController) mentionsOther(processedMsg *platform.ProcessedMessage) bool {
	botQQ := strings.TrimSpace(tc.config.Bot.QQ)
	for _, uid := range processedMsg.MentionedUsers {
		uid = strings.TrimSpace(uid)
		if uid == "" || (botQQ != "" && uid == botQQ) {
			continue
		}
		return true
	}
	return false
}

var mediaPlaceholderRe = regexp.MustCompile(`\[[^\]]*\]`)

// hasQuestionMark 判断文本是否包含问号。
func hasQuestionMark(content string) bool {
	return strings.Contains(content, "?") || strings.Contains(content, "？")
}

// placeholderOnly 判断消息是否只有媒体占位或表情，没有可读文字。
func placeholderOnly(processedMsg *platform.ProcessedMessage) bool {
	if processedMsg.IsPureEmoji {
		return true
	}
	if strings.TrimSpace(mediaPlaceholderRe.ReplaceAllString(processedMsg.Content, "")) != "" {
		return false
	}
	return processedMsg.HasImage ||
		processedMsg.HasSticker ||
		processedMsg.HasVoice ||
		processedMsg.OriginalMessage.HasFileShare
}

func (tc *TriggerController) ReloadConfig() {
	tc.config = &config.AppConfig
}
