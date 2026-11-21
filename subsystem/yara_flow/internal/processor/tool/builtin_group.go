package tool

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"YaraFlow/internal/config"
	"YaraFlow/internal/logger"
	"YaraFlow/internal/platform"
	"YaraFlow/internal/storage"
)

// registerListGroups 注册隐藏工具：查询机器人所有允许的群聊（群名 + 群号）。
// 群列表来源：messages 表最近出现过的群；独立 deferred 工具，经 tool_search 按名发现。
func (r *BuiltinToolRegistry) registerListGroups() {
	r.addTool("list_groups", builtinToolEntry{
		Def: config.ToolDefData{
			Name:        "list_groups",
			Description: "列出机器人当前可用的群聊，返回「群名(群号)」列表（只包含机器人最近活跃过的群）。\n何时使用：要确认机器人有哪些群，或要按群名定位某个群——例如调用 relay_task / list_group_members 之前先拿到准确群名。\n不要用于：查群里的成员（用 list_group_members）、查某个群聊过什么（用 search_messages）、查某个人的资料（用 query_profile）。",
			Parameters: []config.ToolParamData{
				{Name: "limit", Type: "integer", Description: "最多返回多少个群，默认20，最大50", Required: false},
			},
			Visibility: "deferred",
			ToolType:   "core",
		},
		Handler: r.handleListGroups,
	})
}

func (r *BuiltinToolRegistry) handleListGroups(args map[string]any, ctx *BuiltinToolContext) (string, error) {
	limit := parseLimitArg(args, 20, 50)
	groups, err := storage.ListGroups("qq")
	if err != nil {
		return "", fmt.Errorf("查询群列表失败: %v", err)
	}
	if len(groups) == 0 {
		return "当前没有可用的群聊记录。", nil
	}

	var sb strings.Builder
	sb.WriteString("当前可用的群聊：\n")
	shown := 0
	for _, g := range groups {
		if shown >= limit {
			break
		}
		// 群名缺失（回退成群号）：主动向适配器拉取真实群名再展示。
		name := g.Name
		if name == g.GroupID {
			if realName := platform.RequestGroupName(g.GroupID); realName != "" {
				name = realName
			}
		}
		sb.WriteString(fmt.Sprintf("- %s(%s)\n", name, g.GroupID))
		shown++
	}
	if len(groups) > shown {
		sb.WriteString(fmt.Sprintf("（共 %d 个群，已显示前 %d 个）", len(groups), shown))
	} else {
		sb.WriteString(fmt.Sprintf("（共 %d 个群）", len(groups)))
	}
	logger.Sugar.Infow("[内置工具] list_groups", "count", shown, "total", len(groups))
	return sb.String(), nil
}

// registerListGroupMembers 注册隐藏工具：在指定群里按关键词找群友（基于缓存，只返回昵称）。
func (r *BuiltinToolRegistry) registerListGroupMembers() {
	r.addTool("list_group_members", builtinToolEntry{
		Def: config.ToolDefData{
			Name:        "list_group_members",
			Description: "在指定群里按关键词找群友，返回匹配到的昵称（只给昵称，不返回QQ号）。\n何时使用：想找某个群里名字带某几个字的人、确认某个昵称在不在群里，或想知道某个群的总人数（可先 list_groups 拿到准确群名）。\n不要用于：查某个人的身份/偏好（用 query_profile）、查群里的聊天内容（用 search_messages）。\n不填 keyword 只会返回该群总人数，不会把几百个昵称全铺出来。",
			Parameters: []config.ToolParamData{
				{Name: "group_name", Type: "string", Description: "目标群的群名（可用 list_groups 查看群名与群号）", Required: true},
				{Name: "keyword", Type: "string", Description: "昵称关键词（昵称里的两三个字即可），返回昵称包含它的群友；也可直接填QQ号精确找人。不填则只返回群总人数", Required: false},
			},
			Visibility: "deferred",
			ToolType:   "core",
		},
		Handler: r.handleListGroupMembers,
	})
}

// keywordMatchMax 带关键词时一次最多列出多少位匹配成员。群动辄几百人，即便筛选后
// 命中过多也会把上下文烧掉，超出部分提示用更精确的关键词再查。
const keywordMatchMax = 50

func (r *BuiltinToolRegistry) handleListGroupMembers(args map[string]any, ctx *BuiltinToolContext) (string, error) {
	groupName, _ := args["group_name"].(string)
	if groupName == "" {
		return "", fmt.Errorf("list_group_members 需要提供 group_name 参数")
	}
	keyword := strings.ToLower(strings.TrimSpace(getStringArg(args, "keyword")))

	groups, err := storage.FindGroupByName("qq", groupName)
	if err != nil {
		return "", fmt.Errorf("查询群信息失败: %v", err)
	}
	if len(groups) == 0 {
		return fmt.Sprintf("未找到名为「%s」的群。可先用 list_groups 查看可用群名。", groupName), nil
	}

	var sb strings.Builder
	for _, g := range groups {
		members := platform.GetGroupMembers(g.GroupID)
		if len(members) == 0 {
			// 缓存为空：主动请求适配器刷新并同步等待回传，一次拿到成员列表。
			members = platform.RequestGroupMembers(g.GroupID)
		}

		// 群名缺失（回退成群号）时向适配器拉真实群名，避免把群号当群名展示。
		name := g.Name
		if name == g.GroupID {
			if realName := platform.RequestGroupName(g.GroupID); realName != "" {
				name = realName
			}
		}

		if len(members) == 0 {
			sb.WriteString(fmt.Sprintf("群「%s」暂无成员缓存（适配器未返回成员列表，可能是该群无成员或拉取失败）。\n", name))
			continue
		}

		// 无关键词：只报总人数，不铺昵称（几百人的群全铺出来毫无价值密度）。
		if keyword == "" {
			sb.WriteString(fmt.Sprintf("群「%s」共有 %d 位成员（未给关键词，不列出昵称；要找某人请带上 keyword）。\n", name, len(members)))
			continue
		}

		// 有关键词：在昵称里模糊匹配，也允许直接填QQ号精确命中（但输出只给昵称，不带QQ号）。
		matched := make([]platform.MemberInfo, 0, 8)
		for _, m := range members {
			if strings.Contains(strings.ToLower(m.Nickname), keyword) || m.UserID == keyword {
				matched = append(matched, m)
			}
		}
		if len(matched) == 0 {
			sb.WriteString(fmt.Sprintf("群「%s」里没有昵称含「%s」的成员（共 %d 位成员）。\n", name, keyword, len(members)))
			continue
		}
		sb.WriteString(fmt.Sprintf("群「%s」里昵称含「%s」的成员有 %d 位：\n", name, keyword, len(matched)))
		for i, m := range matched {
			if i >= keywordMatchMax {
				sb.WriteString(fmt.Sprintf("  ...（还有 %d 位未列出，请给更精确的关键词）\n", len(matched)-i))
				break
			}
			sb.WriteString(fmt.Sprintf("- %s\n", m.Nickname))
		}
	}
	if keyword != "" {
		sb.WriteString("\n注：成员列表基于最近缓存，未发言成员可能缺失。")
	}
	logger.Sugar.Infow("[内置工具] list_group_members", "group_name", groupName, "keyword", keyword, "group_count", len(groups))
	return sb.String(), nil
}

// registerRelayTask 注册隐藏工具：定时/延时执行任务（可跨群也可本群，不带时间则当场执行）。
// 任务会作为单次临时指令注入目标群规划器上下文顶部，不计入目标群聊天历史。
// group_name 留空 = 在当前群执行；填群名 = 去目标群执行（配合 list_groups 使用）。
func (r *BuiltinToolRegistry) registerRelayTask() {
	r.addTool("relay_task", builtinToolEntry{
		Def: config.ToolDefData{
			Name: "relay_task",
			Description: "在指定群（或本群）交给那个群的机器人一件事去办：content 写清“要办什么”，由那个群的机器人自己决定怎么措辞、要不要@人。单次、不进聊天记录、做完即消失。\n何时使用：对方要你做一件“之后才做”的事——定时提醒某人、到点叫某人、稍后转达一句话、或把话带到别的群。\n不要用于：只是随口提到时间词（明天、6点）而并没有要你真的去做；也不要用于本轮就能答完的事（查资料用 web_search，查记忆用 query_memory）；本群现在就说一句话也不需要它。\n" +
				"group_name 不填则在本群执行（当前对话所在群）；想指定其他群时填目标群群名（可先 list_groups 查看）。可指定时间定时执行（when 不带则立即执行）。content 只需写'要完成的事'，怎么组织语言、是否@人由机器人自己决定；如果要一字不差地发某句话，就用 message 参数（逐字发出，不经过目标群的机器人）。",
			Parameters: []config.ToolParamData{
				{Name: "group_name", Type: "string", Description: "目标群群名。不填 = 在当前群（本群）执行。要发给其他群时才填群名（可用 list_groups 确认群名）", Required: false},
				{Name: "content", Type: "string", Description: "要办的事：写清“让那个群的机器人去做什么”，第三人称的意图，一句话即可。\n正例（通用写法）：'提醒某人 9 点开会'、'问问对方那件事定了没'。\n反例（不要这样写）：'老王，记得 9 点开会'——这是要发的措辞、不是任务；写成这样会让机器人以为群里有人在说这句话，于是去回应它而不是去办。\n不要写时间（时间由 when 参数单独管理），也不要自己加@某人（怎么@由机器人自己决定）。", Required: false},
				{Name: "message", Type: "string", Description: "要原样发到目标群的一条消息（逐字发送，不经过那个群的机器人，也不会被改写）。\n用途：需要“在某个群、某个时间，一字不差地发这句话”时用它；预知这属于“发消息”而不是“派活”时才用。\n与 content 二选一：给了 message 就只发消息，不再触发目标群的机器人。\n不要写时间（时间由 when 参数单独管理）。", Required: false},
				{Name: "when", Type: "string", Description: "可选，定时执行时间。必须填 RFC3339 格式的绝对时间戳（含年月日时分和时区）。你知道当前日期时间（见系统提示），据此把用户说的'几点/几天后'换算成具体时间戳填入。不填则立即执行", Required: false},
			},
			Visibility: "deferred",
			ToolType:   "core",
		},
		Handler: r.handleRelayTask,
	})
}

func (r *BuiltinToolRegistry) handleRelayTask(args map[string]any, ctx *BuiltinToolContext) (string, error) {
	groupName, _ := args["group_name"].(string)
	content := strings.TrimSpace(getStringArg(args, "content"))
	message := strings.TrimSpace(getStringArg(args, "message"))
	if content == "" && message == "" {
		return "", fmt.Errorf("relay_task 需要提供 content（要办的事）或 message（要原样发出的消息）之一")
	}

	// group_name 留空 = 当前群（本群）。ctx.GroupID 是当前对话所在群。
	var target storage.GroupInfo
	if groupName == "" {
		if ctx == nil || ctx.GroupID == "" {
			return "", fmt.Errorf("当前不在群聊中，无法在本群执行，请指定 group_name")
		}
		target = storage.GroupInfo{GroupID: ctx.GroupID, Name: ctx.SessionID}
	} else {
		groups, err := storage.FindGroupByName("qq", groupName)
		if err != nil {
			return "", fmt.Errorf("查询群信息失败: %v", err)
		}
		if len(groups) == 0 {
			return fmt.Sprintf("未找到名为「%s」的群。可先用 list_groups 查看可用群名。", groupName), nil
		}
		target = groups[0]
	}

	// 解析定时时间：when 参数为空则当场执行。
	delay := time.Duration(0)
	if whenRaw, _ := args["when"].(string); whenRaw != "" {
		d, err := parseWhenDuration(whenRaw)
		if err != nil {
			return "", fmt.Errorf("when 参数解析失败: %v", err)
		}
		delay = d
	}

	// 路径一：message = 把这条消息原样发到目标群，不经过目标群的规划器/回复器。
	// 这正是"在某个群、某个时间，发某条消息"的用法，逐字发送最省也最准。
	if message != "" {
		if r.directSendFn == nil {
			return "", fmt.Errorf("直发消息功能未启用")
		}
		if delay > 0 {
			r.scheduler.AddAfter(delay, func() { r.directSend(target, message) })
			return fmt.Sprintf("已记住，会在%s到「%s」发出这条消息。",
				formatTriggerTime(time.Now().Add(delay)), target.Name), nil
		}
		r.directSend(target, message)
		return fmt.Sprintf("已把消息发到「%s」。", target.Name), nil
	}

	// 路径二：content = 交给目标群的机器人去办（由它自己决定措辞与是否@人）。
	if delay > 0 {
		if r.crossGroupRelayFn == nil {
			return "", fmt.Errorf("跨群带话功能未启用")
		}
		r.scheduler.AddAfter(delay, func() {
			r.relay(target, content)
		})
		// 自然语言返回：告知"已记住 + 何时去哪个群"，让 Replyer 能人性化转述。
		whenText := formatTriggerTime(time.Now().Add(delay))
		return fmt.Sprintf("已记住，会在%s到「%s」转达。", whenText, target.Name), nil
	}

	// 当场执行
	if r.crossGroupRelayFn == nil {
		return "", fmt.Errorf("跨群带话功能未启用")
	}
	r.relay(target, content)
	return fmt.Sprintf("已到「%s」转达。", target.Name), nil
}

// directSend 把一条消息原样发到目标群（实际发送由宿主回调完成，不触发目标群的规划器）。
func (r *BuiltinToolRegistry) directSend(target storage.GroupInfo, text string) {
	if r.directSendFn == nil {
		logger.Sugar.Warnw("[relay_task] 直发消息回调未注入，无法发送", "group_id", target.GroupID)
		return
	}
	if err := r.directSendFn(target.GroupID, text); err != nil {
		logger.Sugar.Warnw("[relay_task] 直发消息失败", "group_id", target.GroupID, "error", err)
		return
	}
	logger.Sugar.Infow("[relay_task] 已直发消息", "group_id", target.GroupID, "content_len", len([]rune(text)))
}

// formatTriggerTime 把触发时刻格式化成自然说法：今天上午7点 / 明天下午3点 / 3天后下午3点30分等。
func formatTriggerTime(t time.Time) string {
	now := time.Now()
	dayOffset := int(t.YearDay()) - int(now.YearDay())
	// 跨年场景简单兜底：直接用日期。
	var prefix string
	switch {
	case dayOffset == 0:
		prefix = "今天"
	case dayOffset == 1:
		prefix = "明天"
	case dayOffset > 1:
		prefix = fmt.Sprintf("%d天后", dayOffset)
	default:
		// 跨年或已过，用日期兜底
		return t.Format("1月2日15:04")
	}

	hh := t.Hour()
	period := "上午"
	if hh == 0 {
		period = "凌晨"
	} else if hh == 12 {
		period = "中午"
	} else if hh > 12 {
		period = "下午"
		hh -= 12
	}

	base := fmt.Sprintf("%s%s%d点", prefix, period, hh)
	if t.Minute() > 0 {
		base += fmt.Sprintf("%d分", t.Minute())
	}
	return base
}

// relay 实际执行跨群带话（由宿主回调完成规划器注入）。
func (r *BuiltinToolRegistry) relay(target storage.GroupInfo, content string) {
	if r.crossGroupRelayFn == nil {
		logger.Sugar.Warnw("[relay_task] 跨群带话回调未注入，无法执行", "group_id", target.GroupID)
		return
	}
	r.crossGroupRelayFn(target.GroupID, content)
	logger.Sugar.Infow("[relay_task] 跨群带话已触发", "group_id", target.GroupID, "content_len", len([]rune(content)))
}

// 时间解析正则
var (
	reWhenDateTime = regexp.MustCompile(`^(\d{4})-(\d{1,2})-(\d{1,2})[T\s](\d{1,2}):(\d{2})(?::(\d{2}))?(?:\s*([+-]\d{2}:?\d{2}|Z))?$`) // RFC3339 或日期时间
	reWhenHM       = regexp.MustCompile(`^(\d{1,2}):(\d{2})$`)                                                                          // 07:00 / 7:30
	reWhenNdays    = regexp.MustCompile(`^(\d+)\s*(?:天|日|d|D)\s*(?:后)?\s*(?:(\d{1,2})\s*[点时:]\s*(\d{2})?)?$`)                           // 3天后 07:00 / 3d 7:30 / 3天7点 / 3天后7点
	reWhenDur      = regexp.MustCompile(`(?i)(\d+(?:\.\d+)?)\s*(天|日|d|小时|时|h|分钟|分|m|秒|s)`)                                              // 匹配 3天 / 5小时 / 90分钟 / 30m 片段（可多个）
	reWhenNatural  = regexp.MustCompile(`(?i)(明天|今晚|今天|凌晨|早上|上午|中午|下午|晚上|明早)(\d{1,2})[点时:]?(\d{2})?`)                                   // 明天7点 / 今晚8点 / 晚上7:30
)

// parseWhenDuration 解析 when 参数，支持尽可能多的时间表达：
//
//	相对时长：30m、2h、1h30m、90m、3天、5小时、3d12h、2天5小时
//	时刻：07:00、7:30（今天，已过则明天）
//	N天后的时刻：3天后 07:00、3d 7:30
//	自然语言：5小时后、3天后7点、明天7点、今晚8点、早上7点
//	时间戳：2026-09-23T07:00:00+08:00、2026-09-23 07:00
//
// 返回从现在到执行时刻的延迟时长；解析失败返回错误。
func parseWhenDuration(when string) (time.Duration, error) {
	w := strings.TrimSpace(when)
	if w == "" {
		return 0, nil
	}

	now := time.Now()

	// 1) 标准相对时长（Go 原生：30m/2h/1h30m）
	if d, err := time.ParseDuration(w); err == nil {
		if d <= 0 {
			return 0, nil
		}
		return d, nil
	}

	// 2) N天后的时刻：3天后 07:00 / 3d 7:30 / 3天后7点（比自然时长更具体，先判断）
	if m := reWhenNdays.FindStringSubmatch(w); m != nil {
		days, _ := strconv.Atoi(m[1])
		if m[2] != "" {
			h, _ := strconv.Atoi(m[2])
			mi, _ := strconv.Atoi(m[3])
			base := now.AddDate(0, 0, days)
			target := time.Date(base.Year(), base.Month(), base.Day(), h, mi, 0, 0, now.Location())
			if target.Before(now) {
				target = target.AddDate(0, 0, 1)
			}
			return target.Sub(now), nil
		}
		return time.Duration(days) * 24 * time.Hour, nil
	}

	// 3) 自然语言相对时长：5小时后 / 3天后 / 90分钟 / 2天5小时
	if d, ok := parseNaturalDuration(w); ok {
		if d <= 0 {
			return 0, nil
		}
		return d, nil
	}

	// 4) 时间戳 / 完整日期时间（带时区或无时区）
	if m := reWhenDateTime.FindStringSubmatch(w); m != nil {
		layout := "2006-1-2T15:04"
		value := m[1] + "-" + m[2] + "-" + m[3] + "T" + m[4] + ":" + m[5]
		if m[6] != "" {
			layout = "2006-1-2T15:04:05"
			value += ":" + m[6]
		}
		loc := time.Local
		if m[7] != "" {
			if m[7] == "Z" {
				loc = time.UTC
			} else {
				offset := strings.Replace(m[7], ":", "", 1)
				sign := 1
				if strings.HasPrefix(offset, "-") {
					sign = -1
					offset = strings.TrimPrefix(offset, "-")
				} else {
					offset = strings.TrimPrefix(offset, "+")
				}
				h, _ := strconv.Atoi(offset[:2])
				mn := 0
				if len(offset) > 2 {
					mn, _ = strconv.Atoi(offset[2:])
				}
				loc = time.FixedZone("", sign*(h*3600+mn*60))
			}
		}
		if t, err := time.ParseInLocation(layout, value, loc); err == nil {
			d := t.Sub(now)
			if d < 0 {
				return 0, nil // 已过期，立即执行
			}
			return d, nil
		}
	}

	// 5) 时刻 07:00（今天，已过则明天）
	if m := reWhenHM.FindStringSubmatch(w); m != nil {
		h, _ := strconv.Atoi(m[1])
		mi, _ := strconv.Atoi(m[2])
		target := time.Date(now.Year(), now.Month(), now.Day(), h, mi, 0, 0, now.Location())
		if !target.After(now) {
			target = target.Add(24 * time.Hour)
		}
		return target.Sub(now), nil
	}

	// 6) 自然语言时刻：明天7点 / 今晚8点 / 早上7点
	if m := reWhenNatural.FindStringSubmatch(w); m != nil {
		keyword := m[1]
		hour, _ := strconv.Atoi(m[2])
		minute := 0
		if m[3] != "" {
			minute, _ = strconv.Atoi(m[3])
		}
		// 下午/晚上/今晚 → +12（若 <=12）
		switch keyword {
		case "下午", "晚上", "今晚":
			if hour < 12 {
				hour += 12
			}
		case "中午":
			if hour < 11 {
				hour += 12
			}
		}
		dayOffset := 0
		if strings.Contains(keyword, "明天") || strings.Contains(keyword, "明早") {
			dayOffset = 1
		}
		target := time.Date(now.Year(), now.Month(), now.Day()+dayOffset, hour, minute, 0, 0, now.Location())
		if !target.After(now) {
			target = target.Add(24 * time.Hour)
		}
		return target.Sub(now), nil
	}

	return 0, fmt.Errorf("无法识别的时间格式 %q（支持 07:00 时刻、3天后 07:00、5小时后、明天7点、RFC3339 时间戳等）", when)
}

// parseNaturalDuration 解析自然语言相对时长：5小时后 / 3天后 / 90分钟 / 2天5小时 / 3d12h。
func parseNaturalDuration(w string) (time.Duration, bool) {
	w = strings.TrimSpace(w)
	// 去掉可能的中文"后"
	w = strings.TrimSuffix(w, "后")
	w = strings.TrimSpace(w)
	if w == "" {
		return 0, false
	}

	// 标准 time.ParseDuration 处理 3d12h 这类：Go 不认 d，先特殊处理"数字d数字h"
	if m := regexp.MustCompile(`(?i)^(\d+)\s*d\s*(\d+)\s*h$`).FindStringSubmatch(w); m != nil {
		d, _ := strconv.Atoi(m[1])
		h, _ := strconv.Atoi(m[2])
		return time.Duration(d)*24*time.Hour + time.Duration(h)*time.Hour, true
	}

	// 逐个匹配 数字+单位 片段（支持 天/小时/分钟/秒 与 d/h/m/s）
	total := time.Duration(0)
	matchedAny := false
	for _, mm := range reWhenDur.FindAllStringSubmatch(w, -1) {
		if len(mm) < 3 {
			continue
		}
		val, err := strconv.ParseFloat(mm[1], 64)
		if err != nil {
			continue
		}
		unit := mm[2]
		var mult time.Duration
		switch unit {
		case "天", "日", "d", "D":
			mult = 24 * time.Hour
		case "小时", "时", "h", "H":
			mult = time.Hour
		case "分钟", "分", "m", "M":
			mult = time.Minute
		case "秒", "s", "S":
			mult = time.Second
		default:
			continue
		}
		total += time.Duration(val * float64(mult))
		matchedAny = true
	}
	if !matchedAny {
		return 0, false
	}
	if total <= 0 {
		return 0, true
	}
	return total, true
}
