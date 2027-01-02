package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestComposeMediaPathAcceptsLibraryRefs(t *testing.T) {
	root := t.TempDir()
	rel := "multimedia/generated/videos/demo.mp4"
	abs := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(abs, []byte("video"), 0o644); err != nil {
		t.Fatal(err)
	}
	cases := []string{
		rel,
		"/api/library/file/" + rel,
		"http://127.0.0.1:36789/api/library/file/" + rel,
		"local_data/" + rel,
	}
	for _, c := range cases {
		gotRel, gotAbs, err := composeMediaPath(root, c)
		if err != nil {
			t.Fatalf("composeMediaPath(%q) error: %v", c, err)
		}
		if gotRel != rel || filepath.Clean(gotAbs) != filepath.Clean(abs) {
			t.Fatalf("composeMediaPath(%q) = (%q,%q), want (%q,%q)", c, gotRel, gotAbs, rel, abs)
		}
	}
	for _, bad := range []string{"", "../outside.mp4", "multimedia/../../outside.mp4", "data:video/mp4;base64,AAAA", "multimedia/generated/videos/missing.mp4"} {
		if _, _, err := composeMediaPath(root, bad); err == nil {
			t.Fatalf("composeMediaPath(%q) expected error", bad)
		}
	}
}

func TestBuildComposeFFmpegArgsMixesVoiceAndBGM(t *testing.T) {
	plan := composePlan{
		Clips: []composeClip{
			{Abs: `C:\repo\local_data\multimedia\generated\videos\a.mp4`, Duration: 5.0, HasAudio: true},
			{Abs: `C:\repo\local_data\multimedia\generated\videos\b.mp4`, Duration: 5.0, HasAudio: false},
		},
		Voices: []composeVoicePlan{
			{TmpPath: `C:\temp\voice-00.wav`, Start: 1.25, GainDb: 0},
		},
		BGM: composeBGMPlan{
			Present: true, Path: `C:\temp\bgm.wav`, Volume: 0.12, FadeOut: 0.8, FadeIn: 0.6,
		},
		Total: 10, Width: 1024, Height: 576, FPS: 24, MuteClips: true,
		Output: `C:\repo\local_data\multimedia\generated\videos\out.mp4`,
	}
	args := buildComposeFFmpegArgs(plan)
	joined := strings.Join(args, " | ")
	for _, want := range []string{
		"-stream_loop | -1 | -i | C:\\temp\\bgm.wav",
		"anullsrc=r=48000:cl=stereo,atrim=end=5.000000",
		"volume=0[a0]",
		"concat=n=2:v=1:a=0[vcat]",
		"concat=n=2:v=0:a=1[abase]",
		"volume=1.000000,adelay=1250|1250[vo0]",
		"amix=inputs=3:duration=first:dropout_transition=0:normalize=0[acat]",
		"-c:v | libx264",
		"-t | 10.000000",
		"-movflags | +faststart",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("ffmpeg args missing %q in:\n%s", want, joined)
		}
	}
	if len(args) == 0 || args[len(args)-1] != plan.Output {
		t.Fatalf("output path should be last argument, got %v", args)
	}
}

func TestBuildComposeFFmpegArgsWithoutVoicesOrBGM(t *testing.T) {
	plan := composePlan{
		Clips: []composeClip{{Abs: "a.mp4", Duration: 3, HasAudio: true}},
		Total: 3, Width: 640, Height: 360, FPS: 24, MuteClips: false,
		Output: "out.mp4",
	}
	joined := strings.Join(buildComposeFFmpegArgs(plan), " ")
	if !strings.Contains(joined, "[abase]anull[acat]") {
		t.Fatalf("expected pass-through audio chain, got %s", joined)
	}
	if strings.Contains(joined, "amix=") {
		t.Fatalf("single audio source should not use amix: %s", joined)
	}
}

func TestSanitizeComposeName(t *testing.T) {
	got := sanitizeComposeName(`  星雨:之约 / 第1集?  `)
	if strings.ContainsAny(got, `<>:"/\|?*`) {
		t.Fatalf("unsafe chars remain in %q", got)
	}
	if got == "" || strings.HasPrefix(got, "-") || strings.HasPrefix(got, ".") {
		t.Fatalf("unexpected sanitized name %q", got)
	}
	long := strings.Repeat("星", 100)
	if n := len([]rune(sanitizeComposeName(long))); n > 60 {
		t.Fatalf("name should be limited to 60 runes, got %d", n)
	}
}

func TestClampEven(t *testing.T) {
	if got := clampEven(1025, 64, 4096); got != 1024 {
		t.Fatalf("clampEven(1025) = %d", got)
	}
	if got := clampEven(32, 64, 4096); got != 64 {
		t.Fatalf("clampEven(32) = %d", got)
	}
	if got := clampEven(9999, 64, 4096); got != 4096 {
		t.Fatalf("clampEven(9999) = %d", got)
	}
}
