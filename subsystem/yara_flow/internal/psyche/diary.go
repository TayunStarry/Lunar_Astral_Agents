package psyche

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"YaraFlow/internal/config"
	"YaraFlow/internal/llm"
	"YaraFlow/internal/logger"
	"YaraFlow/internal/memory"
)

// diaryJSONSchema 是写日记的输出契约；首次生成和修复重问共用同一份。
const diaryJSONSchema = `只输出 JSON：{"content":"...","mood":"...","reflections":["..."]}，不要代码块、不要解释。`

// Diarist 把一天攒下来的念头压成一篇第一人称日记。
type Diarist struct {
	llm  llm.LLMProvider
	nick string
}

func NewDiarist(provider llm.LLMProvider) *Diarist {
	nick := strings.TrimSpace(config.AppConfig.Bot.Nickname)
	if nick == "" {
		nick = "语瞳"
	}
	return &Diarist{llm: provider, nick: nick}
}

// Write 生成日记正文、心情小结和 1-3 条反思。
func (d *Diarist) Write(ctx context.Context, st State, thoughts []Thought, details []LifeDetail, now time.Time) (*DiaryResult, error) {
	if d.llm == nil {
		return nil, fmt.Errorf("没有配置思考模型")
	}

	persona := strings.TrimSpace(config.AppConfig.Personality.BaseIdentity)
	if persona == "" {
		persona = fmt.Sprintf("你是%s，一个有自己的生活、自己想法的人。", d.nick)
	}

	system := fmt.Sprintf(`%s

你在给自己写今天的日记。
用第一人称写一篇今天的日记，200-400 字，口语，像自己跟自己说话。

规则：
- 只写今天真实发生过的事（看过的视频、冒出来的念头、群里的片段），不要编造没发生的事；
- 可以有自己的情绪和判断，但不要写成总结报告，也不要分点；
- 不要提到"系统""任务""工具""模型""prompt"这些词；
- 不要写具体文件路径、Cookie、别人的隐私；
- 最后给一句今天的心情，再给 1-3 条对自己的小结（每条不超过 60 字）。

%s`, persona, diaryJSONSchema)

	var lines []string
	lines = append(lines, fmt.Sprintf("现在时间：%s", now.Format("2006-01-02 15:04")))
	lines = append(lines, fmt.Sprintf("当前驱力：无聊 %.0f%% / 好奇 %.0f%% / 社交 %.0f%% / 表达 %.0f%% / 精力 %.0f%%",
		st.Boredom*100, st.Curiosity*100, st.Social*100, st.Expression*100, st.Energy*100))

	if len(details) > 0 {
		var ds []string
		for _, d := range details {
			if c := cleanText(d.Summary, 120); c != "" {
				line := fmt.Sprintf("· 《%s》：%s", cleanText(d.Title, 40), c)
				if len(d.KeyPoints) > 0 {
					var kp []string
					for _, p := range d.KeyPoints {
						if s := cleanText(p, 25); s != "" {
							kp = append(kp, s)
						}
						if len(kp) >= 3 {
							break
						}
					}
					if len(kp) > 0 {
						line += "（要点：" + strings.Join(kp, "；") + "）"
					}
				}
				if d.NotePath != "" {
					line += "（顺手记了一份笔记）"
				}
				ds = append(ds, line)
			}
			if len(ds) >= 5 {
				break
			}
		}
		if len(ds) > 0 {
			lines = append(lines, "今天看过的/查过的：\n"+strings.Join(ds, "\n"))
		}
	}

	var items []string
	for _, th := range thoughts {
		c := cleanText(th.Content, 100)
		if c == "" {
			continue
		}
		items = append(items, fmt.Sprintf("· [%s] %s", thoughtKindCN(th.Kind), c))
		if len(items) >= 40 {
			break
		}
	}
	if len(items) == 0 {
		items = append(items, "· 今天没留下什么特别的想法。")
	}
	lines = append(lines, "今天攒下来的念头：\n"+strings.Join(items, "\n"))

	user := strings.Join(lines, "\n")

	resp, err := d.llm.ChatEx([]llm.ChatMessage{
		{Role: "system", Content: system},
		{Role: "user", Content: user},
	})
	if err != nil {
		return nil, err
	}
	tokens := 0
	content := ""
	if resp != nil {
		tokens = resp.PromptTokens + resp.CompletionTokens
		content = resp.Content
	}

	res, ok := parseDiaryJSON(content)
	if !ok {
		logger.Sugar.Warnw("[心灵] 日记输出无法解析，重问一次", "raw", truncateRunes(content, 600))
		repaired, repairTokens, repairErr := d.repairDiary(content)
		tokens += repairTokens
		switch {
		case repairErr == nil && repaired != nil:
			res = repaired
		default:
			// 模型坚持不按 JSON 输出时，纯文本本身仍然是一篇日记；
			// 只有看起来像坏 JSON 的才放弃，避免把半截 JSON 存成日记。
			if text := diaryPlainText(content); text != "" {
				res = &DiaryResult{Diary: Diary{Content: text}}
			} else {
				return nil, fmt.Errorf("日记 JSON 解析失败")
			}
		}
	}
	res.Tokens = tokens
	return res, nil
}

// repairDiary 把上一次的坏输出原样带回给模型，要求它只做 JSON 改写。
func (d *Diarist) repairDiary(previous string) (*DiaryResult, int, error) {
	resp, err := d.llm.ChatEx([]llm.ChatMessage{
		{Role: "system", Content: "把用户给的日记输出改写成约定 JSON，只输出 JSON，不要解释。"},
		{Role: "user", Content: diaryJSONSchema + "\n\n上一次输出：\n" + truncateRunes(previous, 4000)},
	})
	if err != nil {
		return nil, 0, err
	}
	if resp == nil {
		return nil, 0, fmt.Errorf("修复重问没有返回内容")
	}
	tokens := resp.PromptTokens + resp.CompletionTokens
	res, ok := parseDiaryJSON(resp.Content)
	if !ok {
		return nil, tokens, fmt.Errorf("修复后仍不是约定 JSON")
	}
	return res, tokens, nil
}

// diaryPlainText 把明显不是 JSON 的回复当纯文本日记使用。
func diaryPlainText(raw string) string {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "```json")
	s = strings.TrimPrefix(s, "```")
	s = strings.TrimSuffix(s, "```")
	s = strings.TrimSpace(s)
	if s == "" || strings.HasPrefix(s, "{") {
		return ""
	}
	return cleanText(s, 1200)
}

func parseDiaryJSON(raw string) (*DiaryResult, bool) {
	raw = strings.TrimSpace(raw)
	start := strings.Index(raw, "{")
	end := strings.LastIndex(raw, "}")
	if start < 0 || end <= start {
		return nil, false
	}
	var payload struct {
		Content     string   `json:"content"`
		Mood        string   `json:"mood"`
		Reflections []string `json:"reflections"`
	}
	if err := json.Unmarshal([]byte(raw[start:end+1]), &payload); err != nil {
		return nil, false
	}
	content := strings.TrimSpace(payload.Content)
	if content == "" {
		return nil, false
	}

	var reflections []string
	for _, r := range payload.Reflections {
		c := cleanText(r, 60)
		if c == "" {
			continue
		}
		reflections = append(reflections, c)
		if len(reflections) >= 3 {
			break
		}
	}
	return &DiaryResult{
		Diary: Diary{
			Content:     content,
			MoodSummary: cleanText(payload.Mood, 60),
		},
		Reflections: reflections,
	}, true
}

// storeDiaryEpisode 把日记写进情景记忆；未装配记忆模块时只留在本地表。
func storeDiaryEpisode(d Diary) {
	if defaultMemory == nil || strings.TrimSpace(d.Content) == "" {
		return
	}
	if _, err := defaultMemory.SaveEpisode(context.Background(), memory.EpisodeInput{
		Scope:         psycheScope,
		Topic:         d.Day,
		Summary:       d.Content,
		Ref:           fmt.Sprintf("psyche:diary:%d", d.ID),
		Importance:    0.6,
		EventTS:       time.Unix(d.CreatedAt, 0),
		SubjectRole:   "bot",
		OwnerPersonID: "local_self",
	}); err != nil {
		logger.Sugar.Warnw("[心灵] 日记写入情景记忆失败", "error", err)
	}
}

func thoughtKindCN(kind string) string {
	switch kind {
	case "intent":
		return "想做"
	case "activity_start":
		return "开始"
	case "activity_done":
		return "完成"
	case "sleep", "wake":
		return "作息"
	case "activity_note":
		return "笔记"
	case "rest":
		return "休息"
	case "reflection":
		return "反思"
	default:
		return "念头"
	}
}
