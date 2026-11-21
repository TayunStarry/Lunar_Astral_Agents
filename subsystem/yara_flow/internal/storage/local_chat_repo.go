package storage

import (
	"encoding/json"
	"fmt"
)

// AppendLocalClearMarker 写入本地私聊清空标记；历史查询会只返回标记之后的消息。
func AppendLocalClearMarker(platform, scope string, timestamp int64) error {
	if db == nil {
		return fmt.Errorf("数据库未初始化")
	}
	return SaveMessage(MessageRecord{
		MessageID: fmt.Sprintf("clear_%d", timestamp),
		Platform:  platform,
		GroupID:   scope,
		GroupName: "本地聊天",
		Content:   "clear",
		Direction: "clear",
		Timestamp: timestamp,
	})
}

// GetLocalChatHistory 返回清空标记之后的本地私聊消息（按时间正序）。
func GetLocalChatHistory(platform, scope string, limit int) ([]MessageRecord, error) {
	if db == nil {
		return nil, fmt.Errorf("数据库未初始化")
	}
	if limit <= 0 {
		limit = 60
	}
	var clearTS int64
	_ = db.QueryRow(
		`SELECT COALESCE(MAX(timestamp), 0) FROM messages
		 WHERE platform = ? AND group_id = ? AND direction = 'clear'`,
		platform, scope,
	).Scan(&clearTS)

	rows, err := db.Query(
		`SELECT id, message_id, platform, sender_id, sender_name, group_id, COALESCE(group_name,'') as group_name,
		        content, direction, is_at_me, has_image, reply_to_msg_id, timestamp, COALESCE(image_urls,'')
		 FROM messages
		 WHERE platform = ? AND group_id = ? AND direction IN ('in','out') AND timestamp > ?
		 ORDER BY timestamp DESC LIMIT ?`,
		platform, scope, clearTS, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var records []MessageRecord
	for rows.Next() {
		var record MessageRecord
		var imageURLs string
		if err := rows.Scan(&record.ID, &record.MessageID, &record.Platform, &record.SenderID, &record.SenderName,
			&record.GroupID, &record.GroupName, &record.Content, &record.Direction, &record.IsAtMe,
			&record.HasImage, &record.ReplyToMsgID, &record.Timestamp, &imageURLs); err != nil {
			return nil, err
		}
		if imageURLs != "" {
			_ = json.Unmarshal([]byte(imageURLs), &record.ImageURLs)
		}
		records = append(records, record)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for left, right := 0, len(records)-1; left < right; left, right = left+1, right-1 {
		records[left], records[right] = records[right], records[left]
	}
	return records, nil
}
