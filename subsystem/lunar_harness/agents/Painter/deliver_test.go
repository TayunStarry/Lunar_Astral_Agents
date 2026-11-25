package Painter

// deliver_test.go 钉住「图片先交付、句柄后补」的顺序：
// 出图接口没返回句柄时，图片仍然必须推送进对话，不能整条消息消失。

import (
	"os"
	"path/filepath"
	"testing"

	"LunarSubsystem/LunarHarness/engine/config"
)

func TestDeliverOutputPushesEvenWithoutHandle(t *testing.T) {
	old := config.LocalDir
	config.LocalDir = t.TempDir()
	defer func() { config.LocalDir = old }()
	dir := filepath.Join(config.LocalDir, "multimedia", "generated")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "20260101_120000.png")
	if err := os.WriteFile(path, []byte("png"), 0o644); err != nil {
		t.Fatal(err)
	}

	var pushed []string
	s := &session{env: fakeEnv{pushLog: &pushed}, outputFolder: "generated"}
	s.deliverOutput(map[string]any{"path": path}, "扩散图像生成")

	if len(pushed) != 1 || pushed[0] == "" {
		t.Fatalf("句柄缺失时也必须推送图片，实际推送: %v", pushed)
	}
	if s.resultPath == "" {
		t.Fatal("交付后应记录展示地址")
	}
}

func TestDeliverOutputKeepsEngineHandle(t *testing.T) {
	old := config.LocalDir
	config.LocalDir = t.TempDir()
	defer func() { config.LocalDir = old }()
	dir := filepath.Join(config.LocalDir, "multimedia", "generated")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "20260101_120001.png")
	if err := os.WriteFile(path, []byte("png"), 0o644); err != nil {
		t.Fatal(err)
	}

	var pushed []string
	s := &session{env: fakeEnv{pushLog: &pushed}, outputFolder: "generated"}
	_, handle := s.deliverOutput(map[string]any{"path": path, "handle": "@I.001"}, "扩散图像生成")
	if handle != "@I.001" {
		t.Fatalf("应沿用引擎返回的句柄，实际 %q", handle)
	}
	if len(s.produced) != 1 || s.produced[0] != "@I.001" {
		t.Fatalf("产出的句柄应记入本次任务，实际 %v", s.produced)
	}
	if len(pushed) != 1 {
		t.Fatalf("有句柄时也应推送图片，实际推送 %d 次", len(pushed))
	}
}
