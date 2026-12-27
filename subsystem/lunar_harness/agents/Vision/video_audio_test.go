package Vision

// video_audio_test.go 视频音轨来源解析：/file/read/ 路由必须还原成本机绝对路径。

import (
	"os"
	"path/filepath"
	"testing"

	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/resource"
)

func TestAudioSourceForResolvesFileReadRoute(t *testing.T) {
	origLocal := config.LocalDir
	config.LocalDir = t.TempDir()
	t.Cleanup(func() { config.LocalDir = origLocal })

	rel := "multimedia/watch/watch_BV1cG41157hx.mp4"
	abs := filepath.Join(config.LocalDir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		t.Fatalf("创建目录失败: %v", err)
	}
	if err := os.WriteFile(abs, []byte("mp4"), 0o644); err != nil {
		t.Fatalf("写入临时视频失败: %v", err)
	}

	res := resource.Resource{Kind: resource.KindVideo, URL: resource.FileReadURL(rel)}
	got := audioSourceFor(res)
	if !filepath.IsAbs(got) {
		t.Fatalf("音轨来源应为绝对路径，实际 %q", got)
	}
	if filepath.Clean(got) != filepath.Clean(abs) {
		t.Fatalf("音轨来源解析错误: got=%q want=%q", got, abs)
	}
}

func TestAudioSourceForKeepsRemoteURL(t *testing.T) {
	remote := "https://cdn.example.com/video.mp4"
	res := resource.Resource{Kind: resource.KindVideo, URL: remote}
	if got := audioSourceFor(res); got != remote {
		t.Fatalf("远程来源应原样保留，实际 %q", got)
	}
}
