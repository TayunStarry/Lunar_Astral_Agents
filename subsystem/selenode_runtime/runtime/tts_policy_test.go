package runtime

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	hconfig "LunarSubsystem/SelenodeRuntime/config"
)

func TestTTSConfigHotReloadsOnlyPolicy(t *testing.T) {
	path := filepath.Join(t.TempDir(), "models.yaml")
	originalPath := modelConfigPath
	originalPolicy := TTSConfig()
	t.Cleanup(func() {
		modelConfigPath = originalPath
		storeTTSPolicy(originalPolicy)
		resetTTSPolicyStamp()
	})

	write := func(content string, modTime time.Time) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, modTime, modTime); err != nil {
			t.Fatal(err)
		}
	}

	base := time.Unix(1700000000, 0)
	write("tts:\n  split_threshold_runes: 100\n  max_chunk_runes: 80\n  chunk_timeout_seconds: 30\n", base)
	modelConfigPath = path
	storeTTSPolicy(hconfig.DefaultTTSPolicy())
	resetTTSPolicyStamp()

	got := TTSConfig()
	if got.SplitThresholdRunes != 100 || got.MaxChunkRunes != 80 || got.ChunkTimeoutSeconds != 30 {
		t.Fatalf("首次读取策略错误: %+v", got)
	}

	// 同一 mtime/size 命中状态缓存，不应重新解析。
	if got = TTSConfig(); got.SplitThresholdRunes != 100 {
		t.Fatalf("未变化的配置读取错误: %+v", got)
	}

	// 修改时间变化后只重读 tts 节，不触碰模型表与调度器。
	write("tts:\n  split_threshold_runes: 120\n  max_chunk_runes: 90\n  chunk_timeout_seconds: 45\n",
		base.Add(2*time.Second))
	got = TTSConfig()
	if got.SplitThresholdRunes != 120 || got.MaxChunkRunes != 90 || got.ChunkTimeoutSeconds != 45 {
		t.Fatalf("保存后的策略未热更新: %+v", got)
	}

	// 损坏文件保留上一份有效策略，且不 panic。
	write("tts: [broken", base.Add(4*time.Second))
	got = TTSConfig()
	if got.SplitThresholdRunes != 120 || got.MaxChunkRunes != 90 || got.ChunkTimeoutSeconds != 45 {
		t.Fatalf("解析失败后应保留有效策略: %+v", got)
	}
}
