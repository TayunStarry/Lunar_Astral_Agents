package scheduler

import (
	"os"
	"path/filepath"
	"testing"

	hconfig "LunarSubsystem/SelenodeRuntime/config"
)

// TestModelAliasResolution mapping 用途名与 models.id 物理名都能装载同一个模型。
func TestModelAliasResolution(t *testing.T) {
	raw := `models:
  - id: qwen-4-35b-a3b
    kind: vlm
    model: ./local_data/models/text-generation/qwen.gguf
mapping:
  default_reasoning:
    model: qwen-4-35b-a3b
    idle_unload_seconds: 1800
`
	path := filepath.Join(t.TempDir(), "models.yaml")
	if err := os.WriteFile(path, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := hconfig.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(f, &fakeLibrary{})
	if err != nil {
		t.Fatalf("创建调度器失败: %v", err)
	}

	// 物理 id 与用途名都能取到同一条生效配置。
	byRole, ok := s.Model("default_reasoning")
	if !ok || byRole.ID != "default_reasoning" {
		t.Fatalf("用途名解析失败: %+v（ok=%v）", byRole, ok)
	}
	byPhysical, ok := s.Model("qwen-4-35b-a3b")
	if !ok || byPhysical.ID != "default_reasoning" {
		t.Fatalf("物理 id 未归一到用途条目: %+v（ok=%v）", byPhysical, ok)
	}

	// 用物理 id 装载后，两种名字都应命中同一个在位句柄。
	h, release, err := s.Acquire("qwen-4-35b-a3b")
	if err != nil {
		t.Fatalf("按物理 id 装载失败: %v", err)
	}
	if got, ok := s.Peek("default_reasoning"); !ok || got != h {
		t.Fatalf("用途名未命中同一句柄: got=%d want=%d（ok=%v）", got, h, ok)
	}
	if got, ok := s.Peek("qwen-4-35b-a3b"); !ok || got != h {
		t.Fatalf("物理 id 未命中同一句柄: got=%d want=%d（ok=%v）", got, h, ok)
	}
	release()

	// 卸载同样接受两种名字。
	unloaded, err := s.Unload("qwen-4-35b-a3b")
	if err != nil || !unloaded {
		t.Fatalf("按物理 id 卸载失败: unloaded=%v err=%v", unloaded, err)
	}
	if _, ok := s.Peek("default_reasoning"); ok {
		t.Fatal("卸载后不应仍在位")
	}
}
