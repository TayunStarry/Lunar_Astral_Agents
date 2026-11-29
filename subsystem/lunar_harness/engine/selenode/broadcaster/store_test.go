package broadcaster

// store_test.go TTS 音频落盘契约：内容哈希命名、可回放 URL、重复内容复用同一文件。

import (
	"os"
	"path"
	"path/filepath"
	"testing"

	"LunarSubsystem/LunarHarness/engine/config"
)

func TestPersistWAV(t *testing.T) {
	dir := t.TempDir()
	previous := config.LocalDir
	config.LocalDir = dir
	t.Cleanup(func() { config.LocalDir = previous })

	wav := []byte("RIFF\x24\x00\x00\x00WAVEfmt ")
	rel, url, err := PersistWAV(wav)
	if err != nil {
		t.Fatalf("落盘失败: %v", err)
	}
	if rel == "" || url != fileReadPrefix+rel {
		t.Fatalf("URL 与相对路径不一致: rel=%q url=%q", rel, url)
	}
	if path.Dir(rel) != ttsAudioDir {
		t.Fatalf("音频应落在 %s 下，实际 %q", ttsAudioDir, rel)
	}
	if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(rel))); err != nil {
		t.Fatalf("音频文件不存在: %v", err)
	}

	// 同一内容再次落盘应复用同一文件（内容哈希命名，不产生副本）
	relAgain, _, err := PersistWAV(wav)
	if err != nil {
		t.Fatalf("二次落盘失败: %v", err)
	}
	if relAgain != rel {
		t.Fatalf("相同内容应复用同一文件: %q != %q", relAgain, rel)
	}
	if _, _, err := PersistWAV(nil); err == nil {
		t.Fatal("空音频应被拒绝")
	}
}
