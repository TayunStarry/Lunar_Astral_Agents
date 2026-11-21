package chat

import (
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"YaraFlow/internal/platform"
)

const LocalSessionPrefix = "local:"

// IsLocalSession 判断是否为本地私聊会话。
func IsLocalSession(sessionID string) bool {
	return strings.HasPrefix(sessionID, LocalSessionPrefix)
}

type SessionInfo struct {
	Platform  string
	UserID    string
	GroupID   string
	AccountID string
	Scope     string
}

// CalculateSessionID 基于消息计算会话ID，自动加入当前日期维度
// 同一天同一群/同一私聊会话共享一个ID，跨天后自动分片为新会话
func CalculateSessionID(message *platform.Message) string {
	return CalculateSessionIDWithInfo(&SessionInfo{
		Platform:  "lunar",
		UserID:    message.SenderID,
		GroupID:   message.GroupID,
		AccountID: "",
		Scope:     "",
	})
}

// SessionIDForMessage 是"这条消息属于哪个会话"的唯一回答。
//
// 群聊用带日期维度的哈希（跨天分片）；本地私聊固定 local:<uid>，
// 与 ChatManager 的会话键一致。事件日志、插件上下文、工具回放都必须用它，
// 否则同一条私聊消息会落在两个不同的 session_id 下，投影永远对不上。
func SessionIDForMessage(message *platform.Message) string {
	if message == nil {
		return ""
	}
	if strings.EqualFold(strings.TrimSpace(message.Platform), "local") && strings.TrimSpace(message.SenderID) != "" {
		return LocalSessionPrefix + strings.TrimSpace(message.SenderID)
	}
	return CalculateSessionID(message)
}

func CalculateSessionIDWithInfo(info *SessionInfo) string {
	var builder strings.Builder

	builder.WriteString(info.Platform)
	builder.WriteString("|")

	if info.GroupID != "" {
		builder.WriteString(info.GroupID)
	} else {
		builder.WriteString(info.UserID)
	}

	if info.AccountID != "" {
		builder.WriteString("|")
		builder.WriteString(info.AccountID)
	}

	if info.Scope != "" {
		builder.WriteString("|")
		builder.WriteString(info.Scope)
	}

	// 加入日期维度，使不同天的对话成为独立会话
	// 格式: YYYYMMDD，例如 20260608
	dayLabel := time.Now().Format("20060102")
	builder.WriteString("|")
	builder.WriteString(dayLabel)

	hash := md5.Sum([]byte(builder.String()))
	return hex.EncodeToString(hash[:])
}

func IsGroupChat(groupID string) bool {
	return groupID != ""
}

func GetUserIdentifier(senderID, groupID string) string {
	if groupID != "" {
		return fmt.Sprintf("%s@%s", senderID, groupID)
	}
	return senderID
}

func GenerateMessageID(timestamp int64, senderID string) string {
	hash := md5.Sum([]byte(fmt.Sprintf("%d_%s", timestamp, senderID)))
	return hex.EncodeToString(hash[:8])
}
