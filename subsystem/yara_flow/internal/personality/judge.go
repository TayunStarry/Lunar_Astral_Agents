package personality

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"

	"YaraFlow/internal/llm"
)

// JudgeInput 一次心情判断的输入。
type JudgeInput struct {
	Initiator  string // "user" | "self"
	TargetID   string
	TargetName string
	Scene      string
	Transcript string
	UserText   string
	ReplyText  string
}

// EmotionJudgment 模型给出的六维涨跌、来由与置信度。
type EmotionJudgment struct {
	MoodDelta  float64
	Energy     float64
	Calmness   float64
	Excitement float64
	Curiosity  float64
	Boredom    float64
	Reason     string
	Confidence float64
}

// IsNoop 判断这次变化是否完全为零。
func (j EmotionJudgment) IsNoop() bool {
	return j.MoodDelta == 0 && j.Energy == 0 && j.Calmness == 0 &&
		j.Excitement == 0 && j.Curiosity == 0 && j.Boredom == 0
}

// JudgeEmotion 用一次小模型调用判断这一轮的心情变化。
func JudgeEmotion(provider llm.LLMProvider, in JudgeInput) (*EmotionJudgment, error) {
	if provider == nil {
		return nil, fmt.Errorf("情绪判断模型未配置")
	}

	system := buildJudgeSystem(in)
	user := buildJudgeUser(in)
	raw, err := provider.Chat([]llm.ChatMessage{
		{Role: "system", Content: system},
		{Role: "user", Content: user},
	})
	if err != nil {
		return nil, err
	}
	return ParseEmotionJudgment(raw)
}

func buildJudgeSystem(in JudgeInput) string {
	scene := strings.TrimSpace(in.Scene)
	if scene == "" {
		scene = "聊天"
	}

	var b strings.Builder
	b.WriteString("你是聊天记录里标为 [你] 的那个人。判断这一轮里你的心情和情绪发生了怎样的变化。\n\n")
	b.WriteString("【场景】\n")
	b.WriteString(scene)
	b.WriteString(`

只输出一个 JSON 对象，不要解释、不要 markdown 代码块：
{"mood_delta":0,"dims":{"energy":0,"calmness":0,"excitement":0,"curiosity":0,"boredom":0},"reason":"","confidence":0.7}

规则：
0. 先分清两件事：对方的情绪会影响你，这是应该的，别刻意淡化；但你也有自己的判断和主意，不用等对方点头。两边都要看：对方这一轮怎么了，以及你自己这一轮做了什么、怎么应的。
1. mood_delta 是总心情涨跌，-10..10 的整数；dims 是五根即时情绪的涨跌，同样 -10..10。
2. 心情下降只允许三种原因：心疼对方、担心对方、或者你自己这一轮没做好/说错话（被凶也归入"自己没做好"）。不许因为"对方惹你生气"而降。
3. 普通的好 +1~+4，明显的好 +5~+7，特别大的好事 +8~+10；"对方吃了、睡了、报平安"这类常态给 0~+1。没有明显情绪信号时给 0，不要硬凑。
   - 但对话里只要出现了明确的情绪信号（对方开心/难受/受委屈，或你自己得意/委屈/扫兴），就不要整轮判全 0。
   - 普通夸奖/打招呼：mood_delta +1~+3，excitement +1~+4，energy +1~+2，boredom -2~-4；
   - 明显的好：mood_delta +4~+6，excitement +4~+6，energy +2~+4；
   - 特别大的好事：才给 +7~+10。
   - 活力代表长期精力，普通互动不要给到 +5 以上；兴奋才是即时情绪，可以比活力高一点。
4. 你自己的回复是重要证据：语气、撒娇、念叨、叹气、办成/没办成，都要算进去，不能只看对方说了什么。
5. 聊天记录里：
   - [你] 是你说过的话；
   - [对方] 是你这一轮实际回复的人，是主要依据；
   - [群友] 是群里其他人，只是背景。群友之间互相聊天、互相夸、互相吐槽，不改变你的心情；只有群友直接对你做了什么（夸你、凶你、谢你、向你求助）才算。
   - 分隔线之前的内容只作背景，不要重复计算旧情绪。
6. 六维取向：
   - 被夸、好事、撒娇 → mood_delta（总心情）升、excitement 升、boredom 降；
   - 对方难过/受委屈 → mood_delta 降、calmness 降、excitement 降、boredom 降；
   - 对方生气/吐槽 → excitement 升、calmness 降；
   - 新鲜话题/请教 → curiosity 升、energy 升、boredom 降；
   - 客套/冷场 → boredom 升、calmness 升。
7. reason 只写**本轮最主要的一件事**，两段式、全用过去时：
   - 第一段：只写 [对方] 这一轮做的那一件具体的事，不要把更早的、背景里的事也列进来；
   - 第二段：写你当时的反应，写完就停，不要把之后又发生的事接上去；
   - 不要写"我回复…""我回…"这种描述自己回复动作的句子；
   - 禁止"此刻/现在/正/一直/还"这类把状态延伸到现在的说法，这段会被带到下一轮，写现在时容易和下一句撞上；
   - 别每次都套"踏实/甜/开心/心疼/担心"这几个词，换成有画面感的口语说法；
   - 控制在 15~30 字，不要以逗号结尾；没有变化就留空。
8. reason 里禁止出现群名、昵称、QQ 号、平台名；指对方时写"对方"或"你"，指自己时写"我"；提到第三个人时写他在本轮对话里的称呼，别用"她/他"。
9. confidence 是 0..1：事情和反应都清楚给 0.8~0.95；只能凭语气猜给 0.55~0.75；信息不够给 0.2~0.45。宁可标低——低于 0.5 的来由不会被说出来，只记进时间线。
`)

	if strings.EqualFold(in.Initiator, "self") {
		b.WriteString(`
10. 这一轮不是对方在跟你聊天，是你自己被叫起来干活，或者你自己主动开口。只看你自己说的话（语气、办成没办成、得意/扫兴/委屈），不要把事件文本当成对方的情绪；幅度小一点，mood_delta 一般 -2~+2，自己主动搭话 +1~+4。
`)
	}
	return b.String()
}

func buildJudgeUser(in JudgeInput) string {
	var b strings.Builder
	if strings.TrimSpace(in.Transcript) != "" {
		b.WriteString("【最近聊天记录】\n")
		b.WriteString(in.Transcript)
		b.WriteString("\n\n")
	}
	if strings.TrimSpace(in.UserText) != "" {
		b.WriteString("【这一轮的起点】\n")
		b.WriteString(in.UserText)
		b.WriteString("\n\n")
	}
	b.WriteString("【你这一轮回的是】\n")
	b.WriteString(in.ReplyText)
	b.WriteString("\n\n请按上面的规则判断这一轮的心情变化，只输出 JSON。")
	return b.String()
}

type rawJudgment struct {
	MoodDelta  *float64           `json:"mood_delta"`
	Dims       map[string]float64 `json:"dims"`
	Reason     string             `json:"reason"`
	Confidence *float64           `json:"confidence"`
}

// ParseEmotionJudgment 解析模型输出，容忍 markdown 围栏和前后废话。
func ParseEmotionJudgment(raw string) (*EmotionJudgment, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, fmt.Errorf("情绪判断为空")
	}
	start := strings.Index(s, "{")
	end := strings.LastIndex(s, "}")
	if start < 0 || end <= start {
		return nil, fmt.Errorf("情绪判断不是 JSON: %s", truncateRunes(s, 80))
	}
	var rj rawJudgment
	if err := json.Unmarshal([]byte(s[start:end+1]), &rj); err != nil {
		return nil, fmt.Errorf("解析情绪判断失败: %w", err)
	}

	out := &EmotionJudgment{
		Energy:     roundClamp10(rj.Dims["energy"]),
		Calmness:   roundClamp10(rj.Dims["calmness"]),
		Excitement: roundClamp10(rj.Dims["excitement"]),
		Curiosity:  roundClamp10(rj.Dims["curiosity"]),
		Boredom:    roundClamp10(rj.Dims["boredom"]),
		Reason:     cleanReason(rj.Reason),
		Confidence: 0.6,
	}
	if rj.MoodDelta != nil {
		out.MoodDelta = roundClamp10(*rj.MoodDelta)
	}
	if rj.Confidence != nil {
		out.Confidence = clamp(*rj.Confidence, 0, 1)
	}
	return out, nil
}

func roundClamp10(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return math.Round(clamp(v, -10, 10))
}

// cleanReason 去掉引号/换行和结尾标点，并在 30 字内尽量从标点处截断，
// 避免模型给出一长串概括时被硬切在逗号上。
func cleanReason(s string) string {
	s = strings.TrimSpace(s)
	s = strings.Trim(s, "“”\"'`。，,、；;：:！!？? ")
	s = strings.Join(strings.Fields(s), "")
	r := []rune(s)
	if len(r) > 30 {
		cut := 30
		for i := 29; i >= 12; i-- {
			if strings.ContainsRune("。！？；，", r[i]) {
				cut = i
				break
			}
		}
		s = string(r[:cut])
	}
	return strings.TrimRight(s, "。，,、；;：:！!？? ")
}

func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}
