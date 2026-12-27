package multimodal

// generated_test.go 生成产物登记衔接：钩子未注入时原样返回，注入后以实际存活路径回传

import (
	"path/filepath"
	"testing"

	"LunarSubsystem/LunarHarness/engine/config"
)

func TestRegisterGeneratedOutput(t *testing.T) {
	orig := config.LocalDir
	config.LocalDir = t.TempDir()
	t.Cleanup(func() {
		SetGeneratedRegisterHook(nil)
		config.LocalDir = orig
	})

	original := filepath.Join(config.LocalDir, "multimedia", "generated", "20260101_120000.png")

	// 未注入钩子（未启用资源库）：原样返回，不阻断生成
	SetGeneratedRegisterHook(nil)
	if got, handle := registerGeneratedOutput(original); got != original || handle != "" {
		t.Errorf("未注入钩子时应原样返回: %s/%s", got, handle)
	}

	// 注入钩子：重复件让位，返回钩子给出的实际存活路径与句柄
	SetGeneratedRegisterHook(func(absPath string) (string, string, error) {
		if absPath != original {
			t.Errorf("钩子应收到产物的绝对路径: %s", absPath)
		}
		return "multimedia/3f2a9c11d4e5b6a7.png", "@I.099", nil
	})
	want := filepath.Join(config.LocalDir, filepath.FromSlash("multimedia/3f2a9c11d4e5b6a7.png"))
	got, handle := registerGeneratedOutput(original)
	if got != want || handle != "@I.099" {
		t.Errorf("应返回实际存活路径与句柄: %s/%s", got, handle)
	}

	// 钩子判定不归资源库管（空路径）：保留原路径
	SetGeneratedRegisterHook(func(string) (string, string, error) { return "", "", nil })
	if got, _ := registerGeneratedOutput(original); got != original {
		t.Errorf("钩子未接管时应保留原路径: %s", got)
	}
}
