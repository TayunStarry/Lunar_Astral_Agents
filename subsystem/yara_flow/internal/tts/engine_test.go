package tts

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestLoadEnginesSkipsBroken(t *testing.T) {
	root := t.TempDir()
	good := filepath.Join(root, "good")
	if err := os.MkdirAll(good, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(good, "engine.yaml"), []byte("id: good\ntype: exe\ncommand: cmd.exe\nport: 9999\nhealth:\n  path: /health\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	bad := filepath.Join(root, "bad")
	if err := os.MkdirAll(bad, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bad, "engine.yaml"), []byte("id: bad\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	specs := LoadEngines(root)
	if len(specs) != 1 || specs[0].ID != "good" || specs[0].Health.Timeout != 60 || specs[0].IdleTimeout != 300 {
		t.Fatalf("specs = %+v", specs)
	}
}

func TestEngineManagerIdleUnload(t *testing.T) {
	spec := EngineSpec{
		ID: "idle", Type: "exe", Command: "cmd.exe",
		Args:   []string{"/c", "ping -n 60 127.0.0.1 >nul"},
		Health: EngineHealth{Path: "/health", Timeout: 1, Interval: 1},
		Port:   1, IdleTimeout: 1, Priority: 10,
	}
	manager := NewEngineManager([]EngineSpec{spec}, EngineManagerOptions{
		HealthCheck: func(context.Context, EngineSpec) error { return nil },
		VramFreeMB:  func() (int, error) { return 10000, nil },
		LogDir:      t.TempDir(),
	})
	if err := manager.Start(context.Background(), "idle"); err != nil {
		t.Fatal(err)
	}
	if !manager.Running("idle") {
		t.Fatal("should be running")
	}
	manager.Touch("idle")
	time.Sleep(1200 * time.Millisecond)
	manager.unloadIdle()
	if manager.Running("idle") {
		t.Fatal("idle engine should be stopped")
	}
}

func TestEngineManagerPrewarm(t *testing.T) {
	var warmed atomic.Int32
	spec := EngineSpec{
		ID: "warm", Type: "exe", Command: "cmd.exe",
		Args:   []string{"/c", "ping -n 60 127.0.0.1 >nul"},
		Health: EngineHealth{Path: "/health", Timeout: 1, Interval: 1},
		Port:   1, IdleTimeout: 300,
		Prewarm: EnginePrewarm{Enabled: true, Text: "hi", Language: "ja"},
	}
	manager := NewEngineManager([]EngineSpec{spec}, EngineManagerOptions{
		HealthCheck: func(context.Context, EngineSpec) error { return nil },
		VramFreeMB:  func() (int, error) { return 10000, nil },
		LogDir:      t.TempDir(),
		Warmup: func(context.Context, EngineSpec) error {
			warmed.Add(1)
			return nil
		},
	})
	if err := manager.Start(context.Background(), "warm"); err != nil {
		t.Fatal(err)
	}
	if warmed.Load() != 1 {
		t.Fatalf("warmup = %d", warmed.Load())
	}
	manager.Close()
}

func TestEngineManagerVramFallback(t *testing.T) {
	spec := EngineSpec{ID: "vram", Type: "exe", Command: "cmd.exe", Args: []string{"/c", "ping -n 60 127.0.0.1 >nul"}, Health: EngineHealth{Path: "/health", Timeout: 1, Interval: 1}, Port: 1, ResourceHint: EngineResourceHint{VramMB: 500}}
	manager := NewEngineManager([]EngineSpec{spec}, EngineManagerOptions{
		HealthCheck: func(context.Context, EngineSpec) error { return nil },
		VramFreeMB:  func() (int, error) { return 100, nil },
	})
	err := manager.Ensure(context.Background(), "vram")
	if !errors.Is(err, ErrInsufficientVram) {
		t.Fatalf("err = %v", err)
	}
}

func TestEngineManagerWeightsUnloadReload(t *testing.T) {
	spec := EngineSpec{
		ID: "weights", Type: "exe", Command: "definitely-not-a-real-command",
		Port: 1, Health: EngineHealth{Path: "/health", Timeout: 1, Interval: 1},
		UnloadMode: "weights", IdleTimeout: 1,
	}
	var loads, unloads atomic.Int32
	manager := NewEngineManager([]EngineSpec{spec}, EngineManagerOptions{
		HealthCheck:   func(context.Context, EngineSpec) error { return nil },
		WeightsLoaded: func(context.Context, EngineSpec) (bool, error) { return true, nil },
		LoadWeights: func(context.Context, EngineSpec) error {
			loads.Add(1)
			return nil
		},
		UnloadWeights: func(context.Context, EngineSpec) error {
			unloads.Add(1)
			return nil
		},
	})
	if err := manager.Start(context.Background(), "weights"); err != nil {
		t.Fatal(err)
	}
	if !manager.Ready("weights") {
		t.Fatal("should be ready after adopt")
	}
	manager.unloadWeights("weights", spec)
	if !manager.Running("weights") || manager.Ready("weights") {
		t.Fatalf("after unload running=%v ready=%v", manager.Running("weights"), manager.Ready("weights"))
	}
	if unloads.Load() != 1 {
		t.Fatalf("unloads = %d", unloads.Load())
	}
	if err := manager.Ensure(context.Background(), "weights"); err != nil {
		t.Fatal(err)
	}
	if !manager.Ready("weights") || loads.Load() != 1 {
		t.Fatalf("reload ready=%v loads=%d", manager.Ready("weights"), loads.Load())
	}
	manager.Close()
}

func TestEngineManagerAdoptIfRunning(t *testing.T) {
	spec := EngineSpec{ID: "adopt", Type: "exe", Command: "definitely-not-a-real-command", Port: 1, Health: EngineHealth{Path: "/health", Timeout: 1, Interval: 1}, Prewarm: EnginePrewarm{Enabled: true}}
	var warmed atomic.Int32
	manager := NewEngineManager([]EngineSpec{spec}, EngineManagerOptions{
		HealthCheck: func(context.Context, EngineSpec) error { return nil },
		Warmup: func(context.Context, EngineSpec) error {
			warmed.Add(1)
			return nil
		},
	})
	manager.AdoptIfRunning(context.Background(), "adopt")
	if !manager.Running("adopt") || warmed.Load() != 1 {
		t.Fatalf("running=%v warmed=%d", manager.Running("adopt"), warmed.Load())
	}
	manager.Close()
}

func TestEngineManagerCooldown(t *testing.T) {
	spec := EngineSpec{ID: "fail", Type: "exe", Command: "cmd.exe", Args: []string{"/c", "exit 1"}, Health: EngineHealth{Path: "/health", Timeout: 1, Interval: 1}, Port: 1}
	manager := NewEngineManager([]EngineSpec{spec}, EngineManagerOptions{
		HealthCheck: func(context.Context, EngineSpec) error { return errors.New("not ready") },
		VramFreeMB:  func() (int, error) { return 10000, nil },
		LogDir:      t.TempDir(),
	})
	_ = manager.Start(context.Background(), "fail")
	_ = manager.Start(context.Background(), "fail")
	err := manager.Start(context.Background(), "fail")
	if !errors.Is(err, ErrEngineCooldown) {
		t.Fatalf("err = %v", err)
	}
}

// 子进程启动后立刻退出时，必须在进程退出检查处报退出码和日志尾部，不能继续等 HTTP 探针。
func TestEngineManagerReportsProcessExit(t *testing.T) {
	t.Setenv("YARAFLOW_TTS_HELPER", "1")
	spec := EngineSpec{
		ID: "exit", Type: "exe", Command: os.Args[0],
		Args:   []string{"-test.run=TestEngineProcessExitHelper"},
		Port:   18999,
		Health: EngineHealth{Path: "/openapi.json", Timeout: 5, Interval: 1},
	}
	manager := NewEngineManager([]EngineSpec{spec}, EngineManagerOptions{
		HealthCheck: func(context.Context, EngineSpec) error { return errors.New("connection refused") },
		VramFreeMB:  func() (int, error) { return 10000, nil },
		LogDir:      t.TempDir(),
	})
	started := time.Now()
	err := manager.Start(context.Background(), "exit")
	if err == nil {
		t.Fatal("expected process exit error")
	}
	if time.Since(started) > 3*time.Second {
		t.Fatalf("process exit should fail fast, took %s", time.Since(started))
	}
	message := err.Error()
	if !strings.Contains(message, "引擎进程已退出，退出码 3") {
		t.Fatalf("unexpected error: %s", message)
	}
	if !strings.Contains(message, "最后 20 行") || !strings.Contains(message, "missing GSV_ROOT") {
		t.Fatalf("log tail missing: %s", message)
	}
}

func TestEngineProcessExitHelper(t *testing.T) {
	if os.Getenv("YARAFLOW_TTS_HELPER") != "1" {
		t.Skip("helper only")
	}
	fmt.Fprintln(os.Stdout, "boot fake engine")
	fmt.Fprintln(os.Stdout, "missing GSV_ROOT: set env or local_paths.ps1")
	os.Exit(3)
}

func TestValidateEngineSpecMissingScript(t *testing.T) {
	spec := EngineSpec{
		ID: "missing", Type: "exe", Command: "powershell.exe",
		Cwd:    t.TempDir(),
		Args:   []string{"-File", "missing-start.ps1"},
		Port:   18888,
		Health: EngineHealth{Path: "/health", Timeout: 1, Interval: 1},
	}
	err := validateEngineSpec(spec)
	if err == nil || !strings.Contains(err.Error(), "启动脚本不存在") {
		t.Fatalf("err = %v", err)
	}
}

func TestTailLogFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "engine.log")
	if err := os.WriteFile(path, []byte("line1\nline2\nline3\nline4\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := tailLogFile(path, 2); got != "line3\nline4" {
		t.Fatalf("tail = %q", got)
	}
}
