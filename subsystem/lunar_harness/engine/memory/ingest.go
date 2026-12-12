package memory

// ingest.go 聊天发言入库：用户与人格发言走同一个写入口。

import (
	"context"
	"strings"

	"LunarSubsystem/LunarHarness/engine/console/logger"
)

// chatIngest 一条通过校验、等待落库的聊天记录。
type chatIngest struct {
	speaker string
	record  Record
}

// StoreChatRecord 写入一条聊天发言。
//
// 输入先做前缀匹配：剥掉 `[群聊: 群名]` 与 `[用户: 昵称]: `，只落真实正文。
// 归属由 Speaker 直接决定，与正文前缀无关；Role 区分用户与人格。
// 没有发言者或角色缺失的发言属于无效数据：直接丢弃，不写库。
// 正文为空（例如纯图片/纯引用消息）属于正常情况：静默跳过，不报错也不告警。
func (d *Store) StoreChatRecord(ctx context.Context, input ChatRecord) (string, error) {
	saved, err := d.StoreChatRecords(ctx, []ChatRecord{input})
	if err != nil {
		return "", err
	}
	if len(saved) == 0 {
		return "", nil
	}
	return saved[0].ID, nil
}

// StoreChatRecords 批量写入聊天发言。
//
// 每批先统一做正文校验与向量生成，再按发言人分组、每组只落盘一次，
// 避免逐条写文件；返回实际命中或新增的记录（同一 MessageID 去重）。
func (d *Store) StoreChatRecords(ctx context.Context, inputs []ChatRecord) ([]Record, error) {
	if len(inputs) == 0 {
		return nil, nil
	}
	prepared := make([]chatIngest, 0, len(inputs))
	texts := make([]string, 0, len(inputs))
	for _, input := range inputs {
		speaker := strings.TrimSpace(input.Speaker)
		if !validPartitionName(speaker) {
			continue
		}
		role := strings.TrimSpace(input.Role)
		if role != RoleUser && role != RoleAssistant {
			continue
		}
		body := stripBody(input.Content)
		if body == "" {
			continue
		}
		timestamp := input.Timestamp
		if timestamp <= 0 {
			timestamp = nowUnix()
		}
		prepared = append(prepared, chatIngest{
			speaker: speaker,
			record: Record{
				ID:        strings.TrimSpace(input.MessageID),
				Role:      role,
				Content:   body,
				Timestamp: timestamp,
			},
		})
		texts = append(texts, body)
	}
	if len(prepared) == 0 {
		return nil, nil
	}
	vectors := d.embedTextsForArchive(ctx, texts)
	for i := range prepared {
		prepared[i].record.Embedding = vectors[i]
	}
	groups := make(map[string][]Record, len(prepared))
	order := make([]string, 0, len(prepared))
	for _, item := range prepared {
		if _, ok := groups[item.speaker]; !ok {
			order = append(order, item.speaker)
		}
		groups[item.speaker] = append(groups[item.speaker], item.record)
	}
	saved := make([]Record, 0, len(prepared))
	for _, speaker := range order {
		records, err := d.appendChatRecords(speaker, groups[speaker])
		if err != nil {
			return saved, err
		}
		saved = append(saved, records...)
	}
	return saved, nil
}

// embedTextsForArchive 生成一批正文的向量。
//
// 整批失败时退回逐条生成：嵌入不可用仍保留正文，关键词通道还能命中，
// 不能因为一条失败把整批记录丢掉。
func (d *Store) embedTextsForArchive(ctx context.Context, texts []string) [][]float32 {
	vectors, err := d.embedTexts(ctx, texts)
	if err == nil {
		return vectors
	}
	logger.Warn("FileManager", "[记忆] 批量向量生成失败，改逐条重试: %v", err)
	out := make([][]float32, len(texts))
	for i, text := range texts {
		if vector, err := d.embedText(ctx, text); err == nil {
			out[i] = vector
		}
	}
	return out
}
