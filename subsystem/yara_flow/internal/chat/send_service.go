package chat

import (
	"fmt"
	"regexp"

	"YaraFlow/internal/outbound"
	"YaraFlow/internal/platform"
)

// SendService 统一消息发送服务
// 封装 PlatformDriver 的发送操作，发送后自动记录到聊天历史，
// 确保规划器和回复器看到的聊天记录完整一致（包括插件发送的消息、文件发送等）。
type SendService struct {
	driver  platform.PlatformDriver
	session *ChatSession
}

// SendService 创建与当前会话绑定的发送服务实例
func (s *ChatSession) SendService(driver platform.PlatformDriver) *SendService {
	return &SendService{driver: driver, session: s}
}

// exit 返回绑定当前驱动的出站口；所有发送都必须经过它。
func (s *SendService) exit() *outbound.Exit {
	return outbound.New(s.driver)
}

// SendText 发送文本消息并记录到聊天历史
func (s *SendService) SendText(content string, groupID string) error {
	if s.driver == nil {
		return fmt.Errorf("平台驱动未初始化")
	}
	msg := platform.Message{
		ID:        platform.GenerateMessageID(),
		Platform:  s.driver.Name(),
		SenderID:  "lunar",
		GroupID:   groupID,
		Content:   content,
		Timestamp: platform.NowMilliseconds(),
	}
	if err := s.exit().Send(msg); err != nil {
		return err
	}
	s.session.RecordBotReply(content, groupID, s.driver.Name())
	return nil
}

// SendAt 发送一条"@某QQ + 文本"的真@消息，并记录到聊天历史。
// 对方在 QQ 上会收到"有人@你"通知，而非纯文本 @昵称。atQQ 为空则退化为普通文本。
func (s *SendService) SendAt(content string, groupID string, atQQ string) error {
	if s.driver == nil {
		return fmt.Errorf("平台驱动未初始化")
	}
	msg := platform.Message{
		ID:        platform.GenerateMessageID(),
		Platform:  s.driver.Name(),
		SenderID:  "lunar",
		GroupID:   groupID,
		Content:   content,
		Timestamp: platform.NowMilliseconds(),
	}
	if atQQ != "" {
		msg.AtUsers = []string{atQQ}
	}
	if err := s.exit().Send(msg); err != nil {
		return err
	}
	s.session.RecordBotReply(content, groupID, s.driver.Name())
	return nil
}

// sendAtRegex 匹配回复文本中的 @昵称（英文 @ 或中文 ＠），昵称不含空白与 @、。，）
var sendAtRegex = regexp.MustCompile(`[@＠]([^@＠\s,，。]+)`)

// SendTextAutoAt 发送文本，并自动把文本中出现的 @昵称 转为平台真@。
// 昵称通过群成员缓存反查 QQ；查不到时保留纯文本 @昵称。
func (s *SendService) SendTextAutoAt(content string, groupID string) error {
	if s.driver == nil {
		return fmt.Errorf("平台驱动未初始化")
	}
	matches := sendAtRegex.FindAllStringSubmatch(content, -1)
	if len(matches) == 0 {
		return s.SendText(content, groupID)
	}
	// 取第一个能反查到 QQ 的 @昵称 作为真@目标（其余保留文本）。
	atQQ := ""
	for _, m := range matches {
		if len(m) < 2 {
			continue
		}
		nick := m[1]
		if qq := platform.LookupUser(groupID, nick); qq != "" {
			atQQ = qq
			break
		}
	}
	if atQQ == "" {
		return s.SendText(content, groupID)
	}
	return s.SendAt(content, groupID, atQQ)
}

// SendFile 发送文件消息并记录系统通知到聊天历史
func (s *SendService) SendFile(filePath string, fileName string, groupID string) error {
	if s.driver == nil {
		return fmt.Errorf("平台驱动未初始化")
	}
	if err := s.exit().SendFile(filePath, fileName, groupID); err != nil {
		return err
	}
	s.session.RecordSystemNotification(
		fmt.Sprintf("%s 已发送到群聊", fileName), groupID)
	return nil
}

// SendImage 发送图片消息到平台。
// 图片内容的聊天历史记录由统一发图识图闸口完成（先识图再发出），这里不再重复记录。
func (s *SendService) SendImage(msgContent string, imagesBase64 []string, groupID string) error {
	if s.driver == nil {
		return fmt.Errorf("平台驱动未初始化")
	}
	return s.exit().SendImage(imagesBase64, groupID, 0)
}

// SendEmoji 发送表情包消息并记录到聊天历史
func (s *SendService) SendEmoji(emojiID string, groupID string, desc string) error {
	if s.driver == nil {
		return fmt.Errorf("平台驱动未初始化")
	}
	if err := s.exit().SendEmoji(emojiID, groupID); err != nil {
		return err
	}
	if desc == "" {
		desc = "[表情包]"
	}
	s.session.RecordBotReply(desc, groupID, s.driver.Name())
	return nil
}
