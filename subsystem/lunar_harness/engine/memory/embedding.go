package memory

// embedding.go 嵌入调用：统一推理引擎的进程内嵌入。

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"time"

	"LunarSubsystem/LunarHarness/protocol/agentbase"
)

// embedTexts 批量嵌入（document 语义：先验路由按当前模型风格拼装文档指令前缀）。
func (d *Store) embedTexts(ctx context.Context, texts []string) ([][]float32, error) {
	return d.embedTextsWithPurpose(ctx, texts, "document")
}

func (d *Store) embedTextsWithPurpose(ctx context.Context, texts []string, purpose string) ([][]float32, error) {
	if len(texts) == 0 {
		return nil, nil
	}
	if !agentbase.NativePriorInvokeEnabled() {
		return nil, fmt.Errorf("统一推理引擎未启用先验路由")
	}
	result := make([][]float32, len(texts))
	for i, text := range texts {
		vec, err := agentbase.PriorEmbedWithPurpose(ctx, text, purpose)
		if err != nil {
			return nil, fmt.Errorf("进程内嵌入失败: %w", err)
		}
		converted := make([]float32, len(vec))
		for j, v := range vec {
			converted[j] = float32(v)
		}
		result[i] = converted
	}
	return result, nil
}

// embedText 嵌入单条文本（document 语义，用于记忆入库与向量重建）。
func (d *Store) embedText(ctx context.Context, text string) ([]float32, error) {
	vectors, err := d.embedTexts(ctx, []string{text})
	if err != nil {
		return nil, err
	}
	return vectors[0], nil
}

// embedQuery 嵌入查询文本（query 语义；任务指令前缀由运行时按模型风格统一拼装，
// 宿主不再硬编码 Qwen3-Embedding 的 Instruct 前缀）。
func (d *Store) embedQuery(ctx context.Context, text string) ([]float32, error) {
	vectors, err := d.embedTextsWithPurpose(ctx, []string{text}, "query")
	if err != nil {
		return nil, err
	}
	return vectors[0], nil
}

// embedQueryPlain 嵌入表情包/图片记忆的查询文本（文本侧 query 语义，与无前缀的图片
// 嵌入向量按模型原生的图文对齐方式比对）。
func (d *Store) embedQueryPlain(ctx context.Context, text string) ([]float32, error) {
	return d.embedQuery(ctx, text)
}

// EmbedDocuments 嵌入一组文档文本（document 语义）。
func EmbedDocuments(ctx context.Context, texts []string) ([][]float32, error) {
	return (&Store{}).embedTexts(ctx, texts)
}

// EmbedQuery 用当前嵌入模型嵌入查询文本（query 语义）。
func EmbedQuery(ctx context.Context, text string) ([]float32, error) {
	return (&Store{}).embedQuery(ctx, text)
}

// nowUnix 当前 Unix 秒。
func nowUnix() int64 { return time.Now().Unix() }

// newRecordID 生成记录 UUID v4。
func newRecordID() string {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("rec-%d", time.Now().UnixNano())
	}
	buf[6] = (buf[6] & 0x0f) | 0x40
	buf[8] = (buf[8] & 0x3f) | 0x80
	return fmt.Sprintf("%s-%s-%s-%s-%s",
		hex.EncodeToString(buf[0:4]),
		hex.EncodeToString(buf[4:6]),
		hex.EncodeToString(buf[6:8]),
		hex.EncodeToString(buf[8:10]),
		hex.EncodeToString(buf[10:16]))
}
