package logbuf

// attribution.go 日志行的轮次归属：把宿主遥测日志映射到
// Astral Deck 执行页构建的合成运行（turn-N）、步骤（turn-N-2）与智能体。
//
// 运行/步骤视图来自 logbuf 的 AgentTurn 流式轮次；遥测日志本身只带时间与模块，
// 因此在日志入档时按时间落入的轮次补齐归属标签，按运行/步骤/智能体导出才有内容。

import (
	"fmt"
	"strings"
	"time"
)

// TurnAttribution 一条日志在流式轮次中的归属；没有命中轮次时各字段为空。
type TurnAttribution struct {
	RunID   string
	StepID  string
	AgentID string
	ModelID string
}

// AttributeAt 返回时间 at 所属的模型轮次归属。
func AttributeAt(at time.Time) TurnAttribution {
	if at.IsZero() {
		return TurnAttribution{}
	}
	streamMu.Lock()
	defer streamMu.Unlock()
	turns := snapshotTurnsLocked()
	now := time.Now()
	best := -1
	for i, turn := range turns {
		if turn == nil || turn.StartedAt.IsZero() {
			continue
		}
		if at.Before(turn.StartedAt) {
			continue
		}
		end := turn.FinishedAt
		if turn.Active || end.IsZero() || hasRunningCall(turn) {
			end = now
		}
		if at.After(end) {
			continue
		}
		if best < 0 || turn.StartedAt.After(turns[best].StartedAt) {
			best = i
		}
	}
	if best < 0 {
		return TurnAttribution{}
	}
	turn := turns[best]
	runID := fmt.Sprintf("turn-%d", best+1)
	stepID := runID + "-1"
	stepStart := turn.StartedAt
	for i, call := range turn.Calls {
		if call.At.IsZero() || call.At.Before(stepStart) || at.Before(call.At) {
			continue
		}
		stepStart = call.At
		stepID = fmt.Sprintf("%s-%d", runID, i+2)
		if i >= len(turn.Tools) {
			// 步骤列表由 Tools 构建；没有对应工具项时仍按模型步骤归属更稳妥。
			stepID = runID + "-1"
		}
	}
	role := strings.TrimSpace(turn.Role)
	if role == "" {
		role = "未命名角色"
	}
	return TurnAttribution{
		RunID:   runID,
		StepID:  stepID,
		AgentID: role,
		ModelID: turn.Model,
	}
}

func hasRunningCall(turn *AgentTurn) bool {
	for _, call := range turn.Calls {
		if call.State == "running" {
			return true
		}
	}
	return false
}