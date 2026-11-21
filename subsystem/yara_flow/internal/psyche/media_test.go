package psyche

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCleanupDirOlderThan(t *testing.T) {
	dir := t.TempDir()
	oldPath := filepath.Join(dir, "old.mp4")
	newPath := filepath.Join(dir, "new.mp4")
	if err := os.WriteFile(oldPath, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newPath, []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	oldTime := time.Now().Add(-3 * time.Hour)
	if err := os.Chtimes(oldPath, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}

	n, bytes := cleanDirOlderThan(dir, 2*time.Hour)
	if n != 1 || bytes != 3 {
		t.Fatalf("应删掉一个旧文件，got n=%d bytes=%d", n, bytes)
	}
	if _, err := os.Stat(oldPath); !os.IsNotExist(err) {
		t.Fatal("旧文件应被删除")
	}
	if _, err := os.Stat(newPath); err != nil {
		t.Fatal("新文件不该被删")
	}
}

func TestVideoFrameCount(t *testing.T) {
	cases := []struct {
		duration, max, want int
	}{
		{83, 12, 12},
		{20, 12, 6},
		{600, 12, 12},
		{600, 30, 24}, // 超过硬上限 24 时截断
		{0, 12, 11},
	}
	for _, c := range cases {
		if got := videoFrameCount(c.duration, c.max); got != c.want {
			t.Fatalf("videoFrameCount(%d,%d) = %d, want %d", c.duration, c.max, got, c.want)
		}
	}
}

func TestVideoScanSeconds(t *testing.T) {
	w := &Watcher{}
	if got := w.videoScanSeconds(600); got != 600 {
		t.Fatalf("默认应看整段: %d", got)
	}
	w.mediaVideoSec = 60
	if got := w.videoScanSeconds(600); got != 60 {
		t.Fatalf("配置 60 秒时只看开头: %d", got)
	}
	w.mediaVideoSec = 0
	if got := w.videoScanSeconds(3000); got != maxVideoScanSec {
		t.Fatalf("超长视频应截断到 %d，实际 %d", maxVideoScanSec, got)
	}
}

func TestFrameTimesCoverWholeScan(t *testing.T) {
	got := frameTimes(120, 12)
	if len(got) != 12 || got[0] != 10 || got[11] != 120 {
		t.Fatalf("12 帧应均匀覆盖 0~120 秒，got %+v", got)
	}
	if got := frameTimes(0, 12); len(got) != 0 {
		t.Fatalf("没有时长应返回空，got %+v", got)
	}
}

func TestAudioSegments(t *testing.T) {
	if segs := audioSegments(30, 60); len(segs) != 1 || segs[0].Start != 0 || segs[0].Dur != 30 {
		t.Fatalf("短歌应整首取: %+v", segs)
	}
	if segs := audioSegments(0, 60); len(segs) != 1 || segs[0].Dur != 60 {
		t.Fatalf("未知时长应按总长取: %+v", segs)
	}

	segs := audioSegments(180, 60)
	if len(segs) != 3 {
		t.Fatalf("长歌应取 3 段: %+v", segs)
	}
	for i, s := range segs {
		if s.Dur != 20 {
			t.Fatalf("第 %d 段长度应为 20: %+v", i, s)
		}
	}
	if segs[0].Start != 0 || segs[2].Start != 160 {
		t.Fatalf("应覆盖开头和结尾: %+v", segs)
	}
	if segs[1].Start <= segs[0].Start || segs[1].Start >= segs[2].Start {
		t.Fatalf("中段应落在中间: %+v", segs)
	}
}

func TestBuildAudioArgsConcatsSegments(t *testing.T) {
	segs := audioSegments(180, 60)
	args := buildAudioArgs("https://example.com/a.m4s", "Referer: x\r\n", segs, "out.wav")
	joined := strings.Join(args, " ")
	for _, want := range []string{"-filter_complex", "[a0][a1][a2]concat=n=3:v=0:a=1[out]", "-map [out]", "-c:a pcm_s16le"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("音频参数缺少 %q:\n%s", want, joined)
		}
	}
}
