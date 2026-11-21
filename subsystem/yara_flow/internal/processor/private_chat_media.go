package processor

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"YaraFlow/internal/logger"
	"YaraFlow/internal/paths"
	"YaraFlow/internal/processor/types"
	"YaraFlow/internal/webui"
)

var localChatMediaDir = paths.Join("data", "local_chat_media")

const localChatMediaURL = "/api/local-chat/media/"

var localChatMediaIDPattern = regexp.MustCompile(`^[a-f0-9]{16}\.[a-z0-9]{1,8}$`)

type localChatMediaMeta struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"`
	MIME        string `json:"mime"`
	Description string `json:"description"`
	CreatedAt   int64  `json:"created_at"`
}

func (bot *ChatBot) uploadLocalChatMedia(_ context.Context, filename, contentType string, data []byte) (webui.LocalChatAttachment, error) {
	if len(data) == 0 {
		return webui.LocalChatAttachment{}, fmt.Errorf("上传文件为空")
	}
	ext := strings.ToLower(filepath.Ext(filename))
	kind := detectLocalMediaKind(contentType, ext)
	if kind == "" {
		return webui.LocalChatAttachment{}, fmt.Errorf("仅支持图片或音频文件")
	}
	if ext == "" || len(ext) > 9 {
		ext = defaultLocalMediaExt(kind, contentType)
	}

	hash := sha256.Sum256(data)
	id := hex.EncodeToString(hash[:8]) + ext
	if err := os.MkdirAll(localChatMediaDir, 0o755); err != nil {
		return webui.LocalChatAttachment{}, fmt.Errorf("创建本地媒体目录失败: %w", err)
	}

	mediaPath := filepath.Join(localChatMediaDir, id)
	metaPath := mediaPath + ".json"
	if _, err := os.Stat(mediaPath); err != nil {
		if err := os.WriteFile(mediaPath, data, 0o644); err != nil {
			return webui.LocalChatAttachment{}, fmt.Errorf("保存媒体文件失败: %w", err)
		}
	}

	description := ""
	if existing, err := readLocalMediaMeta(metaPath); err == nil {
		description = existing.Description
	}
	if description == "" {
		description = bot.describeLocalMedia(kind, data, ext)
		meta := localChatMediaMeta{
			ID:          id,
			Kind:        kind,
			MIME:        normalizeLocalMediaMIME(kind, contentType, ext),
			Description: description,
			CreatedAt:   time.Now().UnixMilli(),
		}
		if payload, err := json.Marshal(meta); err == nil {
			_ = os.WriteFile(metaPath, payload, 0o644)
		}
	}

	logger.Sugar.Infow("[本地私聊] 媒体上传",
		"kind", kind, "media_id", id, "filename", filename,
		"bytes", len(data), "description_chars", len([]rune(description)),
		"description_preview", types.Truncate(description, 80))
	return webui.LocalChatAttachment{
		Kind:        kind,
		URL:         localChatMediaURL + id,
		Description: description,
		MediaID:     id,
	}, nil
}

func (bot *ChatBot) readLocalChatMedia(_ context.Context, mediaID string) ([]byte, string, error) {
	if !localChatMediaIDPattern.MatchString(mediaID) {
		return nil, "", fmt.Errorf("非法媒体 ID")
	}
	mediaPath := filepath.Join(localChatMediaDir, mediaID)
	data, err := os.ReadFile(mediaPath)
	if err != nil {
		return nil, "", err
	}
	contentType := ""
	if meta, err := readLocalMediaMeta(mediaPath + ".json"); err == nil {
		contentType = meta.MIME
	}
	if contentType == "" {
		contentType = http.DetectContentType(data)
	}
	return data, contentType, nil
}

func readLocalMediaMeta(path string) (localChatMediaMeta, error) {
	var meta localChatMediaMeta
	data, err := os.ReadFile(path)
	if err != nil {
		return meta, err
	}
	if err := json.Unmarshal(data, &meta); err != nil {
		return meta, err
	}
	return meta, nil
}

func (bot *ChatBot) describeLocalMedia(kind string, data []byte, ext string) string {
	if kind == "image" {
		if bot.visionProvider == nil {
			return "图片内容未识别（视觉模型未启用）"
		}
		desc, err := bot.visionProvider.DescribeImage(data, "请用一段简短中文描述这张图片的内容，供聊天上下文使用；不要输出推测性细节。")
		if err != nil {
			logger.Sugar.Warnw("[本地私聊] 图片描述失败", "error", err)
			return "图片内容无法识别"
		}
		desc = strings.TrimSpace(desc)
		if desc == "" {
			return "图片内容无法识别"
		}
		logger.Sugar.Infow("[本地私聊] 图片描述完成",
			"bytes", len(data), "desc_chars", len([]rune(desc)),
			"desc_preview", types.Truncate(desc, 80))
		return desc
	}

	if bot.voiceService == nil {
		return "语音内容无法识别（语音服务未启用）"
	}
	result, err := bot.voiceService.SpeechToText(data, detectLocalAudioFormat(ext))
	if err != nil {
		logger.Sugar.Warnw("[本地私聊] 语音转写失败", "error", err)
		return "语音内容无法识别"
	}
	text := strings.TrimSpace(result.Text)
	if text == "" {
		logger.Sugar.Warnw("[本地私聊] 语音转写为空", "bytes", len(data), "format", detectLocalAudioFormat(ext))
		return "语音内容无法识别"
	}
	logger.Sugar.Infow("[本地私聊] 语音转写完成",
		"bytes", len(data), "format", detectLocalAudioFormat(ext),
		"text_chars", len([]rune(text)), "text_preview", types.Truncate(text, 80))
	return text
}

// resolveLocalChatAttachments 把请求里的媒体附件还原成展示附件，并组装给模型的描述文本。
func (bot *ChatBot) resolveLocalChatAttachments(atts []webui.LocalChatAttachment) ([]webui.LocalChatAttachment, string) {
	if len(atts) == 0 {
		return nil, ""
	}
	resolved := make([]webui.LocalChatAttachment, 0, len(atts))
	var modelParts []string
	imageIndex := 0
	for _, att := range atts {
		mediaID := strings.TrimSpace(att.MediaID)
		if mediaID == "" && strings.HasPrefix(att.URL, localChatMediaURL) {
			mediaID = strings.TrimPrefix(att.URL, localChatMediaURL)
		}
		if !localChatMediaIDPattern.MatchString(mediaID) {
			continue
		}
		meta, err := readLocalMediaMeta(filepath.Join(localChatMediaDir, mediaID) + ".json")
		if err != nil {
			logger.Sugar.Debugw("[本地私聊] 媒体元数据缺失", "media_id", mediaID, "error", err)
			continue
		}
		item := webui.LocalChatAttachment{
			Kind:        meta.Kind,
			URL:         localChatMediaURL + mediaID,
			Description: meta.Description,
			MediaID:     mediaID,
		}
		resolved = append(resolved, item)
		if meta.Kind == "audio" {
			if meta.Description == "" || strings.Contains(meta.Description, "无法识别") {
				modelParts = append(modelParts, "[用户发送了一段语音，但语音内容无法识别]")
			} else {
				modelParts = append(modelParts, "[用户发送了一段语音，转写："+meta.Description+"]")
			}
		} else {
			imageIndex++
			if strings.TrimSpace(meta.Description) == "" {
				modelParts = append(modelParts, fmt.Sprintf("[图片%d：用户发送了一张图片，还没有识别内容；用户问图片内容时先调用 describe_image]", imageIndex))
			} else {
				modelParts = append(modelParts, fmt.Sprintf("[图片%d：已识别内容：%s。直接根据这段描述回答，不要说正在分析或稍等]", imageIndex, meta.Description))
			}
		}
	}
	return resolved, strings.Join(modelParts, "\n")
}

func detectLocalMediaKind(contentType, ext string) string {
	contentType = strings.ToLower(contentType)
	if strings.HasPrefix(contentType, "image/") {
		return "image"
	}
	if strings.HasPrefix(contentType, "audio/") {
		return "audio"
	}
	switch ext {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp":
		return "image"
	case ".mp3", ".wav", ".ogg", ".amr", ".silk", ".m4a", ".aac", ".flac", ".webm":
		return "audio"
	}
	return ""
}

func defaultLocalMediaExt(kind, contentType string) string {
	contentType = strings.ToLower(contentType)
	switch {
	case strings.Contains(contentType, "jpeg"):
		return ".jpg"
	case strings.Contains(contentType, "png"):
		return ".png"
	case strings.Contains(contentType, "gif"):
		return ".gif"
	case strings.Contains(contentType, "webp"):
		return ".webp"
	case strings.Contains(contentType, "wav"):
		return ".wav"
	case strings.Contains(contentType, "mp3"), strings.Contains(contentType, "mpeg"):
		return ".mp3"
	case strings.Contains(contentType, "ogg"):
		return ".ogg"
	}
	if kind == "audio" {
		return ".mp3"
	}
	return ".png"
}

func normalizeLocalMediaMIME(kind, contentType, ext string) string {
	contentType = strings.TrimSpace(contentType)
	if strings.HasPrefix(contentType, "image/") || strings.HasPrefix(contentType, "audio/") {
		return contentType
	}
	if strings.HasPrefix(contentType, "application/octet-stream") {
		contentType = ""
	}
	if contentType != "" {
		return contentType
	}
	switch ext {
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	case ".wav":
		return "audio/wav"
	case ".mp3":
		return "audio/mpeg"
	case ".ogg":
		return "audio/ogg"
	}
	if kind == "audio" {
		return "audio/mpeg"
	}
	return "image/png"
}

func detectLocalAudioFormat(ext string) string {
	ext = strings.ToLower(strings.TrimPrefix(ext, "."))
	switch ext {
	case "wav", "mp3", "ogg", "amr", "silk", "m4a", "aac", "flac", "webm":
		return ext
	default:
		return "mp3"
	}
}
