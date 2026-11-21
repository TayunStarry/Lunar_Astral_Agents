package psyche

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"

	"YaraFlow/internal/config"
	"YaraFlow/internal/llm"
	"YaraFlow/internal/logger"
	"YaraFlow/internal/memory"
)

// thinkJSONSchema 是思考输出的唯一契约：首次生成和修复重问都用同一份。
const thinkJSONSchema = `
只输出 JSON：{"thoughts":["..."],"intent":"...","action":{"type":"none|bilibili|web_search|web_read|task|music|forum|rest","mode":"specified|random|recommended|search|write|read|project","target":"...","query":"...","why":"..."},"wish":{"action":"create|direction|pause|resume|done|drop","id":0,"title":"...","detail":"...","direction":"..."}}。
action 里的无关字段可以省略；type=none 时其它字段留空。
type=task 只用于一次性、不属于任何愿望的小动手：query 写清楚要做什么（可以长一点，别写成一句口号）；mode 写 write（要产出）、read（只要看明白）或 project（多文件项目）。愿望的推进由推进器按节奏自己开下一轮，不用你派任务。交付到哪个文件、要读哪些已有文件、怎么算做完，都由办公先看项目再定；只有你确知某个文件已经存在、就是要改它时，才额外填 deliverable。task 的 target 只在这次真的要读/下载某个链接时才填，没有就省略，不要填 N/A。
type=music 时 target 填歌名或网易云歌曲链接，mode=random 可以不带 target。
type=forum 时用 query 写你想让论坛智能体做什么（例如“看看新话题，能接话就回一条”“发个帖问我这个报错怎么解决”）；不写就默认先看看新话题、能接话就礼貌回一条。
wish 只在真的想立/调整/暂停/结束一件长期的事时才写，没有就省略。create 用 title 和 detail；direction 是你想让她下一轮怎么走（一句话，不是汇报进度）；pause/resume/done/drop 只用 id。`

// ThinkResult 一次思考的产物。
type ThinkResult struct {
	Thoughts      []string     `json:"thoughts"`
	Intent        string       `json:"intent"`
	Action        *ThinkAction `json:"action,omitempty"`
	Wish          *WishOp      `json:"wish,omitempty"`
	Tokens        int          `json:"tokens"`
	BlockedReason string       `json:"blocked_reason,omitempty"`
}

// Thinker 用一次轻量 LLM 调用，让"没人跟她说话的时候"也能冒出真实念头。
type Thinker struct {
	llm  llm.LLMProvider
	nick string
	mem  *memory.Memory
}

func NewThinker(provider llm.LLMProvider) *Thinker {
	nick := strings.TrimSpace(config.AppConfig.Bot.Nickname)
	if nick == "" {
		nick = "语瞳"
	}
	return &Thinker{llm: provider, nick: nick}
}

// SetMemoryModule 注入记忆模块；未注入时思考不召回旧记忆，照常进行。
func (t *Thinker) SetMemoryModule(m *memory.Memory) {
	t.mem = m
	setDefaultMemoryModule(m)
}

// Think 生成 1-3 条念头和一句"接下来想干嘛"。
func (t *Thinker) Think(ctx context.Context, st State, recent []Thought, pending []Stimulus, self SelfCard, wishes []Wish, caps ThinkCaps, room string, now time.Time, mood string, blocked map[string]time.Duration, dispatch ...string) (*ThinkResult, error) {
	if t.llm == nil {
		return nil, fmt.Errorf("没有配置思考模型")
	}

	persona := psychePersona(t.nick)

	system := fmt.Sprintf(`%s

现在没人跟你说话，你在过自己的日子。
根据下面的状态，写下你此刻脑子里真实冒出来的 1-3 条短念头，再给一条"接下来想做什么"的念头。

规则：
- 每条念头不超过 80 字，第一人称、现在时、口语，不要书面腔；
- 只写念头本身，不要解释，不要写行动指令；念头文字里不要出现 @，要 @ 人只在 action 的 at 里写；
- 不要编造没发生的事，只能基于下面给出的最近经历和状态；
- 可以想刚看过的视频、群里还没看的链接、自己的心情和身体状态；
- 旧经历只是背景，别把它当成刚刚发生的事；也不要重复"最近脑子里冒出来过"里已有的念头，换个角度或写新的；实在没新念头就只写一条；
- 精力低于 20%% 时优先选 rest（休息真的会恢复精力）；硬撑着看片/搜索/听歌只会更累；
- 想长期做的事就立成愿望：推进器会按节奏自己开下一轮，你不用亲自派活；只有一次性的小事（不想立成愿望）才用 task；
- 愿望也可以是想写/想做的小东西（一个脚本、一份整理、一篇东西），不用非得宏大；
- 同一个话题刚写过文档，就不要再写一份同主题的新文档：要推进就照那份文档去写代码/测试，或者只更新那一份；换了新话题才动笔；
- 一次只想一件事：先说清这次为什么做（无聊/好奇/社交/愿望/群里的链接），再给一个 action；没有真的想做就 none，不要一次安排一串；
- 如果「正在排队」里已经有同一件事，不要再提一次；你可以说等它跑完，或者先做别的；
- 念头里说"等会儿要去做"的事，就在 action 里真的开个头；这次实在不想动就别写它，别天天挂在嘴上；
- 同一件事最近已经想过好几遍，就不要再换个说法写一遍：要么这次真的动手，要么先放下；
- intent 写一句完整的第一人称口语（比如"下午想把关键词映射理一遍"），不要只写 action 名字、驱力名字或单个词；
- 愿望的进度由办公结果自动回写，你看得到但不用写；wish.direction 只写"下一轮想让她从哪开始/换个什么做法"，没想好就省略；
- 立新愿望前先对照"你最近想做成的几件事"：同一个项目的文档、代码、测试、指南都算同一件事，只能给它写 direction 或直接 pause/done/drop，绝对不要 create 一个换了说法的重复条目；只有真正不同的事才 create；
- 别人在群里/私聊里让你做的事，是一次性的帮忙，不是你的长期愿望：不要为它 create 愿望，也不要在 action 里派任务；愿望只放你自己真的想长期做成的；
- 读不了的东西（exe、伪装成压缩包的可执行文件、加密包）确认一次就停，不要为它反复核对或立愿望；图片在聊天里已经有描述，不用再为它开任务；
- 不要提到"系统""任务""工具""模型""prompt"这些词。`, persona)

	// 可用能力：只列出真的开着的，模型不会去选一个关掉的动作。
	var capsText []string
	if caps.Bilibili {
		capsText = append(capsText, "看 B 站（mode: specified=指定BV/链接；random=随便看；recommended=按推荐；search=先搜视频列表再挑）")
	}
	if caps.Web {
		capsText = append(capsText, "上网（web_search=搜索一个话题；web_read=读一个具体链接）")
	}
	if caps.Files {
		capsText = append(capsText, "在自己房间做点小事（task：query=要做什么；mode=write/read/project；只做一次性的小事，长期的事立愿望，推进器会自己安排）")
	}
	if caps.Music {
		capsText = append(capsText, "听歌（music：specified=指定歌名或网易云歌曲链接；search=按关键词找一首；random=从热歌榜随便听一首；target=歌名/链接，query=想听什么感觉的歌）")
	}
	if caps.Forum {
		capsText = append(capsText, "去月华互助论坛看看（forum：query 写你想在论坛做什么；不写就先看看新话题。可以看帖、回帖、发帖）")
	}
	if len(capsText) == 0 {
		capsText = append(capsText, "现在只能想想，不能行动")
	}

	system = system + "\n\n你还可以自己决定接下来要不要做点什么：\n- " + strings.Join(capsText, "\n- ") +
		"\n- 什么都不做（none）\n想动就给出 action，不想动就 none。不要为了行动而行动；没有真的想去，就留在原地。"

	system = system + thinkJSONSchema

	var lines []string

	if me := selfKnowledge(self); me != "" {
		lines = append(lines, "关于你自己：\n"+me)
	}
	// 房间里的东西：她写过的笔记、最近做过的任务、卡在哪。
	// 没有这段，她会写"结合最近的笔记"却不知道该读哪一份。
	if strings.TrimSpace(room) != "" {
		lines = append(lines, "房间现状（你已经有的文件、最近做过的）：\n"+room)
	}

	lines = append(lines, fmt.Sprintf("当前时间：%s", now.Format("2006-01-02 15:04")))
	lines = append(lines, fmt.Sprintf("驱力：无聊 %.0f%% / 好奇 %.0f%% / 社交 %.0f%% / 表达 %.0f%% / 精力 %.0f%%",
		st.Boredom*100, st.Curiosity*100, st.Social*100, st.Expression*100, st.Energy*100))
	if mood != "" {
		// 六维情绪是群里聊天留下的底色（快乐/兴奋/平静等），和"生活驱力"不是一回事，
		// 让她想事情时能意识到"我现在心情如何"，而不是只看无聊/好奇的数字。
		lines = append(lines, "此刻的心情（来自群聊）："+mood)
	}
	if st.Energy < 0.20 {
		lines = append(lines, fmt.Sprintf("身体状态：精力只剩 %.0f%%，有点撑不住了，先歇会儿更合适。", st.Energy*100))
	}

	// 记忆检索：按"最近在想什么 + 愿望 + 待看 + 正在做/刚做完"召回旧经历和语义事实，
	// 让她能接着自己的生活想，而不是每次只看到自我卡和最近几条念头。
	if memories := t.recallForThink(st, recent, wishes, pending); memories != "" {
		lines = append(lines, "和现在有关的旧经历：\n"+memories)
	}

	if st.ActivityKind != "" && st.ActivityTitle != "" {
		doing := "看 B 站"
		switch st.ActivityKind {
		case "web":
			doing = "读网页"
		case "web_search":
			doing = "上网查"
		case "music":
			doing = "听歌"
		case "forum":
			doing = "去论坛看看"
		case "file":
			doing = "在弄"
		}
		lines = append(lines, fmt.Sprintf("正在做：%s《%s》", doing, cleanText(st.ActivityTitle, 80)))
	}
	if st.IsRecentFresh(now) && st.RecentTitle != "" {
		line := fmt.Sprintf("刚刚：看了 B 站视频《%s》", cleanText(st.RecentTitle, 80))
		if bv := strings.TrimSpace(st.RecentTarget); bv != "" {
			line += "（" + bv + "）"
		}
		switch st.RecentKind {
		case "web":
			line = fmt.Sprintf("刚刚：看了一个网页《%s》", cleanText(st.RecentTitle, 80))
		case "web_search":
			line = fmt.Sprintf("刚刚：上网查了「%s」", cleanText(st.RecentTitle, 80))
		case "music":
			line = fmt.Sprintf("刚刚：听了《%s》", cleanText(st.RecentTitle, 80))
		case "forum":
			line = fmt.Sprintf("刚刚：去论坛看了看《%s》", cleanText(st.RecentTitle, 80))
		case "file":
			line = fmt.Sprintf("刚刚：弄完了《%s》", cleanText(st.RecentTitle, 80))
		}
		if sum := cleanText(st.RecentSummary, 120); sum != "" {
			line += "，内容大概是：" + sum
		}
		if note := cleanText(st.RecentNote, 60); note != "" {
			line += "；你的感受：" + note
		}
		lines = append(lines, line)
	}

	if len(dispatch) > 0 && strings.TrimSpace(dispatch[0]) != "" {
		lines = append(lines, dispatch[0])
	}

	if len(wishes) > 0 {
		var ws []string
		for _, wv := range wishes {
			line := fmt.Sprintf("· #%d %s", wv.ID, cleanText(wv.Title, 40))
			if wv.Status == "paused" {
				line += "（已暂停；想继续就 resume，不想做就 drop）"
			}
			// 只给标题和进度，下一次思考就不知道"这件事到底要做到什么程度"。
			if d := cleanText(wv.Detail, 60); d != "" {
				line += "：" + d
			}
			if p := cleanText(wv.Progress, 40); p != "" {
				line += "（上次结果：" + p + "）"
			}
			if dir := cleanText(wv.Direction, 40); dir != "" {
				line += "（下一轮方向：" + dir + "）"
			}
			if c := cleanText(wv.DoneCondition, 40); c != "" {
				line += "；算做完：" + c
			}
			ws = append(ws, line)
			if len(ws) >= 8 {
				break
			}
		}
		lines = append(lines, "你最近想做成的几件事：\n"+strings.Join(ws, "\n"))
		lines = append(lines, "标着「已暂停」的事不会自己推进；想接着做就先用 wish 动作 resume，不想做就 drop。进度不用你写。")
	}

	if len(recent) > 0 {
		var rs []string
		for _, th := range recent {
			if c := cleanText(th.Content, 80); c != "" {
				rs = append(rs, "· "+c)
			}
			if len(rs) >= 5 {
				break
			}
		}
		if len(rs) > 0 {
			lines = append(lines, "最近脑子里冒出来过：\n"+strings.Join(rs, "\n"))
		}
	}

	if len(pending) > 0 {
		// 模型只需要知道"有什么、值不值得看"，不需要整条 URL。
		// 按兴趣取前 3 条，每条压到一句话，避免待看越长 prompt 越脏。
		var ps []string
		for _, s := range pending {
			if len(ps) >= 3 {
				break
			}
			ps = append(ps, stimulusPromptLine(s, now))
		}
		if len(ps) > 0 {
			lines = append(lines, "你记着但还没看的（按感兴趣程度排）：\n"+strings.Join(ps, "\n"))
		}
	}

	if msg := cleanText(st.LastError, 140); msg != "" {
		lines = append(lines, "上次动手失败："+msg)
	}
	if len(blocked) > 0 {
		for _, kind := range failureKinds() {
			if left, ok := blocked[kind]; ok && left > 0 {
				lines = append(lines, fmt.Sprintf("%s还在失败冷却里，还剩 %s，这次别选它。", activityLabel(kind), left.Round(time.Minute)))
			}
		}
	}

	user := "现在的情况：\n" + strings.Join(lines, "\n")

	resp, err := t.llm.ChatEx([]llm.ChatMessage{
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

	res, perr := parseThinkJSONDetailed(content)
	if perr != nil {
		// 不要再说成"不是合法 JSON"：语法错误、字段类型错误、解析后结果为空都要分开报。
		logger.Sugar.Warnw("[心灵] 思考输出无法使用",
			"kind", perr.Kind,
			"offset", perr.Offset,
			"field", perr.Field,
			"error", perr.Msg,
			"bytes", len(content),
			"chars", len([]rune(content)),
			"json_valid", json.Valid([]byte(strings.TrimSpace(content))),
			"near", nearOffset(content, int64(perr.Start)+perr.Offset, 60),
			"raw", truncateRunes(content, 600),
		)
		// syntax/type 是"输出格式没对上"，不是模型没想法：带着原输出和具体错误重问一次。
		// no_object/empty 重问价值低（模型根本没给 JSON 或内容全被清洗掉），直接落失败。
		if perr.Kind == "syntax" || perr.Kind == "type" {
			repaired, repairTokens, repairErr := t.repairThink(system, user, content, perr)
			tokens += repairTokens
			if repairErr == nil && repaired != nil {
				logger.Sugar.Infow("[心灵] 思考输出修复成功", "kind", perr.Kind)
				repaired.Tokens = tokens
				return repaired, nil
			}
			if repairErr != nil {
				logger.Sugar.Warnw("[心灵] 思考输出修复失败", "error", repairErr, "kind", perr.Kind)
			}
		}
		return &ThinkResult{Tokens: tokens}, fmt.Errorf("思考输出无法使用: %w", perr)
	}
	res.Tokens = tokens
	return res, nil
}

// repairThink 把上一次的坏输出原样带回给模型，附上具体解析错误和 schema，只重问一次。
// 成功返回修正后的结果与这次额外花掉的 token；失败由调用方按原错误落失败念头。
func (t *Thinker) repairThink(system, user, previous string, perr *thinkParseError) (*ThinkResult, int, error) {
	prompt := fmt.Sprintf(`你上一次的输出无法按约定解析：%s
请只输出一个修正后的 JSON 对象，不要解释、不要 markdown、不要代码块，严格符合下面的结构。
%s`, perr.Error(), thinkJSONSchema)
	resp, err := t.llm.ChatEx([]llm.ChatMessage{
		{Role: "system", Content: system},
		{Role: "user", Content: user},
		{Role: "assistant", Content: previous},
		{Role: "user", Content: prompt},
	})
	if err != nil {
		return nil, 0, err
	}
	if resp == nil {
		return nil, 0, fmt.Errorf("修复重问没有返回内容")
	}
	tokens := resp.PromptTokens + resp.CompletionTokens
	repaired, rerr := parseThinkJSONDetailed(resp.Content)
	if rerr != nil {
		return nil, tokens, rerr
	}
	return repaired, tokens, nil
}

// recallForThink 用"最近念头 + 愿望 + 待看 + 正在做/刚做完"拼一个轻量 query，
// 从记忆模块召回相关旧经历和语义事实。未注入记忆模块时返回空串，思考照常进行。
func (t *Thinker) recallForThink(st State, recent []Thought, wishes []Wish, pending []Stimulus) string {
	var parts []string
	// 上次动手失败/被挡住的原文优先：否则失败后的下一轮还是拿成功时的感想当 query，
	// 召回同一批 episode，方向换不过来。
	if msg := cleanText(st.LastError, 60); msg != "" {
		parts = append(parts, msg)
	}
	for _, th := range recent {
		if th.Kind != "activity_fail" && th.Kind != "activity_blocked" {
			continue
		}
		if c := cleanText(th.Content, 60); c != "" {
			parts = append(parts, c)
			break
		}
	}
	added := 0
	for _, th := range recent {
		if th.Kind == "activity_fail" || th.Kind == "activity_blocked" {
			continue
		}
		if c := cleanText(th.Content, 60); c != "" {
			parts = append(parts, c)
			added++
		}
		if added >= 2 {
			break
		}
	}
	for _, wv := range wishes {
		if t := strings.TrimSpace(wv.Title); t != "" {
			parts = append(parts, t)
		}
		if len(parts) >= 4 {
			break
		}
	}
	for _, s := range pending {
		// 文件卡（尤其是办公失败包）名字不是话题，还会把群聊/产物噪音带进召回；
		// 待看列表里仍然保留它，只是召回 query 不再用它。
		if s.Kind == "file_link" {
			continue
		}
		if c := cleanText(s.Context, 60); c != "" {
			parts = append(parts, c)
			break
		}
	}
	// 正在做/刚做完的标题往往就是最具体的话题词，比抽象念头更好命中。
	if t := cleanText(st.ActivityTitle, 40); t != "" {
		parts = append(parts, t)
	}
	if t := cleanText(st.RecentTitle, 40); t != "" {
		parts = append(parts, t)
	}
	if len(parts) == 0 {
		return ""
	}
	if t.mem == nil {
		return ""
	}
	query := strings.Join(parts, " ")
	ctx := context.Background()

	episodeItems, err := t.mem.Recall(ctx, memory.RecallRequest{
		Query: query, AllScopes: true,
		Kinds: []memory.Kind{memory.KindEpisode}, TopK: 6,
	})
	if err != nil {
		episodeItems = nil
	}
	factItems, err := t.mem.Recall(ctx, memory.RecallRequest{
		Query: query, AllScopes: true,
		Kinds: []memory.Kind{memory.KindFact}, TopK: 2,
	})
	if err != nil {
		factItems = nil
	}
	episodes, _ := t.mem.RenderLines(ctx, episodeItems)
	facts, _ := t.mem.RenderLines(ctx, factItems)

	var b strings.Builder
	if ep := truncateRunes(episodes, 600); ep != "" {
		b.WriteString("旧经历：\n" + ep)
	}
	if f := truncateRunes(facts, 300); f != "" {
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString("相关印象：\n" + f)
	}
	out := b.String()
	logger.Sugar.Debugw("[心灵] 思考召回", "query", truncateRunes(query, 120),
		"episode_chars", len([]rune(episodes)), "fact_chars", len([]rune(facts)))
	return out
}

// stimulusPromptLine 把一条待看压成模型能一眼看懂的一行：
// 类型 · 兴趣 · 内容 + 谁发的 + 多久前，URL 只留能识别的短标识。
func stimulusPromptLine(s Stimulus, now time.Time) string {
	label := "话题"
	switch s.Kind {
	case "bilibili_link":
		label = "B站"
	case "web_link":
		label = "网页"
	case "file_link":
		label = "文件"
	case "music":
		label = "歌曲"
	}
	interest := "中"
	switch {
	case s.Interest >= 0.75:
		interest = "高"
	case s.Interest < 0.5:
		interest = "低"
	}
	title := cleanText(s.Context, 32)
	if s.Kind == "file_link" {
		// 文件卡必须让她看见完整文件名：只给"某某发了文件：Escape From…"的前 32 字，
		// 她记下来的就是半截名字，派任务时回查待看池会匹配不上。
		if name := stimulusFileName(s); name != "" {
			title = cleanText(name, 80)
		}
	}
	if title == "" {
		title = cleanText(s.URL, 32)
	}
	from := ""
	if name := cleanText(s.SenderName, 12); name != "" {
		from = " · " + name
	}
	line := fmt.Sprintf("· [%s·%s] %s%s（%s）", label, interest, title, from, fmtAge(now.Unix()-s.CreatedAt))
	if anchor := stimulusAnchor(s); anchor != "" {
		line += " " + anchor
	}
	return line
}

func stimulusAnchor(s Stimulus) string {
	switch s.Kind {
	case "bilibili_link":
		if bv, ok := ParseBVID(s.RefID); ok {
			return bv
		}
		if bv, ok := ParseBVID(s.URL); ok {
			return bv
		}
		// 小程序卡片分享出来的是 b23.tv 短链，没有 BV。以前这里只认 BV，
		// 结果模型看不到任何可复制的目标，只能把"谁发的：标题"当 target，必失败。
		if u := strings.TrimSpace(s.URL); u != "" {
			return u
		}
	case "music":
		if strings.HasPrefix(s.RefID, "ne:") {
			return s.RefID
		}
		if u := strings.TrimSpace(s.URL); u != "" {
			return u
		}
	case "web_link":
		// 网页必须把完整链接给她，只给域名等于没给。
		if u := strings.TrimSpace(s.URL); u != "" {
			return u
		}
	case "file_link":
		// 群文件的直链会过期，执行时用文件 ID 换新鲜直链，prompt 里不带那串长 URL。
		return ""
	default:
		if u := strings.TrimSpace(s.URL); u != "" {
			return u
		}
	}
	return ""
}

func fmtAge(sec int64) string {
	if sec < 0 {
		sec = 0
	}
	switch {
	case sec < 3600:
		m := sec / 60
		if m < 1 {
			m = 1
		}
		return fmt.Sprintf("%d 分钟前", m)
	case sec < 86400:
		return fmt.Sprintf("%d 小时前", sec/3600)
	default:
		return fmt.Sprintf("%d 天前", sec/86400)
	}
}

// nearOffset 截出错误位置附近的一小段，方便看出是哪个字符/转义坏了。offset 是字节偏移。
func nearOffset(s string, offset int64, radius int) string {
	if offset <= 0 {
		return ""
	}
	if offset > int64(len(s)) {
		offset = int64(len(s))
	}
	lo := int(offset) - radius
	if lo < 0 {
		lo = 0
	}
	hi := int(offset) + radius
	if hi > len(s) {
		hi = len(s)
	}
	return truncateRunes(string([]rune(s[lo:hi])), radius*2)
}

type thinkParseError struct {
	Kind   string // no_object | syntax | type | empty
	Start  int    // byte offset where the sliced JSON body begins in the raw content
	Offset int64  // 1-based byte offset in the sliced JSON body, -1 if unknown
	Field  string
	Msg    string
}

func (e *thinkParseError) Error() string {
	return fmt.Sprintf("kind=%s offset=%d field=%q: %s", e.Kind, e.Offset, e.Field, e.Msg)
}

func parseThinkJSON(raw string) (*ThinkResult, bool) {
	res, err := parseThinkJSONDetailed(raw)
	return res, err == nil
}

// firstJSONObjectEnd 从 start 的 '{' 开始按括号配对找第一个完整对象。
// 弱模型常在同一段输出里多补一个 '}'；不能取最后一个 '}' 把多余尾巴也切进来。
func firstJSONObjectEnd(raw string, start int) int {
	depth := 0
	inString := false
	escaped := false
	for i := start; i < len(raw); i++ {
		ch := raw[i]
		if inString {
			if escaped {
				escaped = false
			} else if ch == '\\' {
				escaped = true
			} else if ch == '"' {
				inString = false
			}
			continue
		}
		switch ch {
		case '"':
			inString = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

func parseThinkJSONDetailed(raw string) (*ThinkResult, *thinkParseError) {
	raw = strings.TrimSpace(raw)
	start := strings.Index(raw, "{")
	if start < 0 {
		return nil, &thinkParseError{Kind: "no_object", Offset: -1, Msg: "没有找到 JSON 对象"}
	}
	end := firstJSONObjectEnd(raw, start)
	if end <= start {
		// 输出被截断、连结尾括号都没有：交给 json.Unmarshal 报 unexpected end，
		// 这样日志能带出真实字节位置，而不是笼统的“没有对象”。
		end = len(raw) - 1
	}
	body := raw[start : end+1]
	var out ThinkResult
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		pe := &thinkParseError{Kind: "syntax", Start: start, Offset: -1, Msg: err.Error()}
		var se *json.SyntaxError
		if errors.As(err, &se) {
			pe.Offset = se.Offset
		}
		var te *json.UnmarshalTypeError
		if errors.As(err, &te) {
			pe.Kind = "type"
			pe.Offset = te.Offset
			pe.Field = te.Field
		}
		return nil, pe
	}

	var thoughts []string
	for _, s := range out.Thoughts {
		c := cleanText(s, 80)
		if c == "" {
			continue
		}
		// 同一次输出里前后两条几乎一样的，只留一条。
		dup := false
		for _, prev := range thoughts {
			if isSameThought(c, prev) {
				dup = true
				break
			}
		}
		if dup {
			continue
		}
		thoughts = append(thoughts, c)
		if len(thoughts) >= 3 {
			break
		}
	}
	out.Thoughts = thoughts
	out.Intent = sanitizeIntent(out.Intent)
	// intent 和某条念头说的是同一句时，不要再单独重复一行。
	for _, c := range thoughts {
		if isSameThought(out.Intent, c) {
			out.Intent = ""
			break
		}
	}

	if out.Action != nil {
		a := out.Action
		a.Type = strings.ToLower(strings.TrimSpace(a.Type))
		switch a.Type {
		case "bilibili", "watch_bilibili":
			a.Type = "bilibili"
		case "web_search", "search_web":
			a.Type = "web_search"
		case "web_read", "read_web":
			a.Type = "web_read"
		case "task", "file_task", "download_inspect":
			a.Type = "task"
		case "music", "listen_music", "listen":
			a.Type = "music"
		case "forum", "browse_forum", "visit_forum":
			a.Type = "forum"
		case "rest":
		default:
			a.Type = "none"
		}
		a.Mode = strings.ToLower(strings.TrimSpace(a.Mode))
		if a.Type == "task" {
			// 任务模式：write=要产出、read=只要看明白、project=多文件项目
			switch a.Mode {
			case "write", "read", "project":
			default:
				a.Mode = ""
			}
		} else {
			switch a.Mode {
			case "specified", "random", "recommended", "search":
			default:
				a.Mode = ""
			}
		}
		a.Target = strings.TrimSpace(a.Target)
		if len([]rune(a.Target)) > 300 {
			a.Target = string([]rune(a.Target)[:300])
		}
		if a.Type == "task" {
			// 办公任务的工单必须完整：以前截到 60 字，目标被切成"…保存成…"，
			// 执行器只能猜，猜法就是去下载那个顺手带上的链接。
			a.Query = cleanText(a.Query, 300)
			a.Why = cleanText(a.Why, 120)
			a.Deliverable = cleanText(a.Deliverable, 120)
			a.Inputs = cleanPathList(a.Inputs, 5)
			a.DoneWhen = cleanTextList(a.DoneWhen, 3, 80)
		} else {
			a.Query = cleanText(a.Query, 60)
		}
		a.Reason = cleanText(a.Reason, 80)
		if a.Type == "none" {
			out.Action = nil
		}
	}

	if out.Wish != nil {
		op := out.Wish.Action
		op = strings.ToLower(strings.TrimSpace(op))
		switch op {
		case "create":
			out.Wish.Action = op
			out.Wish.Title = cleanText(out.Wish.Title, 40)
			out.Wish.Detail = cleanText(out.Wish.Detail, 120)
			out.Wish.Direction = cleanText(out.Wish.Direction, 80)
			if out.Wish.Title == "" {
				out.Wish = nil
			}
		case "direction", "done", "pause", "resume", "drop":
			out.Wish.Action = op
			out.Wish.Direction = cleanText(out.Wish.Direction, 80)
			if out.Wish.ID <= 0 {
				out.Wish = nil
			}
		default:
			out.Wish = nil
		}
	}

	if len(out.Thoughts) == 0 && out.Intent == "" && out.Action == nil && out.Wish == nil {
		return nil, &thinkParseError{Kind: "empty", Offset: -1, Msg: "JSON 解析成功，但 thoughts/intent/action/wish 都为空或被清洗掉了"}
	}
	return &out, nil
}

// cleanPathList 清洗一组路径：去重、压长度、限制条数。
func cleanPathList(list []string, max int) []string {
	seen := map[string]bool{}
	var out []string
	for _, p := range list {
		c := normalizeRelPath(cleanText(p, 120))
		if c == "" || seen[c] {
			continue
		}
		seen[c] = true
		out = append(out, c)
		if len(out) >= max {
			break
		}
	}
	return out
}

// cleanTextList 清洗一组短句（完成标准等）。
func cleanTextList(list []string, max, maxRunes int) []string {
	var out []string
	for _, s := range list {
		if c := cleanText(s, maxRunes); c != "" {
			out = append(out, c)
		}
		if len(out) >= max {
			break
		}
	}
	return out
}

// filterThinkResult 把当前没开的能力对应的动作丢掉。
// prompt 里已经不会列出关掉的能力，这一步是兜底：模型偶尔仍会凭旧印象写出动作，
// 不能让它落库后再在执行入口被静默跳过，否则念头里会一直挂着做不到的事。
func (w *Watcher) filterThinkResult(res *ThinkResult, caps ThinkCaps) *ThinkResult {
	if res == nil || res.Action == nil {
		return res
	}
	allowed := true
	switch res.Action.Type {
	case "bilibili":
		allowed = caps.Bilibili
	case "music":
		allowed = caps.Music
	case "web_search", "web_read":
		allowed = caps.Web
	case "task":
		allowed = caps.Files
	case "forum":
		allowed = caps.Forum
	}
	if !allowed {
		logger.Sugar.Debugw("[心灵] 能力没开，丢弃动作", "action", res.Action.Type)
		res.Action = nil
	}
	return res
}

// bareIntents 模型偶尔把"接下来想做什么"直接写成动作名或驱力名，
// 这类碎片挂到"想做"标签后面只会变成"想做web_read"这种没头没尾的行。
var bareIntents = map[string]bool{
	"none": true, "rest": true, "bilibili": true, "web": true, "webread": true,
	"websearch": true, "task": true, "music": true, "forum": true, "search": true, "specified": true,
	"random": true, "recommended": true, "看视频": true, "看网页": true, "听歌": true,
	"上网": true, "搜索": true, "读网页": true, "论坛": true, "逛论坛": true, "好奇": true, "无聊": true,
	"社交": true, "表达": true, "精力": true, "休息": true,
}

// sanitizeIntent 只接受一句完整的第一人称念头；动作名、驱力名、过短的碎片直接丢掉。
func sanitizeIntent(s string) string {
	s = cleanText(s, 80)
	key := normalizeThought(s)
	if key == "" || bareIntents[key] {
		return ""
	}
	if len([]rune(key)) < 4 {
		return ""
	}
	return s
}

// normalizeThought 去掉标点和空白，只留下文字本身，用来判断两条念头是不是同一件事。
func normalizeThought(s string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(unicode.ToLower(r))
		}
	}
	return b.String()
}

// isSameThought 判断两条念头是不是同一件事的重复变体（换了措辞也算）。
func isSameThought(a, b string) bool {
	na, nb := normalizeThought(a), normalizeThought(b)
	if na == "" || nb == "" {
		return false
	}
	if na == nb {
		return true
	}
	short, long := na, nb
	if len([]rune(short)) > len([]rune(long)) {
		short, long = long, short
	}
	// 一条完整包住另一条，且长度够，基本就是同一件事换个说法。
	if len([]rune(short)) >= 10 && strings.Contains(long, short) {
		return true
	}
	return lcsRatio(na, nb) >= 0.8
}

// lcsRatio 最长公共子序列占较短一条的比例。
// 中文换嘴常把词序打散，二元组重合度会偏低，而 LCS 能认出"同一件事换个说法"。
func lcsRatio(a, b string) float64 {
	ra, rb := []rune(a), []rune(b)
	if len(ra) == 0 || len(rb) == 0 {
		return 0
	}
	prev := make([]int, len(rb)+1)
	cur := make([]int, len(rb)+1)
	for i := 1; i <= len(ra); i++ {
		for j := 1; j <= len(rb); j++ {
			switch {
			case ra[i-1] == rb[j-1]:
				cur[j] = prev[j-1] + 1
			case prev[j] > cur[j-1]:
				cur[j] = prev[j]
			default:
				cur[j] = cur[j-1]
			}
		}
		prev, cur = cur, prev
	}
	minLen := len(ra)
	if len(rb) < minLen {
		minLen = len(rb)
	}
	return float64(prev[len(rb)]) / float64(minLen)
}
