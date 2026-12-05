package life

// variable.go 生活体系的常量、状态与依赖注入点。

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"LunarSubsystem/LunarHarness/agents/MemoryOrganizer"
	"LunarSubsystem/LunarHarness/engine/bilibili"
	"LunarSubsystem/LunarHarness/engine/wishchain"
)

const (
	// Module 生活体系日志模块名
	Module = "Life"
	// stateFile 生活状态文件（相对 LocalDir）
	stateFile = "database/life/life_state.json"
	// idleActivation 生活激活阈值：空闲满 15 分钟才唤醒一次人格。
	// 判定按墙钟时长表达，具体 Tick 数由 SetTickInterval 按实际 Tick 间隔换算。
	idleActivation = 15 * time.Minute
	// defaultTickInterval 未注入 Tick 间隔时的默认值（与调度器 5Hz 一致）
	defaultTickInterval = 200 * time.Millisecond
	// memoryClusterThreshold 相似条目聚类阈值
	memoryClusterThreshold float32 = 0.90
	// memoryGroupMaxItems 单个合并组的条目上限（限制的是模型输入，不是正文）
	memoryGroupMaxItems = 8
	// biliPullInterval B 站消息中心拉取间隔
	biliPullInterval = 5 * time.Minute
	// biliMaxPages 单次拉取的最大翻页数
	biliMaxPages = 2
	// biliSeenLimit 已处理消息 ID 的保留条数（去重集合，不是正文）
	biliSeenLimit = 200
	// biliRepliedLimit 已回评论坐标的保留条数（去重集合，不是正文）
	biliRepliedLimit = 200
	// biliReplyMaxAttempts 回帖失败的最大尝试次数
	biliReplyMaxAttempts = 3
)

var (
	mu    sync.Mutex
	state = State{Version: 1}
	// tickInterval 当前 Tick 间隔（由人格链在启动时注入，默认按 5Hz 计）
	tickInterval = defaultTickInterval
	// idleThreshold 生活激活阈值（空闲 Tick 数，按 idleActivation 与 tickInterval 换算）
	idleThreshold = int(idleActivation / defaultTickInterval)

	// wishDueHook 到期愿望入队（由 lunar 注入，返回入队条数）
	wishDueHook func() int
	// dialogueRoundsHook 各角色最近若干轮的成对交互（由 lunar 注入）
	dialogueRoundsHook func() []wishchain.Round
	// idleHook 长时间空闲时唤醒一个人格（由 lunar 注入）
	idleHook func(persona string)

	// mergeHook 相似组的模型整理：返回事实条目，或「整组没有可整理正文」的舍弃决定
	mergeHook = func(ctx context.Context, contents []string) (MemoryOrganizer.Result, error) {
		return MemoryOrganizer.Organize(ctx, contents)
	}
	// fitHook 超长整理产物的处理：由记忆整理智能体决定精简还是拆分成多条
	fitHook = func(ctx context.Context, text string, limit int) ([]string, error) {
		return MemoryOrganizer.Fit(ctx, text, limit)
	}

	// biliEnqueueHook 把一条 B 站消息投递给对话者（由 lunar 注入）
	biliEnqueueHook = func(message BiliMessage) bool { return false }
	// biliPullHook 拉取消息中心（测试可替换为确定性桩）
	biliPullHook = pullInbox
	// biliPostHook 发布回帖（测试可替换为记录调用次数的桩）
	biliPostHook = postBiliReply

	// 固定步骤注入点，测试可替换为记录调用顺序的桩
	wishStepHook          = settleWishesStep
	moodStepHook          = updateMoodStep
	affectionStepHook     = updateAffectionStep
	memoryPendingStepHook = mergePendingMemories
	memoryMergeRunHook    = runMemoryBatches
)

// biliSeenSet 把去重列表转成集合。
func biliSeenSetLocked() map[string]bool {
	seen := make(map[string]bool, len(state.BiliSeen))
	for _, id := range state.BiliSeen {
		if id != "" {
			seen[id] = true
		}
	}
	return seen
}

// markBiliSeenLocked 记录已处理的消息 ID，超出上限时丢弃最早的。
func markBiliSeenLocked(id string) {
	if id == "" {
		return
	}
	state.BiliSeen = append(state.BiliSeen, id)
	if len(state.BiliSeen) > biliSeenLimit {
		state.BiliSeen = state.BiliSeen[len(state.BiliSeen)-biliSeenLimit:]
	}
}

// biliUserKey 同一位 B 站用户的去重键：优先用 UID，缺失时退回昵称。
func biliUserKey(mid int64, user string) string {
	if mid > 0 {
		return "mid:" + strconv.FormatInt(mid, 10)
	}
	user = strings.TrimSpace(user)
	if user == "" {
		return ""
	}
	return "name:" + user
}

// biliReplyKey 回帖坐标的去重键。
//
// 以「被回复的那条评论」（parent）为准：同一条评论无论从「回复我的」还是「@我的」
// 通知进来，parent 都指向它，因此只会产生一个键；根评论没有 parent 时退回 root。
func biliReplyKey(target bilibili.ReplyTarget) string {
	if strings.TrimSpace(target.Oid) == "" {
		return ""
	}
	anchor := strings.TrimSpace(target.Parent)
	if anchor == "" {
		anchor = strings.TrimSpace(target.Root)
	}
	if anchor == "" {
		return ""
	}
	return fmt.Sprintf("%s|%d|%s|%s", target.Venue, target.Type, target.Oid, anchor)
}

// biliRepliedSetLocked 已回评论坐标的集合。
func biliRepliedSetLocked() map[string]bool {
	replied := make(map[string]bool, len(state.BiliReplied))
	for _, key := range state.BiliReplied {
		if key != "" {
			replied[key] = true
		}
	}
	return replied
}

// biliPendingSetsLocked 待投递队列里的坐标集合与用户集合（同一用户只排一条）。
func biliPendingSetsLocked() (keys, users map[string]bool) {
	keys = make(map[string]bool, len(state.BiliPending))
	users = make(map[string]bool, len(state.BiliPending))
	for _, pending := range state.BiliPending {
		if key := biliReplyKey(pending.Target); key != "" {
			keys[key] = true
		}
		if userKey := biliUserKey(pending.Mid, ""); userKey != "" {
			users[userKey] = true
		}
	}
	return keys, users
}

// pickBiliCandidates 从一次拉取结果里挑出真正要投递的消息（纯函数，便于测试）。
//
// 过滤顺序：
//  1. 时间水位：早于 watermark 的消息视为已经回应过；
//  2. 消息 ID 去重（seen）；
//  3. 评论坐标去重（已回过 / 已在待投递队列）；
//  4. 同一用户去重：该用户已有待投递消息则跳过；同一批里每位用户只保留最新一条。
//
// seenIDs 是需要记入 BiliSeen 的条目（被去重掉的也要记，避免下次再被翻出来）；
// newest 是本批所有条目的最新时间，用于推进水位。
func pickBiliCandidates(
	fetched []bilibili.InboxMessage,
	seen, replied, pendingKeys, pendingUsers map[string]bool,
	watermark int64,
) (accepted []BiliMessage, seenIDs []string, newest int64) {
	type candidate struct {
		item  bilibili.InboxMessage
		order int
	}
	byUser := make(map[string]candidate, len(fetched))
	order := make([]string, 0, len(fetched))
	appendPlain := func(item bilibili.InboxMessage) {
		// 发言人用消息中心给出的真实昵称；昵称缺失时才退回固定名（无法获取时的兜底）。
		user := strings.TrimSpace(item.User)
		if user == "" {
			user = biliFallbackUser
		}
		accepted = append(accepted, BiliMessage{
			MessageID: item.MessageID,
			Mid:       item.Mid,
			User:      user,
			Body:      strings.TrimSpace(item.Message),
			Target:    replyTargetOf(item),
			Time:      item.Time,
		})
		seenIDs = append(seenIDs, item.MessageID)
	}

	for _, item := range fetched {
		if item.Time > newest {
			newest = item.Time
		}
		if item.MessageID == "" || seen[item.MessageID] {
			continue
		}
		if strings.TrimSpace(item.Message) == "" {
			continue
		}
		// 时间水位：早于已处理最新时间的一律视为已经回应过。
		if watermark > 0 && item.Time > 0 && item.Time < watermark {
			continue
		}
		target := replyTargetOf(item)
		if key := biliReplyKey(target); key != "" && (replied[key] || pendingKeys[key]) {
			seenIDs = append(seenIDs, item.MessageID)
			continue
		}
		userKey := biliUserKey(item.Mid, item.User)
		if userKey == "" {
			appendPlain(item)
			continue
		}
		if pendingUsers[userKey] {
			seenIDs = append(seenIDs, item.MessageID)
			continue
		}
		if prev, ok := byUser[userKey]; ok {
			// 同一批里同一位用户只保留最新的一条，其余记为已处理。
			if prev.item.Time >= item.Time {
				seenIDs = append(seenIDs, item.MessageID)
				continue
			}
			seenIDs = append(seenIDs, prev.item.MessageID)
			byUser[userKey] = candidate{item: item, order: prev.order}
			continue
		}
		byUser[userKey] = candidate{item: item, order: len(order)}
		order = append(order, userKey)
	}
	for _, userKey := range order {
		item := byUser[userKey].item
		appendPlain(item)
	}
	return accepted, seenIDs, newest
}

// markBiliRepliedLocked 记录一条已经成功发布的回帖坐标，超出上限时丢弃最早的。
func markBiliRepliedLocked(key string) {
	if key == "" {
		return
	}
	state.BiliReplied = append(state.BiliReplied, key)
	if len(state.BiliReplied) > biliRepliedLimit {
		state.BiliReplied = state.BiliReplied[len(state.BiliReplied)-biliRepliedLimit:]
	}
}
