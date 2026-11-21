package platform

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// atQQNumberRegex 匹配 @纯数字 的模式（如 @2583705834），用于清理消息中的 QQ号残留
var atQQNumberRegex = regexp.MustCompile(`\s*@\d{5,12}\s*`)

type MessageComponent interface {
	GetType() string
	Process() string
}

type TextComponent struct {
	Text string
}

func (c *TextComponent) GetType() string { return "text" }
func (c *TextComponent) Process() string { return c.Text }

type ImageComponent struct {
	URL       string
	Width     int
	Height    int
	Size      int
	IsSticker bool
}

func (c *ImageComponent) GetType() string { return "image" }
func (c *ImageComponent) Process() string { return "[图片]" }

type EmojiComponent struct {
	ID   string
	Name string
}

func (c *EmojiComponent) GetType() string { return "emoji" }
func (c *EmojiComponent) Process() string {
	if c.Name != "" {
		return fmt.Sprintf("[表情：%s]", c.Name)
	}
	if name, ok := qqFaceNames[c.ID]; ok {
		return fmt.Sprintf("[表情：%s]", name)
	}
	// 未知表情不输出占位符，避免污染内容（Llm 通过 HasEmoji 知道是表情）
	log.Warnw("未知QQ表情ID，请补充到qqFaceNames", "id", c.ID)
	return ""
}

// QQ 内置表情 ID → 名称映射
// 以 Napcat 适配器实际收发的 QQ 表情数据为准，冲突时优先采用 qq_emoji_list 映射
var qqFaceNames = map[string]string{
	"0":   "惊讶",
	"1":   "撇嘴",
	"2":   "色",
	"3":   "发呆",
	"4":   "得意",
	"5":   "流泪",
	"6":   "害羞",
	"7":   "闭嘴",
	"8":   "睡",
	"9":   "大哭",
	"10":  "尴尬",
	"11":  "发怒",
	"12":  "调皮",
	"13":  "呲牙",
	"14":  "微笑",
	"15":  "难过",
	"16":  "酷",
	"18":  "抓狂",
	"19":  "吐",
	"20":  "偷笑",
	"21":  "可爱",
	"22":  "白眼",
	"23":  "傲慢",
	"24":  "饥饿",
	"25":  "困",
	"26":  "惊恐",
	"27":  "流汗",
	"28":  "憨笑",
	"29":  "悠闲",
	"30":  "奋斗",
	"31":  "咒骂",
	"32":  "疑问",
	"33":  "嘘",
	"34":  "晕",
	"35":  "折磨",
	"36":  "衰",
	"37":  "骷髅",
	"38":  "敲打",
	"39":  "再见",
	"41":  "发抖",
	"42":  "爱情",
	"43":  "跳跳",
	"46":  "猪头",
	"49":  "拥抱",
	"53":  "蛋糕",
	"54":  "闪电",
	"55":  "炸弹",
	"56":  "刀",
	"57":  "足球",
	"59":  "便便",
	"60":  "咖啡",
	"61":  "饭",
	"63":  "玫瑰",
	"64":  "凋谢",
	"66":  "爱心",
	"67":  "心碎",
	"69":  "礼物",
	"74":  "太阳",
	"75":  "月亮",
	"76":  "赞",
	"77":  "踩",
	"78":  "握手",
	"79":  "胜利",
	"84":  "飞吻",
	"85":  "怄火",
	"86":  "西瓜",
	"89":  "发抖",
	"96":  "冷汗",
	"97":  "擦汗",
	"98":  "抠鼻",
	"99":  "鼓掌",
	"100": "糗大了",
	"101": "坏笑",
	"102": "左哼哼",
	"103": "右哼哼",
	"104": "哈欠",
	"105": "鄙视",
	"106": "委屈",
	"107": "快哭了",
	"108": "阴险",
	"109": "左亲亲",
	"110": "吓",
	"111": "可怜",
	"112": "菜刀",
	"113": "瓢虫",
	"114": "篮球",
	"115": "勾引",
	"116": "示爱",
	"117": "差劲",
	"118": "爱你",
	"119": "抱拳",
	"120": "拳头",
	"121": "差劲",
	"122": "磕头",
	"123": "NO",
	"124": "OK",
	"125": "转圈",
	"126": "激动",
	"127": "街舞",
	"128": "献吻",
	"129": "挥手",
	"130": "右太极",
	"137": "鞭炮",
	"144": "喝彩",
	"146": "爆筋",
	"147": "棒棒糖",
	"168": "迎财",
	"169": "手枪",
	"170": "头大",
	"171": "茶",
	"172": "眨眼睛",
	"173": "泪奔",
	"174": "无奈",
	"175": "卖萌",
	"176": "小纠结",
	"177": "喷血",
	"178": "斜眼笑",
	"179": "doge",
	"180": "只想和你",
	"181": "戳一戳",
	"182": "笑哭",
	"183": "我最美",
	"184": "再见",
	"185": "羊驼",
	"186": "挑眉",
	"187": "幽灵",
	"188": "裂开",
	"189": "抱头",
	"190": "搞怪",
	"191": "摸鱼",
	"192": "叹气",
	"193": "调整心情",
	"194": "认真工作",
	"199": "举牌牌",
	"200": "庆祝",
	"201": "点赞",
	"202": "我没事",
	"204": "呼叫",
	"205": "甩头",
	"206": "接住",
	"207": "自闭",
	"208": "秃头",
	"209": "压力",
	"210": "害怕",
	"211": "打工人",
	"212": "托腮",
	"213": "裂开",
	"214": "叹气",
	"215": "哇",
	"262": "脑阔疼",
	"263": "沧桑",
	"264": "捂脸",
	"265": "辣眼睛",
	"266": "哦哟",
	"267": "头秃",
	"268": "问号脸",
	"269": "暗中观察",
	"270": "emm",
	"271": "吃瓜",
	"272": "呵呵哒",
	"273": "我酸了",
	"277": "汪汪",
	"281": "无眼笑",
	"282": "敬礼",
	"283": "狂笑",
	"284": "面无表情",
	"285": "摸鱼",
	"286": "魔鬼笑",
	"287": "哦",
	"289": "睁眼",
	"293": "摸锦鲤",
	"294": "期待",
	"295": "拿到红包",
	"297": "拜谢",
	"298": "元宝",
	"299": "牛啊",
	"300": "胖三斤",
	"302": "左拜年",
	"303": "右拜年",
	"305": "右亲亲",
	"306": "牛气冲天",
	"307": "喵喵",
	"311": "打call",
	"312": "变形",
	"314": "仔细分析",
	"315": "庆祝",
	"316": "惊喜",
	"317": "菜汪",
	"318": "崇拜",
	"319": "比心",
	"320": "庆祝",
	"321": "拉面",
	"322": "绿帽子",
	"323": "嫌弃",
	"324": "吃糖",
	"325": "惊吓",
	"326": "生气",
	"327": "好快乐",
	"328": "拜年",
	"329": "可以吗",
	"330": "学习",
	"331": "太棒了",
	"332": "举牌牌",
	"333": "烟花",
	"334": "虎虎生威",
	"335": "爆火",
	"336": "豹富",
	"337": "花朵脸",
	"338": "我想开了",
	"339": "舔屏",
	"340": "恭喜发财",
	"341": "打招呼",
	"342": "酸Q",
	"343": "我方了",
	"344": "大怨种",
	"345": "红包多多",
	"346": "你真棒棒",
	"347": "大展宏兔",
	"349": "坚强",
	"350": "贴贴",
	"351": "敲敲",
	"352": "咦",
	"353": "拜托",
	"354": "尊嘟假嘟",
	"355": "耶",
	"356": "666",
	"357": "裂开",
	"392": "龙年快乐",
	"393": "新年中龙",
	"394": "新年大龙",
	"395": "略略略",
}

type StickerComponent struct {
	URL string
}

func (c *StickerComponent) GetType() string { return "sticker" }
func (c *StickerComponent) Process() string { return "[表情包]" }

type AtComponent struct {
	QQ   string
	Name string
}

func (c *AtComponent) GetType() string { return "at" }
func (c *AtComponent) Process() string {
	// @全体成员：适配器常发两个段（qq=all 的真段 + 一个只有名字的段），
	// 统一渲染成"@全体成员"，别把内部的 "all" 漏给模型看；重复的由外层折叠。
	if isAtAllTarget(c.QQ, c.Name) {
		return "@全体成员 "
	}
	if c.Name != "" {
		// 人名后补一个空格，避免 @名字 与后续内容粘连（结尾多余空格会被 TrimSpace 清理）
		return fmt.Sprintf("@%s ", c.Name)
	}
	return fmt.Sprintf("@%s", c.QQ)
}

// isAtAllTarget 判断一个 at 段是否指向"全体成员"：
// qq 为 all，或名字本身就是 all/所有人/全体成员这类变体。
func isAtAllTarget(qq, name string) bool {
	if strings.EqualFold(strings.TrimSpace(qq), "all") {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "all", "everyone", "所有人", "全体成员", "全部人", "全体群友", "全体群员", "全体人":
		return true
	}
	return false
}

// atAllVariantPattern 文本里出现的"@all/@所有人/@全体成员"等写法（含内部占位写法）。
var atAllVariantPattern = regexp.MustCompile(`(?i)@(all\b|everyone\b|所有人|全体成员|全部人|全体群友|全体群员|全体人)`)

// repeatedAtAllPattern 连续出现（中间只有空白）的多个"@全体成员"。
var repeatedAtAllPattern = regexp.MustCompile(`(?:\s*@全体成员)+`)

// atAllSpacesPattern 由段拼接产生的连续空白（半角空格/制表/全角空格）。
var atAllSpacesPattern = regexp.MustCompile("[ \\t　]+")

// normalizeAtAll 统一"@全体成员"的写法并折叠重复：
// 适配器常会把一次艾特全体拆成"文本 @all" + "at 段 qq=all"，原样拼出来就是 "@all @all"，
// 模型会当成两个不同的对象。这里统一成 "@全体成员"，重复的合并成一个。
func normalizeAtAll(s string) string {
	s = atAllVariantPattern.ReplaceAllString(s, " @全体成员")
	s = repeatedAtAllPattern.ReplaceAllString(s, " @全体成员")
	s = atAllSpacesPattern.ReplaceAllString(s, " ")
	return strings.TrimSpace(s)
}

// hasString 判断切片里是否已包含某个值。
func hasString(slice []string, v string) bool {
	for _, s := range slice {
		if s == v {
			return true
		}
	}
	return false
}

type VoiceComponent struct {
	URL string
}

func (c *VoiceComponent) GetType() string { return "voice" }
func (c *VoiceComponent) Process() string { return "[语音]" }

type ForwardComponent struct {
	Content []any // 转发消息中的嵌套消息段
}

func (c *ForwardComponent) GetType() string { return "forward" }
func (c *ForwardComponent) Process() string { return "[转发消息]" }

type ReplyComponent struct {
	MessageID string
	SenderID  string
}

func (c *ReplyComponent) GetType() string { return "reply" }
func (c *ReplyComponent) Process() string { return "" }

func parseComponent(seg map[string]any) MessageComponent {
	segType, _ := seg["type"].(string)

	switch segType {
	case "text":
		text, _ := seg["text"].(string)
		return &TextComponent{Text: text}

	case "image_url":
		image := &ImageComponent{}
		if imageUrl, ok := seg["image_url"].(map[string]any); ok {
			if url, ok := imageUrl["url"].(string); ok {
				image.URL = url
			}
			if width, ok := imageUrl["width"].(float64); ok {
				image.Width = int(width)
			}
			if height, ok := imageUrl["height"].(float64); ok {
				image.Height = int(height)
			}
			if subType, ok := imageUrl["sub_type"].(float64); ok && int(subType) == 1 {
				image.IsSticker = true
			}
		}
		if image.URL == "" {
			if url, ok := seg["url"].(string); ok {
				image.URL = url
			}
		}
		if subType, ok := seg["sub_type"].(float64); ok && int(subType) == 1 {
			image.IsSticker = true
		}
		return image

	case "image":
		image := &ImageComponent{}
		if url, ok := seg["url"].(string); ok {
			image.URL = url
		}
		if imageUrl, ok := seg["image_url"].(map[string]any); ok {
			if url, ok := imageUrl["url"].(string); ok && image.URL == "" {
				image.URL = url
			}
		}
		if subType, ok := seg["sub_type"].(float64); ok && int(subType) == 1 {
			image.IsSticker = true
		}
		return image

	case "sticker", "emoji_image":
		sticker := &StickerComponent{}
		if stickerData, ok := seg["sticker"].(map[string]any); ok {
			if url, ok := stickerData["url"].(string); ok {
				sticker.URL = url
			}
		}
		if sticker.URL == "" {
			if stickerData, ok := seg["emoji_image"].(map[string]any); ok {
				if url, ok := stickerData["url"].(string); ok {
					sticker.URL = url
				}
			}
		}
		if sticker.URL == "" {
			if url, ok := seg["url"].(string); ok {
				sticker.URL = url
			}
		}
		if sticker.URL == "" {
			if imageUrl, ok := seg["image_url"].(map[string]any); ok {
				if url, ok := imageUrl["url"].(string); ok {
					sticker.URL = url
				}
			}
		}
		return sticker

	case "face", "emoji":
		emoji := &EmojiComponent{}
		if id, ok := seg["id"].(string); ok {
			emoji.ID = id
		}
		if name, ok := seg["name"].(string); ok {
			emoji.Name = name
		}
		return emoji

	case "at":
		at := &AtComponent{}
		// 适配器可能把 qq 发成字符串或 JSON 数字，两种都认，避免拿不到 @ 目标
		switch v := seg["qq"].(type) {
		case string:
			at.QQ = v
		case float64:
			at.QQ = fmt.Sprintf("%.0f", v)
		case int64:
			at.QQ = fmt.Sprintf("%d", v)
		}
		if name, ok := seg["name"].(string); ok {
			at.Name = name
		}
		return at

	case "record", "voice":
		voice := &VoiceComponent{}
		// url优先：适配器发来的record段中url是可下载地址，file只是文件名
		if url, ok := seg["url"].(string); ok && url != "" {
			voice.URL = url
		} else if file, ok := seg["file"].(string); ok && file != "" {
			voice.URL = file
		} else if data, ok := seg["data"].(map[string]any); ok {
			if url, ok := data["url"].(string); ok && url != "" {
				voice.URL = url
			} else if file, ok := data["file"].(string); ok && file != "" {
				voice.URL = file
			}
		}
		return voice

	case "forward":
		forward := &ForwardComponent{}
		// 尝试从 data.content 中提取嵌套消息段
		if data, ok := seg["data"].(map[string]any); ok {
			if content, ok := data["content"].([]any); ok {
				forward.Content = content
			}
		}
		// 兼容：content 直接在 seg 层级
		if len(forward.Content) == 0 {
			if content, ok := seg["content"].([]any); ok {
				forward.Content = content
			}
		}
		return forward

	case "reply":
		reply := &ReplyComponent{}
		// message_id 可能是字符串也可能是 JSON 数字（适配器两种都发过），
		// 之前只认字符串会导致图片消息被引用时拿不到被回复消息ID，工具找不到图片。
		switch v := seg["message_id"].(type) {
		case string:
			reply.MessageID = v
		case float64:
			reply.MessageID = fmt.Sprintf("%.0f", v)
		case int64:
			reply.MessageID = fmt.Sprintf("%d", v)
		}
		if senderID, ok := seg["sender_id"]; ok {
			switch v := senderID.(type) {
			case string:
				reply.SenderID = v
			case float64:
				reply.SenderID = fmt.Sprintf("%.0f", v)
			}
		}
		return reply

	default:
		return &TextComponent{Text: fmt.Sprintf("[%s]", segType)}
	}
}

func ProcessMessageSegments(segments []any) (*Message, error) {
	msg := &Message{
		Images:     []ImageInfo{},
		AtUsers:    []string{},
		HasImage:   false,
		HasSticker: false,
		HasEmoji:   false,
		IsAtMe:     false,
		IsAtAll:    false,
		HasVoice:   false,
	}

	botQQ := getBotQQ()
	var contentBuilder strings.Builder

	for _, segment := range segments {
		seg, ok := segment.(map[string]any)
		if !ok {
			continue
		}

		component := parseComponent(seg)
		contentBuilder.WriteString(component.Process())

		switch c := component.(type) {
		case *TextComponent:

		case *ImageComponent:
			msg.HasImage = true
			if c.IsSticker {
				msg.HasSticker = true
			}
			imgType := ImageTypeNormal
			if c.IsSticker {
				imgType = ImageTypeSticker
			}
			msg.Images = append(msg.Images, ImageInfo{
				URL:       c.URL,
				Type:      imgType,
				Width:     c.Width,
				Height:    c.Height,
				IsSticker: c.IsSticker,
			})

		case *StickerComponent:
			msg.HasImage = true
			msg.HasSticker = true
			msg.Images = append(msg.Images, ImageInfo{
				URL:  c.URL,
				Type: ImageTypeEmoji,
			})

		case *EmojiComponent:
			msg.HasEmoji = true

		case *AtComponent:
			// @全体成员：有的适配器一次 @全体 会发两个段（一个 qq=all，一个只有名字），
			// 这里统一认成 at-all，并且只记一次，避免后面把"全体"当两个不同对象处理。
			if isAtAllTarget(c.QQ, c.Name) {
				msg.IsAtAll = true
				msg.IsAtMe = true
				if !hasString(msg.AtUsers, "all") {
					msg.AtUsers = append(msg.AtUsers, "all")
				}
				break
			}
			qq := strings.TrimSpace(c.QQ)
			if qq == "" {
				// 拿不到 QQ 的 at 段（老适配器/仅昵称）不能当成任何人的 @，
				// 否则 bot QQ 未配置时会出现 "" == "" 的误判：@别人被判成 @自己。
				break
			}
			msg.AtUsers = append(msg.AtUsers, qq)
			if botQQ != "" && qq == botQQ {
				msg.IsAtMe = true
			}
			if qq == "all" {
				// @全体成员 天然包含 bot 自己，按 @我 处理，否则"被@必回复"不会触发
				msg.IsAtAll = true
				msg.IsAtMe = true
			}

		case *VoiceComponent:
			msg.HasVoice = true
			if c.URL != "" {
				msg.VoiceURL = c.URL
			}

		case *ForwardComponent:
			msg.IsForward = true
			// 递归统计转发消息中的图片数量
			msg.ForwardImageCount += countImagesRecursive(c.Content)

		case *ReplyComponent:
			msg.ReplyMessageID = c.MessageID
			msg.ReplySenderID = c.SenderID
		}
	}

	msg.Content = contentBuilder.String()
	// 一次 @全体 被拆成"文本 @all"+"at 段"时，正文里会出现两遍，统一成一遍"@全体成员"。
	if msg.IsAtAll {
		msg.Content = normalizeAtAll(msg.Content)
	}
	msg.RawContent = msg.Content

	if msg.IsAtMe {
		msg.Content = removeAtBotTag(msg.Content)
	}

	// 清理所有 @纯数字 的残留（如 @2583705834），QQ号对 LLM 理解无意义
	msg.Content = removeAllAtQQNumbers(msg.Content)

	msg.Content = strings.TrimSpace(msg.Content)

	return msg, nil
}

// countImagesRecursive 递归统计嵌套消息段中的图片数量
// 用于转发消息等包含嵌套内容的消息类型
func countImagesRecursive(segments []any) int {
	count := 0
	for _, seg := range segments {
		segMap, ok := seg.(map[string]any)
		if !ok {
			continue
		}
		segType, _ := segMap["type"].(string)
		switch segType {
		case "image", "image_url":
			count++
		case "forward":
			// 递归处理嵌套的转发消息
			if data, ok := segMap["data"].(map[string]any); ok {
				if content, ok := data["content"].([]any); ok {
					count += countImagesRecursive(content)
				}
			}
			if content, ok := segMap["content"].([]any); ok {
				count += countImagesRecursive(content)
			}
		}
	}
	return count
}

func getBotQQ() string {
	return strings.TrimSpace(cfg.BotQQ)
}

func ExtractSegments(content any) []any {
	switch v := content.(type) {
	case string:
		return []any{
			map[string]any{
				"type": "text",
				"text": v,
			},
		}
	case []any:
		return v
	default:
		return []any{}
	}
}

func removeAtBotTag(content string) string {
	botQQ := getBotQQ()
	if botQQ == "" {
		// 未配置 bot QQ：不能拿空串当匹配模式，否则会把所有 "@" 都删掉
		return content
	}
	patterns := []string{
		fmt.Sprintf("@%s", botQQ),
		fmt.Sprintf("@%s ", botQQ),
		fmt.Sprintf(" @%s", botQQ),
		fmt.Sprintf(" @%s ", botQQ),
	}

	result := content
	for _, pattern := range patterns {
		result = strings.ReplaceAll(result, pattern, "")
	}

	return result
}

// removeAllAtQQNumbers 移除所有 @纯数字 的残留（如 @2583705834）
// QQ号对 LLM 理解消息内容没有意义，且会造成回复中误带 QQ号
func removeAllAtQQNumbers(content string) string {
	return atQQNumberRegex.ReplaceAllString(content, "")
}

func ExtractRawContent(content any) string {
	switch v := content.(type) {
	case string:
		return v
	case []any:
		var result strings.Builder
		for _, seg := range v {
			if segMap, ok := seg.(map[string]any); ok {
				if segType, _ := segMap["type"].(string); segType == "text" {
					if text, ok := segMap["text"].(string); ok {
						result.WriteString(text)
					}
				}
			}
		}
		return result.String()
	default:
		data, err := json.Marshal(content)
		if err != nil {
			return fmt.Sprintf("%v", content)
		}
		return string(data)
	}
}
