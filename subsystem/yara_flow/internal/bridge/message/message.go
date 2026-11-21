package message

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"YaraFlow/internal/bridge/config"
	"YaraFlow/internal/bridge/logger"
	"YaraFlow/internal/bridge/napcat"
	"YaraFlow/internal/bridge/types"
)

// NapCat 偶发重复推送同一条消息，用 MessageID 去重
var (
	recentMessageIDs   = make(map[int64]time.Time, 256)
	recentMessageIDsMu sync.RWMutex
)

// 机器人检测缓存，避免重复 API 调用
var (
	botCache   = make(map[int64]bool)
	botCacheMu sync.RWMutex
)

func isDuplicateMessage(msgID int64) bool {
	if msgID == 0 {
		return false
	}
	recentMessageIDsMu.RLock()
	lastSeen, exists := recentMessageIDs[msgID]
	recentMessageIDsMu.RUnlock()
	if exists && time.Since(lastSeen) < 30*time.Second {
		logger.Warn("收到重复消息(mID=%d)，已跳过", msgID)
		return true
	}
	recentMessageIDsMu.Lock()
	recentMessageIDs[msgID] = time.Now()
	// 超过 500 条时清理过期条目
	if len(recentMessageIDs) > 500 {
		deadline := time.Now().Add(-30 * time.Second)
		for id, t := range recentMessageIDs {
			if t.Before(deadline) {
				delete(recentMessageIDs, id)
			}
		}
	}
	recentMessageIDsMu.Unlock()
	return false
}

// voiceTempTTL 临时语音文件的保留时长：平台侧需要时间读取该文件做识别/TTS。
const voiceTempTTL = 30 * time.Minute

// scheduleVoiceTempCleanup 在 TTL 后删除下载到本地的临时语音文件，避免长期泄漏。
func scheduleVoiceTempCleanup(path string) {
	time.AfterFunc(voiceTempTTL, func() {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			logger.Warn("清理临时语音文件失败: %v", err)
		}
	})
}

func ParseMessageSegments(segments []types.MessageSegment, groupID int64) (any, bool, error) {
	var contentArray []map[string]any
	var hasImages bool

	for _, segment := range segments {
		switch segment.Type {
		case "text":
			var textData types.TextData
			if err := json.Unmarshal(segment.Data, &textData); err != nil {
				return nil, false, err
			}
			contentArray = append(contentArray, map[string]any{
				"type": "text",
				"text": textData.Text,
			})
		case "reply":
			var replyData types.ReplyData
			if err := json.Unmarshal(segment.Data, &replyData); err != nil {
				return nil, false, err
			}
			replyMsg := map[string]any{
				"type":       "reply",
				"message_id": replyData.ID,
			}
			replyContent, replySenderID, err := napcat.GetMessageContent(replyData.ID)
			if err != nil {
				logger.Warn("获取回复消息内容失败: %v", err)
				replyText := "[回复] "
				contentArray = append(contentArray, map[string]any{
					"type": "text",
					"text": replyText,
				})
			} else {
				replyMsg["sender_id"] = replySenderID
				replyText := "[回复: " + replyContent + "] "
				contentArray = append(contentArray, map[string]any{
					"type": "text",
					"text": replyText,
				})
			}
			contentArray = append(contentArray, replyMsg)
		case "image":
			var imageData types.ImageData
			if err := json.Unmarshal(segment.Data, &imageData); err != nil {
				return nil, false, err
			}
			hasImages = true
			logger.Info("收到图片段 - SubType=%d, Type=%s, URL=%s", imageData.SubType, imageData.Type, imageData.URL[:min(80, len(imageData.URL))])
			// SubType==0 为普通图片，其余为表情包/贴纸（对齐 Napcat 协议）
			if imageData.SubType == 0 && imageData.Type != "sticker" {
				contentArray = append(contentArray, map[string]any{
					"type": "image_url",
					"image_url": map[string]string{
						"url": imageData.URL,
					},
				})
			} else {
				contentArray = append(contentArray, map[string]any{
					"type": "sticker",
					"sticker": map[string]string{
						"url": imageData.URL,
					},
				})
			}
		case "sticker":
			var imageData types.ImageData
			if err := json.Unmarshal(segment.Data, &imageData); err != nil {
				return nil, false, err
			}
			hasImages = true
			contentArray = append(contentArray, map[string]any{
				"type": "sticker",
				"sticker": map[string]string{
					"url": imageData.URL,
				},
			})
		case "at":
			var atData types.AtData
			if err := json.Unmarshal(segment.Data, &atData); err != nil {
				return nil, false, err
			}
			atUserID, err := strconv.ParseInt(atData.QQ, 10, 64)
			var atText string
			if err != nil {
				atText = "@" + atData.QQ + " "
			} else {
				// 按需查询单用户信息（不依赖预加载缓存）
				userName, err := napcat.GetGroupMemberInfo(groupID, atUserID)
				if err != nil {
					logger.Warn("获取群成员信息失败，使用QQ号: %v", err)
					userName = config.GetUserName(groupID, atUserID) // fallback: QQ号
				} else {
					// 缓存查询结果，避免重复查询
					if _, ok := config.GroupMembers[groupID]; !ok {
						config.GroupMembers[groupID] = make(map[int64]string)
					}
					config.GroupMembers[groupID][atUserID] = userName
				}
				atText = "@" + userName + " "
			}
			contentArray = append(contentArray, map[string]any{
				"type": "text",
				"text": atText,
			})
			contentArray = append(contentArray, map[string]any{
				"type": "at",
				"qq":   atData.QQ,
			})
		case "forward":
			var forwardData types.ForwardData
			if err := json.Unmarshal(segment.Data, &forwardData); err != nil {
				return nil, false, err
			}
			forwardContent, forwardHasImages, err := napcat.GetForwardMessageContent(forwardData.ID, groupID)
			if err != nil {
				logger.Warn("获取转发消息内容失败: %v", err)
				forwardText := "[转发消息] "
				contentArray = append(contentArray, map[string]any{
					"type": "text",
					"text": forwardText,
				})
			} else {
				forwardPrefix := "[转发消息]: "
				contentArray = append(contentArray, map[string]any{
					"type": "text",
					"text": forwardPrefix,
				})
				if forwardHasImages {
					hasImages = true
					if fcArray, ok := forwardContent.([]map[string]any); ok {
						contentArray = append(contentArray, fcArray...)
					}
				} else {
					if fcStr, ok := forwardContent.(string); ok {
						contentArray = append(contentArray, map[string]any{
							"type": "text",
							"text": fcStr,
						})
					}
				}
			}
		case "file":
			var fileData types.FileData
			if err := json.Unmarshal(segment.Data, &fileData); err != nil {
				return nil, false, err
			}
			// 统一走 DisplayName：优先 name、回退 file，避免文件名丢失
			fileText := "[文件] " + fileData.DisplayName() + " " + fileData.URL + " "
			contentArray = append(contentArray, map[string]any{
				"type": "text",
				"text": fileText,
			})
		case "face":
			var faceData types.FaceData
			if err := json.Unmarshal(segment.Data, &faceData); err != nil {
				return nil, false, err
			}
			contentArray = append(contentArray, map[string]any{
				"type": "face",
				"id":   faceData.ID,
			})
		case "record":
			var recordData types.RecordData
			if err := json.Unmarshal(segment.Data, &recordData); err != nil {
				return nil, false, err
			}

			audioURL := recordData.URL
			// NapCat 返回的 URL 可能不可直接访问，用 get_record API 兜底。
			// get_record 只返回 base64；缺失时不再把本地路径误当 base64 解码。
			if audioURL == "" && recordData.File != "" {
				base64Audio, err := napcat.GetRecord(recordData.File)
				if err != nil {
					logger.Warn("获取语音数据失败: %v", err)
				} else {
					audioData, decErr := base64.StdEncoding.DecodeString(base64Audio)
					if decErr != nil {
						logger.Warn("语音 base64 解码失败: %v", decErr)
					} else {
						tmpFile, tmpErr := os.CreateTemp("", "voice_*.wav")
						if tmpErr != nil {
							logger.Warn("创建临时语音文件失败: %v", tmpErr)
						} else {
							if _, writeErr := tmpFile.Write(audioData); writeErr != nil {
								logger.Warn("写入临时语音文件失败: %v", writeErr)
							}
							tmpFile.Close()
							audioURL = tmpFile.Name()
							scheduleVoiceTempCleanup(audioURL)
							logger.Info("语音已下载到临时文件: %s", audioURL)
						}
					}
				}
			}

			contentArray = append(contentArray, map[string]any{
				"type": "record",
				"url":  audioURL,
				"file": recordData.File,
			})
		case "json":
			contentArray = append(contentArray, parseJSONCard(segment.Data)...)
		default:
			logger.Warn("未知的消息段类型: %s, 数据: %s", segment.Type, string(segment.Data))
		}
	}

	return contentArray, hasImages, nil
}

// parseJSONCard 解析 JSON 卡片消息段（小程序、分享、公告等）
func parseJSONCard(rawData json.RawMessage) []map[string]any {
	var jsonData types.JSONData
	if err := json.Unmarshal(rawData, &jsonData); err != nil {
		logger.Warn("JSON卡片解析失败: %v", err)
		return []map[string]any{{"type": "text", "text": "[卡片消息]"}}
	}

	if jsonData.Data == "" {
		return []map[string]any{{"type": "text", "text": "[卡片消息]"}}
	}

	var parsed map[string]any
	if err := json.Unmarshal([]byte(jsonData.Data), &parsed); err != nil {
		// 解析失败，用 prompt 兜底
		prompt := jsonData.Data
		if len(prompt) > 100 {
			prompt = prompt[:100] + "..."
		}
		return []map[string]any{{"type": "text", "text": "[卡片消息] " + prompt}}
	}

	app, _ := parsed["app"].(string)
	meta, _ := parsed["meta"].(map[string]any)

	switch app {
	case "com.tencent.miniapp_01":
		return parseMiniAppCard(meta)
	case "com.tencent.mannounce":
		return parseAnnouncement(meta)
	case "com.tencent.music.lua", "com.tencent.structmsg":
		return parseMusicCard(meta)
	case "com.tencent.tuwen.lua":
		return parseTuwenCard(meta)
	case "com.tencent.giftmall.giftark":
		return parseGiftCard(meta)
	case "com.tencent.hongbao_01":
		return parseHongbaoCard(meta)
	case "com.tencent.contact.lua":
		return parseContactCard(meta)
	case "com.tencent.troopsharecard":
		return parseTroopShareCard(meta)
	case "com.tencent.map":
		return parseLocationCard(meta)
	case "com.tencent.together":
		return parseTogetherCard(meta)
	default:
		prompt, _ := parsed["prompt"].(string)
		if prompt == "" {
			prompt = "[卡片消息]"
		}
		return []map[string]any{{"type": "text", "text": prompt}}
	}
}

// parseMiniAppCard 解析 QQ 小程序分享卡片
func parseMiniAppCard(meta map[string]any) []map[string]any {
	detail, ok := meta["detail_1"].(map[string]any)
	if !ok {
		return []map[string]any{{"type": "text", "text": "[小程序分享]"}}
	}

	title, _ := detail["title"].(string)
	desc, _ := detail["desc"].(string)
	qqdocurl, _ := detail["qqdocurl"].(string)
	preview, _ := detail["preview"].(string)

	var text string
	if title != "" && desc != "" {
		text = fmt.Sprintf("[小程序] %s: %s", title, desc)
	} else if title != "" {
		text = fmt.Sprintf("[小程序] %s", title)
	} else if desc != "" {
		text = fmt.Sprintf("[小程序] %s", desc)
	} else {
		text = "[小程序分享]"
	}
	if qqdocurl != "" {
		text += "\n" + qqdocurl
	}

	result := []map[string]any{{"type": "text", "text": text}}
	if preview != "" {
		result = append(result, map[string]any{
			"type":      "image_url",
			"image_url": map[string]string{"url": preview},
		})
	}
	return result
}

// parseAnnouncement 解析群公告
func parseAnnouncement(meta map[string]any) []map[string]any {
	mannounce, _ := meta["mannounce"].(map[string]any)
	if mannounce == nil {
		return []map[string]any{{"type": "text", "text": "[群公告]"}}
	}

	title, _ := mannounce["title"].(string)
	text, _ := mannounce["text"].(string)

	var content string
	if title != "" && text != "" {
		content = fmt.Sprintf("[群公告] %s: %s", title, text)
	} else if title != "" {
		content = fmt.Sprintf("[群公告] %s", title)
	} else if text != "" {
		content = fmt.Sprintf("[群公告] %s", text)
	} else {
		content = "[群公告]"
	}
	return []map[string]any{{"type": "text", "text": content}}
}

// parseMusicCard 解析音乐分享卡片
func parseMusicCard(meta map[string]any) []map[string]any {
	music, _ := meta["music"].(map[string]any)
	if music == nil {
		return []map[string]any{{"type": "text", "text": "[音乐分享]"}}
	}

	title, _ := music["title"].(string)
	singer, _ := music["desc"].(string)
	if singer == "" {
		singer, _ = music["singer"].(string)
	}

	var text string
	if title != "" && singer != "" {
		text = fmt.Sprintf("[音乐分享] %s - %s", title, singer)
	} else if title != "" {
		text = fmt.Sprintf("[音乐分享] %s", title)
	} else {
		text = "[音乐分享]"
	}
	return []map[string]any{{"type": "text", "text": text}}
}

// parseTuwenCard 解析图文分享卡片
func parseTuwenCard(meta map[string]any) []map[string]any {
	news, _ := meta["news"].(map[string]any)
	if news == nil {
		return []map[string]any{{"type": "text", "text": "[图文分享]"}}
	}

	title, _ := news["title"].(string)
	desc, _ := news["desc"].(string)
	tag, _ := news["tag"].(string)
	preview, _ := news["preview"].(string)

	var text string
	if tag != "" {
		text = fmt.Sprintf("[%s] %s", tag, title)
	} else {
		text = fmt.Sprintf("[图文分享] %s", title)
	}
	if desc != "" {
		text += ": " + desc
	}

	result := []map[string]any{{"type": "text", "text": text}}
	if preview != "" {
		result = append(result, map[string]any{
			"type":      "image_url",
			"image_url": map[string]string{"url": preview},
		})
	}
	return result
}

// parseGiftCard 解析礼物消息
func parseGiftCard(meta map[string]any) []map[string]any {
	giftark, _ := meta["giftark"].(map[string]any)
	if giftark == nil {
		return []map[string]any{{"type": "text", "text": "[礼物]"}}
	}

	giftName, _ := giftark["title"].(string)
	if giftName == "" {
		giftName = "礼物"
	}
	desc, _ := giftark["desc"].(string)

	text := fmt.Sprintf("[赠送礼物: %s]", giftName)
	if desc != "" {
		text += "\n" + desc
	}
	return []map[string]any{{"type": "text", "text": text}}
}

// parseHongbaoCard 解析红包消息卡片
func parseHongbaoCard(meta map[string]any) []map[string]any {
	// meta 中可能为 hongbaopanel 或 hongbao 字段，兼容两种结构
	panel, _ := meta["hongbaopanel"].(map[string]any)
	if panel == nil {
		panel, _ = meta["hongbao"].(map[string]any)
	}
	if panel == nil {
		return []map[string]any{{"type": "text", "text": "[红包]"}}
	}

	title, _ := panel["title"].(string)
	if title == "" {
		title = "红包"
	}
	content, _ := panel["content"].(string)
	// 部分结构内容放在 subtext/tip 字段
	if content == "" {
		if subtext, ok := panel["subtext"].(string); ok {
			content = subtext
		}
	}
	if content == "" {
		if tip, ok := panel["tip"].(string); ok {
			content = tip
		}
	}

	text := "[红包: " + title + "]"
	if content != "" {
		text += "\n" + content
	}
	return []map[string]any{{"type": "text", "text": text}}
}

// parseContactCard 解析推荐联系人
func parseContactCard(meta map[string]any) []map[string]any {
	contact, _ := meta["contact"].(map[string]any)
	name := "未知联系人"
	tag := "推荐联系人"
	if contact != nil {
		if n, ok := contact["nickname"].(string); ok && n != "" {
			name = n
		}
		if t, ok := contact["tag"].(string); ok && t != "" {
			tag = t
		}
	}
	return []map[string]any{{"type": "text", "text": fmt.Sprintf("[%s] %s", tag, name)}}
}

// parseTroopShareCard 解析推荐群聊
func parseTroopShareCard(meta map[string]any) []map[string]any {
	contact, _ := meta["contact"].(map[string]any)
	name := "未知群聊"
	tag := "推荐群聊"
	if contact != nil {
		if n, ok := contact["nickname"].(string); ok && n != "" {
			name = n
		}
		if t, ok := contact["tag"].(string); ok && t != "" {
			tag = t
		}
	}
	return []map[string]any{{"type": "text", "text": fmt.Sprintf("[%s] %s", tag, name)}}
}

// parseLocationCard 解析位置分享
func parseLocationCard(meta map[string]any) []map[string]any {
	location, _ := meta["Location.Search"].(map[string]any)
	name := "未知地点"
	address := ""
	if location != nil {
		if n, ok := location["name"].(string); ok && n != "" {
			name = n
		}
		if a, ok := location["address"].(string); ok {
			address = a
		}
	}
	text := fmt.Sprintf("[位置] %s", name)
	if address != "" {
		text += " · " + address
	}
	return []map[string]any{{"type": "text", "text": text}}
}

// parseTogetherCard 解析一起听歌/一起看
func parseTogetherCard(meta map[string]any) []map[string]any {
	invite, _ := meta["invite"].(map[string]any)
	title := "一起听歌"
	summary := ""
	if invite != nil {
		if t, ok := invite["title"].(string); ok && t != "" {
			title = t
		}
		if s, ok := invite["summary"].(string); ok {
			summary = s
		}
	}
	text := fmt.Sprintf("[%s]", title)
	if summary != "" {
		text += " " + summary
	}
	return []map[string]any{{"type": "text", "text": text}}
}

func HandleNapcatMessage(message []byte) {
	var napcatMsg types.NapcatMessage
	if err := json.Unmarshal(message, &napcatMsg); err != nil {
		return
	}

	if napcatMsg.UserID == napcatMsg.SelfID {
		return
	}

	// NapCat 偶发重复推送，按 MessageID 去重
	if isDuplicateMessage(napcatMsg.MessageID) {
		return
	}

	// 适配器层过滤：屏蔽官方机器人
	if config.AppConfig.QQAdapter.BanQQBot && napcatMsg.GroupID > 0 {
		isBot, err := isQQBot(napcatMsg.GroupID, napcatMsg.UserID)
		if err == nil && isBot {
			logger.Info("消息来自官方机器人，已过滤: user_id=%d", napcatMsg.UserID)
			return
		}
	}

	// 全局黑名单用户直接拦截，不转发给核心
	if config.IsBlockedUser(napcatMsg.UserID) {
		logger.Info("消息来自黑名单用户，已拦截: user_id=%d", napcatMsg.UserID)
		return
	}

	// 按消息类型检查名单
	switch napcatMsg.MessageType {
	case "group":
		if !config.IsInGroupList(napcatMsg.GroupID) {
			return
		}
	case "private":
		if !config.IsInPrivateList(napcatMsg.UserID) {
			return
		}
	default:
		return
	}

	content, _, err := ParseMessageSegments(napcatMsg.Message, napcatMsg.GroupID)
	if err != nil {
		return
	}

	// Napcat 对红包等富媒体通过私有字段 raw.elements 上报（message 数组为空），
	// 段解析结果为空时尝试从 walletElement 提取红包文本
	parsedLen := 0
	if arr, ok := content.([]map[string]any); ok {
		parsedLen = len(arr)
	}
	if parsedLen == 0 {
		if redbagText := extractRedbagContent(napcatMsg.Raw, napcatMsg.GroupID); redbagText != "" {
			content = []map[string]any{{"type": "text", "text": redbagText}}
			logger.Info("已从 raw 提取红包内容: %s", redbagText)
		} else {
			// 排查用：非红包的空消息，dump 原始报文
			logger.Info("收到空内容消息，原始报文: %s", string(message))
		}
	}

	// 私聊没有群号：不要把它塞进群通道，也不能用"上一个群"兜底，
	// 否则私聊回复会被发到群里（历史上真实发生过）。
	isPrivate := napcatMsg.MessageType == "private"
	groupIDText := strconv.FormatInt(napcatMsg.GroupID, 10)
	groupName := ""
	if isPrivate {
		groupIDText = ""
		logger.Info("收到了私聊消息（%d）", napcatMsg.UserID)
	} else {
		// 如果群名未缓存，从 NapCat API 获取（每条消息来时按需调用 get_group_info）
		groupName = config.GetGroupName(napcatMsg.GroupID)
		if groupName == fmt.Sprintf("%d", napcatMsg.GroupID) {
			token := config.AppConfig.QQAdapter.NapcatWsToken
			baseURL := config.GetNapcatHTTPBaseURL()
			napcat.FetchGroupInfo(baseURL, token, napcatMsg.GroupID)
			groupName = config.GetGroupName(napcatMsg.GroupID)
		}
		logger.Info("收到了【%s】（%d）的消息", groupName, napcatMsg.GroupID)
	}

	senderName := ""
	if napcatMsg.Sender.Nickname != "" {
		senderName = napcatMsg.Sender.Nickname
	} else {
		senderName = config.GetUserName(napcatMsg.GroupID, napcatMsg.UserID)
	}

	timestamp := napcatMsg.Time
	if timestamp == 0 {
		timestamp = int64(time.Now().Unix())
	}
	timestamp *= 1000

	// 文件消息：额外带上 file_id / 原始 URL / 文件名。
	// QQ 分享链接会过期，YaraFlow 下载前会用 file_id 走 NapCat 换新鲜直链。
	var fileID, fileURL, fileName string
	for _, seg := range napcatMsg.Message {
		if seg.Type != "file" {
			continue
		}
		var fd types.FileData
		if err := json.Unmarshal(seg.Data, &fd); err == nil {
			fileID = fd.FileID
			fileURL = fd.URL
			fileName = fd.DisplayName()
		}
		break
	}

	openAIMessages := []types.OpenAIMessage{
		{
			Role:        "user",
			Content:     content,
			SenderID:    napcatMsg.UserID,
			SenderName:  senderName,
			Platform:    "qq",
			GroupID:     groupIDText,
			GroupName:   groupName,
			MessageType: napcatMsg.MessageType,
			Timestamp:   timestamp,
			MessageID:   napcatMsg.MessageID,
			FileID:      fileID,
			FileURL:     fileURL,
			FileName:    fileName,
		},
	}

	err = SendToLunarCore(openAIMessages)
	if err != nil {
		logger.Error("提交给 lunar 失败")
		return
	}

	logger.Info("提交给 lunar 进行处理")
}

// 红包类型判断
// 关键字段（实测）：
//
//	msgType:  2=普通红包, 3=拼手气红包, 6=口令红包
//	redChannel: 32=口令, 1024=专属红包（指定某人领取）
const (
	redChannelExclusive = 1024 // 专属红包
	redChannelPwd       = 32   // 口令红包
)

// redbagTypeName 根据 wallet 的 msgType/redChannel 判断红包类型并返回类型名。
// 注意：redType 无法区分普通/拼手气，必须用 msgType。
func redbagTypeName(wallet map[string]any, _ int64) string {
	var redChannel int64
	if rc, ok := wallet["redChannel"].(float64); ok {
		redChannel = int64(rc)
	}
	var msgType int64
	if mt, ok := wallet["msgType"].(float64); ok {
		msgType = int64(mt)
	}
	switch {
	case redChannel&redChannelExclusive != 0:
		return "专属红包"
	case redChannel&redChannelPwd != 0:
		return "口令红包"
	case msgType == 3:
		return "拼手气红包"
	default:
		return "红包"
	}
}

// extractRedbagContent 从 Napcat 私有的 raw 数据中提取红包文本。
// 红包通过 raw.elements[].walletElement（elementType=9）上报，message 数组为空。
// 会识别红包类型（普通/拼手气/口令/专属/语音），专属红包还能读出接收人（grapUin）。
func extractRedbagContent(raw json.RawMessage, groupID int64) string {
	if len(raw) == 0 {
		return ""
	}

	var rawData map[string]any
	if err := json.Unmarshal(raw, &rawData); err != nil {
		return ""
	}

	elements, _ := rawData["elements"].([]any)
	for _, elem := range elements {
		elemMap, ok := elem.(map[string]any)
		if !ok {
			continue
		}
		wallet, ok := elemMap["walletElement"].(map[string]any)
		if !ok {
			continue
		}

		receiver, _ := wallet["receiver"].(map[string]any)
		if receiver == nil {
			receiver, _ = wallet["sender"].(map[string]any)
		}
		if receiver == nil {
			continue
		}

		var redType int64
		if rt, ok := wallet["redType"].(float64); ok {
			redType = int64(rt)
		}

		title, _ := receiver["title"].(string)
		subTitle, _ := receiver["subTitle"].(string)

		typeName := redbagTypeName(wallet, redType)

		text := "[" + typeName + "]"
		if title != "" {
			text = "[" + typeName + ": " + title + "]"
		}

		// 专属红包：从 grapUin 读出接收人 QQ 并转为用户名
		if grapUins, ok := wallet["grapUin"].([]any); ok && len(grapUins) > 0 {
			var names []string
			for _, u := range grapUins {
				uid := int64(0)
				switch uv := u.(type) {
				case float64:
					uid = int64(uv)
				case string:
					uid, _ = strconv.ParseInt(uv, 10, 64)
				}
				if uid > 0 {
					name := config.GetUserName(groupID, uid)
					if name == fmt.Sprintf("%d", uid) {
						// 缓存未命中，主动查询群成员昵称（查不到则退化回QQ号）
						if groupID > 0 {
							if memberName, err := napcat.GetGroupMemberInfo(groupID, uid); err == nil && memberName != "" {
								name = memberName
							}
						}
					}
					names = append(names, name)
				}
			}
			if len(names) > 0 {
				text += "（给" + strings.Join(names, "、") + "）"
			}
		}

		if subTitle != "" && subTitle != title {
			text += " " + subTitle
		}
		return text
	}

	return ""
}

func SendToLunarCore(messages []types.OpenAIMessage) error {
	url := config.AppConfig.QQAdapter.LunarCoreUrl + "/write/message"

	requestData := types.BatchMessageRequest{
		Messages: messages,
	}

	body, err := json.Marshal(requestData)
	if err != nil {
		return err
	}

	// 入队后由后台 worker 重试投递，避免同步重试阻塞 NapCat 的 WS 读循环。
	if err := enqueueDelivery(url, body); err != nil {
		logger.Error("入站消息入队失败: %v", err)
		spillUndelivered(url, body, err)
		return err
	}

	return nil
}

// 入站投递队列：读循环只做入队，重试与失败落盘在后台 worker 完成。
var (
	deliveryQueue     = make(chan deliveryJob, 512)
	deliveryWorkerRun sync.Once
)

type deliveryJob struct {
	url  string
	body []byte
}

func enqueueDelivery(url string, body []byte) error {
	deliveryWorkerRun.Do(func() {
		go deliveryWorker()
	})
	select {
	case deliveryQueue <- deliveryJob{url: url, body: body}:
		return nil
	default:
		return fmt.Errorf("入站投递队列已满（容量 %d）", cap(deliveryQueue))
	}
}

func deliveryWorker() {
	for job := range deliveryQueue {
		if err := napcat.RetryHTTPPost(job.url, job.body, 5); err != nil {
			logger.Error("入站消息投递失败（重试耗尽）: %v", err)
			spillUndelivered(job.url, job.body, err)
			continue
		}
		logger.Info("入站消息已投递到 lunar")
	}
}

// spillUndelivered 把投递失败的消息追加到本地文件，避免只留一行日志就彻底丢失。
func spillUndelivered(url string, body []byte, reason error) {
	path := filepath.Join(os.TempDir(), "yaraflow_undelivered.jsonl")
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		logger.Error("写入未送达消息文件失败: %v", err)
		return
	}
	defer file.Close()

	entry, marshalErr := json.Marshal(map[string]string{
		"time":   time.Now().Format(time.RFC3339),
		"url":    url,
		"reason": fmt.Sprintf("%v", reason),
		"body":   string(body),
	})
	if marshalErr != nil {
		logger.Error("序列化未送达消息失败: %v", marshalErr)
		return
	}
	if _, err := file.Write(append(entry, '\n')); err != nil {
		logger.Error("写入未送达消息失败: %v", err)
		return
	}
	logger.Warn("未送达消息已落盘: %s", path)
}

// isQQBot 检查用户是否为 QQ 官方机器人，优先查缓存，未命中则调用 API
func isQQBot(groupID, userID int64) (bool, error) {
	botCacheMu.RLock()
	isBot, ok := botCache[userID]
	botCacheMu.RUnlock()
	if ok {
		return isBot, nil
	}

	isBot, err := napcat.IsQQBot(groupID, userID)
	if err != nil {
		return false, err
	}

	botCacheMu.Lock()
	botCache[userID] = isBot
	botCacheMu.Unlock()
	return isBot, nil
}
