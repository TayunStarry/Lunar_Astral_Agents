package personality

import (
	"math"
	"sync"
	"time"
)

// 情绪模型：六个维度各自向基线回落。
//   - Happiness 是"总心情"，慢变量：单轮只吃判定的 1/3，半衰期 3 小时，贴顶/贴底时再减半。
//   - 其余五维是即时情绪：半衰期 90 分钟，双向回稳，避免被连续事件顶死。
//
// 对外字段仍保留原名字，供回复档位、仪表盘和既有测试直接读取。
type EmotionalState struct {
	Happiness  float64
	Energy     float64
	Calmness   float64
	Excitement float64
	Curiosity  float64
	Boredom    float64

	values [6]float64 // 单一事实源；recompute 同步到上面的导出字段

	lastReason     string
	lastConfidence float64
	updatedAt      time.Time
	lastNotedMood  float64 // 上次记过时间线时的总心情
	minor          bool    // 最近一次变化是否小波动
	sinceInject    float64 // 小波动累计幅度（点）
	lastInjectedID int64   // 已注入到哪条时间线记录

	lastUpdate time.Time
	mu         sync.Mutex
}

// 维度下标（与 GetDimensions 的顺序保持一致）。
const (
	idxHappiness = iota
	idxEnergy
	idxCalmness
	idxExcitement
	idxCuriosity
	idxBoredom
)

// baseline 各维度的回落基线。
var baseline = [6]float64{0.7, 0.7, 0.7, 0.5, 0.5, 0.2}

const (
	moodHalfLifeHours = 3.0
	dimHalfLifeHours  = 1.5
	moodDeltaScale    = 1.0 / 3.0

	notedMoodStep        = 0.03
	minorMoodThreshold   = 3.0
	minorDimThreshold    = 5.0
	sinceInjectThreshold = 3.0
)

// DecayNote 一次"自然平复"的记录，供上层写时间线。
type DecayNote struct {
	Mood   float64
	Delta  float64
	Reason string
	At     time.Time
}

// JudgmentOutcome 一次模型判断的实际结果。
type JudgmentOutcome struct {
	Applied   bool
	MoodDelta float64 // 实际总心情变化（0..1）
	Minor     bool
}

func NewEmotionalState() *EmotionalState {
	s := &EmotionalState{
		values:        baseline,
		lastUpdate:    time.Now(),
		updatedAt:     time.Now(),
		lastNotedMood: baseline[idxHappiness],
	}
	s.recompute()
	return s
}

// recompute 把内部 values 同步到导出字段。调用方须已持锁。
func (s *EmotionalState) recompute() {
	s.Happiness = s.values[idxHappiness]
	s.Energy = s.values[idxEnergy]
	s.Calmness = s.values[idxCalmness]
	s.Excitement = s.values[idxExcitement]
	s.Curiosity = s.values[idxCuriosity]
	s.Boredom = s.values[idxBoredom]
}

// decay 按真实经过时间把六维拉回基线；总心情变化超过阈值时返回一条平复记录。
func (s *EmotionalState) decay() *DecayNote {
	now := time.Now()
	elapsed := now.Sub(s.lastUpdate).Seconds()
	s.lastUpdate = now
	if elapsed <= 0 {
		return nil
	}

	hours := elapsed / 3600.0
	for i := range s.values {
		halfLife := dimHalfLifeHours
		if i == idxHappiness {
			halfLife = moodHalfLifeHours
		}
		factor := math.Exp(-math.Ln2 * hours / halfLife)
		s.values[i] = baseline[i] + (s.values[i]-baseline[i])*factor
		s.values[i] = clamp(s.values[i], 0, 1)
	}
	s.recompute()

	delta := s.values[idxHappiness] - s.lastNotedMood
	if math.Abs(delta) < notedMoodStep {
		return nil
	}
	reason := "过了几个钟头，心里那点别扭自己散了，人也松快回来"
	if delta < 0 {
		reason = "过了几个钟头，刚才那点劲儿慢慢淡了，心里回到平常的样子"
	}
	s.lastNotedMood = s.values[idxHappiness]
	s.lastReason = reason
	s.lastConfidence = 1
	s.updatedAt = now
	s.minor = false
	return &DecayNote{Mood: s.values[idxHappiness], Delta: delta, Reason: reason, At: now}
}

// Decay 让情绪随真实时间推进，供后台定时器调用。
func (s *EmotionalState) Decay() *DecayNote {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.decay()
}

// EmotionEffect 一次情绪触发：触发类型 + 强度档位(1轻/2中/3强)。
type EmotionEffect struct {
	Trigger   EmotionTrigger
	Intensity int
}

func intensityMultiplier(intensity int) float64 {
	switch intensity {
	case 1:
		return 0.5
	case 3:
		return 1.5
	default:
		return 1.0
	}
}

// Update 兼容单触发入口（默认中档强度），供既有调用与测试使用。
func (s *EmotionalState) Update(trigger EmotionTrigger) {
	s.UpdateMany([]EmotionEffect{{Trigger: trigger, Intensity: 2}})
}

// UpdateMany 应用一批规则触发。作为模型判断不可用时的兜底路径：
// 总心情仍按 1/3 缩放并走饱和保护，其余五维即时生效。
func (s *EmotionalState) UpdateMany(effects []EmotionEffect) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.decay()

	for _, e := range effects {
		mult := intensityMultiplier(e.Intensity)

		mood := func(points float64) {
			s.applyMoodPoints(points * mult)
		}
		dim := func(idx int, d float64) {
			s.values[idx] = clamp(s.values[idx]+d*mult, 0, 1)
		}

		switch e.Trigger {
		case TriggerPraised:
			mood(8)
			dim(idxExcitement, 0.05)
			dim(idxBoredom, -0.07)
		case TriggerCriticized:
			mood(-10)
			dim(idxCalmness, -0.07)
			dim(idxExcitement, -0.05)
			dim(idxBoredom, -0.03)
		case TriggerThanked:
			mood(6)
			dim(idxBoredom, -0.04)
		case TriggerHappyShare:
			mood(7)
			dim(idxExcitement, 0.06)
			dim(idxCuriosity, 0.05)
			dim(idxBoredom, -0.09)
		case TriggerSadShare:
			mood(-5)
			dim(idxExcitement, -0.05)
			dim(idxCalmness, 0.05)
			dim(idxCuriosity, 0.03)
			dim(idxBoredom, -0.04)
		case TriggerAngryShare:
			mood(-2)
			dim(idxExcitement, 0.04)
			dim(idxCalmness, -0.04)
			dim(idxBoredom, -0.05)
		case TriggerCasualChat:
			mood(2)
			dim(idxCalmness, 0.02)
			dim(idxBoredom, -0.02)
		case TriggerLongSilence:
			dim(idxEnergy, -0.04)
			dim(idxCalmness, 0.04)
			dim(idxBoredom, 0.08)
		case TriggerFrequentChat:
			dim(idxEnergy, -0.02)
			dim(idxExcitement, 0.02)
			dim(idxBoredom, -0.04)
		case TriggerFunnyMessage:
			mood(7)
			dim(idxExcitement, 0.05)
			dim(idxEnergy, 0.03)
			dim(idxBoredom, -0.08)
		case TriggerCuriousAsk:
			dim(idxCuriosity, 0.10)
			dim(idxExcitement, 0.03)
			dim(idxEnergy, 0.04)
			dim(idxBoredom, -0.06)
		case TriggerSmallTalk:
			dim(idxBoredom, 0.05)
			dim(idxCalmness, 0.02)
			dim(idxExcitement, -0.02)
		}
	}

	s.minor = false
	s.lastNotedMood = s.values[idxHappiness]
	s.recompute()
}

// applyMoodPoints 把"点"（-10..10）应用到总心情：1/3 缩放 + 贴顶/贴底减半。
// 返回实际变化量（0..1）。调用方须已持锁。
func (s *EmotionalState) applyMoodPoints(points float64) float64 {
	d := points / 100.0 * moodDeltaScale
	if d > 0 && s.values[idxHappiness] >= 0.85 {
		d *= 0.5
	}
	if d < 0 && s.values[idxHappiness] <= 0.40 {
		d *= 0.5
	}
	before := s.values[idxHappiness]
	s.values[idxHappiness] = clamp(before+d, 0, 1)
	return s.values[idxHappiness] - before
}

// ApplyJudgment 应用模型判断，返回是否真的改变、实际总心情增量和小波动标记。
func (s *EmotionalState) ApplyJudgment(j EmotionJudgment) JudgmentOutcome {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.decay()

	before := s.values[idxHappiness]
	actual := s.applyMoodPoints(j.MoodDelta)

	maxDim := 0.0
	dims := [...]struct {
		idx int
		v   float64
	}{
		{idxEnergy, j.Energy},
		{idxCalmness, j.Calmness},
		{idxExcitement, j.Excitement},
		{idxCuriosity, j.Curiosity},
		{idxBoredom, j.Boredom},
	}
	for _, d := range dims {
		delta := d.v / 100.0
		s.values[d.idx] = clamp(s.values[d.idx]+delta, 0, 1)
		if math.Abs(delta) > maxDim {
			maxDim = math.Abs(delta)
		}
	}
	s.recompute()

	applied := math.Abs(s.values[idxHappiness]-before) > 0 || maxDim > 0
	minor := math.Abs(j.MoodDelta) < minorMoodThreshold && maxDim*100 < minorDimThreshold
	if minor {
		s.sinceInject += math.Abs(j.MoodDelta)
		if s.sinceInject >= sinceInjectThreshold {
			minor = false
		}
	}
	s.minor = minor
	s.lastNotedMood = s.values[idxHappiness]
	s.updatedAt = time.Now()

	return JudgmentOutcome{Applied: applied, MoodDelta: actual, Minor: minor}
}

// SetLastReason 记录最近一次来由，供注入与仪表盘使用。
func (s *EmotionalState) SetLastReason(reason string, confidence float64, at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastReason = reason
	s.lastConfidence = clamp(confidence, 0, 1)
	if at.IsZero() {
		at = time.Now()
	}
	s.updatedAt = at
}

// LastReason 返回最近一次来由、置信度与更新时间。
func (s *EmotionalState) LastReason() (string, float64, time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastReason, s.lastConfidence, s.updatedAt
}

// MarkInjected 记录某条时间线已注入，并清空小波动累计。
func (s *EmotionalState) MarkInjected(id int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastInjectedID = id
	s.sinceInject = 0
}

// LastInjectedID 返回已注入的时间线记录 ID。
func (s *EmotionalState) LastInjectedID() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastInjectedID
}

// Meta 返回平复记账水位、小波动累计与最近一次是否小波动。
func (s *EmotionalState) Meta() (lastNotedMood, sinceInject float64, minor bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastNotedMood, s.sinceInject, s.minor
}

func (s *EmotionalState) MoodLabel() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.moodLabel()
}

// Apply 覆盖当前情绪并回调衰减基准时间，用于启动时读回跨会话状态。
func (s *EmotionalState) Apply(happiness, energy, calmness, excitement, curiosity, boredom float64, lastUpdate time.Time, reason string, confidence, lastNotedMood, sinceInject float64, lastInjectedID int64) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.values = [6]float64{happiness, energy, calmness, excitement, curiosity, boredom}
	for i := range s.values {
		s.values[i] = clamp(s.values[i], 0, 1)
	}
	s.lastReason = reason
	s.lastConfidence = clamp(confidence, 0, 1)
	s.lastNotedMood = lastNotedMood
	if s.lastNotedMood == 0 {
		s.lastNotedMood = s.values[idxHappiness]
	}
	s.sinceInject = sinceInject
	s.lastInjectedID = lastInjectedID
	s.updatedAt = time.Now()
	if !lastUpdate.IsZero() {
		s.lastUpdate = lastUpdate
		s.updatedAt = lastUpdate
	}
	s.recompute()
}

// GetDimensions 返回当前各维度值，供外部根据情绪选择风格。
func (s *EmotionalState) GetDimensions() (happiness, energy, excitement, calmness, boredom, curiosity float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.Happiness, s.Energy, s.Excitement, s.Calmness, s.Boredom, s.Curiosity
}

// GetBase 返回当前六维值（持久化用）。保留旧名字，避免调用方大改。
func (s *EmotionalState) GetBase() (happiness, energy, calmness, excitement, curiosity, boredom float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.values[idxHappiness], s.values[idxEnergy], s.values[idxCalmness], s.values[idxExcitement], s.values[idxCuriosity], s.values[idxBoredom]
}

func (s *EmotionalState) moodLabel() string {
	h := s.Happiness
	e := s.Energy
	c := s.Calmness
	cu := s.Curiosity
	b := s.Boredom

	if h > 0.8 && e > 0.7 {
		return "开心兴奋"
	}
	if h > 0.7 {
		return "愉快轻松"
	}
	if cu > 0.75 {
		return "好奇感兴趣"
	}
	if b > 0.7 {
		return "无聊发呆"
	}
	if h < 0.3 {
		return "有点低落"
	}
	if e < 0.3 {
		return "有些疲惫"
	}
	if c < 0.4 {
		return "不太淡定"
	}
	if h > 0.5 && cu > 0.6 {
		return "有点得意"
	}
	return "平静自然"
}

// MoodDirection 返回当前情绪的三值分类：positive / negative / neutral。
func (s *EmotionalState) MoodDirection() string {
	s.mu.Lock()
	defer s.mu.Unlock()

	h := s.Happiness
	e := s.Energy
	if h > 0.65 && e > 0.4 {
		return "positive"
	}
	if h < 0.35 {
		return "negative"
	}
	return "neutral"
}

type EmotionTrigger int

// 触发类型按"对方流露的情绪信号"分类，不按话题。
const (
	TriggerPraised      EmotionTrigger = iota // 被夸/被认可
	TriggerCriticized                         // 被骂/被攻击
	TriggerThanked                            // 被道谢
	TriggerHappyShare                         // 对方分享好消息/成就
	TriggerSadShare                           // 对方倾诉难过/坏消息
	TriggerAngryShare                         // 对方愤怒/吐槽
	TriggerFunnyMessage                       // 对方说了好笑/逗笑的
	TriggerLongSilence                        // 长时间冷场（时间驱动）
	TriggerFrequentChat                       // 高频闲聊（频率驱动）
	TriggerCasualChat                         // 其余一般闲聊兜底
	TriggerCuriousAsk                         // 对方抛出新鲜话题/请教深挖
	TriggerSmallTalk                          // 对方客套寒暄/机械应答
)

func clamp(v, lo, hi float64) float64 {
	return math.Max(lo, math.Min(hi, v))
}
