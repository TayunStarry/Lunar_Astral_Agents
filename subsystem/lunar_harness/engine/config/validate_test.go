package config

// validate_test.go 配置写回校验的边界。

import (
	"strings"
	"testing"
)

const validateGeneralFixture = `{
  "system": {"developer": false, "character_renderer": "bedrock"},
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
	if err := ValidateGeneral([]byte(`{"system": {"character_renderer": "webgl"}}`)); err == nil {
		t.Fatal("非法渲染器枚举应被拒绝")
	}
}
