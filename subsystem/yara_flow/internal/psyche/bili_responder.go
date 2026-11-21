package psyche

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"YaraFlow/internal/config"
	"YaraFlow/internal/expression"
	"YaraFlow/internal/llm"
)

// BiliResponder 只负责轮询到的 B 站 @/回复：
// 看清整层对话、视频内容和自己的状态后，决定要不要回、怎么回。
// 它不在自主思考循环里，也不会因为"没检测到新消息"被触发。
type BiliResponder struct {
	llm  llm.LLMProvider
	nick string
}

func NewBiliResponder(provider llm.LLMProvider) *BiliResponder {
	nick := strings.TrimSpace(config.AppConfig.Bot.Nickname)
	return &BiliResponder{llm: provider, nick: nick}
}

// Reply 返回回复正文和额外想 @ 的人（名字/关系原文，调用方再对白名单校验）。
// 不想回复时正文为空。
func (r *BiliResponder) Reply(ctx context.Context, ev BiliEvent, videoDesc string, self SelfCard, mentions []config.PsycheBiliMentionTarget) (string, []string, int, error) {
	if r == nil || r.llm == nil {
		return "", nil, 0, fmt.Errorf("没有配置回复模型")
	}

	var parts []string
	parts = append(parts, psychePersona(r.nick))
	if me := selfKnowledge(self); me != "" {
		parts = append(parts, "关于你自己：\n"+me)
	}

	action := "回复了你"
	if ev.Kind == "at" {
		action = "@ 了你"
	}
	head := fmt.Sprintf("你正在看 B 站的消息。有人在视频《%s》下面%s。", cleanText(ev.VideoTitle, 60), action)
	if ev.BVID != "" {
		head += "（" + ev.BVID + "）"
	}
	parts = append(parts, head)

	if content := cleanText(ev.Content, 240); content != "" {
		parts = append(parts, "对方说："+content)
	}
	if ev.Kind == "reply" {
		if my := cleanText(ev.MyComment, 160); my != "" {
			parts = append(parts, "你原来写的是："+my)
		}
	}

	var video []string
	if desc := cleanText(videoDesc, 300); desc != "" {
		video = append(video, "简介："+desc)
	}
	if strings.TrimSpace(ev.WatchSummary) != "" {
		video = append(video, "你看过这个视频，当时记的是："+strings.TrimSpace(ev.WatchSummary))
	} else if ev.BVID != "" {
		video = append(video, "你还没看过这个视频，不要装懂画面和剧情；只根据对方说的、标题和简介来接话。")
	}
	if len(video) > 0 {
		parts = append(parts, "视频内容：\n"+strings.Join(video, "\n"))
	}

	thread := strings.TrimSpace(ev.ThreadText)
	if thread == "" {
		thread = fmt.Sprintf("%s：%s", cleanText(ev.ActorName, 20), cleanText(ev.Content, 160))
	}
	parts = append(parts, "这一层的完整对话（时间正序）：\n"+thread)

	if len(mentions) > 0 {
		if names := biliMentionNameLines(mentions); names != "" {
			parts = append(parts, "你可以 @ 的人（只能从这份名单里选）：\n"+names)
		}
	}

	parts = append(parts, expression.Guide(expression.GuideOptions{
		Scene:    expression.SceneReply,
		Style:    config.SelectReplyStyle(),
		MaxLen:   300,
		MaxEmoji: 1,
	}))

	parts = append(parts, `规则：
- 先看完整对话再决定回不回；想回就写 1~2 句，像你平时说话，第一人称、口语，不客套；
- 想 @ 谁只填在 at 数组里（结构化参数），不要写进 reply 正文；at 只能填名单里的名字，可以不 @；
- 不想回就留空，不用为了回而回；
- 接整段对话，不要只复述对方最后一句；
- 不装懂没看过的画面和剧情，也不强行夸；
- 不提"AI""模型""系统"这些词。
只输出 JSON：{"reply":"...","at":["名字"]}。不想回时 reply 为空字符串。`)

	system := strings.Join(parts, "\n\n")
	resp, err := r.llm.ChatEx([]llm.ChatMessage{
		{Role: "system", Content: system},
		{Role: "user", Content: "现在决定要不要回、怎么回。"},
	})
	if err != nil {
		return "", nil, 0, err
	}
	if resp == nil {
		return "", nil, 0, fmt.Errorf("回复模型没有返回内容")
	}
	tokens := resp.PromptTokens + resp.CompletionTokens
	raw := strings.TrimSpace(resp.Content)
	start := strings.Index(raw, "{")
	end := strings.LastIndex(raw, "}")
	if start < 0 || end <= start {
		return "", nil, tokens, fmt.Errorf("回复返回不是 JSON")
	}
	var out struct {
		Reply string   `json:"reply"`
		At    []string `json:"at"`
	}
	if err := json.Unmarshal([]byte(raw[start:end+1]), &out); err != nil {
		return "", nil, tokens, err
	}
	// 和群发言同一套表达后处理：去名字前缀/括号旁白/退化复读，emoji 最多 1 个。
	reply, degenerate := expression.Clean(out.Reply, expression.CleanOptions{
		MaxLen:       300,
		MaxSentences: 2,
		Nickname:     r.nick,
	})
	if degenerate {
		return "", nil, tokens, nil
	}
	reply = expression.LimitEmoji(reply, 1)
	return strings.TrimSpace(reply), out.At, tokens, nil
}
