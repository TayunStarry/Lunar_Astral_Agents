package lunar

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"regexp"
	"strings"
	"sync"
	"time"

	"YaraFlow/internal/bridge/config"
	"YaraFlow/internal/bridge/logger"
	"YaraFlow/internal/bridge/napcat"
	"YaraFlow/internal/bridge/types"

	"github.com/gorilla/websocket"
)

const RED = "\033[31m"
const RESET = "\033[0m"

// lunarConn 保存当前 Lunar WebSocket 连接，用于热重载时主动断开
var (
	lunarConn    *websocket.Conn
	lunarMu      sync.Mutex
	lunarWriteMu sync.Mutex
)

// DisconnectLunar 主动断开 Lunar 连接（热重载用）
func DisconnectLunar() {
	lunarMu.Lock()
	defer lunarMu.Unlock()
	if lunarConn != nil {
		logger.Info("[热重载] 主动断开 Lunar 连接")
		lunarConn.Close()
		lunarConn = nil
	}
}

func ConnectToLunarWebSocket(messageHandler func([]byte)) {
	backoff := time.Second
	const maxBackoff = 30 * time.Second

	for {
		// 每次重连都读取最新配置
		url := config.AppConfig.QQAdapter.LunarWsServer

		logger.Info("正在连接到 lunar_ws_server: %s", url)

		conn, _, err := websocket.DefaultDialer.Dial(url, nil)
		if err != nil {
			fmt.Printf("%s[ERROR] lunar_ws_server 连接失败: %v%s\n", RED, err, RESET)
			config.LunarConnected = false
			time.Sleep(nextBackoff(backoff))
			backoff = growBackoff(backoff, maxBackoff)
			continue
		}
		connStart := time.Now()

		lunarMu.Lock()
		lunarConn = conn
		lunarMu.Unlock()

		config.LunarConnected = true
		if !config.LunarWasConnected {
			logger.Info("成功连接到 lunar")
		} else {
			logger.Info("lunar 重连成功")
		}
		config.LunarWasConnected = true

		// 控制帧不会让 ReadMessage 返回，读超时必须在 ping/pong handler 内刷新，
		// 否则健康但空闲的连接也会在 90 秒后被误判为半开。
		conn.SetPingHandler(func(appData string) error {
			_ = conn.WriteControl(websocket.PongMessage, []byte(appData), time.Now().Add(10*time.Second))
			return conn.SetReadDeadline(time.Now().Add(90 * time.Second))
		})
		conn.SetPongHandler(func(string) error {
			return conn.SetReadDeadline(time.Now().Add(90 * time.Second))
		})

		// 应用层 ping：让 YaraFlow 侧持续收到入站帧，刷新它的读超时；对端也会回 pong。
		stopPing := make(chan struct{})
		go func(c *websocket.Conn) {
			ticker := time.NewTicker(30 * time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-stopPing:
					return
				case <-ticker.C:
					if err := c.WriteControl(websocket.PingMessage, nil, time.Now().Add(10*time.Second)); err != nil {
						_ = c.Close()
						return
					}
				}
			}
		}(conn)

		for {
			// 90 秒内没有任何入站帧（含 platform 的 ping）就认为连接已死。
			_ = conn.SetReadDeadline(time.Now().Add(90 * time.Second))
			_, message, err := conn.ReadMessage()
			if err != nil {
				fmt.Printf("%s[ERROR] lunar_ws_server 连接断开: %v%s\n", RED, err, RESET)
				config.LunarConnected = false
				lunarMu.Lock()
				lunarConn = nil
				lunarMu.Unlock()
				conn.Close()
				break
			}
			messageHandler(message)
		}
		close(stopPing)

		// 连上后活过 10 秒才重置退避；刚连上就被断（例如被另一实例的连接顶替）
		// 继续按指数退避，避免两边互相踢时高频空转。
		if time.Since(connStart) >= 10*time.Second {
			backoff = time.Second
		}
		time.Sleep(nextBackoff(backoff))
		backoff = growBackoff(backoff, maxBackoff)
	}
}

// nextBackoff 在指数退避基础上加抖动，避免多实例同时重连。
func nextBackoff(d time.Duration) time.Duration {
	if d <= 0 {
		d = time.Second
	}
	jitter := time.Duration(rand.Int63n(int64(d/2 + 1)))
	return d + jitter
}

func growBackoff(d, max time.Duration) time.Duration {
	d *= 2
	if d > max {
		return max
	}
	return d
}

// writeLunarFrame 向平台回写一帧（目前用于语音回执）。
func writeLunarFrame(frame any) error {
	data, err := json.Marshal(frame)
	if err != nil {
		return err
	}

	lunarMu.Lock()
	conn := lunarConn
	lunarMu.Unlock()
	if conn == nil {
		return fmt.Errorf("lunar 未连接")
	}

	lunarWriteMu.Lock()
	defer lunarWriteMu.Unlock()
	_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	return conn.WriteMessage(websocket.TextMessage, data)
}

// sendVoiceResult 把语音发送结果回传给平台；message_id 为空（旧版平台）时跳过。
func sendVoiceResult(messageID, groupID string, ok bool, wording string) {
	if messageID == "" {
		return
	}
	resultBytes, err := json.Marshal(types.LunarVoiceResultData{
		Type:      "voice_result",
		MessageID: messageID,
		GroupID:   groupID,
		OK:        ok,
		Wording:   wording,
	})
	if err != nil {
		logger.Error("序列化语音回执失败: %v", err)
		return
	}
	if err := writeLunarFrame(types.LunarMessage{
		Type:    "voice_result",
		GroupID: groupID,
		Data:    resultBytes,
	}); err != nil {
		logger.Error("回传语音结果失败: %v", err)
	}
}

func HandleLunarMessage(message []byte) {
	logger.Debug("HandleLunarMessage 收到原始消息: %s", string(message))

	var lunarMsg types.LunarMessage
	if err := json.Unmarshal(message, &lunarMsg); err != nil {
		logger.Error("解析 lunar 消息失败: %v", err)
		return
	}

	logger.Debug("解析后 Type=%q, 外层GroupID=%q, Data=%s", lunarMsg.Type, lunarMsg.GroupID, string(lunarMsg.Data))

	switch lunarMsg.Type {
	case "context":
		handleLunarContextMessage(lunarMsg.Data)
	case "image":
		handleLunarImageMessage(lunarMsg.Data)
	case "hybrid":
		handleLunarHybridMessage(lunarMsg.Data)
	case "response":
		handleLunarResponseMessage(lunarMsg.Data)
	case "active":
		handleLunarActiveMessage(lunarMsg.Data)
	case "file":
		handleLunarFileMessage(lunarMsg.Data)
	case "voice":
		handleLunarVoiceMessage(lunarMsg.Data)
	case "group_ban":
		handleLunarGroupBanMessage(lunarMsg.Data)
	case "delete_msg":
		handleLunarDeleteMsgMessage(lunarMsg.Data)
	case "group_kick":
		handleLunarGroupKickMessage(lunarMsg.Data)
	case "group_whole_ban":
		handleLunarGroupWholeBanMessage(lunarMsg.Data)
	case "send_poke":
		handleLunarSendPokeMessage(lunarMsg.Data)
	case "set_group_name":
		handleLunarSetGroupNameMessage(lunarMsg.Data)
	case "get_group_member_list":
		handleLunarGetGroupMemberListMessage(lunarMsg.Data)
	case "get_group_info":
		handleLunarGetGroupInfoMessage(lunarMsg.Data)
	case "get_group_file_url":
		handleLunarGetGroupFileURLMessage(lunarMsg.Data)
	default:
		logger.Warn("未知的 lunar 消息类型: %s", lunarMsg.Type)
	}
}

var thinkPattern = regexp.MustCompile(` thinking[\s\S]*? response`)

func cleanContent(content string) string {
	content = thinkPattern.ReplaceAllString(content, "")
	// 清洗 LLM 输出中可能混入的异常 Unicode 字符，防止发送到QQ后显示乱码
	content = strings.ReplaceAll(content, "\ufffd", "") // Unicode 替换字符
	content = strings.ReplaceAll(content, "\u200b", "") // 零宽空格
	content = strings.ReplaceAll(content, "\u200c", "") // 零宽非连接符
	content = strings.ReplaceAll(content, "\u200d", "") // 零宽连接符
	content = strings.ReplaceAll(content, "\ufeff", "") // BOM
	return content
}

func handleLunarContextMessage(data json.RawMessage) {
	logger.Debug("handleLunarContextMessage 收到原始数据: %s", string(data))

	var contextData types.LunarContextData
	if err := json.Unmarshal(data, &contextData); err != nil {
		logger.Error("解析 LunarContextData 失败: %v", err)
		return
	}

	logger.Debug("解析后的 GroupID=%q, UserID=%q, Type=%q, Content=%q",
		contextData.GroupID, contextData.UserID, contextData.MessageType, contextData.Content)

	contextData.Content = cleanContent(contextData.Content)

	// 私聊下行：按 user_id 发给好友，绝不能回退到群。
	if isPrivateFrame(contextData.GroupID, contextData.UserID, contextData.MessageType) {
		userID := config.StringToInt64(contextData.UserID)
		if userID == 0 {
			logger.Error("私聊消息缺少 user_id，拒绝发送")
			return
		}
		if err := napcat.SendPrivateSmartMessage(userID, contextData.Content, contextData.QuoteMessageID); err != nil {
			logger.Error("发送私聊消息失败: %v", err)
			return
		}
		logger.Info("已私聊回复 %d", userID)
		return
	}

	groupID := config.StringToInt64(contextData.GroupID)
	if groupID == 0 {
		logger.Error("群聊消息缺少 group_id，拒绝发送")
		return
	}
	var err error
	// 优先按 @ 占位符原位渲染真@（保留@在句中的顺序）；否则回退到 at-first 规则
	err = napcat.SendGroupSmartMessage(groupID, contextData.Content, contextData.AtUsers, contextData.AtAll, contextData.QuoteMessageID)
	if err != nil {
		return
	}

	groupName := config.GetGroupName(groupID)
	logger.Info("接收到lunar的消息，已发送至【%s】（%d）", groupName, groupID)
}

// isPrivateFrame 判断下行消息是不是私聊：新帧带 message_type=private 和 user_id；
// 老帧只有空 group_id 时不能猜（宁可报错，也不发到群里）。
func isPrivateFrame(groupID, userID, messageType string) bool {
	if strings.EqualFold(strings.TrimSpace(messageType), "private") {
		return true
	}
	return strings.TrimSpace(groupID) == "" && strings.TrimSpace(userID) != ""
}

func handleLunarImageMessage(data json.RawMessage) {
	var imageData types.LunarImageData
	if err := json.Unmarshal(data, &imageData); err != nil {
		logger.Error("解析 lunar 图片消息失败: %v", err)
		return
	}

	groupID := config.StringToInt64(imageData.GroupID)
	if isPrivateFrame(imageData.GroupID, imageData.UserID, imageData.MessageType) {
		userID := config.StringToInt64(imageData.UserID)
		if userID == 0 {
			logger.Error("私聊图片缺少 user_id，拒绝发送")
			return
		}
		if err := napcat.SendPrivateImageMessage(userID, imageData.Images, imageData.SubType); err != nil {
			logger.Error("发送私聊图片失败: %v", err)
			return
		}
		logger.Info("已将图片私聊发送给 %d", userID)
		return
	}
	if groupID == 0 {
		logger.Error("图片消息缺少 group_id，拒绝发送")
		return
	}

	err := napcat.SendGroupImageMessage(groupID, imageData.Images, imageData.SubType)
	if err != nil {
		logger.Error("发送群组图片消息失败: %v", err)
		return
	}

	groupName := config.GetGroupName(groupID)
	logger.Info("已将图片发送至【%s】（%d）", groupName, groupID)
}

func handleLunarResponseMessage(data json.RawMessage) {
	logger.Debug("handleLunarResponseMessage 收到原始数据: %s", string(data))

	var contextData types.LunarContextData
	if err := json.Unmarshal(data, &contextData); err != nil {
		logger.Error("解析 LunarContextData 失败: %v", err)
		return
	}

	logger.Debug("解析后的 GroupID=%q, UserID=%q, Type=%q, Content=%q",
		contextData.GroupID, contextData.UserID, contextData.MessageType, contextData.Content)

	contextData.Content = cleanContent(contextData.Content)

	// 私聊下行：按 user_id 发给好友，绝不能回退到群。
	if isPrivateFrame(contextData.GroupID, contextData.UserID, contextData.MessageType) {
		userID := config.StringToInt64(contextData.UserID)
		if userID == 0 {
			logger.Error("私聊消息缺少 user_id，拒绝发送")
			return
		}
		if err := napcat.SendPrivateSmartMessage(userID, contextData.Content, contextData.QuoteMessageID); err != nil {
			logger.Error("发送私聊消息失败: %v", err)
			return
		}
		logger.Info("已私聊回复 %d", userID)
		return
	}

	groupID := config.StringToInt64(contextData.GroupID)
	if groupID == 0 {
		logger.Error("群聊消息缺少 group_id，拒绝发送")
		return
	}
	var err error
	// 优先按 @ 占位符原位渲染真@（保留@在句中的顺序）；否则回退到 at-first 规则
	err = napcat.SendGroupSmartMessage(groupID, contextData.Content, contextData.AtUsers, contextData.AtAll, contextData.QuoteMessageID)
	if err != nil {
		return
	}

	groupName := config.GetGroupName(groupID)
	logger.Info("接收到lunar的消息，已发送至【%s】（%d）", groupName, groupID)
}

func handleLunarHybridMessage(data json.RawMessage) {
	var hybridData types.LunarHybridData
	if err := json.Unmarshal(data, &hybridData); err != nil {
		logger.Error("解析 lunar 图文混合消息失败: %v", err)
		return
	}

	hybridData.Content = cleanContent(hybridData.Content)

	groupID := config.StringToInt64(hybridData.GroupID)
	if isPrivateFrame(hybridData.GroupID, hybridData.UserID, hybridData.MessageType) {
		userID := config.StringToInt64(hybridData.UserID)
		if userID == 0 {
			logger.Error("私聊图文缺少 user_id，拒绝发送")
			return
		}
		if err := napcat.SendPrivateHybridMessage(userID, hybridData.Content, hybridData.Images); err != nil {
			logger.Error("发送私聊图文消息失败: %v", err)
			return
		}
		logger.Info("已将图文消息私聊发送给 %d", userID)
		return
	}
	if groupID == 0 {
		logger.Error("图文消息缺少 group_id，拒绝发送")
		return
	}
	err := napcat.SendGroupHybridMessage(groupID, hybridData.Content, hybridData.Images)
	if err != nil {
		logger.Error("发送图文混合消息失败: %v", err)
		return
	}

	groupName := config.GetGroupName(groupID)
	logger.Info("已将图文混合消息发送至【%s】（%d）", groupName, groupID)
}

func handleLunarActiveMessage(data json.RawMessage) {
	var contextData types.LunarContextData
	if err := json.Unmarshal(data, &contextData); err != nil {
		return
	}

	contextData.Content = cleanContent(contextData.Content)

	for _, groupIDStr := range config.AppConfig.QQAdapter.GroupList {
		groupID := config.StringToInt64(groupIDStr)
		err := napcat.SendGroupTextMessage(groupID, contextData.Content)
		if err != nil {
			logger.Error("发送到群 %d 失败: %v", groupID, err)
			continue
		}

		groupName := config.GetGroupName(groupID)
		logger.Info("接收到lunar的消息，已发送至【%s】（%d）", groupName, groupID)
	}
}

// handleLunarFileMessage 处理 Lunar Core 发来的文件消息
func handleLunarFileMessage(data json.RawMessage) {
	var fileData types.LunarFileData
	if err := json.Unmarshal(data, &fileData); err != nil {
		logger.Error("解析 lunar 文件消息失败: %v", err)
		return
	}

	groupID := config.StringToInt64(fileData.GroupID)
	if isPrivateFrame(fileData.GroupID, fileData.UserID, fileData.MessageType) {
		userID := config.StringToInt64(fileData.UserID)
		if userID == 0 {
			logger.Error("私聊文件缺少 user_id，拒绝发送")
			return
		}
		if err := napcat.SendPrivateFileMessage(userID, fileData.FilePath, fileData.FileName); err != nil {
			logger.Error("发送私聊文件失败: %v", err)
			return
		}
		logger.Info("已将文件【%s】私聊发送给 %d", fileData.FileName, userID)
		return
	}
	if groupID == 0 {
		logger.Error("文件消息缺少 group_id，拒绝发送")
		return
	}

	err := napcat.SendGroupFileMessage(fileData.FilePath, fileData.FileName, groupID)
	if err != nil {
		logger.Error("发送群组文件消息失败: %v", err)
		return
	}

	groupName := config.GetGroupName(groupID)
	logger.Info("已将文件【%s】发送至【%s】（%d）", fileData.FileName, groupName, groupID)
}

// handleLunarVoiceMessage 处理 Lunar Core 发来的语音条消息。
// 适配器只转发本地音频路径，NapCat 会自行转码成 SILK 后作为 record 段发送。
// 处理完成后必须回传 voice_result，平台据此决定是否降级文字；缺群号直接判失败，不再猜群。
func handleLunarVoiceMessage(data json.RawMessage) {
	var voiceData types.LunarVoiceData
	if err := json.Unmarshal(data, &voiceData); err != nil {
		logger.Error("解析 lunar 语音消息失败: %v", err)
		return
	}

	messageID := voiceData.MessageID
	if isPrivateFrame(voiceData.GroupID, voiceData.UserID, voiceData.MessageType) {
		userID := config.StringToInt64(voiceData.UserID)
		if userID == 0 {
			sendVoiceResult(messageID, "", false, "missing user_id")
			return
		}
		if strings.TrimSpace(voiceData.FilePath) == "" {
			sendVoiceResult(messageID, "", false, "missing file_path")
			return
		}
		if err := napcat.SendPrivateVoiceMessage(userID, voiceData.FilePath); err != nil {
			logger.Error("发送私聊语音失败: %v", err)
			sendVoiceResult(messageID, "", false, err.Error())
			return
		}
		logger.Info("已将语音私聊发送给 %d", userID)
		sendVoiceResult(messageID, "", true, "")
		return
	}

	groupID := config.StringToInt64(voiceData.GroupID)
	if groupID == 0 {
		logger.Error("语音消息缺少 group_id，拒绝发送并回传失败")
		sendVoiceResult(messageID, voiceData.GroupID, false, "missing group_id")
		return
	}
	if strings.TrimSpace(voiceData.FilePath) == "" {
		logger.Error("语音消息缺少 file_path，回传失败")
		sendVoiceResult(messageID, voiceData.GroupID, false, "missing file_path")
		return
	}

	if err := napcat.SendGroupVoiceMessage(groupID, voiceData.FilePath); err != nil {
		logger.Error("发送群组语音消息失败: %v", err)
		sendVoiceResult(messageID, voiceData.GroupID, false, err.Error())
		return
	}

	groupName := config.GetGroupName(groupID)
	logger.Info("已将语音发送至【%s】（%d）", groupName, groupID)
	sendVoiceResult(messageID, voiceData.GroupID, true, "")
}

// handleLunarGroupBanMessage 处理 Lunar Core 发来的群禁言命令
func handleLunarGroupBanMessage(data json.RawMessage) {
	var banData types.LunarGroupBanData
	if err := json.Unmarshal(data, &banData); err != nil {
		logger.Error("解析 group_ban 消息失败: %v", err)
		return
	}

	groupID := config.StringToInt64(banData.GroupID)
	userID := config.StringToInt64(banData.UserID)
	if groupID == 0 || userID == 0 {
		logger.Warn("group_ban 参数无效: groupID=%s -> %d, userID=%s -> %d",
			banData.GroupID, groupID, banData.UserID, userID)
		return
	}

	err := napcat.SendGroupBan(groupID, userID, banData.Duration)
	if err != nil {
		logger.Error("禁言失败: %v", err)
		return
	}

	groupName := config.GetGroupName(groupID)
	logger.Info("已对群【%s】(%d) 用户 %d 执行禁言 %d秒", groupName, groupID, userID, banData.Duration)
}

// handleLunarDeleteMsgMessage 处理 Lunar Core 发来的撤回消息命令
func handleLunarDeleteMsgMessage(data json.RawMessage) {
	var delData types.LunarDeleteMsgData
	if err := json.Unmarshal(data, &delData); err != nil {
		logger.Error("解析 delete_msg 消息失败: %v", err)
		return
	}

	messageID := config.StringToInt64(delData.MessageID)
	if messageID == 0 {
		logger.Warn("delete_msg 参数无效: messageID=%s", delData.MessageID)
		return
	}

	err := napcat.DeleteGroupMsg(messageID)
	if err != nil {
		logger.Error("撤回消息失败: %v", err)
		return
	}

	logger.Info("已撤回消息: %d", messageID)
}

// handleLunarGroupKickMessage 处理 Lunar Core 发来的踢出用户命令
func handleLunarGroupKickMessage(data json.RawMessage) {
	var kickData types.LunarKickData
	if err := json.Unmarshal(data, &kickData); err != nil {
		logger.Error("解析 group_kick 消息失败: %v", err)
		return
	}

	groupID := config.StringToInt64(kickData.GroupID)
	userID := config.StringToInt64(kickData.UserID)
	if groupID == 0 || userID == 0 {
		logger.Warn("group_kick 参数无效: groupID=%s -> %d, userID=%s -> %d",
			kickData.GroupID, groupID, kickData.UserID, userID)
		return
	}

	err := napcat.SendGroupKick(groupID, userID, kickData.RejectAddRequest)
	if err != nil {
		logger.Error("踢出用户失败: %v", err)
		return
	}

	groupName := config.GetGroupName(groupID)
	logger.Info("已将用户 %d 从群【%s】(%d) 踢出", userID, groupName, groupID)
}

// handleLunarGroupWholeBanMessage 处理 Lunar Core 发来的群全体禁言命令
func handleLunarGroupWholeBanMessage(data json.RawMessage) {
	var banData types.LunarWholeBanData
	if err := json.Unmarshal(data, &banData); err != nil {
		logger.Error("解析 group_whole_ban 消息失败: %v", err)
		return
	}

	groupID := config.StringToInt64(banData.GroupID)
	if groupID == 0 {
		logger.Warn("group_whole_ban 参数无效: groupID=%s", banData.GroupID)
		return
	}

	err := napcat.SetGroupWholeBan(groupID, banData.Enable)
	if err != nil {
		logger.Error("全体禁言失败: %v", err)
		return
	}

	groupName := config.GetGroupName(groupID)
	action := "关闭"
	if banData.Enable {
		action = "开启"
	}
	logger.Info("已对群【%s】(%d) %s全体禁言", groupName, groupID, action)
}

// handleLunarSendPokeMessage 处理 Lunar Core 发来的戳一戳命令
func handleLunarSendPokeMessage(data json.RawMessage) {
	var pokeData types.LunarPokeData
	if err := json.Unmarshal(data, &pokeData); err != nil {
		logger.Error("解析 send_poke 消息失败: %v", err)
		return
	}

	groupID := config.StringToInt64(pokeData.GroupID)
	userID := config.StringToInt64(pokeData.UserID)
	if groupID == 0 || userID == 0 {
		logger.Warn("send_poke 参数无效: groupID=%s -> %d, userID=%s -> %d",
			pokeData.GroupID, groupID, pokeData.UserID, userID)
		return
	}

	err := napcat.SendPoke(groupID, userID)
	if err != nil {
		logger.Error("戳一戳失败: %v", err)
		return
	}

	groupName := config.GetGroupName(groupID)
	logger.Info("已在群【%s】(%d) 戳了用户 %d", groupName, groupID, userID)
}

// handleLunarSetGroupNameMessage 处理 Lunar Core 发来的改群名命令
func handleLunarSetGroupNameMessage(data json.RawMessage) {
	var nameData types.LunarSetNameData
	if err := json.Unmarshal(data, &nameData); err != nil {
		logger.Error("解析 set_group_name 消息失败: %v", err)
		return
	}

	groupID := config.StringToInt64(nameData.GroupID)
	if groupID == 0 {
		logger.Warn("set_group_name 参数无效: groupID=%s", nameData.GroupID)
		return
	}
	if nameData.Name == "" {
		logger.Warn("set_group_name 参数无效: name 为空")
		return
	}

	err := napcat.SetGroupName(groupID, nameData.Name)
	if err != nil {
		logger.Error("修改群名失败: %v", err)
		return
	}

	logger.Info("已将群 %d 名称修改为【%s】", groupID, nameData.Name)
}

// handleLunarGetGroupMemberListMessage 处理 Lunar Core 发来的获取成员列表命令
// 此命令不会被自动调用，仅作为命令供 Lunar/插件主动请求
func handleLunarGetGroupMemberListMessage(data json.RawMessage) {
	var listData types.LunarGetMemberListData
	if err := json.Unmarshal(data, &listData); err != nil {
		logger.Error("解析 get_group_member_list 消息失败: %v", err)
		return
	}

	groupID := config.StringToInt64(listData.GroupID)
	if groupID == 0 {
		logger.Warn("get_group_member_list 参数无效: groupID=%s", listData.GroupID)
		return
	}

	baseURL := config.GetNapcatHTTPBaseURL()
	token := config.AppConfig.QQAdapter.NapcatWsToken
	err := napcat.FetchGroupMemberList(baseURL, token, groupID)
	if err != nil {
		logger.Error("获取群成员列表失败: %v", err)
		return
	}

	groupName := config.GetGroupName(groupID)
	memberCount := 0
	if members, ok := config.GroupMembers[groupID]; ok {
		memberCount = len(members)
	}
	logger.Info("已刷新群【%s】(%d) 成员列表，共 %d 人", groupName, groupID, memberCount)

	// 获取完成后发送成员列表给 YaraFlow
	SendMemberListToLunar(listData.GroupID, groupID)
}

// handleLunarGetGroupInfoMessage 处理 Lunar Core 发来的查询群名命令：
// 调 Napcat 拉取群信息，成功后把真实群名回传给 YaraFlow（/write/group-info）。
func handleLunarGetGroupInfoMessage(data json.RawMessage) {
	var listData types.LunarGetMemberListData
	if err := json.Unmarshal(data, &listData); err != nil {
		logger.Error("解析 get_group_info 消息失败: %v", err)
		return
	}

	groupID := config.StringToInt64(listData.GroupID)
	if groupID == 0 {
		logger.Warn("get_group_info 参数无效: groupID=%s", listData.GroupID)
		return
	}

	baseURL := config.GetNapcatHTTPBaseURL()
	token := config.AppConfig.QQAdapter.NapcatWsToken
	if err := napcat.FetchGroupInfo(baseURL, token, groupID); err != nil {
		logger.Error("获取群信息失败: %v", err)
		return
	}

	groupName := config.GetGroupName(groupID)
	if groupName == "" || groupName == fmt.Sprintf("%d", groupID) {
		logger.Warn("群 %d 未获取到真实群名，跳过回传", groupID)
		return
	}

	// 回传真实群名给 YaraFlow
	SendGroupInfoToLunar(listData.GroupID, groupName)
	logger.Info("已回传群【%s】（%d）群名", groupName, groupID)
}

// SendGroupInfoToLunar 把群名回传给 YaraFlow（带重试）
func SendGroupInfoToLunar(groupIDStr string, groupName string) {
	requestData := map[string]any{
		"group_id":   groupIDStr,
		"group_name": groupName,
	}
	body, err := json.Marshal(requestData)
	if err != nil {
		logger.Error("序列化群信息失败: %v", err)
		return
	}

	url := config.AppConfig.QQAdapter.LunarCoreUrl + "/write/group-info"
	err = napcat.RetryHTTPPost(url, body, 5)
	if err != nil {
		logger.Error("发送群信息到 YaraFlow 失败（已重试5次）: %v", err)
		return
	}
	logger.Info("已发送群 %s 群名到 YaraFlow", groupIDStr)
}

// handleLunarGetGroupFileURLMessage 处理 Lunar Core 发来的"换群文件直链"命令：
// 用 NapCat 的 get_group_file_url 拿新鲜直链，再把结果回传给 YaraFlow。
func handleLunarGetGroupFileURLMessage(data json.RawMessage) {
	var req types.LunarGetGroupFileURLData
	if err := json.Unmarshal(data, &req); err != nil {
		logger.Error("解析 get_group_file_url 消息失败: %v", err)
		return
	}
	groupID := config.StringToInt64(req.GroupID)
	if groupID == 0 || strings.TrimSpace(req.FileID) == "" {
		logger.Warn("get_group_file_url 参数无效: groupID=%s fileID=%s", req.GroupID, req.FileID)
		// 参数不对也要回一声，否则主程序会一直等到超时。
		SendGroupFileURLToLunar(req.GroupID, req.FileID, "", fmt.Sprintf("参数无效: groupID=%s fileID=%s", req.GroupID, req.FileID))
		return
	}

	baseURL := config.GetNapcatHTTPBaseURL()
	token := config.AppConfig.QQAdapter.NapcatWsToken
	fileURL, err := napcat.GetGroupFileURL(baseURL, token, groupID, req.FileID)
	if err != nil && strings.TrimSpace(req.FileName) != "" {
		// 消息段的 file_id 是原始 file_uuid，NapCat 换链只认群文件列表里的编码 token。
		// 直连失败时按文件名回查一次列表，重新拿一个能解码的 file_id 再试。
		logger.Warn("直接换群文件直链失败，按文件名回查列表: group=%d file=%s name=%s: %v",
			groupID, req.FileID, req.FileName, err)
		realID, resolveErr := napcat.FindGroupFileIDByName(groupID, req.FileName)
		if resolveErr != nil {
			logger.Warn("按文件名回查群文件失败: %v", resolveErr)
		} else {
			logger.Info("按文件名找到群文件 file_id: %s -> %s", req.FileName, realID)
			fileURL, err = napcat.GetGroupFileURL(baseURL, token, groupID, realID)
		}
	}
	errMsg := ""
	if err != nil {
		errMsg = err.Error()
		logger.Error("获取群文件直链失败: group=%d file=%s: %v", groupID, req.FileID, err)
	}
	SendGroupFileURLToLunar(req.GroupID, req.FileID, fileURL, errMsg)
}

// SendGroupFileURLToLunar 把群文件直链（或失败原因）回传给 YaraFlow。
func SendGroupFileURLToLunar(groupID, fileID, fileURL, errMsg string) {
	payload := map[string]any{
		"group_id": groupID,
		"file_id":  fileID,
		"url":      fileURL,
		"error":    errMsg,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		logger.Error("序列化群文件直链失败: %v", err)
		return
	}
	endpoint := config.AppConfig.QQAdapter.LunarCoreUrl + "/write/group-file-url"
	if err := napcat.RetryHTTPPost(endpoint, body, 3); err != nil {
		logger.Error("回传群文件直链到 YaraFlow 失败: %v", err)
	}
}

// SendMemberListToLunar 将缓存的群成员列表发送给 YaraFlow（带重试）
func SendMemberListToLunar(groupIDStr string, groupID int64) {
	members, ok := config.GroupMembers[groupID]
	if !ok || len(members) == 0 {
		logger.Warn("群 %s 成员列表为空，跳过发送", groupIDStr)
		return
	}

	// 转换为 nickname -> userID 格式
	memberMap := make(map[string]string)
	for userID, nickname := range members {
		memberMap[nickname] = fmt.Sprintf("%d", userID)
	}

	requestData := map[string]any{
		"group_id": groupIDStr,
		"members":  memberMap,
	}

	body, err := json.Marshal(requestData)
	if err != nil {
		logger.Error("序列化成员列表失败: %v", err)
		return
	}

	url := config.AppConfig.QQAdapter.LunarCoreUrl + "/write/member-list"
	// 使用重试机制发送，最多重试 5 次（间隔 1s, 2s, 4s, 8s, 16s）
	err = napcat.RetryHTTPPost(url, body, 5)
	if err != nil {
		logger.Error("发送成员列表到 YaraFlow 失败（已重试5次）: %v", err)
		return
	}

	logger.Info("已发送群 %s 成员列表（%d人）到 YaraFlow", groupIDStr, len(memberMap))
}
