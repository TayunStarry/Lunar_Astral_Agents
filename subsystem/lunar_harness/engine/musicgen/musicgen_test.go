package musicgen

// musicgen_test.go 整曲产物路径：原生侧返回绝对路径，LocalDir 为相对目录时也要能算出相对路径。

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"LunarSubsystem/LunarHarness/engine/config"
)

// TestFinishAcceptsAbsolutePathWhenLocalDirIsRelative 复现「Rel: can't make ... relative to local_data」。
func TestFinishAcceptsAbsolutePathWhenLocalDirIsRelative(t *testing.T) {
	dir := t.TempDir()
	prev := config.LocalDir
	t.Cleanup(func() { config.LocalDir = prev })

	cwd, err := os.Getwd()
	if err != nil {
		t.Fatalf("取工作目录失败: %v", err)
	}
	relRoot, err := filepath.Rel(cwd, dir)
	if err != nil {
		t.Skipf("临时目录与工作目录跨盘符，跳过相对路径用例: %v", err)
	}
	config.LocalDir = relRoot

	audio := filepath.Join(dir, "audios", "generated", "月光摇篮曲", "月光摇篮曲.wav")
	if err := os.MkdirAll(filepath.Dir(audio), 0o755); err != nil {
		t.Fatalf("创建音频目录失败: %v", err)
	}
	if err := os.WriteFile(audio, []byte("RIFF"), 0o644); err != nil {
		t.Fatalf("写入音频失败: %v", err)
	}

	raw := fmt.Sprintf(
		`{"sample_rate":44100,"seed":7,"tracks":[{"path":%q,"n_samples":88200,"sample_rate":44100}]}`,
		audio,
	)
	result, err := finish(raw)
	if err != nil {
		t.Fatalf("绝对路径应能换算为相对 LocalDir 的路径: %v", err)
	}
	want := "audios/generated/月光摇篮曲/月光摇篮曲.wav"
	if result.RelPath != want {
		t.Fatalf("相对路径不正确：want %q got %q", want, result.RelPath)
	}
	if result.Duration != 2 {
		t.Fatalf("时长应按 n_samples/采样率 计算为 2 秒，实际 %v", result.Duration)
	}
	if result.URL != "/file/read/"+want {
		t.Fatalf("播放地址不正确：%s", result.URL)
	}
}
