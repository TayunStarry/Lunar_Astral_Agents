package asciipath

import (
	"os"
	"path/filepath"
	"testing"
)

func TestIsASCIIAndHashTag(t *testing.T) {
	if !IsASCII("multimedia/generated/sb-1") {
		t.Fatal("纯 ASCII 路径应判定为 ASCII")
	}
	if IsASCII("documents/雨夜") {
		t.Fatal("含中文的路径不应判定为 ASCII")
	}
	first := HashTag("documents/雨夜")
	if first != HashTag("documents/雨夜") {
		t.Fatal("同一文本的 HashTag 必须稳定")
	}
	if len(first) != 8 {
		t.Fatalf("HashTag 应为 8 位十六进制，实际 %q", first)
	}
}

func TestAliasFileKeepsASCIIAndAliasesChinese(t *testing.T) {
	localDir := t.TempDir()
	ascii := filepath.Join(localDir, "input.mp4")
	if err := os.WriteFile(ascii, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := AliasFile(localDir, ascii); err != nil || got != ascii {
		t.Fatalf("ASCII 路径应原样返回：%q / %v", got, err)
	}

	chinese := filepath.Join(localDir, "素材", "雨夜.mp4")
	if err := os.MkdirAll(filepath.Dir(chinese), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(chinese, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	alias, err := AliasFile(localDir, chinese)
	if err != nil {
		t.Fatalf("中文路径应能建立别名：%v", err)
	}
	if !IsASCII(alias) {
		t.Fatalf("别名必须是 ASCII：%q", alias)
	}
	if again, err := AliasFile(localDir, chinese); err != nil || again != alias {
		t.Fatalf("同一路径的别名必须稳定：%q / %v", again, err)
	}
	data, readErr := os.ReadFile(alias)
	if readErr != nil || string(data) != "x" {
		t.Fatalf("别名应能读到原文件内容：%q / %v", string(data), readErr)
	}
}

func TestOutputPathStagesChineseTarget(t *testing.T) {
	localDir := t.TempDir()
	ascii := filepath.Join(localDir, "out.png")
	path, commit, err := OutputPath(localDir, ascii)
	if err != nil || path != ascii {
		t.Fatalf("ASCII 输出路径应原样返回：%q / %v", path, err)
	}
	if err := commit(); err != nil {
		t.Fatalf("ASCII 输出 commit 应为空操作：%v", err)
	}

	final := filepath.Join(localDir, "配音", "夜曲.wav")
	stage, commit, err := OutputPath(localDir, final)
	if err != nil {
		t.Fatalf("中文输出应能准备暂存路径：%v", err)
	}
	if !IsASCII(stage) || stage == final {
		t.Fatalf("暂存路径必须是 ASCII 且不同于最终路径：%q", stage)
	}
	if err := os.WriteFile(stage, []byte("wav"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := commit(); err != nil {
		t.Fatalf("commit 应把产物搬回最终路径：%v", err)
	}
	if data, err := os.ReadFile(final); err != nil || string(data) != "wav" {
		t.Fatalf("最终路径内容不正确：%q / %v", string(data), err)
	}
}

func TestCleanupClearsAliasesAndStaging(t *testing.T) {
	localDir := t.TempDir()
	source := filepath.Join(localDir, "素材", "雨夜.mp4")
	if err := os.MkdirAll(filepath.Dir(source), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(source, []byte("video"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := AliasFile(localDir, source); err != nil {
		t.Fatalf("建立别名失败：%v", err)
	}
	stage, _, err := OutputPath(localDir, filepath.Join(localDir, "配音", "夜曲.wav"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stage, []byte("half"), 0o644); err != nil {
		t.Fatal(err)
	}

	removed, err := Cleanup(localDir)
	if err != nil {
		t.Fatalf("清理失败：%v", err)
	}
	if removed != 2 {
		t.Fatalf("应清理 2 个中间物，实际 %d", removed)
	}
	for _, rel := range []string{AliasDir, OutputDir} {
		entries, readErr := os.ReadDir(filepath.Join(localDir, rel))
		if readErr != nil || len(entries) != 0 {
			t.Fatalf("%s 应被清空：%d 项 / %v", rel, len(entries), readErr)
		}
	}
	// 别名只是硬链接：清理别名不能带走源文件本体
	if data, readErr := os.ReadFile(source); readErr != nil || string(data) != "video" {
		t.Fatalf("源文件必须保留：%q / %v", string(data), readErr)
	}
}
