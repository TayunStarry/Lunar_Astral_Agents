package logbuf

import (
	"testing"
	"time"
)

func TestAttributeAtMapsTurnAndSteps(t *testing.T) {
	ResetTurns()
	t.Cleanup(ResetTurns)

	StreamBegin("月华人格")
	time.Sleep(5 * time.Millisecond)
	modelAttr := AttributeAt(time.Now())
	if modelAttr.RunID != "turn-1" || modelAttr.StepID != "turn-1-1" || modelAttr.AgentID != "月华人格" {
		t.Fatalf("模型推理阶段归属错误: %+v", modelAttr)
	}

	StreamTool("月华人格", "watch", `{"handle":["@V.185"]}`)
	time.Sleep(5 * time.Millisecond)
	toolAttr := AttributeAt(time.Now())
	if toolAttr.RunID != "turn-1" || toolAttr.StepID != "turn-1-2" || toolAttr.AgentID != "月华人格" {
		t.Fatalf("工具阶段归属错误: %+v", toolAttr)
	}

	StreamEnd("月华人格")
}