package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func loadTestConfig(t *testing.T, raw string) (*File, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "models.yaml")
	if err := os.WriteFile(path, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	return Load(path)
}

func TestPrioriRoutingBindsToolModel(t *testing.T) {
	raw := `models:
  - id: priori-routing-tool
    kind: tool
    model: ./tool.gguf
    audio_mmproj: ./audio-mmproj.gguf
    audio_adapter: ./audio_adapter.gguf
mapping:
  priori_routing: priori-routing-tool
`
	f, err := loadTestConfig(t, raw)
	if err != nil {
		t.Fatalf("priori_routing 应允许绑定 tool 模型: %v", err)
	}
	m, ok := f.Resolve(RolePrioriRouting)
	if !ok || m.Kind != KindTool || m.Base != "priori-routing-tool" {
		t.Fatalf("priori_routing 解析异常: ok=%v kind=%s base=%s", ok, m.Kind, m.Base)
	}
}

func TestPrioriRoutingRejectsNonTool(t *testing.T) {
	raw := `models:
  - id: some-vlm
    kind: vlm
    model: ./vlm.gguf
mapping:
  priori_routing: some-vlm
`
	if _, err := loadTestConfig(t, raw); err == nil || !strings.Contains(err.Error(), RolePrioriRouting) {
		t.Fatalf("priori_routing 绑定非 tool 模型应被拒绝，实得 %v", err)
	}
}
