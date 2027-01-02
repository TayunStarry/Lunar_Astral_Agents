package desktoppet

// chat.go 悬浮精灵的本机服务桥：文本 / 语音 / 截图三类入站消息。
//
// 消息格式与安卓悬浮窗、网页聊天端完全一致：统一 POST /write/message，
// 截图先上传 /file/write 再以 image_static 信封发送；语音以内联 WAV 的 audio 信封发送。

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/memory"
	"LunarSubsystem/LunarHarness/engine/userconfig"
)

// userPrefix 发送给月华的用户名前缀（与 QQ 适配器入站格式一致，非法称呼自动回落默认）。
func userPrefix() string {
	return memory.SpeakerPrefix(userconfig.ProfileName())
}

// sendUserText 发送一条文本消息。
func sendUserText(text string) error {
	value := strings.TrimSpace(text)
	if value == "" {
		return nil
	}
	return postMessages([]any{map[string]any{
		"role":    "user",
		"content": userPrefix() + value,
	}})
}

// sendUserAudio 发送一段 WAV 语音（服务端负责转写与句柄入库）。
func sendUserAudio(wav []byte) error {
	if len(wav) == 0 {
		return fmt.Errorf("语音数据为空")
	}
	audio := map[string]any{
		"source": "client_upload",
		"url":    "data:audio/wav;base64," + base64.StdEncoding.EncodeToString(wav),
		"mime":   "audio/wav",
		"name":   "voice.wav",
	}
	content := []any{
		map[string]any{"type": "text", "text": userPrefix()},
		map[string]any{"type": "audio", "audio": audio},
	}
	return postMessages([]any{map[string]any{"role": "user", "content": content}})
}

// captureAndSendScreenshot 截取全屏、上传并作为图片消息发送。
func captureAndSendScreenshot() error {
	png, err := captureScreenPNG()
	if err != nil {
		return err
	}
	rel := "multimedia/" + hashHex(png, 16) + ".png"
	finalPath, err := uploadFile(rel, png)
	if err != nil {
		return err
	}
	ref := map[string]any{
		"source": "client_upload",
		"url":    config.LocalBaseURL() + "/file/read/" + finalPath,
		"mime":   "image/png",
		"name":   fmt.Sprintf("截屏_%d.png", time.Now().UnixMilli()),
	}
	content := []any{
		map[string]any{"type": "text", "text": userPrefix() + "这是我的电脑屏幕画面"},
		map[string]any{"type": "image_static", "image_static": ref},
	}
	return postMessages([]any{map[string]any{"role": "user", "content": content}})
}

// postInternalPrompt 写入一条只进入模型上下文的运行时消息（不写前端用户记录）。
// 消息由月华直接对用户说话，不带任何人格发言前缀。
func postInternalPrompt(source, content string) error {
	value := strings.TrimSpace(content)
	if value == "" {
		return nil
	}
	return postMessages([]any{map[string]any{
		"role":    "user",
		"content": value,
		"source":  source,
		"persona": "lunar",
	}})
}

// sendReminderMessage 发送桌面运行时提醒消息（时间提醒 / 饥饿没钱提醒），由月华直接对用户开口。
func sendReminderMessage(prompt string) error {
	return postInternalPrompt(petReminderSource, prompt)
}

// sendInteractionMessage 发送「摸摸头」等亲近互动的运行时消息（月华直接回应用户的桌宠动作）。
func sendInteractionMessage(prompt string) error {
	return postInternalPrompt(petInteractionSource, prompt)
}

// sendFeedingMessage 发送用户投喂月华的运行时消息（月华知道具体吃了什么并回应用户）。
func sendFeedingMessage(prompt string) error {
	return postInternalPrompt(petFeedingSource, prompt)
}

// postMessages 写入消息队列。
func postMessages(messages []any) error {
	body, err := json.Marshal(map[string]any{"messages": messages})
	if err != nil {
		return err
	}
	resp, err := chatClient.Post(config.LocalBaseURL()+"/write/message", "application/json; charset=utf-8", bytes.NewReader(body))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		detail, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("消息写入失败 HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(detail)))
	}
	return nil
}

// captureScreenPNG 调用本机截图接口（全屏 PNG）。
func captureScreenPNG() ([]byte, error) {
	payload, _ := json.Marshal(map[string]any{"mode": "fullscreen", "format": "png"})
	resp, err := chatClient.Post(config.LocalBaseURL()+"/capture", "application/json", bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		detail, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("截图失败 HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(detail)))
	}
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("截图返回为空")
	}
	return data, nil
}

// uploadFile 上传文件并按服务端实际落点返回相对路径。
func uploadFile(relPath string, data []byte) (string, error) {
	req, err := http.NewRequest(http.MethodPost, config.LocalBaseURL()+"/file/write", bytes.NewReader(data))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("X-File-Name", base64.StdEncoding.EncodeToString([]byte(relPath)))
	resp, err := uploadClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("文件上传失败 HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var result struct {
		RelPath string `json:"rel_path"`
	}
	if json.Unmarshal(body, &result) == nil && strings.TrimSpace(result.RelPath) != "" {
		return strings.TrimSpace(result.RelPath), nil
	}
	return relPath, nil
}

// hashHex 内容哈希前 n 位（与网页端文件命名规则一致）。
func hashHex(data []byte, n int) string {
	sum := sha256.Sum256(data)
	text := hex.EncodeToString(sum[:])
	if n > 0 && n < len(text) {
		return text[:n]
	}
	return text
}

// wsEndpoint 悬浮精灵的 WebSocket 地址。
func wsEndpoint(channel string) string {
	base := config.LocalBaseURL()
	if strings.HasPrefix(base, "https://") {
		base = "wss://" + strings.TrimPrefix(base, "https://")
	} else {
		base = "ws://" + strings.TrimPrefix(base, "http://")
	}
	return base + "/ws?channel=" + channel
}
