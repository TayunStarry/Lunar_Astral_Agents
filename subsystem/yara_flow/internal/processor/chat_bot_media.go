package processor

import (
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"YaraFlow/internal/chat"
	"YaraFlow/internal/emoji"
	"YaraFlow/internal/llm"
	"YaraFlow/internal/logger"
	"YaraFlow/internal/platform"
	"YaraFlow/internal/processor/tool"
	"YaraFlow/internal/processor/types"
)

func (bot *ChatBot) handleMessageImages(message *platform.Message) []string {
	if !message.HasImage || len(message.Images) == 0 {
		return nil
	}

	imageTags := make([]string, len(message.Images))
	var wg sync.WaitGroup

	for i, img := range message.Images {
		isEmoji := img.IsSticker || img.Type == platform.ImageTypeSticker || img.Type == platform.ImageTypeEmoji

		if !isEmoji {
			continue
		}

		wg.Add(1)
		go func(idx int, imageURL string) {
			defer wg.Done()
			defer func() {
				if r := recover(); r != nil {
					logger.Sugar.Errorw("[PANIC] 表情包处理崩溃，已恢复",
						"index", idx+1, "panic", r)
				}
			}()

			data, err := bot.downloadImage(imageURL)
			if err != nil {
				logger.Sugar.Warnw("表情包下载失败", "index", idx+1, "error", err)
				return
			}

			hash := emoji.CalculateHash(data)

			// 偷表情包模式：收入收件箱
			if bot.config.Emoji.StealEmoji && emoji.DefaultEmojiManager != nil {
				if err := emoji.DefaultEmojiManager.SaveReceivedEmoji(data); err != nil {
					logger.Sugar.Warnw("表情包收入收件箱失败", "error", err)
				}
			}

			// 查表情包数据库缓存（按 hash 查 emotion_tags）
			tags, found := emoji.DefaultEmojiManager.QueryEmojiByHash(hash)
			if found {
				imageTags[idx] = formatEmojiTags(tags)
				logger.Sugar.Debugw("表情包缓存命中，直接使用标签", "hash", hash[:8], "tags", tags)
				return
			}

			// 未命中缓存，调用 VLM 分析
			if bot.visionProvider != nil {
				emojiTags := bot.describeEmoji(hash, data)
				if len(emojiTags) > 0 {
					imageTags[idx] = formatEmojiTags(emojiTags)
					if emoji.DefaultEmojiManager != nil {
						emoji.DefaultEmojiManager.SaveEmojiTags(hash, strings.Join(emojiTags, ","))
					}
					logger.Sugar.Debugw("表情包VLM分析完成", "hash", hash[:8], "tags", emojiTags)
				}
			}
		}(i, img.URL)
	}

	wg.Wait()
	return imageTags
}

// describeEmoji 一步走表情包识别：VLM 直接看图生成情感标签
func (bot *ChatBot) describeEmoji(hash string, data []byte) []string {
	const emojiPrompt = "这是一个表情包图片，请提取该表情主要表达的情绪或语气标签，" +
		"最多5个，使用逗号分隔，每个标签2-6个字，" +
		"从画面内容、情感表达、网络流行梗的角度去分析，直接输出标签不要其他内容。"

	// 动图(GIF)先抽帧成多张关键帧，静态图为单张；统一喂给 VLM 打标签
	frames, err := tool.ExtractAnimationFrames(data)
	if err != nil {
		// 抽帧失败，回退用原始数据仅走单图
		frames = [][]byte{data}
	}

	var raw string
	if len(frames) > 1 {
		raw, err = bot.visionProvider.AnalyzeImages(frames, emojiPrompt)
	} else {
		raw, err = bot.visionProvider.DescribeImage(frames[0], emojiPrompt)
	}
	if err != nil {
		logger.Sugar.Warnw("表情包VLM标签生成失败", "error", err, "hash", hash[:8])
		return nil
	}

	raw = strings.TrimSpace(raw)
	raw = strings.TrimPrefix(raw, "标签：")
	raw = strings.TrimPrefix(raw, "标签:")
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}

	tags := strings.Split(raw, ",")
	var result []string
	for _, t := range tags {
		t = strings.TrimSpace(t)
		if t != "" {
			result = append(result, t)
		}
	}
	return result
}

// formatEmojiTags 格式化为占位符替换用的标签字符串
func formatEmojiTags(tags []string) string {
	if len(tags) == 0 {
		return ""
	}
	return strings.Join(tags, ",")
}

func (bot *ChatBot) downloadImage(url string) ([]byte, error) {
	url = strings.TrimSpace(url)
	if url == "" {
		return nil, fmt.Errorf("图片URL为空")
	}

	resp, err := llm.NewPooledClient(30 * time.Second).Get(url)
	if err != nil {
		return nil, fmt.Errorf("下载图片失败: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("下载图片失败，HTTP状态码: %d", resp.StatusCode)
	}

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("读取图片数据失败: %w", err)
	}

	if len(data) == 0 {
		return nil, fmt.Errorf("图片数据为空")
	}

	logger.Sugar.Debugw("图片下载成功", "bytes", len(data))

	if platform.IsWebP(data) {
		converted, convErr := platform.ConvertWebPToPNG(data)
		if convErr != nil {
			return nil, fmt.Errorf("webp转PNG失败: %w", convErr)
		}
		logger.Sugar.Debugw("webp图片已转换为PNG", "before", len(data), "after", len(converted))
		return converted, nil
	}

	return data, nil
}

func (bot *ChatBot) buildContentWithEmojiTags(processedMsg *platform.ProcessedMessage, imageTags []string) string {
	content := processedMsg.Content

	hasStickerTag := false
	for i, tag := range imageTags {
		if i >= len(processedMsg.OriginalMessage.Images) {
			break
		}
		if tag != "" {
			hasStickerTag = true
			content = replaceNthPlaceholder(content, i, fmt.Sprintf("[表情:%s]", tag))
		} else if processedMsg.OriginalMessage.Images[i].Type == platform.ImageTypeEmoji || processedMsg.OriginalMessage.Images[i].Type == platform.ImageTypeSticker || processedMsg.OriginalMessage.Images[i].IsSticker {
			content = replaceNthPlaceholder(content, i, "[表情]")
		}
	}

	if !hasStickerTag && processedMsg.HasSticker {
		content = replaceFirstPlaceholder(content, "[表情]")
	}

	return content
}

func replaceNthPlaceholder(content string, index int, replacement string) string {
	placeholders := []string{"[图片]", "[表情包]"}
	for _, ph := range placeholders {
		result := replaceNthSpecific(content, index, ph, replacement)
		if result != content {
			return result
		}
	}
	return content
}

func replaceNthSpecific(content string, index int, placeholder string, replacement string) string {
	count := 0
	for i := 0; i < len(content); {
		idx := strings.Index(content[i:], placeholder)
		if idx == -1 {
			break
		}
		actualIdx := i + idx
		if count == index {
			return content[:actualIdx] + replacement + content[actualIdx+len(placeholder):]
		}
		count++
		i = actualIdx + len(placeholder)
	}
	return content
}

func replaceFirstPlaceholder(content string, replacement string) string {
	placeholders := []string{"[图片]", "[表情包]"}
	for _, ph := range placeholders {
		if idx := strings.Index(content, ph); idx != -1 {
			return content[:idx] + replacement + content[idx+len(ph):]
		}
	}
	return content
}

func (bot *ChatBot) replaceImagePlaceholders(content string, visionResults []types.ToolResult) (string, []string) {
	var results []types.ToolResult
	for _, r := range visionResults {
		if r.ToolName == "vision" {
			results = append(results, r)
		}
	}
	if len(results) == 0 {
		return content, nil
	}

	// 消息自身真正附带的图片占位符位于正文中，而回复消息时引用原文里的 [图片]（在 [回复...] 里）不算本消息的图片。
	// context 拼接顺序保证正文占位符一定在最后，因此只替换最后 N 个裸 [图片]，
	// 避免从头部匹配把回复引用的图片占位符替换掉，导致本消息图片始终拿不到描述。
	placeholder := "[图片]"
	var idxs []int
	for i := 0; i+len(placeholder) <= len(content); {
		pos := strings.Index(content[i:], placeholder)
		if pos == -1 {
			break
		}
		pos += i
		idxs = append(idxs, pos)
		i = pos + len(placeholder)
	}
	if len(idxs) == 0 {
		return content, nil
	}

	count := len(results)
	if count > len(idxs) {
		count = len(idxs)
	}
	startIdx := len(idxs) - count // 本消息真正图片占位符的起点
	descriptions := make([]string, count)

	// 从后往前替换，保证前面占位符的 index 不受替换长度变化影响
	for j := count - 1; j >= 0; j-- {
		pos := idxs[startIdx+j]
		label := fmt.Sprintf("[图片：%s]", results[j].Result)
		descriptions[j] = label
		content = content[:pos] + label + content[pos+len(placeholder):]
	}
	return content, descriptions
}

// processVoiceMessage 处理语音消息：下载音频并调用ASR转文字
// 返回格式化后的内容，格式为 "[语音：识别的文字]"
// 语音消息不会给对方任何反馈，所以只在处理前模拟自然延时
func (bot *ChatBot) processVoiceMessage(processedMsg *platform.ProcessedMessage) string {
	if bot.voiceService == nil {
		return "[语音]"
	}

	voiceURL := processedMsg.VoiceURL
	if voiceURL == "" {
		voiceURL = processedMsg.OriginalMessage.VoiceURL
	}
	if voiceURL == "" {
		return "[语音]"
	}

	// 模拟真人听语音的延时：语音消息通常需要一点时间听完
	time.Sleep(platform.SplitDelay(1000, 3000))

	audioData, format, err := downloadAudio(voiceURL)
	if err != nil {
		logger.Sugar.Warnw("[语音] 下载音频失败", "error", err)
		return "[语音]"
	}

	result, err := bot.voiceService.SpeechToText(audioData, format)
	if err != nil {
		logger.Sugar.Warnw("[语音] ASR识别失败", "error", err)
		return "[语音]"
	}

	if result.Text == "" {
		return "[语音]"
	}

	return fmt.Sprintf("[语音：%s]", result.Text)
}

// downloadAudio 下载音频文件，返回数据和格式
func downloadAudio(url string) ([]byte, string, error) {
	// 如果是本地文件路径，直接读取
	if !strings.HasPrefix(url, "http://") && !strings.HasPrefix(url, "https://") {
		data, err := os.ReadFile(url)
		if err != nil {
			return nil, "", fmt.Errorf("读取本地音频文件失败: %w", err)
		}
		format := detectAudioFormat(url)
		return data, format, nil
	}

	resp, err := llm.NewPooledClient(60 * time.Second).Get(url)
	if err != nil {
		return nil, "", fmt.Errorf("下载音频失败: %w", err)
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, "", fmt.Errorf("读取音频数据失败: %w", err)
	}

	format := "amr" // NapCat 默认语音格式
	contentType := resp.Header.Get("Content-Type")
	if strings.Contains(contentType, "wav") || strings.Contains(contentType, "wave") {
		format = "wav"
	} else if strings.Contains(contentType, "mp3") || strings.Contains(contentType, "mpeg") {
		format = "mp3"
	} else if strings.Contains(contentType, "ogg") {
		format = "ogg"
	}

	return data, format, nil
}

func detectAudioFormat(filePath string) string {
	lower := strings.ToLower(filePath)
	switch {
	case strings.HasSuffix(lower, ".wav") || strings.HasSuffix(lower, ".wave"):
		return "wav"
	case strings.HasSuffix(lower, ".mp3"):
		return "mp3"
	case strings.HasSuffix(lower, ".ogg"):
		return "ogg"
	case strings.HasSuffix(lower, ".amr"):
		return "amr"
	case strings.HasSuffix(lower, ".silk"):
		return "silk"
	default:
		return "amr"
	}
}

// ─── 发图统一识图闸口 ───

// RegisterOutgoingImageGate 注册发图统一识图闸口到平台驱动。
// 保证所有发出的图片（插件 send.image、内置工具、回复等任何路径）在真正发送前
// 都先经 VLM 统一识图，并把识别结果写入聊天历史，让智能体知道自己发了什么。
func (bot *ChatBot) RegisterOutgoingImageGate(driver platform.PlatformDriver) {
	server, ok := driver.(*platform.LunarServer)
	if !ok {
		logger.Sugar.Warnw("[发图识图] 平台驱动不支持发图识图闸口", "driver", driver.Name())
		return
	}
	server.SetImagePreSendHook(func(imagesBase64 []string, groupID string, userID string, subType int) {
		bot.processOutgoingImages(imagesBase64, groupID, userID, subType)
	})
}

// processOutgoingImages 处理即将发送的图片：VLM 识图并记录到聊天历史。
// 表情包（subType==1）走既有情绪标签机制，不在此重复识图。
func (bot *ChatBot) processOutgoingImages(imagesBase64 []string, groupID string, userID string, subType int) {
	if len(imagesBase64) == 0 || bot.visionProvider == nil || bot.config == nil {
		return
	}
	if !bot.config.Vision.Enabled {
		return
	}
	if subType == 1 {
		return
	}

	descriptions := make([]string, 0, len(imagesBase64))
	for _, b64 := range imagesBase64 {
		desc, err := bot.recognizeOutgoingImage(b64)
		if err != nil {
			logger.Sugar.Warnw("[发图识图] 单张图片识图失败", "error", err)
			desc = "图片"
		}
		descriptions = append(descriptions, desc)
	}

	var parts []string
	for _, d := range descriptions {
		parts = append(parts, fmt.Sprintf("[图片：%s]", d))
	}
	content := strings.Join(parts, " ")

	// 统一记录到聊天历史（日志+聊天历史+数据库），让智能体知道自己发了什么。
	// 私聊没有群号：用对方 QQ 作为会话用户，才能记进 private_<sender> 会话。
	senderID := "lunar"
	if strings.TrimSpace(groupID) == "" && strings.TrimSpace(userID) != "" {
		senderID = strings.TrimSpace(userID)
	}
	sessionID := chat.CalculateSessionID(&platform.Message{SenderID: senderID, GroupID: groupID})
	if session, ok := chat.DefaultChatManager.GetSession(sessionID); ok {
		session.RecordBotReply(content, groupID, "lunar")
	}
}

// recognizeOutgoingImage 识别单张待发送图片（base64 → 解码 → 预处理 → VLM 分析）
func (bot *ChatBot) recognizeOutgoingImage(b64 string) (string, error) {
	data, err := decodeImageBase64(b64)
	if err != nil {
		return "", err
	}
	frames, ferr := tool.ExtractAnimationFrames(data)
	if ferr != nil {
		// 预处理失败时退回到原始数据
		frames = [][]byte{data}
	}
	if len(frames) > 1 {
		return bot.visionProvider.AnalyzeImages(frames, bot.config.VisionRules)
	}
	return bot.visionProvider.AnalyzeImage(frames[0], bot.config.VisionRules)
}

// decodeImageBase64 解码图片 base64 数据（兼容 data URL 前缀）
func decodeImageBase64(b64 string) ([]byte, error) {
	s := b64
	if idx := strings.Index(s, ";base64,"); idx != -1 {
		s = s[idx+8:]
	}
	data, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return nil, fmt.Errorf("解码图片base64失败: %w", err)
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("图片数据为空")
	}
	return data, nil
}
