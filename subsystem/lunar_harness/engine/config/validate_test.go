package config

// validate_test.go 配置写回校验的边界。

import (
	"strings"
	"testing"
)

const validateGeneralFixture = `{
  "system": {"developer": false, "character_renderer": "bedrock"},
  "agent": {"image_input": "url", "vision_max_side": 1280},
  "tts": {"engine": "Qwen", "speed": 1, "seed": 0},
  "web_search": {"max_pages": 3},
  "document_reader": {"scan_threshold": 20000}
}`

func TestValidateGeneralAcceptsCurrentShape(t *testing.T) {
	if err := ValidateGeneral([]byte(validateGeneralFixture)); err != nil {
		t.Fatalf("现行结构应通过校验: %v", err)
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

const validatePainterFixture = `{
  "default_scheme": "Anime",
  "allow_diffusion": true,
  "sd_steps": 40,
  "Anime": {
    "diffusion_model": "models/a.safetensors",
    "variational_model": "models/vae.safetensors",
    "prompt_analysis_model": "models/text.gguf"
  }
}`

func TestValidatePainterAcceptsFlatScheme(t *testing.T) {
	if err := ValidatePainter([]byte(validatePainterFixture)); err != nil {
		t.Fatalf("现行扁平结构应通过校验: %v", err)
	}
}

func TestValidatePainterRejectsLegacyNested(t *testing.T) {
	err := ValidatePainter([]byte(`{"models": {}, "schemes": {}}`))
	if err == nil || !strings.Contains(err.Error(), "旧版嵌套节") {
		t.Fatalf("旧版嵌套结构应被拒绝，实际: %v", err)
	}
}

func TestValidatePainterRejectsUnknownSchemeField(t *testing.T) {
	err := ValidatePainter([]byte(`{"Anime": {"diffusion_model": "a", "variational_model": "b", "prompt_analysis_model": "c", "typo": 1}}`))
	if err == nil || !strings.Contains(err.Error(), "typo") {
		t.Fatalf("方案未知字段应被拒绝，实际: %v", err)
	}
}

func TestValidatePainterRejectsMissingSchemeModel(t *testing.T) {
	err := ValidatePainter([]byte(`{"Anime": {"diffusion_model": "a"}}`))
	if err == nil || !strings.Contains(err.Error(), "缺少") {
		t.Fatalf("缺少模型路径应被拒绝，实际: %v", err)
	}
}
