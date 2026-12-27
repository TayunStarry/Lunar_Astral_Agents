package emotion

// daily.go 每日心情浮动：每个自然日第一次结算时给两个人格的心情一次小幅随机漂移。
//
// 浮动只改变心情权重与向量，不触碰对话内容与持久化原文；同一天只结算一次，
// 日期写在状态文件的 mood_day 字段。随机源可在测试中替换。

import (
	"fmt"
	"math/rand"
	"strings"
	"time"

	"LunarSubsystem/LunarHarness/engine/logger"
)

func defaultRandFloat() float64 { return rand.Float64() }

func defaultRandInt(n int) int {
	if n <= 0 {
		return 0
	}
	return rand.Intn(n)
}

// IsMoodLabel 判断标签是否属于基础情绪词表。
func IsMoodLabel(label string) bool {
	label = strings.TrimSpace(label)
	for _, name := range labels {
		if name == label {
			return true
		}
	}
	return false
}

// MoodLabels 返回基础情绪词表的副本。
func MoodLabels() []string {
	return append([]string(nil), labels...)
}

// MoodSpeechHint 返回某种心情下自然流露的表达倾向，供生活对话约束语气与反应。
func MoodSpeechHint(label string) string {
	switch strings.TrimSpace(label) {
	case "开心":
		return "语气轻快，愿意主动分享细节，容易笑出来，会顺着好气氛提议下一步"
	case "愤怒":
		return "语速变快、措辞直接，容易反驳、较真或提高音量，但仍要讲得出火气从哪来"
	case "伤心":
		return "话变少、声音低，容易停顿或避开话题，被追问时才慢慢说一点"
	case "好奇":
		return "主动追问细节，想凑近看、动手试，会一直问「为什么」「然后呢」"
	case "无聊":
		return "容易走神、拖着调子抱怨没事做，想找点新鲜事来提神"
	case "失望":
		return "兴致缺缺、短句回应，可能轻轻叹气或说反话，需要具体的转机才缓过来"
	case "厌倦":
		return "敷衍、不想继续当前话题，会直接说想换件事或想休息"
	case "担忧":
		return "反复确认细节，容易往坏处想，会提醒风险或追问是否真的没问题"
	case "恐慌":
		return "语气发紧、急于确认安全或找解决办法，容易打断对方催促"
	case "满足":
		return "放松、慢慢说话，愿意肯定眼前的东西，语气里带着踏实"
	case "遗憾":
		return "语气偏低，常提「要是刚才……就好了」，会回想错过的细节"
	case "焦急":
		return "催促、频繁看时间，想马上行动，容易打断或抢着定方案"
	case "期待":
		return "语气上扬，主动提议下一步，忍不住畅想结果并追问对方想法"
	default:
		return "自然说话，用具体的动作、细节和情绪推动对话"
	}
}

// ApplyDailyDrift 在新的一天为两个人格各施加一次小幅随机心情浮动。
//
// 同一天重复调用直接返回 false；返回 true 表示至少一份心情被推动并已落盘。
func ApplyDailyDrift(now time.Time) bool {
	if now.IsZero() {
		now = time.Now()
	}
	day := now.Format("2006-01-02")

	mu.Lock()
	defer mu.Unlock()
	ensureLoadedLocked()
	if state.MoodDay == day {
		return false
	}
	if !initialized || len(state.BaseVectors) == 0 {
		// 锚点尚未就绪时不标记日期，下一次生活 Tick 再补做当日浮动。
		return false
	}
	state.MoodDay = day

	applied := false
	details := make([]string, 0, len(moodOwners))
	for _, persona := range moodOwners {
		label := labels[moodDriftRandInt(len(labels))]
		span := dailyDriftMax - dailyDriftMin
		strength := dailyDriftMin + moodDriftRandFloat()*span
		if !nudgeMoodLocked(persona, label, strength, "新的一天带来的心情浮动") {
			continue
		}
		applied = true
		details = append(details, fmt.Sprintf("%s→%s(%.2f)", persona, label, strength))
	}
	saveLocked()
	if applied {
		logger.Info(Module, "[情绪] 每日心情浮动：%s，当前=%s", strings.Join(details, " "), moodLabelSummary())
	}
	return applied
}
