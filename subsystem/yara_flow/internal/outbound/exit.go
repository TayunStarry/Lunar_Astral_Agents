// Package outbound 是唯一的出站口：所有发往平台的文本、图片、表情、文件、语音
// 都必须经过 Exit。出口守卫（敏感模式、频率、私密复述）后续只在这里加一次，
// 不再散落在各个发送函数里。
//
// 本地私聊不走平台驱动，由 webui 的 SSE 投递，不经过这里。
package outbound

import (
	"fmt"
	"strings"
	"sync"

	"YaraFlow/internal/logger"
	"YaraFlow/internal/platform"
)

// maxTextRunes 单条文本上限（4500）。
// 超过时在出口切段：优先换行，其次句末标点，最后硬切。
const maxTextRunes = 4500

// Exit 绑定一个平台驱动，提供唯一的发送入口。
type Exit struct {
	driver platform.PlatformDriver
	mode   GuardMode
}

// 默认守卫模式。Exit 是每次发送时新建的轻量对象，所以"全局开关"必须放在包级，
// 否则在某个实例上 SetGuardMode 不会影响其他发送入口。
var (
	guardConfigMu sync.RWMutex
	guardMode     = GuardShadow
)

// SetDefaultGuardMode 设置所有新出口的守卫模式；启动后调用一次即可。
func SetDefaultGuardMode(mode GuardMode) {
	guardConfigMu.Lock()
	guardMode = mode
	guardConfigMu.Unlock()
}

// DefaultGuardMode 返回当前默认守卫模式。
func DefaultGuardMode() GuardMode {
	guardConfigMu.RLock()
	defer guardConfigMu.RUnlock()
	return guardMode
}

// New 用给定驱动创建出口；driver 为 nil 时所有发送都返回错误。
// 守卫默认跑影子模式：命中只记日志，不拦截。
func New(driver platform.PlatformDriver) *Exit {
	return &Exit{driver: driver, mode: DefaultGuardMode()}
}

// SetGuardMode 调整守卫模式，返回自身便于链式装配。
func (e *Exit) SetGuardMode(mode GuardMode) *Exit {
	if e != nil {
		e.mode = mode
	}
	return e
}

// Driver 返回绑定的平台驱动，供需要读取平台名的入口使用。
func (e *Exit) Driver() platform.PlatformDriver {
	if e == nil {
		return nil
	}
	return e.driver
}

// Send 发送一条文本消息。Platform / SenderID 缺省时补齐，避免各入口各写一份。
// 超过单条上限时自动切段，逐条发送；任一段失败即返回错误。
func (e *Exit) Send(msg platform.Message) error {
	if e == nil || e.driver == nil {
		return fmt.Errorf("平台驱动未初始化")
	}
	// 群聊必须有 GroupID；私聊必须有收件人。两者都没有时明确报错，
	// 避免空地址被静默发到一个不存在的地方（历史上曾回退到随机群）。
	private := strings.TrimSpace(msg.GroupID) == ""
	if private && strings.TrimSpace(msg.ToUserID) == "" {
		return fmt.Errorf("消息缺少收件人：群聊需要 group_id，私聊需要 user_id")
	}
	if msg.Platform == "" {
		msg.Platform = e.driver.Name()
	}
	if msg.SenderID == "" {
		msg.SenderID = "lunar"
	}
	if e.mode != GuardOff {
		if v := inspectSensitive(msg.Content); v != nil {
			blocked := e.mode == GuardEnforce
			logger.Sugar.Warnw("[出口守卫] 命中敏感模式",
				"rule", v.Rule, "evidence", v.Evidence,
				"blocked", blocked, "group_id", msg.GroupID, "platform", msg.Platform)
			if blocked {
				return fmt.Errorf("出口守卫拦截：%s", v.Rule)
			}
		}
		// 私密复述：只检查发往群里的文本；本地/私聊没有"跨场景复述"问题。
		if strings.TrimSpace(msg.GroupID) != "" {
			if checker := currentEchoChecker(); checker != nil {
				if reason, hit := checker(msg.GroupID, msg.Content); hit {
					blocked := e.mode == GuardEnforce
					logger.Sugar.Warnw("[出口守卫] 私密内容可能被复述",
						"reason", reason, "blocked", blocked, "group_id", msg.GroupID)
					if blocked {
						return fmt.Errorf("出口守卫拦截：私密复述")
					}
				}
			}
		}
	}
	parts := splitText(msg.Content, maxTextRunes)
	if len(parts) <= 1 {
		return e.driver.SendMessage(msg)
	}
	for _, part := range parts {
		chunk := msg
		chunk.Content = part
		if err := e.driver.SendMessage(chunk); err != nil {
			return err
		}
	}
	return nil
}

// splitText 把文本切成不超过 maxRunes 的若干段：换行优先，其次句末标点，最后硬切。
func splitText(text string, maxRunes int) []string {
	runes := []rune(text)
	if maxRunes <= 0 || len(runes) <= maxRunes {
		return []string{text}
	}
	minCut := maxRunes / 2
	var parts []string
	for len(runes) > maxRunes {
		cut := -1
		for i := maxRunes - 1; i >= minCut; i-- {
			if runes[i] == '\n' {
				cut = i
				break
			}
		}
		if cut < 0 {
			for i := maxRunes - 1; i >= minCut; i-- {
				switch runes[i] {
				case '。', '！', '？', '.', '!', '?', '；', ';', '，', ',', '、':
					cut = i
				}
				if cut >= 0 {
					break
				}
			}
		}
		if cut < 0 {
			cut = maxRunes - 1
		}
		parts = append(parts, strings.TrimSpace(string(runes[:cut+1])))
		rest := runes[cut+1:]
		for len(rest) > 0 && strings.ContainsRune("\r\n \t", rest[0]) {
			rest = rest[1:]
		}
		runes = rest
	}
	if rest := strings.TrimSpace(string(runes)); rest != "" {
		parts = append(parts, rest)
	}
	return parts
}

// SendVoice 发送语音条；驱动不支持语音时返回错误，由调用方决定降级文字。
func (e *Exit) SendVoice(groupID, audioPath string) (platform.VoiceSendResult, error) {
	if e == nil || e.driver == nil {
		return platform.VoiceSendResult{}, fmt.Errorf("平台驱动未初始化")
	}
	sender, ok := e.driver.(platform.VoiceSender)
	if !ok {
		return platform.VoiceSendResult{}, fmt.Errorf("平台驱动不支持语音")
	}
	return sender.SendVoiceMessage(groupID, audioPath)
}

// SendVoiceTo 按目标发送语音：groupID 非空发群，否则按 userID 私聊发。
func (e *Exit) SendVoiceTo(groupID, userID, audioPath string) (platform.VoiceSendResult, error) {
	if strings.TrimSpace(groupID) != "" {
		return e.SendVoice(groupID, audioPath)
	}
	if e == nil || e.driver == nil {
		return platform.VoiceSendResult{}, fmt.Errorf("平台驱动未初始化")
	}
	sender, ok := e.driver.(platform.PrivateMediaSender)
	if !ok {
		return platform.VoiceSendResult{}, fmt.Errorf("平台驱动不支持私聊语音")
	}
	return sender.SendPrivateVoiceMessage(userID, audioPath)
}

// SendImageTo 按目标发送图片：groupID 非空发群，否则按 userID 私聊发。
func (e *Exit) SendImageTo(groupID, userID string, imageData []string, subType int) error {
	if strings.TrimSpace(groupID) != "" {
		return e.SendImage(imageData, groupID, subType)
	}
	if e == nil || e.driver == nil {
		return fmt.Errorf("平台驱动未初始化")
	}
	sender, ok := e.driver.(platform.PrivateMediaSender)
	if !ok {
		return fmt.Errorf("平台驱动不支持私聊图片")
	}
	return sender.SendPrivateImageMessage(userID, imageData, subType)
}

// SendFileTo 按目标发送文件：groupID 非空发群，否则按 userID 私聊发。
func (e *Exit) SendFileTo(groupID, userID, filePath, fileName string) error {
	if strings.TrimSpace(groupID) != "" {
		return e.SendFile(filePath, fileName, groupID)
	}
	if e == nil || e.driver == nil {
		return fmt.Errorf("平台驱动未初始化")
	}
	sender, ok := e.driver.(platform.PrivateMediaSender)
	if !ok {
		return fmt.Errorf("平台驱动不支持私聊文件")
	}
	return sender.SendPrivateFileMessage(userID, filePath, fileName)
}

// SendImage 发送图片。
func (e *Exit) SendImage(imageData []string, groupID string, subType int) error {
	if e == nil || e.driver == nil {
		return fmt.Errorf("平台驱动未初始化")
	}
	return e.driver.SendImageMessage(imageData, groupID, subType)
}

// SendEmoji 发送表情包。
func (e *Exit) SendEmoji(emojiID, groupID string) error {
	if e == nil || e.driver == nil {
		return fmt.Errorf("平台驱动未初始化")
	}
	return e.driver.SendEmojiMessage(emojiID, groupID)
}

// SendFile 发送文件。
func (e *Exit) SendFile(filePath, fileName, groupID string) error {
	if e == nil || e.driver == nil {
		return fmt.Errorf("平台驱动未初始化")
	}
	return e.driver.SendFileMessage(filePath, fileName, groupID)
}
