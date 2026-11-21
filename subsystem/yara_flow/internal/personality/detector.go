package personality

import "strings"

func hasAny(s string, subs ...string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

// DetectEmotionEffects 从一条用户消息推断一组情绪触发（可同时命中多个）。
// 规则只认"对方流露的情绪信号"，不认话题：聊代码、发问这类主题不决定语瞳心情，
// 只有对方是开心、难过、愤怒、还是被夸/被骂，才与语瞳的心情相关，因此放任何话题都通用。
// 纯本地、零 LLM 成本、可预测；一条消息可命中多个触发（如"哈哈我成功了"→逗笑+分享好消息），
// 每个触发按强度档位(1轻/2中/3强)缩放步长。无任何命中时退化为 TriggerCasualChat。
func DetectEmotionEffects(text string) []EmotionEffect {
	t := strings.ToLower(strings.TrimSpace(text))
	effects := []EmotionEffect{}

	intensity := detectIntensity(t)

	add := func(tr EmotionTrigger) {
		effects = append(effects, EmotionEffect{Trigger: tr, Intensity: intensity})
	}

	// 被夸/被认可
	if hasAny(t, "夸", "厉害", "好强", "真棒", "真牛", "牛啊", "六六", "还不错", "爱了", "佩服",
		"优秀", "聪明", "好看", "帅气", "赞", "能干", "靠谱", "贴心", "开窍", "给力", "加分", "好可爱") {
		add(TriggerPraised)
	}
	// 被骂/被攻击（人身攻击，词条集中在"冲我来"的负面对立）
	if hasAny(t, "滚", "蠢", "笨", "傻", "垃圾", "废物", "滚蛋", "白痴", "蠢货", "弱鸡", "菜鸡",
		"傻逼", "有病", "恶心死了", "讨厌死", "烦死你", "气死你", "能不能滚") {
		add(TriggerCriticized)
	}
	// 被道谢
	if hasAny(t, "谢谢", "辛苦", "谢了", "感激", "感谢", "帮了大忙", "拜托", "麻烦你", "有心了") {
		add(TriggerThanked)
	}
	// 对方说了逗笑的话
	if hasAny(t, "哈哈", "哈哈哈", "笑死", "好笑", "hhhh", "233", "笑不活", "绷不住", "笑飞", "xswl") {
		add(TriggerFunnyMessage)
	}
	// 对方分享好消息/成就
	if hasAny(t, "成功", "成了", "搞定", "太好了", "中奖", "考过", "上岸", "升职", "结婚", "发布",
		"上线", "赢了", "过关", "录取", "通过", "惊喜", "开心", "快乐", "爽", "耶", "万岁",
		"终于", "达成", "实现", "出炉", "好消息") {
		add(TriggerHappyShare)
	}
	// 对方倾诉难过/坏消息
	if hasAny(t, "难受", "难过", "哭了", "委屈", "压力", "好累", "累死", "失眠", "失败", "挂科",
		"被辞", "分手", "丢了", "丢了", "生病", "住院", "崩溃", "想哭", "emo", "崩了", "好惨",
		"倒霉", "糟糕", "糟了", "真难") {
		add(TriggerSadShare)
	}
	// 对方愤怒/吐槽（对事情或第三方发火，语瞳同仇敌忾）
	if hasAny(t, "气死", "离谱", "受不了", "什么玩意", "抓狂", "无语", "炸了", "愤怒", "吐槽",
		"服了", "烦人", "太气", "气炸", "坑人", "恶心人") {
		add(TriggerAngryShare)
	}
	// 对方抛出有意思的新话题 / 请教深挖 → 勾起好奇（不按"是不是问句"，按有没有新意）
	if hasAny(t, "有意思", "新奇", "新鲜", "有趣", "怎么说", "展开", "展开讲讲", "多讲讲", "细说",
		"详细说说", "讲解", "然后呢", "还有呢", "你怎么看", "你怎么想", "你觉得呢", "你觉得这个", "你咋看",
		"说说看法", "请教", "求教", "求指教", "跟你商量", "聊到", "有个想法", "听了感兴趣") {
		add(TriggerCuriousAsk)
	}
	// 对方客套寒暄 / 机械应答 → 没啥新意，略感无聊（给"无聊"一个与快乐无关的回升来源）
	if hasAny(t, "在吗", "早上好", "早安", "晚上好", "晚安", "拜拜", "白白", "再见", "好的好的", "收到",
		"嗯嗯", "哦哦", "懂了", "明白了", "好滴", "好嘞", "行吧", "好吧") {
		add(TriggerSmallTalk)
	}

	if len(effects) == 0 {
		effects = append(effects, EmotionEffect{Trigger: TriggerCasualChat, Intensity: intensity})
	}
	return effects
}

// detectIntensity 根据消息的强调程度推断强度档位：1轻 / 2中 / 3强。
// 感叹号连发、重复字或强烈程度词 → 强；语气词弱化 → 轻；其余默认中。
func detectIntensity(t string) int {
	if strings.Contains(t, "！！！") || strings.Contains(t, "!!") ||
		hasAny(t, "太", "超级", "非常", "真的", "特别", "巨", "超", "好厉害", "太强", "太好了", "绝了") {
		return 3
	}
	if hasAny(t, "还行", "有点", "一般", "略", "稍微") {
		return 1
	}
	return 2
}

// TriggerAttitudeDelta 把一个情绪触发映射为语瞳对"触发它的那个人"的情绪倾向变化量。
// 正=更亲近，负=更疏远。只对已建立画像的人累计。
func TriggerAttitudeDelta(t EmotionTrigger) float64 {
	switch t {
	case TriggerPraised:
		return 0.12
	case TriggerThanked:
		return 0.08
	case TriggerFunnyMessage:
		return 0.05
	case TriggerHappyShare: // 对方把好消息告诉语瞳 → 更亲近
		return 0.06
	case TriggerSadShare: // 对方把难处告诉语瞳 → 建立信任，稍亲近
		return 0.04
	case TriggerAngryShare: // 一同吐槽 → 同仇敌忾，微微亲近
		return 0.02
	case TriggerCuriousAsk: // 对方愿意跟语瞳深聊 → 相互投入，微微亲近
		return 0.02
	case TriggerCriticized:
		return -0.15
	default:
		return 0
	}
}

// hasTrigger 判断一次命中里是否包含指定触发类型。
func hasTrigger(hits []EmotionEffect, tr EmotionTrigger) bool {
	for _, h := range hits {
		if h.Trigger == tr {
			return true
		}
	}
	return false
}

// NeedsEmotionLLMFallback 判断这条消息是否"拿不准、需要升级给 LLM 兜底"。
// 只有两种极少数情况会额外调一次 LLM：
//  1. 规则命中自相矛盾（同一条既"被夸"又"被骂"）→ 多半是反话/复杂情绪，需要模型消歧定主情绪；
//  2. 规则零命中（退化为闲聊），但句子带感叹号且不短 → 可能藏着规则抓不到的讽刺/委婉表达。
//
// 其余消息一律保持纯规则判定，零附加 token 成本。返回 true 才算一次"该兜底"。
func NeedsEmotionLLMFallback(text string, hits []EmotionEffect) bool {
	t := strings.ToLower(strings.TrimSpace(text))
	if len(t) < 2 {
		return false
	}
	// 情况1：自相矛盾的信号
	if hasTrigger(hits, TriggerPraised) && hasTrigger(hits, TriggerCriticized) {
		return true
	}
	// 情况2：零命中 + 感叹号 → 疑似藏着非字面情绪
	if len(hits) == 1 && hits[0].Trigger == TriggerCasualChat {
		if (strings.Contains(t, "！") || strings.Contains(t, "!")) && len([]rune(t)) >= 4 {
			return true
		}
	}
	return false
}
