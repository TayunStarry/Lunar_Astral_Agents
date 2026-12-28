package config

// validate_test.go 配置写回校验的边界。

import (
	"strings"
	"testing"
)

const validateGeneralFixture = `{
  "system": {"developer": false, "loop_similarity": 0.65},
  "agent": {},
  "web_search": {"max_pages": 3},
  "document_reader": {"section_threshold": 24000}
}`

func TestValidateGeneralAcceptsCurrentShape(t *testing.T) {
	if err := ValidateGeneral([]byte(validateGeneralFixture)); err != nil {
		t.Fatalf("现行结构应通过校验: %v", err)
	}
}

// 语音合成配置已迁到 models.yaml：general.yaml 里再出现 tts 节必须被拒绝。
func TestValidateGeneralRejectsTTSSection(t *testing.T) {
	err := ValidateGeneral([]byte(`{"tts": {"instruct": "温柔"}}`))
	if err == nil || !strings.Contains(err.Error(), "tts") {
		t.Fatalf("tts 节应被拒绝，实际: %v", err)
	}
}

func TestValidateGeneralRejectsUnknownSection(t *testing.T) {
	err := ValidateGeneral([]byte(`{"system": {"developer": true}, "legacy": {}}`))
	if err == nil || !strings.Contains(err.Error(), "legacy") {
		t.Fatalf("未知配置节应被拒绝，实际: %v", err)
	}
}

func TestValidateGeneralRejectsUnknownField(t *testing.T) {
	err := ValidateGeneral([]byte(`{"system": {"developer": true, "typo": 1}}`))
	if err == nil || !strings.Contains(err.Error(), "typo") {
		t.Fatalf("未知字段应被拒绝，实际: %v", err)
	}
}

func TestValidateGeneralRejectsBadEnum(t *testing.T) {
	if err := ValidateGeneral([]byte(`{"system": {"loop_similarity": 2}}`)); err == nil {
		t.Fatal("越界阈值应被拒绝")
	}
}

// chat_vram_guard 系列已无运行时消费者，写回时必须按未知字段拒绝。
func TestValidateGeneralRejectsRemovedChatVRAMGuard(t *testing.T) {
	err := ValidateGeneral([]byte(`{"system": {"chat_vram_guard": true}}`))
	if err == nil || !strings.Contains(err.Error(), "chat_vram_guard") {
		t.Fatalf("已移除的配置项应被拒绝，实际: %v", err)
	}
}

// web_search 越界值在写回前拒绝，避免落盘后运行期被静默夹取。
func TestValidateGeneralRejectsWebSearchOutOfRange(t *testing.T) {
	cases := []string{
		`{"web_search": {"max_pages": 11}}`,
		`{"web_search": {"scroll_settle_ms": 99}}`,
		`{"web_search": {"scroll_max_steps": 4}}`,
	}
	for _, raw := range cases {
		if err := ValidateGeneral([]byte(raw)); err == nil {
			t.Fatalf("越界 web_search 配置应被拒绝: %s", raw)
		}
	}
}

// text_total_chars 已随动态上下文预算重构移除，写回时必须按未知字段拒绝。
func TestValidateGeneralRejectsRemovedTextTotalChars(t *testing.T) {
	err := ValidateGeneral([]byte(`{"web_search": {"text_total_chars": 48000}}`))
	if err == nil || !strings.Contains(err.Error(), "text_total_chars") {
		t.Fatalf("已移除的配置项应被拒绝，实际: %v", err)
	}
}
