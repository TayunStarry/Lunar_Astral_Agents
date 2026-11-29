package wishchain

// mood.go 心情生命周期：锚点初始化、快照、按最近 5 轮对话更新、愿望联动偏移。
//
// 心情是人格属性：两个人格各有一份（见 moodOwners），互不覆盖；
// 愿望、态度与联动记录仍是全库共享的一份，共享事件会同时推动两份心情。

import (
	"context"
	"fmt"
	"maps"
	"strings"
	"time"

	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/console/logger"
)

// Init 初始化心情与态度锚点；失败不阻塞愿望读写，下一次更新会重试。
func Init(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	mu.Lock()
	ensureLoadedLocked()
	ready := initialized
	mu.Unlock()
	if ready {
		logger.Info(Module, "[心愿] 已恢复，当前心情=%s", moodLabelSummary())
		return nil
	}
	return initializeAnchors(ctx)
}

// SnapshotMood 返回指定人格的只读心情快照；未初始化时返回兜底「开心」。
func SnapshotMood(persona string) MoodSnapshot {
	mu.Lock()
	defer mu.Unlock()
	ensureLoadedLocked()
	mood := moodLocked(persona)
	label := mood.Label
	if label == "" {
		label = defaultLabel
	}
	weights := make(map[string]float64, len(mood.Weights))
	maps.Copy(weights, mood.Weights)
	return MoodSnapshot{Label: label, Weights: weights, Vector: append([]float32(nil), mood.Vector...)}
}

// UpdateMoodFromRounds 用最近 5 轮「用户发言 + 人格回应」更新对应人格的心情。
//
// 轮次按回应所属人格分组，各人格只吃自己的那几轮；窗口最新一轮没有前移时直接跳过，
// 避免每轮生活 Tick 重复嵌入同一段内容。
func UpdateMoodFromRounds(ctx context.Context, rounds []Round) error {
	grouped := make(map[string][]Round, len(moodOwners))
	for _, round := range rounds {
		persona := strings.TrimSpace(round.Persona)
		if persona == "" {
			persona = moodOwners[0]
		}
		grouped[persona] = append(grouped[persona], round)
	}
	for _, persona := range moodOwners {
		segment := lastMoodRounds(grouped[persona], moodRoundWindow)
		if len(segment) == 0 {
			continue
		}
		key := strings.TrimSpace(segment[len(segment)-1].Key)
		if key == "" {
			last := segment[len(segment)-1]
			key = last.UserText + "\x00" + last.ReplyText
		}
		mu.Lock()
		if key == lastMoodWindowKeys[persona] {
			mu.Unlock()
			continue
		}
		mu.Unlock()
		if err := updateMoodText(ctx, persona, joinRounds(segment)); err != nil {
			return err
		}
		mu.Lock()
		lastMoodWindowKeys[persona] = key
		mu.Unlock()
	}
	return nil
}

// NudgeMood 把指定人格的心情朝指定锚点偏移；返回是否实际施加。
func NudgeMood(persona, label string, strength float64) bool {
	persona = strings.TrimSpace(persona)
	if persona == "" {
		persona = moodOwners[0]
	}
	label, strength, ok := normalizeNudge(label, strength)
	if !ok {
		return false
	}
	mu.Lock()
	defer mu.Unlock()
	ensureLoadedLocked()
	if !nudgeMoodLocked(persona, label, strength) {
		return false
	}
	saveLocked()
	logger.Info(Module, "[心愿] %s 的心情向「%s」偏移 %.2f，当前=%s",
		persona, label, strength, moodLocked(persona).Label)
	return true
}

// NudgeAllMoods 把两个人格各自的心情朝同一锚点偏移；返回是否至少有一份被推动。
//
// 愿望结算与机制联动这类共享事件走这里，保证两份心情都被同一个事实推动。
func NudgeAllMoods(label string, strength float64) bool {
	label, strength, ok := normalizeNudge(label, strength)
	if !ok {
		return false
	}
	mu.Lock()
	defer mu.Unlock()
	ensureLoadedLocked()
	applied := false
	for _, persona := range moodOwners {
		if nudgeMoodLocked(persona, label, strength) {
			applied = true
		}
	}
	if applied {
		saveLocked()
		logger.Info(Module, "[心愿] 两份心情向「%s」偏移 %.2f，当前=%s", label, strength, moodLabelSummary())
	}
	return applied
}

// normalizeNudge 校验并收敛一次偏移的入参。
func normalizeNudge(label string, strength float64) (string, float64, bool) {
	label = strings.TrimSpace(label)
	if label == "" || strength <= 0 {
		return "", 0, false
	}
	if strength > 1 {
		strength = 1
	}
	return label, strength, true
}

// nudgeMoodLocked 单人份的心情偏移实现（调用方需持有锁，并按需 saveLocked）。
func nudgeMoodLocked(persona, label string, strength float64) bool {
	mood := moodLocked(persona)
	target := mood.Base[label]
	if len(target) == 0 {
		return false
	}
	current := mood.Vector
	next := normalize(lerp(current, target, 1-strength))
	weights := make(map[string]float64, len(labels))
	for _, name := range labels {
		weights[name] = mood.Weights[name] * (1 - strength)
	}
	weights[label] += strength
	// 归一化，保证权重总和恒为 1。
	var sum float64
	for _, weight := range weights {
		sum += weight
	}
	if sum > 0 {
		for name := range weights {
			weights[name] /= sum
		}
	}
	mood.Vector = next
	mood.Weights = weights
	mood.Label = dominantLabel(weights, labels, label)
	mood.UpdatedAt = time.Now().Unix()
	return true
}

// updateMoodText 用文本嵌入计算目标情绪并融入指定人格的心情。
func updateMoodText(ctx context.Context, persona, text string) error {
	if err := initializeAnchors(ctx); err != nil {
		return err
	}
	mu.Lock()
	mood := moodLocked(persona)
	base := copyBase(mood.Base)
	current := append([]float32(nil), mood.Vector...)
	mu.Unlock()
	if len(base) == 0 {
		return fmt.Errorf("基础情绪向量为空")
	}

	vecs, err := embedDocumentsHook(ctx, []string{text})
	if err != nil {
		return fmt.Errorf("计算发言嵌入失败: %w", err)
	}
	if len(vecs) == 0 {
		return fmt.Errorf("发言嵌入为空")
	}
	utterance := vecs[0]
	sims := make([]float64, len(labels))
	for i, label := range labels {
		sims[i] = cosine(utterance, base[label])
	}
	probs := softmax(sims, currentMoodTemperature, moodTemperature)
	target := weightedVector(base, probs, labels)
	if len(target) == 0 {
		return fmt.Errorf("基础情绪向量为空")
	}
	next := normalize(lerp(current, target, currentMoodAlpha))
	weights := make(map[string]float64, len(labels))
	for i, label := range labels {
		weights[label] = probs[i]
	}
	label := dominantLabel(weights, labels, defaultLabel)

	mu.Lock()
	mood = moodLocked(persona)
	mood.Vector = next
	mood.Weights = weights
	mood.Label = label
	mood.UpdatedAt = time.Now().Unix()
	saveLocked()
	mu.Unlock()
	logger.Info(Module, "[心愿] %s 的心情更新完成，标签=%s", persona, label)
	return nil
}

// initializeAnchors 计算心情基础情绪与态度两极锚点的嵌入向量。
func initializeAnchors(ctx context.Context) error {
	initMu.Lock()
	defer initMu.Unlock()

	mu.Lock()
	ensureLoadedLocked()
	if initialized {
		mu.Unlock()
		return nil
	}
	mu.Unlock()

	initCtx := ctx
	var cancel context.CancelFunc
	if _, ok := ctx.Deadline(); !ok {
		initCtx, cancel = context.WithTimeout(ctx, initTimeoutSeconds*time.Second)
		defer cancel()
	}
	names := attitudeAnchorNames()
	texts := make([]string, 0, len(labels)+len(names))
	texts = append(texts, labels...)
	texts = append(texts, attitudeAnchorTexts(names)...)
	vecs, err := embedDocumentsHook(initCtx, texts)
	if err != nil {
		markFallbackMood()
		return fmt.Errorf("计算心情 / 态度锚点嵌入失败: %w", err)
	}
	if len(vecs) != len(texts) {
		markFallbackMood()
		return fmt.Errorf("锚点嵌入数量不匹配: 期望 %d, 实际 %d", len(texts), len(vecs))
	}
	dim := len(vecs[0])
	if dim == 0 {
		markFallbackMood()
		return fmt.Errorf("锚点嵌入为空")
	}

	base := make(map[string][]float32, len(labels))
	for i, label := range labels {
		if len(vecs[i]) != dim {
			markFallbackMood()
			return fmt.Errorf("基础情绪「%s」向量维度不一致", label)
		}
		base[label] = normalize(vecs[i])
	}
	anchors := make(map[string][]float32, len(names))
	for i, name := range names {
		vec := vecs[len(labels)+i]
		if len(vec) != dim {
			markFallbackMood()
			return fmt.Errorf("态度锚点「%s」向量维度不一致", name)
		}
		anchors[name] = normalize(vec)
	}

	mu.Lock()
	defer mu.Unlock()
	state.Model = config.AgentEmbeddingModel
	state.Dim = dim
	if state.Moods == nil {
		state.Moods = make(map[string]*MoodState, len(moodOwners))
	}
	for _, persona := range moodOwners {
		weights := make(map[string]float64, len(labels))
		if previous := state.Moods[persona]; previous != nil && len(previous.Weights) == len(labels) && len(previous.Vector) == dim {
			maps.Copy(weights, previous.Weights)
		} else {
			// 初始权重偏向开心：开心 70%，其余锚点均分剩下的 30%。
			for i, label := range labels {
				if i == 0 {
					weights[label] = 0.70
					continue
				}
				weights[label] = 0.30 / float64(len(labels)-1)
			}
		}
		weightList := make([]float64, len(labels))
		for i, label := range labels {
			weightList[i] = weights[label]
		}
		state.Moods[persona] = &MoodState{
			Base:      copyBase(base),
			Vector:    normalize(weightedVector(base, weightList, labels)),
			Weights:   weights,
			Label:     dominantLabel(weights, labels, defaultLabel),
			UpdatedAt: time.Now().Unix(),
		}
	}
	state.Attitude.Anchors = anchors
	state.Attitude.UpdatedAt = time.Now().Unix()
	initialized = true
	saveLocked()
	logger.Info(Module, "[心愿] 锚点初始化完成，维度=%d，心情=%s", dim, moodLabelSummary())
	return nil
}

// moodLocked 取出指定人格的心情状态；缺失时就地补一条兜底记录。
//
// 基础情绪锚点是模型指纹的纯函数，可直接从已有人格的心情里复制，不必重新嵌入。
func moodLocked(persona string) *MoodState {
	if persona == "" {
		persona = moodOwners[0]
	}
	if state.Moods == nil {
		state.Moods = make(map[string]*MoodState, len(moodOwners))
	}
	if mood, ok := state.Moods[persona]; ok && mood != nil {
		return mood
	}
	mood := &MoodState{}
	for _, candidate := range state.Moods {
		if candidate != nil && len(candidate.Base) > 0 {
			mood.Base = candidate.Base
			mood.Vector = candidate.Vector
			mood.Weights = candidate.Weights
			break
		}
	}
	if mood.Label == "" {
		mood.Label = defaultLabel
	}
	state.Moods[persona] = mood
	return mood
}

// moodLabelSummary 两个人格的心情标签摘要（日志用）。
func moodLabelSummary() string {
	parts := make([]string, 0, len(moodOwners))
	for _, persona := range moodOwners {
		label := defaultLabel
		if mood := state.Moods[persona]; mood != nil && mood.Label != "" {
			label = mood.Label
		}
		parts = append(parts, persona+"="+label)
	}
	return strings.Join(parts, " ")
}

// markFallbackMood 嵌入不可用时至少给出兜底标签，愿望仍可正常读写。
func markFallbackMood() {
	mu.Lock()
	defer mu.Unlock()
	for _, persona := range moodOwners {
		mood := moodLocked(persona)
		if mood.Label == "" {
			mood.Label = defaultLabel
		}
	}
}

// lastMoodRounds 取最近 window 轮有效交互。
func lastMoodRounds(rounds []Round, window int) []Round {
	valid := make([]Round, 0, len(rounds))
	for _, round := range rounds {
		userText := strings.TrimSpace(round.UserText)
		replyText := strings.TrimSpace(round.ReplyText)
		if userText == "" && replyText == "" {
			continue
		}
		valid = append(valid, Round{
			Key:       round.Key,
			UserName:  round.UserName,
			UserText:  userText,
			ReplyText: replyText,
			Persona:   round.Persona,
		})
	}
	if len(valid) > window {
		valid = valid[len(valid)-window:]
	}
	return valid
}

// joinRounds 把窗口内的成对交互拼成一段用于嵌入的文本。
func joinRounds(rounds []Round) string {
	var builder strings.Builder
	for _, round := range rounds {
		if round.UserText != "" {
			builder.WriteString(round.UserText)
			builder.WriteString("\n")
		}
		if round.ReplyText != "" {
			builder.WriteString(round.ReplyText)
			builder.WriteString("\n")
		}
	}
	return strings.TrimSpace(builder.String())
}
