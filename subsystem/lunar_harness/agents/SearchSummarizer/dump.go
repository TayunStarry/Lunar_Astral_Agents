package SearchSummarizer

// dump.go 搜索摘要智能体的数据导出：最近一次摘要的调度快照（只读能力，不保留跨需求上下文）。

import (
	"sync"
	"time"

	"LunarSubsystem/LunarHarness/protocol/agentdump"
)

// lastDigestRecord 最近一次摘要执行记录（用于控制台数据导出排查）。
type lastDigestRecord struct {
	Query         string    `json:"query"`
	Strategy      string    `json:"strategy"`
	Model         string    `json:"model"`
	ContextTokens int       `json:"context_tokens"`
	InputBudget   int       `json:"input_budget_tokens"`
	TotalTokens   int       `json:"content_tokens"`
	Chunks        int       `json:"chunks"`
	OutputChars   int       `json:"output_chars"`
	Digest        string    `json:"digest"`
	At            time.Time `json:"at"`
}

var (
	digestRecordMu sync.RWMutex
	lastDigest     *lastDigestRecord
)

// recordLastDigest 记录最近一次摘要的策略、预算与实际输出。
func recordLastDigest(query, strategy string, plan ContentPlan, capacity Capacity, digest string) {
	record := &lastDigestRecord{
		Query:         query,
		Strategy:      strategy,
		Model:         capacity.Model,
		ContextTokens: capacity.ContextTokens,
		InputBudget:   capacity.SingleInputTokens,
		TotalTokens:   plan.TotalTokens,
		Chunks:        plan.ChunkCount,
		OutputChars:   len([]rune(digest)),
		Digest:        digest,
		At:            time.Now(),
	}
	digestRecordMu.Lock()
	lastDigest = record
	digestRecordMu.Unlock()
}

// exportContext 搜索摘要智能体的上下文快照。
func exportContext(includeImages bool) (any, error) {
	digestRecordMu.RLock()
	var record any
	if lastDigest != nil {
		copied := *lastDigest
		record = copied
	}
	digestRecordMu.RUnlock()
	return map[string]any{
		"kind":         "search-summarizer-context",
		"generated_at": time.Now().Format(time.RFC3339),
		"model":        summaryModel,
		"strategy":     "按 default_reasoning 实际上下文窗口动态规划预算：single / segment / truncate",
		"last_digest":  record,
		"note":         "摘要链路统一调度 default_reasoning；单次总结、分段摘要与二次整合共用同一智能体标识",
	}, nil
}

func init() {
	agentdump.Register(agentdump.Provider{
		ID:          AgentID,
		Label:       modelRole,
		Group:       "Go 智能体",
		Description: "搜索摘要智能体：模型上下文容量规划、最近一次摘要策略与输出快照",
		Export:      exportContext,
	})
}
