package processor

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"YaraFlow/internal/config"
	"YaraFlow/internal/llm"
	"YaraFlow/internal/logger"
	"YaraFlow/internal/platform"
	"YaraFlow/internal/processor/tool"
	"YaraFlow/internal/storage"
)

type MessageProcessor struct {
	config         *config.Config
	visionProvider llm.VisionProvider
}

func NewMessageProcessor(cfg *config.Config, vision llm.VisionProvider) *MessageProcessor {
	return &MessageProcessor{
		config:         cfg,
		visionProvider: vision,
	}
}

func (p *MessageProcessor) Process(message platform.Message) (*platform.ProcessedMessage, error) {
	// 兜底清理：去掉 senderName 前缀（如 "月白清风⁧～喵⁧ : "）
	// 防止 lunar_server.go 中的 senderPrefix 剥离因 Unicode 问题未生效
	content := message.Content
	if message.SenderName != "" {
		senderPrefix := message.SenderName + " : "
		content, _ = strings.CutPrefix(content, senderPrefix)
	}

	// 群名兜底：适配器没提供群名时，用消息表里记录的群名补齐。
	// 规划器/回复器的场景描述要把"当前在哪个群"告诉模型，群名缺失会让它分不清场合。
	if message.GroupID != "" && strings.TrimSpace(message.GroupName) == "" {
		if g, err := storage.FindGroupByID(message.Platform, message.GroupID); err == nil && g != nil && g.Name != "" && g.Name != g.GroupID {
			message.GroupName = g.Name
		}
	}

	result := &platform.ProcessedMessage{
		OriginalMessage: message,
		Content:         content,
		Timestamp:       time.Now().UnixMilli(),
		ReplyMessageID:  message.ReplyMessageID,
		ReplySenderID:   message.ReplySenderID,
	}

	if message.SenderID != "" && message.SenderID != "0" && message.SenderName != "" {
		changed, prevName, err := storage.CheckAndUpdateUserName(message.Platform, message.SenderID, message.SenderName)
		if err != nil {
			logger.Sugar.Debugw("检查用户名变更失败", "error", err)
		} else if changed {
			logger.Sugar.Debugw("用户名称变更", "sender_id", message.SenderID, "prev_name", prevName, "new_name", message.SenderName)
		}
	}

	p.detectAtMentions(message, result)
	p.detectMedia(message, result)
	p.detectEmoji(message, result)
	p.detectUserTone(message, result)
	p.detectFileShare(message, result)

	return result, nil
}

func (p *MessageProcessor) detectAtMentions(message platform.Message, result *platform.ProcessedMessage) {
	botQQ := strings.TrimSpace(p.config.Bot.QQ)
	botNickname := strings.TrimSpace(p.config.Bot.Nickname)
	botAliases := p.config.Bot.Aliases

	if message.IsAtAll {
		// @全体成员包含所有人，也算 @我；但引用原文里的"@全体成员"不算，
		// 因为那只是被引用消息的内容，不是本条消息的 at 段。
		result.IsAtMe = true
		return
	}
	if botQQ != "" && message.IsAtMe {
		result.IsAtMe = true
		return
	}

	if len(message.AtUsers) > 0 {
		for _, userID := range message.AtUsers {
			userID = strings.TrimSpace(userID)
			// 空 ID 不是任何人。以前会把它和未配置的 botQQ("") 相等比较，
			// 导致所有拿不到 QQ 的 @（实际是 @别人）都被判成 @自己。
			if userID == "" {
				continue
			}
			result.MentionedUsers = append(result.MentionedUsers, userID)
			if botQQ != "" && userID == botQQ {
				result.IsAtMe = true
				return
			}
		}
	}

	atPattern := regexp.MustCompile(`@(\d+)`)
	matches := atPattern.FindAllStringSubmatch(message.Content, -1)

	for _, match := range matches {
		if len(match) == 2 {
			userId := match[1]
			result.MentionedUsers = append(result.MentionedUsers, userId)
			if botQQ != "" && userId == botQQ {
				result.IsAtMe = true
				return
			}
		}
	}

	specialMentions := []string{"@我", "@bot", "@机器人", "@Bot", "@BOT", "@Robot", "@ROBOT"}
	for _, mention := range specialMentions {
		if strings.Contains(message.Content, mention) {
			result.IsAtMe = true
			return
		}
	}

	contentLower := strings.ToLower(message.Content)
	botNicknameLower := strings.ToLower(botNickname)

	if botNicknameLower != "" && strings.Contains(contentLower, botNicknameLower) {
		result.IsMentioned = true
		return
	}

	for _, alias := range botAliases {
		alias = strings.TrimSpace(alias)
		if alias == "" {
			continue
		}
		if strings.Contains(contentLower, strings.ToLower(alias)) {
			result.IsMentioned = true
			return
		}
	}

	// 批内前面的消息已命中必回复条件时，最后一条按被提及处理
	if message.BatchMentioned {
		result.IsMentioned = true
	}
}

func (p *MessageProcessor) detectMedia(message platform.Message, result *platform.ProcessedMessage) {
	if len(message.Images) > 0 {
		result.HasImage = true
		result.HasSticker = false

		for _, img := range message.Images {
			isSticker := img.IsSticker || img.Type == platform.ImageTypeEmoji || img.Type == platform.ImageTypeSticker

			if isSticker {
				result.HasSticker = true
				if img.Type == platform.ImageTypeNormal {
					img.Type = platform.ImageTypeSticker
				}
				// 表情包不入 result.Images，由表情系统单独处理
				continue
			}
			result.Images = append(result.Images, img.URL)
		}
	}

	if message.HasVoice {
		result.HasVoice = true
		result.VoiceURL = message.VoiceURL
	}
}

func (p *MessageProcessor) detectEmoji(message platform.Message, result *platform.ProcessedMessage) {
	content := message.Content

	cleanContent := regexp.MustCompile(`\[.*?\]`).ReplaceAllString(content, "")
	cleanContent = strings.TrimSpace(cleanContent)

	hasNormalImage := false
	hasOnlyEmojiImages := true

	for _, img := range message.Images {
		// 是否含普通图片（非表情）：平台已按 sub_type 打标，Type==Normal 即非表情
		if img.Type == platform.ImageTypeNormal && !img.IsSticker {
			hasNormalImage = true
			hasOnlyEmojiImages = false
			break
		}
	}

	if len(message.Images) == 0 {
		result.IsPureEmoji = message.HasEmoji && cleanContent == ""
	} else if hasNormalImage {
		result.IsPureEmoji = false
	} else {
		result.IsPureEmoji = cleanContent == "" && hasOnlyEmojiImages
	}
}

// detectUserTone 基于关键词检测用户消息的情绪/语气，优先匹配负面情绪
func (p *MessageProcessor) detectUserTone(message platform.Message, result *platform.ProcessedMessage) {
	content := message.Content
	if content == "" {
		result.UserTone = "中性"
		return
	}

	// 优先级：负面情绪优先（避免被正面词误判），然后是其他情绪
	checks := []struct {
		tone     string
		keywords []string
	}{
		{"愤怒", []string{"操", "妈的", "傻逼", "脑残", "滚", "cnm", "tmd", "有病", "恶心", "白痴",
			"无语了", "服了", "逆天", "离谱他妈", "真服了", "受不了"}},
		{"伤心", []string{"难过", "想哭", "心痛", "难受", "委屈", "哭", "呜呜", "好想哭",
			"心碎", "emo了", "破防", "崩了", "撑不住了"}},
		{"焦虑", []string{"焦虑", "压力", "内耗", "怎么办", "好烦", "纠结", "崩溃",
			"失眠", "睡不着", "害怕", "担心", "紧张", "心态炸了"}},
		{"开心", []string{"哈哈", "笑", "开心", "快乐", "太好了", "哈哈哈", "嘿嘿", "太棒了",
			"喜", "乐", "爽", "卧槽", "牛", "绝了", "yyds", "666", "强"}},
		{"好奇", []string{"为什么", "怎么", "啥", "什么", "这是啥", "好奇", "问问",
			"谁知道", "有没有", "能不能", "可以吗", "是真的吗"}},
		{"冷淡", []string{"嗯", "哦", "行", "好", "知道了", "随便", "算了", "没", "不了"}},
	}

	for _, check := range checks {
		for _, kw := range check.keywords {
			if strings.Contains(content, kw) {
				result.UserTone = check.tone
				logger.Sugar.Debugw("[语气检测]", "tone", check.tone, "keyword", kw)
				return
			}
		}
	}

	result.UserTone = "中性"
}

func (p *MessageProcessor) AnalyzeImages(images []string) ([]string, error) {
	if len(images) == 0 {
		return nil, nil
	}

	helper := &imageAnalyzeHelper{
		visionProvider: p.visionProvider,
		visionRules:    p.config.VisionRules,
	}

	if len(images) == 1 {
		description, err := helper.analyzeOne(images[0])
		if err != nil {
			logger.Sugar.Errorw("图片分析失败", "error", err)
			return []string{"[图片分析失败]"}, nil
		}
		return []string{description}, nil
	}

	// 多图并行分析，避免延迟线性叠加
	descriptions := make([]string, len(images))
	var wg sync.WaitGroup
	var mu sync.Mutex
	var firstErr error

	for i, imageURL := range images {
		wg.Add(1)
		go func(idx int, url string) {
			defer wg.Done()
			defer func() {
				if r := recover(); r != nil {
					logger.Sugar.Errorw("[PANIC] 消息图片分析崩溃，已恢复",
						"index", idx+1, "panic", r)
					mu.Lock()
					descriptions[idx] = fmt.Sprintf("[图片 %d 分析崩溃]", idx+1)
					mu.Unlock()
				}
			}()

			logger.Sugar.Debugw("分析图片", "index", idx+1, "url", url)

			description, err := helper.analyzeOne(url)
			if err != nil {
				logger.Sugar.Errorw("图片分析失败", "index", idx+1, "error", err)
				description = "[图片分析失败]"
			}

			mu.Lock()
			descriptions[idx] = description
			if err != nil && firstErr == nil {
				firstErr = err
			}
			mu.Unlock()
		}(i, imageURL)
	}

	wg.Wait()
	return descriptions, nil
}

// imageAnalyzeHelper 封装单张图片的下载→预处理→VLM 分析流程
type imageAnalyzeHelper struct {
	visionProvider llm.VisionProvider
	visionRules    string
}

func (h *imageAnalyzeHelper) analyzeOne(url string) (string, error) {
	// 1. 下载图片
	data, err := tool.DownloadImageBytes(url)
	if err != nil {
		return "", fmt.Errorf("下载图片失败: %w", err)
	}

	// 2. 预处理：动图(GIF)抽帧成多张关键帧，静态图为单张
	frames, err := tool.ExtractAnimationFrames(data)
	if err != nil {
		// 预处理失败时退回原始数据
		frames = [][]byte{data}
	}

	// 3. 调 VLM 分析（多帧动图走多图接口，单帧静态图走单图接口）
	if len(frames) > 1 {
		return h.visionProvider.AnalyzeImages(frames, h.visionRules)
	}
	return h.visionProvider.AnalyzeImage(frames[0], h.visionRules)
}

func (p *MessageProcessor) BuildContentWithImages(processedMsg *platform.ProcessedMessage, imageDescriptions []string) string {
	if len(imageDescriptions) == 0 {
		return processedMsg.Content
	}

	var builder strings.Builder
	builder.WriteString("图片内容描述：\n")
	for i, desc := range imageDescriptions {
		if i > 0 {
			builder.WriteString("\n---\n")
		}
		builder.WriteString(desc)
	}
	builder.WriteString("\n\n用户消息：")
	builder.WriteString(processedMsg.Content)

	return builder.String()
}

// fileSharePattern 匹配 [文件] 分享片段，提取文件名、下载 URL。
// 文件名允许缺省（远端个别场景不回报文件名），故用 (.*?) 而非 (.+?)，
// 否则 [文件] 与 URL 之间的空格会被当成"文件名"，解析出「 」这种空名字。
// 不锚定行首：文件分享可能被 [回复: ...] 等前缀包裹（如回复某条文件消息），
// 也足以识别。URL 后可能紧跟回复闭合符 ]，故 URL 用 [^\]\s] 限定。
var fileSharePattern = regexp.MustCompile(`\[文件\]\s*[:：]?\s*(.*?)\s*(https?://[^\]\s]+)`)

// detectFileShare 检测 [文件] 分享消息，预处理为友好格式。
// 只替换 [文件] 片段本身，保留回复引用、@、正文等其余内容——文件分享常出现在回复里，
// 整条覆盖会把"引用+正文"一起丢掉。
// 图片文件会额外标记为 HasImage 走 vision 流程，最终以 [图片：描述] 形式呈现给模型，
// 并同步写回 OriginalMessage，使构建聊天记录时能分配全局图片序号（[图片N]），
// 供 describe_image/layer_split 等使用。
func (p *MessageProcessor) detectFileShare(_ platform.Message, result *platform.ProcessedMessage) {
	if !strings.Contains(result.Content, "[文件]") {
		return
	}
	matches := fileSharePattern.FindAllStringSubmatch(result.Content, -1)
	if len(matches) == 0 {
		return
	}

	result.HasFileShare = true
	result.FileShareName = strings.TrimSpace(matches[0][1])
	result.FileShareURL = matches[0][2]
	result.FileShareType = detectFileType(result.FileShareName)

	var imageURLs []string
	result.Content = fileSharePattern.ReplaceAllStringFunc(result.Content, func(seg string) string {
		sub := fileSharePattern.FindStringSubmatch(seg)
		if len(sub) != 3 {
			return seg
		}
		name := strings.TrimSpace(sub[1])
		if name == "" {
			// 文件名缺失时按原样保留，至少 URL 还在，避免输出空名字的假友好文案
			return seg
		}
		fileType := detectFileType(name)
		if fileType == "图片" {
			imageURLs = append(imageURLs, sub[2])
			return "[图片]"
		}
		return fmt.Sprintf("群友分享了一个%s文件「%s」", fileType, name)
	})

	if len(imageURLs) > 0 {
		result.HasImage = true
		result.Images = append(result.Images, imageURLs...)

		om := result.OriginalMessage
		om.HasImage = true
		for _, u := range imageURLs {
			om.Images = append(om.Images, platform.ImageInfo{
				URL:  u,
				Type: platform.ImageTypeNormal,
			})
		}
		result.OriginalMessage = om
	}
}

// detectFileType 根据文件扩展名判断文件类型
func detectFileType(filename string) string {
	ext := strings.ToLower(filepath.Ext(filename))
	switch ext {
	case ".jpg", ".jpeg", ".png", ".gif", ".webp", ".bmp", ".svg", ".ico":
		return "图片"
	case ".mp4", ".avi", ".mov", ".mkv", ".wmv", ".flv", ".webm", ".rmvb":
		return "视频"
	case ".mp3", ".wav", ".flac", ".aac", ".ogg", ".wma", ".m4a":
		return "音频"
	case ".pdf", ".doc", ".docx", ".xls", ".xlsx", ".ppt", ".pptx", ".txt", ".md", ".csv":
		return "文档"
	case ".zip", ".rar", ".7z", ".tar", ".gz", ".bz2", ".xz":
		return "压缩包"
	default:
		return "其他"
	}
}
