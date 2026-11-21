package napcat

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"YaraFlow/internal/bridge/config"
	"YaraFlow/internal/bridge/logger"
	"YaraFlow/internal/bridge/types"

	"github.com/gorilla/websocket"
)

var HTTPClient = &http.Client{Timeout: 10 * time.Second}

func NewHTTPRequest(method, url string, body io.Reader) (*http.Request, error) {
	return http.NewRequest(method, url, body)
}

func ReadResponseBody(resp *http.Response) ([]byte, error) {
	return io.ReadAll(resp.Body)
}

// previewBody 截断响应体，避免把超长响应整体打进日志。
func previewBody(body []byte) string {
	const maxLen = 200
	text := strings.TrimSpace(string(body))
	if len(text) <= maxLen {
		return text
	}
	return text[:maxLen] + "..."
}

// callNapcatAPI 调用 NapCat HTTP API，并按 OneBot 11 约定校验结果。
// NapCat 业务失败通常仍返回 HTTP 200（status=failed / retcode!=0），
// 因此不能只看 HTTP 状态，必须解析响应体；HTTP 非 2xx 或解析失败同样视为失败。
func callNapcatAPI(apiPath string, requestData any) ([]byte, error) {
	baseURL := config.GetNapcatHTTPBaseURL()
	url := baseURL + apiPath
	token := config.AppConfig.QQAdapter.NapcatWsToken

	body, err := json.Marshal(requestData)
	if err != nil {
		return nil, fmt.Errorf("%s 请求序列化失败: %w", apiPath, err)
	}

	req, err := NewHTTPRequest("POST", url, bytes.NewBuffer(body))
	if err != nil {
		return nil, fmt.Errorf("%s 创建请求失败: %w", apiPath, err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)

	resp, err := HTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%s 请求失败: %w", apiPath, err)
	}
	defer resp.Body.Close()

	respBody, err := ReadResponseBody(resp)
	if err != nil {
		return nil, fmt.Errorf("%s 读取响应失败: %w", apiPath, err)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return respBody, fmt.Errorf("%s HTTP 状态码 %d（非 2xx）: %s", apiPath, resp.StatusCode, previewBody(respBody))
	}

	var response types.NapcatWSResponse
	if err := json.Unmarshal(respBody, &response); err != nil {
		return respBody, fmt.Errorf("%s 响应解析失败: %v，原始响应: %s", apiPath, err, previewBody(respBody))
	}
	if response.Status != "ok" || response.Retcode != 0 {
		wording := response.Wording
		if wording == "" {
			wording = response.Message
		}
		if wording == "" {
			wording = "无失败描述"
		}
		return respBody, fmt.Errorf("%s 返回失败: status=%q retcode=%d wording=%q", apiPath, response.Status, response.Retcode, wording)
	}
	return respBody, nil
}

// RetryHTTPPost 带重试的 HTTP POST 请求
// 最多重试 maxRetries 次，每次重试间隔递增（1s, 2s, 4s...）
// 非 2xx、响应体读取失败、或响应体明确表示失败都算失败并触发重试。
func RetryHTTPPost(url string, body []byte, maxRetries int) error {
	var lastErr error
	retry := func(i int, err error) {
		lastErr = err
		if i < maxRetries-1 {
			wait := time.Duration(1<<uint(i)) * time.Second
			logger.Warn("[重试] HTTP POST %s 失败（%d/%d）: %v，%v 后重试", url, i+1, maxRetries, err, wait)
			time.Sleep(wait)
		}
	}

	for i := 0; i < maxRetries; i++ {
		req, err := NewHTTPRequest("POST", url, bytes.NewBuffer(body))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")

		resp, err := HTTPClient.Do(req)
		if err != nil {
			retry(i, err)
			continue
		}

		respBody, readErr := ReadResponseBody(resp)
		resp.Body.Close()
		if readErr != nil {
			retry(i, fmt.Errorf("读取响应失败: %w", readErr))
			continue
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			retry(i, fmt.Errorf("HTTP 状态码 %d（非 2xx）: %s", resp.StatusCode, previewBody(respBody)))
			continue
		}

		// 兼容返回 JSON 的服务端：code/status 明确表示失败时也当失败。
		trimmed := strings.TrimSpace(string(respBody))
		if strings.HasPrefix(trimmed, "{") {
			var result struct {
				Code    int    `json:"code"`
				Status  string `json:"status"`
				Message string `json:"message"`
			}
			if err := json.Unmarshal([]byte(trimmed), &result); err == nil {
				if result.Code != 0 || (result.Status != "" && result.Status != "ok") {
					msg := result.Message
					if msg == "" {
						msg = previewBody(respBody)
					}
					retry(i, fmt.Errorf("响应表示失败: code=%d status=%q %s", result.Code, result.Status, msg))
					continue
				}
			}
		}
		return nil
	}
	return fmt.Errorf("HTTP POST %s 重试 %d 次后仍失败: %w", url, maxRetries, lastErr)
}

func FetchGroupMembers() {
	token := config.AppConfig.QQAdapter.NapcatWsToken
	baseURL := config.GetNapcatHTTPBaseURL()

	for _, groupIDStr := range config.AppConfig.QQAdapter.GroupList {
		groupID := config.StringToInt64(groupIDStr)
		FetchGroupInfo(baseURL, token, groupID)
		FetchGroupMemberList(baseURL, token, groupID)
	}
}

func FetchGroupInfo(baseURL, token string, groupID int64) error {
	url := baseURL + "/get_group_info"

	body, err := json.Marshal(map[string]any{
		"group_id": groupID,
	})
	if err != nil {
		return err
	}

	req, err := NewHTTPRequest("POST", url, bytes.NewBuffer(body))
	if err != nil {
		return err
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)

	resp, err := HTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	respBody, err := ReadResponseBody(resp)
	if err != nil {
		return err
	}

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP 请求失败，状态码: %d, 响应: %s", resp.StatusCode, string(respBody))
	}

	var response types.NapcatWSResponse
	if err := json.Unmarshal(respBody, &response); err != nil {
		return fmt.Errorf("解析响应 JSON 失败: %v, 原始响应: %s", err, string(respBody))
	}

	if response.Status == "ok" && response.Data != nil {
		var data map[string]any
		if err := json.Unmarshal(response.Data, &data); err != nil {
			return err
		}

		if groupName, ok := data["group_name"].(string); ok {
			config.GroupNames[groupID] = groupName
		}
	}

	return nil
}

// GetGroupFileURL 调 NapCat /get_group_file_url，用 file_id 换一个新的群文件直链。
// QQ 分享链接会过期或受下载次数限制，下载前重新换一次最稳。
func GetGroupFileURL(baseURL, token string, groupID int64, fileID string) (string, error) {
	apiURL := baseURL + "/get_group_file_url"
	body, err := json.Marshal(map[string]any{
		"group_id": fmt.Sprintf("%d", groupID),
		"file_id":  fileID,
	})
	if err != nil {
		return "", err
	}
	req, err := NewHTTPRequest("POST", apiURL, bytes.NewBuffer(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)

	resp, err := HTTPClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	respBody, err := ReadResponseBody(resp)
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP 请求失败，状态码: %d, 响应: %s", resp.StatusCode, string(respBody))
	}
	var response types.NapcatWSResponse
	if err := json.Unmarshal(respBody, &response); err != nil {
		return "", fmt.Errorf("解析响应 JSON 失败: %v", err)
	}
	if response.Status != "ok" {
		return "", fmt.Errorf("NapCat 返回错误: %s", response.Wording)
	}
	var data struct {
		URL string `json:"url"`
	}
	if response.Data != nil {
		if err := json.Unmarshal(response.Data, &data); err != nil {
			return "", err
		}
	}
	url := strings.TrimSpace(data.URL)
	if url == "" {
		return "", fmt.Errorf("NapCat 没有返回文件直链")
	}
	return url, nil
}

// GroupFileEntry NapCat 群文件列表项。
// file_id 是 NapCat 为列表项生成的编码 token，get_group_file_url 只认它；
// 消息段里的 file_id 是原始 file_uuid，直接传过去会报 real fileUUID not found。
type GroupFileEntry struct {
	FileID   string `json:"file_id"`
	FileName string `json:"file_name"`
	FileSize int64  `json:"file_size"`
}

// GroupFolderEntry NapCat 群文件夹项。
type GroupFolderEntry struct {
	FolderID   string `json:"folder_id"`
	FolderName string `json:"folder_name"`
}

// 回查群文件时一次拉这么多条，避免文件多的群漏掉目标。
const groupFileScanLimit = 200

// ListGroupRootFiles 拉取群根目录的文件和文件夹。
func ListGroupRootFiles(groupID int64, fileCount int) ([]GroupFileEntry, []GroupFolderEntry, error) {
	body, err := callNapcatAPI("/get_group_root_files", map[string]any{
		"group_id":   fmt.Sprintf("%d", groupID),
		"file_count": fileCount,
	})
	if err != nil {
		return nil, nil, err
	}
	var wrap struct {
		Data struct {
			Files   []GroupFileEntry   `json:"files"`
			Folders []GroupFolderEntry `json:"folders"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &wrap); err != nil {
		return nil, nil, fmt.Errorf("解析群根目录文件列表失败: %w", err)
	}
	return wrap.Data.Files, wrap.Data.Folders, nil
}

// ListGroupFilesByFolder 拉取某个群文件夹下的文件。
func ListGroupFilesByFolder(groupID int64, folderID string, fileCount int) ([]GroupFileEntry, error) {
	body, err := callNapcatAPI("/get_group_files_by_folder", map[string]any{
		"group_id":   fmt.Sprintf("%d", groupID),
		"folder_id":  folderID,
		"file_count": fileCount,
	})
	if err != nil {
		return nil, err
	}
	var wrap struct {
		Data struct {
			Files []GroupFileEntry `json:"files"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &wrap); err != nil {
		return nil, fmt.Errorf("解析群文件夹文件列表失败: %w", err)
	}
	return wrap.Data.Files, nil
}

// FindGroupFileIDByName 按文件名在群根目录和一级文件夹里回查编码 file_id。
// 消息段只给了原始 file_uuid，换链前必须先换成列表里的编码 token。
func FindGroupFileIDByName(groupID int64, fileName string) (string, error) {
	fileName = strings.TrimSpace(fileName)
	if fileName == "" {
		return "", fmt.Errorf("缺少文件名")
	}
	files, folders, err := ListGroupRootFiles(groupID, groupFileScanLimit)
	if err != nil {
		return "", err
	}
	if id := matchGroupFileID(files, fileName); id != "" {
		return id, nil
	}
	for _, folder := range folders {
		folderFiles, ferr := ListGroupFilesByFolder(groupID, folder.FolderID, groupFileScanLimit)
		if ferr != nil {
			logger.Warn("回查群文件夹失败: group=%d folder=%s: %v", groupID, folder.FolderName, ferr)
			continue
		}
		if id := matchGroupFileID(folderFiles, fileName); id != "" {
			return id, nil
		}
	}
	return "", fmt.Errorf("群文件里找不到 %s", fileName)
}

func matchGroupFileID(files []GroupFileEntry, fileName string) string {
	for _, file := range files {
		if strings.TrimSpace(file.FileID) != "" && strings.TrimSpace(file.FileName) == fileName {
			return file.FileID
		}
	}
	return ""
}

func FetchGroupMemberList(baseURL, token string, groupID int64) error {
	url := baseURL + "/get_group_member_list"

	body, err := json.Marshal(map[string]any{
		"group_id": groupID,
	})
	if err != nil {
		return err
	}

	req, err := NewHTTPRequest("POST", url, bytes.NewBuffer(body))
	if err != nil {
		return err
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)

	resp, err := HTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	respBody, err := ReadResponseBody(resp)
	if err != nil {
		return err
	}

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP 请求失败，状态码: %d, 响应: %s", resp.StatusCode, string(respBody))
	}

	var response types.NapcatWSResponse
	if err := json.Unmarshal(respBody, &response); err != nil {
		return fmt.Errorf("解析响应 JSON 失败: %v, 原始响应: %s", err, string(respBody))
	}

	if response.Status == "ok" && response.Data != nil {
		var data any
		if err := json.Unmarshal(response.Data, &data); err != nil {
			return err
		}

		if memberList, ok := data.([]any); ok {
			if _, ok := config.GroupMembers[groupID]; !ok {
				config.GroupMembers[groupID] = make(map[int64]string)
			}

			for _, item := range memberList {
				if member, ok := item.(map[string]any); ok {
					userID := int64(0)
					if uid, ok := member["user_id"].(float64); ok {
						userID = int64(uid)
					}
					nickname := ""
					if card, ok := member["card"].(string); ok && card != "" {
						nickname = card
					} else if nick, ok := member["nickname"].(string); ok {
						nickname = nick
					}

					if userID > 0 && nickname != "" {
						config.GroupMembers[groupID][userID] = nickname
					}
				}
			}
		}
	}

	return nil
}

func GetMessageContent(messageID string) (string, int64, error) {
	token := config.AppConfig.QQAdapter.NapcatWsToken
	baseURL := config.GetNapcatHTTPBaseURL()
	url := baseURL + "/get_msg"

	body, err := json.Marshal(map[string]any{
		"message_id": messageID,
	})
	if err != nil {
		return "", 0, err
	}

	req, err := NewHTTPRequest("POST", url, bytes.NewBuffer(body))
	if err != nil {
		return "", 0, err
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)

	resp, err := HTTPClient.Do(req)
	if err != nil {
		return "", 0, err
	}
	defer resp.Body.Close()

	respBody, err := ReadResponseBody(resp)
	if err != nil {
		return "", 0, err
	}

	var response types.NapcatWSResponse
	if err := json.Unmarshal(respBody, &response); err != nil {
		return "", 0, err
	}

	if response.Status != "ok" {
		return "", 0, fmt.Errorf("get_msg 返回错误: %s", response.Wording)
	}

	if response.Data == nil {
		return "", 0, fmt.Errorf("get_msg 返回空数据")
	}

	var msgData map[string]any
	if err := json.Unmarshal(response.Data, &msgData); err != nil {
		return "", 0, err
	}

	var senderID int64
	if sender, ok := msgData["sender"].(map[string]any); ok {
		if uid, ok := sender["user_id"].(float64); ok {
			senderID = int64(uid)
		}
	}

	if msg, ok := msgData["message"].([]any); ok {
		var content string
		for _, seg := range msg {
			if segMap, ok := seg.(map[string]any); ok {
				segType, _ := segMap["type"].(string)
				switch segType {
				case "text":
					if data, ok := segMap["data"].(map[string]any); ok {
						if text, ok := data["text"].(string); ok {
							content += text
						}
					}
				case "image":
					content += "[图片]"
				case "sticker":
					content += "[贴纸]"
				case "face":
					content += "[表情]"
				case "record":
					content += "[语音]"
				case "file":
					// 输出 [文件] 文件名 URL，保留下载链接供 YaraFlow 分析图片文件；
					// 与 message.go 常规路径的 file 段格式保持一致。
					if data, ok := segMap["data"].(map[string]any); ok {
						name, _ := data["name"].(string)
						// get_msg 场景 NapCat 通常不带 name，文件名在 file 字段，需回退，
						// 否则文件名丢失会让下游把图片文件误判成"其他文件"而不解析。
						if name == "" {
							name, _ = data["file"].(string)
						}
						fileURL, _ := data["url"].(string)
						if fileURL == "" {
							if file, ok := data["file"].(string); ok && strings.HasPrefix(file, "http") {
								fileURL = file
							}
						}
						content += "[文件] " + name + " " + fileURL + " "
					} else {
						content += "[文件] "
					}
				case "video":
					if data, ok := segMap["data"].(map[string]any); ok {
						if file, ok := data["file"].(string); ok && file != "" {
							content += "[视频: " + file + "]"
						} else {
							content += "[视频]"
						}
					} else {
						content += "[视频]"
					}
				case "at":
					if data, ok := segMap["data"].(map[string]any); ok {
						if qq, ok := data["qq"].(string); ok && qq != "all" {
							content += "@" + qq
						} else {
							content += "@全体成员"
						}
					} else {
						content += "@某人"
					}
				case "reply":
					content += "[回复消息]"
				case "forward":
					content += "[转发消息]"
				}
			}
		}
		return content, senderID, nil
	}

	return "", senderID, fmt.Errorf("无法解析消息内容")
}

func GetForwardMessageContent(forwardID string, groupID int64) (any, bool, error) {
	token := config.AppConfig.QQAdapter.NapcatWsToken
	baseURL := config.GetNapcatHTTPBaseURL()
	url := baseURL + "/get_forward_msg"

	body, err := json.Marshal(map[string]any{
		"message_id": forwardID,
	})
	if err != nil {
		return nil, false, err
	}

	req, err := NewHTTPRequest("POST", url, bytes.NewBuffer(body))
	if err != nil {
		return nil, false, err
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)

	resp, err := HTTPClient.Do(req)
	if err != nil {
		return nil, false, err
	}
	defer resp.Body.Close()

	respBody, err := ReadResponseBody(resp)
	if err != nil {
		return nil, false, err
	}

	var response types.NapcatWSResponse
	if err := json.Unmarshal(respBody, &response); err != nil {
		return nil, false, err
	}

	if response.Status != "ok" {
		return nil, false, fmt.Errorf("get_forward_msg 返回错误: %s", response.Wording)
	}

	if response.Data == nil {
		return nil, false, fmt.Errorf("get_forward_msg 返回空数据")
	}

	var forwardResp types.ForwardMessageResponse
	if err := json.Unmarshal(response.Data, &forwardResp); err != nil {
		return nil, false, err
	}

	return ParseForwardMessages(forwardResp.Messages, groupID)
}

func ParseForwardMessages(messages []types.NapcatMessage, groupID int64) (any, bool, error) {
	var contentArray []map[string]any
	var contentStr string
	var hasImages bool
	var messageCount int

	for _, msg := range messages {
		if messageCount >= 99 {
			ellipsis := "...(消息过多)"
			if hasImages {
				contentArray = append(contentArray, map[string]any{
					"type": "text",
					"text": ellipsis,
				})
			} else {
				contentStr += ellipsis
			}
			break
		}

		senderName := config.GetUserName(msg.GroupID, msg.UserID)
		prefix := senderName + ": "

		for _, seg := range msg.Message {
			switch seg.Type {
			case "text":
				var textData types.TextData
				if err := json.Unmarshal(seg.Data, &textData); err == nil {
					textContent := prefix + textData.Text + "\n"
					if hasImages {
						contentArray = append(contentArray, map[string]any{
							"type": "text",
							"text": textContent,
						})
					} else {
						contentStr += textContent
					}
					prefix = ""
				}
			case "image":
				var imageData types.ImageData
				if err := json.Unmarshal(seg.Data, &imageData); err == nil {
					hasImages = true
					if len(contentArray) == 0 && contentStr != "" {
						contentArray = append(contentArray, map[string]any{
							"type": "text",
							"text": contentStr,
						})
						contentStr = ""
					}
					if prefix != "" {
						contentArray = append(contentArray, map[string]any{
							"type": "text",
							"text": prefix,
						})
						prefix = ""
					}
					if imageData.SubType == 1 || imageData.Type == "sticker" {
						contentArray = append(contentArray, map[string]any{
							"type": "sticker",
							"sticker": map[string]string{
								"url": imageData.URL,
							},
						})
					} else {
						contentArray = append(contentArray, map[string]any{
							"type": "image_url",
							"image_url": map[string]string{
								"url": imageData.URL,
							},
						})
					}
				}
			case "at":
				var atData types.AtData
				if err := json.Unmarshal(seg.Data, &atData); err == nil {
					atUserID, _ := strconv.ParseInt(atData.QQ, 10, 64)
					userName := config.GetUserName(msg.GroupID, atUserID)
					atText := prefix + "@" + userName + " "
					if hasImages {
						contentArray = append(contentArray, map[string]any{
							"type": "text",
							"text": atText,
						})
					} else {
						contentStr += atText
					}
					prefix = ""
				}
			case "reply":
				var replyData types.ReplyData
				if err := json.Unmarshal(seg.Data, &replyData); err == nil {
					replyContent, _, _ := GetMessageContent(replyData.ID)
					replyText := prefix + "[回复: " + replyContent + "] "
					if hasImages {
						contentArray = append(contentArray, map[string]any{
							"type": "text",
							"text": replyText,
						})
					} else {
						contentStr += replyText
					}
					prefix = ""
				}
			case "file":
				var fileData types.FileData
				if err := json.Unmarshal(seg.Data, &fileData); err == nil {
					fileText := prefix + "[文件] " + fileData.DisplayName() + " "
					if hasImages {
						contentArray = append(contentArray, map[string]any{
							"type": "text",
							"text": fileText,
						})
					} else {
						contentStr += fileText
					}
					prefix = ""
				}
			case "video":
				var videoData types.VideoData
				if err := json.Unmarshal(seg.Data, &videoData); err == nil {
					videoText := prefix + "[视频: " + videoData.File + "] " + videoData.URL + " "
					if hasImages {
						contentArray = append(contentArray, map[string]any{
							"type": "text",
							"text": videoText,
						})
					} else {
						contentStr += videoText
					}
					prefix = ""
				}
			}
		}

		messageCount++
	}

	if len(contentArray) > 100 {
		contentArray = contentArray[:100]
		contentArray = append(contentArray, map[string]any{
			"type": "text",
			"text": "...(内容过长)",
		})
	}

	if hasImages {
		return contentArray, true, nil
	}
	return contentStr, false, nil
}

func SendGroupTextMessage(groupID int64, content string) error {
	message := []map[string]any{
		{
			"type": "text",
			"data": map[string]string{
				"text": content,
			},
		},
	}
	return sendGroupMessage(groupID, message)
}

// atPlaceholderPattern 匹配下行消息中内嵌的真@占位符 \x02<QQ|all>\x03（STX/ETX 包裹）。
// 该占位符由 YaraFlow 端在回复文本的原位置上插入，适配器据此在对应位置还原为 Napcat 真@段，
// 从而保留 @ 出现在句中的原始顺序（而不是一律挤到最前面）。
var atPlaceholderPattern = regexp.MustCompile("\x02(?:[0-9]+|all)\x03")

// SendGroupSmartMessage 智能发送群消息，按优先级处理真@：
//   - quoteMessageID 非空：在最前面追加一个"引用回复"段（QQ 引用气泡）；
//   - content 中存在 atPlaceholder：按占位符原位置还原为真@段（保留句话顺序）；
//   - 否则保留旧的 at-first 规则：atAll 优先，其次 AtUsers 列表，最后纯文本。
func SendGroupSmartMessage(groupID int64, content string, atUsers []string, atAll bool, quoteMessageID string) error {
	message, err := buildGroupMessage(content, atUsers, atAll, quoteMessageID)
	if err != nil {
		return err
	}
	return sendGroupMessage(groupID, message)
}

// buildGroupMessage 按优先级拼装群消息段列表。
func buildGroupMessage(content string, atUsers []string, atAll bool, quoteMessageID string) ([]map[string]any, error) {
	var segments []map[string]any

	if atPlaceholderPattern.MatchString(content) {
		// 原位还原 @：把 \x02<QQ|all>\x03 展开为 at 段，其余文本按原位切为 text 段
		last := 0
		for _, loc := range atPlaceholderPattern.FindAllStringIndex(content, -1) {
			if loc[0] > last {
				if text := content[last:loc[0]]; text != "" {
					segments = append(segments, textSegment(text))
				}
			}
			// 去掉占位符两端的 STX/ETX，得到中间的 QQ 号或 all
			segments = append(segments, map[string]any{
				"type": "at",
				"data": map[string]string{"qq": content[loc[0]+1 : loc[1]-1]},
			})
			last = loc[1]
		}
		if last < len(content) {
			if text := content[last:]; text != "" {
				segments = append(segments, textSegment(text))
			}
		}
	} else if atAll {
		segments = append(segments, map[string]any{
			"type": "at",
			"data": map[string]string{"qq": "all"},
		})
		if content != "" {
			segments = append(segments, textSegment(content))
		}
	} else if len(atUsers) > 0 {
		for _, qq := range atUsers {
			if qq != "" {
				segments = append(segments, map[string]any{
					"type": "at",
					"data": map[string]string{"qq": qq},
				})
			}
		}
		if content != "" {
			segments = append(segments, textSegment(content))
		}
	} else if content != "" {
		segments = append(segments, textSegment(content))
	}

	if quoteMessageID != "" {
		segments = append([]map[string]any{{
			"type": "reply",
			"data": map[string]string{"id": quoteMessageID},
		}}, segments...)
	}
	return segments, nil
}

func textSegment(text string) map[string]any {
	return map[string]any{
		"type": "text",
		"data": map[string]string{"text": text},
	}
}

// SendPrivateSmartMessage 发送私聊文本；quoteMessageID 非空时先加一个引用段。
// 私聊没有"@全体"语义，群聊用的真@占位符在这里清成纯文本，不渲染成 at 段。
func SendPrivateSmartMessage(userID int64, content string, quoteMessageID string) error {
	content = strings.TrimSpace(atPlaceholderPattern.ReplaceAllString(content, ""))
	segments := make([]map[string]any, 0, 2)
	if id := strings.TrimSpace(quoteMessageID); id != "" {
		segments = append(segments, map[string]any{
			"type": "reply",
			"data": map[string]string{"id": id},
		})
	}
	if content != "" {
		segments = append(segments, textSegment(content))
	}
	return sendPrivateMessage(userID, segments)
}

// sendPrivateMessage 将拼装好的消息段发送到 NapCat 的私聊接口。
func sendPrivateMessage(userID int64, message []map[string]any) error {
	_, err := callNapcatAPI("/send_private_msg", map[string]any{
		"user_id": userID,
		"message": message,
	})
	return err
}

// SendPrivateImageMessage 私聊发图片（base64 段）。
func SendPrivateImageMessage(userID int64, images []string, subType int) error {
	message := make([]map[string]any, 0, len(images))
	for _, img := range images {
		dataMap := map[string]any{"file": "base64://" + img}
		if subType != 0 {
			dataMap["sub_type"] = subType
		}
		message = append(message, map[string]any{"type": "image", "data": dataMap})
	}
	return sendPrivateMessage(userID, message)
}

// SendPrivateHybridMessage 私聊发图文混合消息。
func SendPrivateHybridMessage(userID int64, content string, images []string) error {
	message := make([]map[string]any, 0, len(images)+1)
	if strings.TrimSpace(content) != "" {
		message = append(message, textSegment(content))
	}
	for _, img := range images {
		message = append(message, map[string]any{
			"type": "image",
			"data": map[string]any{"file": "base64://" + img},
		})
	}
	return sendPrivateMessage(userID, message)
}

// SendPrivateFileMessage 私聊发文件。
func SendPrivateFileMessage(userID int64, filePath string, fileName string) error {
	return sendPrivateMessage(userID, []map[string]any{
		{
			"type": "file",
			"data": map[string]string{
				"file": "file:///" + filePath,
				"name": fileName,
			},
		},
	})
}

// SendPrivateVoiceMessage 私聊发语音条（record 段，NapCat 自行转 SILK）。
func SendPrivateVoiceMessage(userID int64, audioPath string) error {
	return sendPrivateMessage(userID, []map[string]any{
		{
			"type": "record",
			"data": map[string]string{
				"file": "file:///" + filepath.ToSlash(strings.TrimSpace(audioPath)),
			},
		},
	})
}

// sendGroupMessage 将拼装好的群消息段发送到 Napcat。
func sendGroupMessage(groupID int64, message []map[string]any) error {
	_, err := callNapcatAPI("/send_group_msg", map[string]any{
		"group_id": groupID,
		"message":  message,
	})
	return err
}

func SendGroupImageMessage(groupID int64, images []string, subType int) error {
	message := make([]map[string]any, 0, len(images))
	for _, img := range images {
		dataMap := map[string]any{
			"file": "base64://" + img,
		}
		if subType != 0 {
			dataMap["sub_type"] = subType
		}
		msgData := map[string]any{
			"type": "image",
			"data": dataMap,
		}
		message = append(message, msgData)
	}

	return sendGroupMessage(groupID, message)
}

// SendGroupHybridMessage 发送图文混合消息（文字+图片合并为一条消息，同一聊天框）
func SendGroupHybridMessage(groupID int64, content string, images []string) error {
	message := make([]map[string]any, 0, len(images)+1)
	if content != "" {
		message = append(message, map[string]any{
			"type": "text",
			"data": map[string]string{"text": content},
		})
	}
	for _, img := range images {
		message = append(message, map[string]any{
			"type": "image",
			"data": map[string]any{"file": "base64://" + img},
		})
	}

	return sendGroupMessage(groupID, message)
}

// SendGroupFileMessage 发送文件到QQ群
// filePath: 文件的绝对路径
// fileName: 显示在群聊中的文件名
// groupID: 目标群号
func SendGroupFileMessage(filePath string, fileName string, groupID int64) error {
	message := []map[string]any{
		{
			"type": "file",
			"data": map[string]string{
				"file": "file:///" + filePath,
				"name": fileName,
			},
		},
	}

	return sendGroupMessage(groupID, message)
}

// SendGroupVoiceMessage 发送 QQ 语音条（record 消息段）。
// 只需提供本地音频路径：NapCat 会自行用内置 silk/ffmpeg 转码成 SILK 再发送。
func SendGroupVoiceMessage(groupID int64, audioPath string) error {
	message := []map[string]any{
		{
			"type": "record",
			"data": map[string]string{
				"file": "file:///" + filepath.ToSlash(strings.TrimSpace(audioPath)),
			},
		},
	}

	return sendGroupMessage(groupID, message)
}

// SendGroupBan 禁言群成员
// groupID: 群号
// userID: 被禁言的QQ号
// duration: 禁言时长(秒)，0表示解除禁言
func SendGroupBan(groupID int64, userID int64, duration int) error {
	_, err := callNapcatAPI("/set_group_ban", map[string]any{
		"group_id": groupID,
		"user_id":  userID,
		"duration": duration,
	})
	return err
}

// DeleteGroupMsg 撤回群消息
// messageID: 要撤回的消息ID
func DeleteGroupMsg(messageID int64) error {
	_, err := callNapcatAPI("/delete_msg", map[string]any{
		"message_id": messageID,
	})
	return err
}

// SendGroupKick 踢出群成员
// groupID: 群号
// userID: 被踢出的QQ号
// rejectAddRequest: 是否拒绝再次加群请求
func SendGroupKick(groupID int64, userID int64, rejectAddRequest bool) error {
	_, err := callNapcatAPI("/set_group_kick", map[string]any{
		"group_id":           groupID,
		"user_id":            userID,
		"reject_add_request": rejectAddRequest,
	})
	return err
}

// SetGroupWholeBan 设置群全体禁言
// groupID: 群号
// enable: true=开启全体禁言, false=关闭全体禁言
func SetGroupWholeBan(groupID int64, enable bool) error {
	_, err := callNapcatAPI("/set_group_whole_ban", map[string]any{
		"group_id": groupID,
		"enable":   enable,
	})
	return err
}

// SendPoke 发送戳一戳
// groupID: 群号
// userID: 被戳的QQ号
func SendPoke(groupID int64, userID int64) error {
	_, err := callNapcatAPI("/send_poke", map[string]any{
		"group_id": groupID,
		"user_id":  userID,
	})
	return err
}

// SetGroupName 修改群名称
// groupID: 群号
// name: 新群名
func SetGroupName(groupID int64, name string) error {
	_, err := callNapcatAPI("/set_group_name", map[string]any{
		"group_id":   groupID,
		"group_name": name,
	})
	return err
}

// IsQQBot 查询群成员是否为 QQ 官方机器人
// 通过 get_group_member_info API 的 is_robot 字段判断
func IsQQBot(groupID int64, userID int64) (bool, error) {
	baseURL := config.GetNapcatHTTPBaseURL()
	url := baseURL + "/get_group_member_info"
	token := config.AppConfig.QQAdapter.NapcatWsToken

	requestData := map[string]any{
		"group_id": groupID,
		"user_id":  userID,
		"no_cache": false,
	}

	body, err := json.Marshal(requestData)
	if err != nil {
		return false, err
	}

	req, err := NewHTTPRequest("POST", url, bytes.NewBuffer(body))
	if err != nil {
		return false, err
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)

	resp, err := HTTPClient.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()

	respBody, err := ReadResponseBody(resp)
	if err != nil {
		return false, err
	}

	var response types.NapcatWSResponse
	if err := json.Unmarshal(respBody, &response); err != nil {
		return false, fmt.Errorf("解析成员信息响应失败: %v", err)
	}

	if response.Status != "ok" || response.Data == nil {
		return false, fmt.Errorf("get_group_member_info 返回错误: %s", response.Wording)
	}

	var memberData map[string]any
	if err := json.Unmarshal(response.Data, &memberData); err != nil {
		return false, err
	}

	isRobot, _ := memberData["is_robot"].(bool)
	return isRobot, nil
}

// GetRecord 通过 NapCat API 获取语音消息的 base64 音频数据
// file: 语音文件名（来自 record 消息段的 data.file）
// 返回 base64 编码的音频数据；NapCat 未返回 base64 时直接报错，
// 由调用方改用 record 段自带的 url/file，避免把本地路径误当 base64 解码。
func GetRecord(file string) (string, error) {
	respBody, err := callNapcatAPI("/get_record", map[string]any{
		"file":       file,
		"out_format": "wav",
	})
	if err != nil {
		return "", err
	}

	var response types.NapcatWSResponse
	if err := json.Unmarshal(respBody, &response); err != nil {
		return "", fmt.Errorf("解析 get_record 响应失败: %v", err)
	}
	if response.Data == nil {
		return "", fmt.Errorf("get_record 返回空数据: %s", response.Wording)
	}

	var recordData map[string]any
	if err := json.Unmarshal(response.Data, &recordData); err != nil {
		return "", err
	}

	base64Audio, _ := recordData["base64"].(string)
	if base64Audio == "" {
		recordURL, _ := recordData["url"].(string)
		recordFile, _ := recordData["file"].(string)
		return "", fmt.Errorf("get_record 未返回 base64 音频数据（url=%q file=%q）", recordURL, recordFile)
	}

	return base64Audio, nil
}

// GetGroupMemberInfo 按需查询单个群成员信息
// groupID: 群号
// userID: 要查询的QQ号
// 返回昵称（优先群名片card，其次nickname）
func GetGroupMemberInfo(groupID int64, userID int64) (string, error) {
	baseURL := config.GetNapcatHTTPBaseURL()
	url := baseURL + "/get_group_member_info"
	token := config.AppConfig.QQAdapter.NapcatWsToken

	requestData := map[string]any{
		"group_id": groupID,
		"user_id":  userID,
		"no_cache": false,
	}

	body, err := json.Marshal(requestData)
	if err != nil {
		return "", err
	}

	req, err := NewHTTPRequest("POST", url, bytes.NewBuffer(body))
	if err != nil {
		return "", err
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)

	resp, err := HTTPClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	respBody, err := ReadResponseBody(resp)
	if err != nil {
		return "", err
	}

	var response types.NapcatWSResponse
	if err := json.Unmarshal(respBody, &response); err != nil {
		return "", fmt.Errorf("解析成员信息响应失败: %v", err)
	}

	if response.Status != "ok" || response.Data == nil {
		return "", fmt.Errorf("get_group_member_info 返回错误: %s", response.Wording)
	}

	var memberData map[string]any
	if err := json.Unmarshal(response.Data, &memberData); err != nil {
		return "", err
	}

	// 优先使用群名片(card)，其次使用昵称(nickname)
	if card, ok := memberData["card"].(string); ok && card != "" {
		return card, nil
	}
	if nickname, ok := memberData["nickname"].(string); ok && nickname != "" {
		return nickname, nil
	}

	return "", fmt.Errorf("无法获取用户 %d 的昵称", userID)
}

const RED = "\033[31m"
const RESET = "\033[0m"

// napcatConn 保存当前 NapCat WebSocket 连接，用于热重载时主动断开
var (
	napcatConn *websocket.Conn
	napcatMu   sync.Mutex
)

// DisconnectNapcat 主动断开 NapCat 连接（热重载用）
func DisconnectNapcat() {
	napcatMu.Lock()
	defer napcatMu.Unlock()
	if napcatConn != nil {
		logger.Info("[热重载] 主动断开 NapCat 连接")
		napcatConn.Close()
		napcatConn = nil
	}
}

func ConnectToNapcatWebSocket(messageHandler func([]byte)) {
	reconnectInterval := 10 * time.Second

	for {
		// 每次重连都读取最新配置
		url := config.AppConfig.QQAdapter.NapcatWsServer
		token := config.AppConfig.QQAdapter.NapcatWsToken

		logger.Info("正在连接到 napcat_ws_server: %s", url)

		headers := http.Header{}
		if token != "" {
			headers.Set("Authorization", "Bearer "+token)
		}

		conn, _, err := websocket.DefaultDialer.Dial(url, headers)
		if err != nil {
			fmt.Printf("%s[ERROR] napcat_ws_server 连接失败: %v%s\n", RED, err, RESET)
			config.NapcatConnected = false
			time.Sleep(reconnectInterval)
			continue
		}

		napcatMu.Lock()
		napcatConn = conn
		napcatMu.Unlock()

		config.NapcatConnected = true
		if !config.NapcatWasConnected {
			logger.Info("成功连接到 napcat")
		} else {
			logger.Info("napcat 重连成功")
		}
		config.NapcatWasConnected = true

		for {
			_, message, err := conn.ReadMessage()
			if err != nil {
				fmt.Printf("%s[ERROR] napcat_ws_server 连接断开: %v%s\n", RED, err, RESET)
				config.NapcatConnected = false
				napcatMu.Lock()
				napcatConn = nil
				napcatMu.Unlock()
				conn.Close()
				break
			}
			messageHandler(message)
		}

		time.Sleep(reconnectInterval)
	}
}
