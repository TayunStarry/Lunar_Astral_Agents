package psyche

import (
	"archive/zip"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"YaraFlow/internal/llm"
)

func TestSandboxRootDirsAreInLifeAndOffice(t *testing.T) {
	home := t.TempDir()
	box := NewSandbox(home, 10, true)
	// 根沙箱的下载/笔记在 life，临时在 office。
	if got := filepath.ToSlash(box.DownloadsDir()); !strings.HasSuffix(got, "life/downloads") {
		t.Fatalf("下载目录应在 life/downloads: %s", got)
	}
	if got := filepath.ToSlash(box.NotesDir()); !strings.HasSuffix(got, "life/notes") {
		t.Fatalf("笔记目录应在 life/notes: %s", got)
	}
	if got := filepath.ToSlash(box.TmpDir()); !strings.HasSuffix(got, "office/tmp") {
		t.Fatalf("临时目录应在 office/tmp: %s", got)
	}
	// 物理路径就是 life/notes，不再做映射。
	if _, _, err := box.WriteText(dirLifeNotes+"/a.md", "她的笔记", false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(home, "life", "notes", "a.md")); err != nil {
		t.Fatalf("life/notes/a.md 应真实存在: %v", err)
	}
	abs, err := box.Resolve(dirLifeProjects + "/p/src/main.js")
	if err != nil {
		t.Fatal(err)
	}
	if got := box.RelPath(abs); got != dirLifeProjects+"/p/src/main.js" {
		t.Fatalf("RelPath 应返回真实相对路径，got %q", got)
	}
}

func TestMigrateHomeLayoutMovesOldDirs(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, "notes"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "notes", "old.md"), []byte("旧笔记"), 0o644); err != nil {
		t.Fatal(err)
	}
	box := NewSandbox(home, 10, true)
	if _, err := os.Stat(filepath.Join(home, "notes")); !os.IsNotExist(err) {
		t.Fatalf("旧的 notes 目录应已搬走")
	}
	text, err := box.ReadText("life/notes/old.md", 100)
	if err != nil || text != "旧笔记" {
		t.Fatalf("老文件迁移后应还能按逻辑路径读到: %q err=%v", text, err)
	}
}

func TestMigrateProjectsSplitsByOwner(t *testing.T) {
	home := t.TempDir()
	// 她自己的愿望项目：wish_id>0 → life/projects
	own := filepath.Join(home, "projects", "wish-7")
	if err := os.MkdirAll(own, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(own, "project.json"), []byte(`{"wish_id":7,"title":"情感分析Bot"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	// 群里的项目：group_id → office/projects
	grouped := filepath.Join(home, "projects", "group-1")
	if err := os.MkdirAll(grouped, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(grouped, "project.json"), []byte(`{"group_id":"g1","title":"群项目"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	NewSandbox(home, 10, true)

	if _, err := os.Stat(filepath.Join(home, filepath.FromSlash(dirLifeProjects), "wish-7")); err != nil {
		t.Fatalf("愿望项目应迁到 %s: %v", dirLifeProjects, err)
	}
	if _, err := os.Stat(filepath.Join(home, filepath.FromSlash(dirOfficeProjects), "group-1")); err != nil {
		t.Fatalf("群项目应迁到 %s: %v", dirOfficeProjects, err)
	}
	if _, err := os.Stat(filepath.Join(home, "projects")); !os.IsNotExist(err) {
		t.Fatalf("旧的 projects 目录应已清空")
	}
}

func TestSandboxDownloadDirIsAbsolute(t *testing.T) {
	// 配置里 home_dir 是相对路径；下载时 curl 的 cwd 就是 life/downloads/，
	// 若 DownloadsDir 还是相对路径，-o 会拼成嵌套目录导致写盘失败。
	box := NewSandbox(filepath.Join("YaraFlow", "data", "agent_home"), 10, true)
	if !filepath.IsAbs(box.DownloadsDir()) {
		t.Fatalf("downloads 目录应是绝对路径: %s", box.DownloadsDir())
	}
}

func TestSandboxResolveRejectsEscape(t *testing.T) {
	home := t.TempDir()
	box := NewSandbox(home, 10, true)
	outside := filepath.Join(filepath.Dir(home), "outside.txt")

	for _, p := range []string{"../outside.txt", outside} {
		if _, err := box.Resolve(p); err == nil {
			t.Fatalf("越界路径应被拒绝: %s", p)
		}
	}
	if _, err := box.Resolve("life/downloads/a.zip"); err != nil {
		t.Fatalf("家目录内路径应允许: %v", err)
	}
}

func TestSandboxSubToleratesRepeatedPrefix(t *testing.T) {
	home := t.TempDir()
	box := NewSandbox(home, 10, true)
	sub, err := box.Sub("office/tasks/17")
	if err != nil {
		t.Fatal(err)
	}
	if got := sub.Where(); got != "office/tasks/17" {
		t.Fatalf("Where 应是任务目录，got %q", got)
	}
	// 模型常把工作目录前缀又写一遍（任务 #17 就因此报过系统路径错误）：应落到当前目录里。
	if _, _, err := sub.WriteText("office/tasks/17/main.js", "console.log(1)", false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(home, "office", "tasks", "17", "main.js")); err != nil {
		t.Fatalf("重复前缀的路径应写进任务目录: %v", err)
	}
	entries, err := sub.ListDir("office/tasks/17", 10)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range entries {
		if e.Name == "main.js" {
			found = true
			if e.Path != "main.js" {
				t.Fatalf("返回路径应是当前目录内的相对路径，got %q", e.Path)
			}
		}
	}
	if !found {
		t.Fatalf("重复前缀应等价于当前目录: %+v", entries)
	}
	// 前缀本身（不带文件名）也应解析到当前目录。
	if p, err := sub.Resolve("office/tasks/17"); err != nil || p != filepath.Join(home, "office", "tasks", "17") {
		t.Fatalf("前缀本身应解析到当前目录: %q %v", p, err)
	}
}

func TestSandboxMissingPathMessage(t *testing.T) {
	home := t.TempDir()
	box := NewSandbox(home, 10, true)
	sub, err := box.Sub("office/tasks/9")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sub.ListDir("nope", 10); err == nil ||
		!strings.Contains(err.Error(), "你现在在 office/tasks/9") {
		t.Fatalf("缺失路径的提示要说清当前目录: %v", err)
	}
	if _, err := sub.ReadText("nope.md", 10); err == nil ||
		strings.Contains(err.Error(), "The system cannot find") {
		t.Fatalf("不要把 OS 原文丢给模型: %v", err)
	}
}

func TestSandboxRejectsExecutableAsArchive(t *testing.T) {
	home := t.TempDir()
	box := NewSandbox(home, 10, true)
	rel := "life/downloads/fake.zip"
	abs, err := box.Resolve(rel)
	if err != nil {
		t.Fatal(err)
	}
	// 扩展名是 .zip，内容却是 PE 可执行文件（阁主发的 Lunar_Astral_Agents 就是这样）。
	pe := []byte("MZ\x90\x00\x03\x00\x00\x00\x04\x00\x00\x00\xff\xff\x00\x00")
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(abs, pe, 0o644); err != nil {
		t.Fatal(err)
	}
	if kind := box.FileKind(rel); kind != "exe" {
		t.Fatalf("应按文件头认出 exe，got %q", kind)
	}
	if _, err := box.ArchiveList(context.Background(), rel); err == nil ||
		!strings.Contains(err.Error(), "可执行程序") {
		t.Fatalf("exe 不该当压缩包列: %v", err)
	}
	if _, _, err := box.Extract(context.Background(), rel); err == nil ||
		!strings.Contains(err.Error(), "可执行程序") {
		t.Fatalf("exe 不该被解压: %v", err)
	}
}

func TestSandboxListAndRead(t *testing.T) {
	home := t.TempDir()
	box := NewSandbox(home, 10, true)
	if err := os.MkdirAll(box.DownloadsDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(box.DownloadsDir(), "note.txt"), []byte("第一行\n第二行"), 0o644); err != nil {
		t.Fatal(err)
	}

	entries, err := box.ListDir(dirLifeDownloads, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name != "note.txt" {
		t.Fatalf("目录内容不对: %+v", entries)
	}
	if entries[0].Path != "life/downloads/note.txt" {
		t.Fatalf("返回给模型的路径应是家目录相对路径，got %q", entries[0].Path)
	}
	text, err := box.ReadText("life/downloads/note.txt", 100)
	if err != nil {
		t.Fatal(err)
	}
	if text != "第一行\n第二行" {
		t.Fatalf("读出来不对: %q", text)
	}
}

func TestSandboxWriteText(t *testing.T) {
	home := t.TempDir()
	box := NewSandbox(home, 10, true)

	rel, n, err := box.WriteText("life/notes/想法.md", "今天听了一首歌", false)
	if err != nil {
		t.Fatal(err)
	}
	if rel != "life/notes/想法.md" || n <= 0 {
		t.Fatalf("写入结果不对: rel=%q n=%d", rel, n)
	}
	if _, _, err := box.WriteText("life/notes/想法.md", "\n还挺好听", true); err != nil {
		t.Fatal(err)
	}
	text, err := box.ReadText("life/notes/想法.md", 100)
	if err != nil {
		t.Fatal(err)
	}
	if text != "今天听了一首歌\n还挺好听" {
		t.Fatalf("追加内容不对: %q", text)
	}

	// 源码/脚本是正常需求，可以写；只有二进制可执行文件要拒绝。
	if _, _, err := box.WriteText("life/notes/tool.js", "console.log('hi')", false); err != nil {
		t.Fatalf("应允许写 py 源码: %v", err)
	}
	if _, _, err := box.WriteText("life/notes/run.bat", "echo hi", false); err != nil {
		t.Fatalf("应允许写脚本: %v", err)
	}
	if _, _, err := box.WriteText("life/notes/tool.exe", "MZ", false); err == nil {
		t.Fatal("不应允许写二进制可执行文件")
	}
	if _, _, err := box.WriteText("../escape.md", "x", false); err == nil {
		t.Fatal("不应允许写出家目录")
	}
}

func TestSandboxCreateArchive(t *testing.T) {
	home := t.TempDir()
	box := NewSandbox(home, 10, true)
	if _, _, err := box.WriteText("life/notes/a.md", "hello", false); err != nil {
		t.Fatal(err)
	}
	if _, _, err := box.WriteText("life/notes/b.js", "console.log(1)", false); err != nil {
		t.Fatal(err)
	}

	rel, size, err := box.CreateArchive(context.Background(), "life/notes/分享包.zip", []string{"life/notes/a.md", "life/notes/b.js"})
	if err != nil {
		t.Skipf("当前机器没有可用的 7z，跳过打包测试: %v", err)
	}
	if size <= 0 || !strings.HasSuffix(rel, ".zip") {
		t.Fatalf("打包结果不对: %s %d", rel, size)
	}
	p, err := box.Resolve(rel)
	if err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(p); err != nil || info.Size() <= 0 {
		t.Fatalf("压缩包未生成: %v", err)
	}
}

func TestSandboxRejectsBinaryRead(t *testing.T) {
	home := t.TempDir()
	box := NewSandbox(home, 10, true)
	if err := os.MkdirAll(box.DownloadsDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(box.DownloadsDir(), "a.bin"), []byte{0x00, 0x01, 0x02, 0x03}, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := box.ReadText("life/downloads/a.bin", 100); err == nil {
		t.Fatal("二进制文件应被拒绝")
	}
}

func TestRefreshFileURLUsesResolver(t *testing.T) {
	st := newTestStore(t, true)
	w := &Watcher{store: st}
	added, err := st.AddStimulus(Stimulus{
		Kind: "file_link", RefID: "file:uuid-1", URL: "https://old.example.com/a.zip",
		Context: "小明发了文件：a.zip", GroupID: "g1",
	})
	if err != nil || !added {
		t.Fatalf("入队失败: %v", err)
	}
	called := ""
	w.SetFileURLResolver(func(groupID, fileID, fileName string) (string, error) {
		called = groupID + "/" + fileID
		return "https://fresh.example.com/a.zip", nil
	})
	got, err := w.refreshFileURL("https://old.example.com/a.zip")
	if err != nil {
		t.Fatal(err)
	}
	if got != "https://fresh.example.com/a.zip" {
		t.Fatalf("应换成新鲜直链，got %q", got)
	}
	if called != "g1/uuid-1" {
		t.Fatalf("resolver 参数不对: %q", called)
	}
	// 普通网页不触发换链
	if got, err := w.refreshFileURL("https://example.com/article"); err != nil || got != "" {
		t.Fatalf("普通链接不应换链: %q %v", got, err)
	}
}

func TestDownloadFileName(t *testing.T) {
	cases := map[string]string{
		"https://example.com/a/b/蛙嗷.zip":                                              "蛙嗷.zip",
		"https://gzc-download.ftn.qq.com/ftn_handler/x/?fname=%E6%A8%A1%E7%BB%84.zip": "模组.zip",
		"https://example.com/download":                                                "download",
	}
	for raw, want := range cases {
		if got := downloadFileName(raw); got != want {
			t.Fatalf("%s: got %q want %q", raw, got, want)
		}
	}
}

func TestFilenameFromDisposition(t *testing.T) {
	cases := map[string]string{
		`attachment; filename="模组.zip"`:                          "模组.zip",
		`attachment; filename*=UTF-8''%E6%A8%A1%E7%BB%84.zip`:    "模组.zip",
		`inline; filename="a b.pdf"; filename*=UTF-8''a%20b.pdf`: "a b.pdf",
		`attachment; filename="../evil/../x.zip"`:                "x.zip",
	}
	for raw, want := range cases {
		if got := filenameFromDisposition(raw); got != want {
			t.Fatalf("%s: got %q want %q", raw, got, want)
		}
	}
}

func TestResolveDownloadNameUsesContentDispositionOrSniff(t *testing.T) {
	dir := t.TempDir()
	zipPath := filepath.Join(dir, "payload")
	if err := os.WriteFile(zipPath, []byte("PK\x03\x04rest-of-zip"), 0o644); err != nil {
		t.Fatal(err)
	}
	raw := "https://gzc-download.ftn.qq.com/ftn_handler/abc123/?fname="
	if got := resolveDownloadName(raw, `attachment; filename="模组.zip"`, "application/octet-stream", zipPath); got != "模组.zip" {
		t.Fatalf("应优先用 Content-Disposition 的文件名, got %q", got)
	}
	if got := resolveDownloadName(raw, "", "application/zip", zipPath); got != "abc123.zip" {
		t.Fatalf("没有文件名时应按 Content-Type 补后缀, got %q", got)
	}
	if got := resolveDownloadName(raw, "", "", zipPath); got != "abc123.zip" {
		t.Fatalf("没有文件名和 Content-Type 时应嗅探 zip, got %q", got)
	}
}

func TestReadTextLargeTruncates(t *testing.T) {
	home := t.TempDir()
	box := NewSandbox(home, 10, true)
	if err := os.MkdirAll(box.DownloadsDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(box.DownloadsDir(), "big.txt")
	if err := os.WriteFile(p, []byte(strings.Repeat("a", maxReadBytes+1024)), 0o644); err != nil {
		t.Fatal(err)
	}
	text, err := box.ReadText("life/downloads/big.txt", 100)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(text, strings.Repeat("a", 100)) || !strings.Contains(text, "只读了开头") {
		t.Fatalf("大文本应返回开头并标注截断: %q", text)
	}
}

func TestArchiveFileWithoutExtension(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "payload")
	if err := os.WriteFile(p, []byte("PK\x03\x04rest-of-zip"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !isArchiveFile(p) {
		t.Fatal("没有后缀的 zip 应该也能识别成压缩包")
	}
}

func TestSandboxRejectsLocalDownload(t *testing.T) {
	box := NewSandbox(t.TempDir(), 10, true)
	if _, _, _, err := box.Download(context.Background(), "http://127.0.0.1/evil.zip"); err == nil {
		t.Fatal("本机地址不允许下载")
	}
	if _, _, _, err := box.Download(context.Background(), "file:///etc/passwd"); err == nil {
		t.Fatal("非 http(s) 不允许下载")
	}
}

func TestSandboxExtractZip(t *testing.T) {
	if _, err := lookPath("tar"); err != nil {
		t.Skip("机器上没有 tar，跳过解压测试")
	}
	home := t.TempDir()
	box := NewSandbox(home, 10, true)
	if err := os.MkdirAll(box.DownloadsDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	zipPath := filepath.Join(box.DownloadsDir(), "pack.zip")
	f, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	w, err := zw.Create("readme.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("压缩包里的内容")); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()

	list, err := box.ArchiveList(context.Background(), "life/downloads/pack.zip")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(list, "readme.txt") {
		t.Fatalf("列包结果不对: %s", list)
	}
	dir, names, err := box.Extract(context.Background(), "life/downloads/pack.zip")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(names, "readme.txt") {
		t.Fatalf("解压后清单不对: %s", names)
	}
	text, err := box.ReadText(filepath.ToSlash(filepath.Join(dir, "readme.txt")), 100)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, "压缩包里的内容") {
		t.Fatalf("解压后读文本不对: %q", text)
	}
}

func TestSandboxDeleteStaysInHome(t *testing.T) {
	box := NewSandbox(t.TempDir(), 10, true)
	if err := box.ensure(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := box.WriteText("office/tmp/a.txt", "hello", false); err != nil {
		t.Fatal(err)
	}
	rel, n, bytes, err := box.Delete("office/tmp/a.txt", false)
	if err != nil || rel != "office/tmp/a.txt" || n != 1 || bytes != 5 {
		t.Fatalf("删除文件失败: rel=%q n=%d bytes=%d err=%v", rel, n, bytes, err)
	}

	if _, _, err := box.WriteText("office/tmp/dir/b.txt", "x", false); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := box.Delete("office/tmp/dir", false); err == nil {
		t.Fatal("非空目录不带 recursive 应拒绝")
	}
	if _, n, _, err := box.Delete("office/tmp/dir", true); err != nil || n != 1 {
		t.Fatalf("递归删目录失败: n=%d err=%v", n, err)
	}

	if _, _, _, err := box.Delete("../outside.txt", false); err == nil {
		t.Fatal("越界路径应拒绝")
	}
	if _, _, _, err := box.Delete(".", true); err == nil {
		t.Fatal("家目录本身不能删")
	}
}

func TestSandboxReadLinesSearchAndEdit(t *testing.T) {
	box := NewSandbox(t.TempDir(), 10, true)
	if err := box.ensure(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := box.WriteText("life/notes/todo.md", "第一行\n第二行 hello\n第三行", false); err != nil {
		t.Fatal(err)
	}
	lines, err := box.ReadTextLines("life/notes/todo.md", 1000)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(lines, "1 | 第一行") || !strings.Contains(lines, "2 | 第二行 hello") {
		t.Fatalf("行号不对: %s", lines)
	}
	hits, err := box.SearchText("", "hello", 10)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(hits, "life/notes/todo.md:2:") {
		t.Fatalf("搜索没命中: %s", hits)
	}

	if _, _, err := box.EditText("life/notes/todo.md", "hello", "world", false); err != nil {
		t.Fatalf("替换失败: %v", err)
	}
	got, _ := box.ReadText("life/notes/todo.md", 1000)
	if !strings.Contains(got, "world") || strings.Contains(got, "hello") {
		t.Fatalf("替换结果不对: %s", got)
	}

	// 原文不唯一时必须拒绝，避免误改别处。
	if _, _, err := box.WriteText("life/notes/dup.md", "x\nx\n", false); err != nil {
		t.Fatal(err)
	}
	if _, _, err := box.EditText("life/notes/dup.md", "x", "y", false); err == nil {
		t.Fatal("不唯一时应拒绝")
	}
	if _, n, err := box.EditText("life/notes/dup.md", "x", "y", true); err != nil || n != 2 {
		t.Fatalf("全量替换失败: n=%d err=%v", n, err)
	}
}

// 群文件落到 life/downloads 常是哈希名（没有扩展名），按文件头识别出 wav/jpg，
// 才能在 list_files 里认出哪个是 audio(4).wav。
func TestFileKindRecognizesAudioAndImage(t *testing.T) {
	box := NewSandbox(t.TempDir(), 10, true)
	writeBytes := func(rel string, data []byte) {
		t.Helper()
		abs, err := box.Resolve(rel)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(abs, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	wav := append([]byte("RIFF"), []byte{0, 0, 0, 0}...)
	wav = append(wav, []byte("WAVEfmt ")...)
	writeBytes("life/downloads/hashfile", wav)
	jpg := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F'}
	writeBytes("life/downloads/another", jpg)
	if kind := box.FileKind("life/downloads/hashfile"); kind != "wav" {
		t.Fatalf("应识别为 wav，got %q", kind)
	}
	if kind := box.FileKind("life/downloads/another"); kind != "jpg" {
		t.Fatalf("应识别为 jpg，got %q", kind)
	}
}

// 测试输出超长时，必须保留末尾的失败信息；只留开头会让模型以为全过了（任务 #46）。
func TestTruncateCheckOutputKeepsTail(t *testing.T) {
	out := strings.Repeat("PASS test_case\n", 800) + "FAIL test_whitelist_hit\n"
	got := truncateCheckOutput(out, 4000)
	if !strings.Contains(got, "FAIL test_whitelist_hit") {
		t.Fatalf("截断后丢了末尾失败信息: %q", got)
	}
	if !strings.Contains(got, "中间省略") {
		t.Fatalf("截断应标出省略，got %q", got)
	}
	if len([]rune(got)) > 4200 {
		t.Fatalf("截断后仍过长: %d 字", len([]rune(got)))
	}
}

// 终端命令的写入边界：根内可写，根外的写入由系统拒绝（Windows 低完整性沙箱）。
func TestRunShellCommandWriteBoundary(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("低完整性写入边界只在 Windows 上生效")
	}
	if name, _, _ := shellInvocation(""); strings.Contains(strings.ToLower(filepath.Base(name)), "bash") {
		t.Skip("这台机器没有 PowerShell")
	}
	_, sub, root := newTaskSandboxForTest(t)
	ctx := context.Background()

	out, err := runShellCommand(ctx, sub, "Set-Content -Path inside.txt -Value inside", 60*time.Second)
	if err != nil {
		t.Fatalf("根目录内写入应成功: err=%v out=%s", err, out)
	}
	if info, serr := os.Stat(filepath.Join(root, "inside.txt")); serr != nil || info.Size() == 0 {
		t.Fatalf("根目录内应生成 inside.txt: %v", serr)
	}

	outside := filepath.Join(filepath.Dir(root), "outside.txt")
	out, err = runShellCommand(ctx, sub, "Set-Content -Path \""+outside+"\" -Value outside", 60*time.Second)
	if err == nil {
		t.Fatalf("根目录外的写入应被拒绝: out=%s", out)
	}
	if _, serr := os.Stat(outside); !os.IsNotExist(serr) {
		t.Fatalf("根目录外的文件不该出现: %v", serr)
	}
	if !commandDeniedBySandbox(out) {
		t.Fatalf("拒绝信息应明确: %s", out)
	}
}

// 超时要连子进程一起结束，不能让命令在后台继续挂着。
func TestRunShellCommandTimeoutKillsTree(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("进程树清理在 Windows 上验证")
	}
	if name, _, _ := shellInvocation(""); strings.Contains(strings.ToLower(filepath.Base(name)), "bash") {
		t.Skip("这台机器没有 PowerShell")
	}
	_, sub, _ := newTaskSandboxForTest(t)
	start := time.Now()
	out, err := runShellCommand(context.Background(), sub, "Start-Sleep -Seconds 8", 2*time.Second)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatalf("超时的命令应返回错误: out=%s", out)
	}
	if !strings.Contains(err.Error(), "超过") {
		t.Fatalf("错误应说明超时: %v", err)
	}
	if elapsed > 6*time.Second {
		t.Fatalf("超时后应立即结束，实际等了 %s", elapsed)
	}
}

func newTaskSandboxForTest(t *testing.T) (*Sandbox, *Sandbox, string) {
	t.Helper()
	home := t.TempDir()
	box := NewSandbox(home, 10, true)
	root := filepath.Join(home, "office", "tasks", "t1")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	sub, err := box.Sub("office/tasks/t1")
	if err != nil {
		t.Fatal(err)
	}
	return box, sub, root
}

func TestExistingSandboxFile(t *testing.T) {
	box := NewSandbox(t.TempDir(), 10, true)
	if err := box.ensure(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := box.WriteText("life/notes/exists.md", "x", false); err != nil {
		t.Fatal(err)
	}
	w := &Watcher{lifeSandbox: box}
	if !w.existingSandboxFile("life/notes/exists.md") {
		t.Fatal("已经存在的文件应保留为交付路径")
	}
	if w.existingSandboxFile("life/notes/missing.md") {
		t.Fatal("不存在的路径不该当成硬交付")
	}
	if w.existingSandboxFile("life/notes") {
		t.Fatal("目录不是文件")
	}
}

func TestGlobMatchesRecursiveAndSingleLevel(t *testing.T) {
	box := NewSandbox(t.TempDir(), 10, true)
	if err := box.ensure(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := box.WriteText("life/notes/a.md", "# a", false); err != nil {
		t.Fatal(err)
	}
	if _, _, err := box.WriteText("life/notes/sub/b.go", "package b", false); err != nil {
		t.Fatal(err)
	}
	all, err := box.Glob("", "**/*.go", 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 1 || !strings.HasSuffix(all[0], "b.go") {
		t.Fatalf("** 应找到深层文件: %v", all)
	}
	rootOnly, err := box.Glob("", "*.md", 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(rootOnly) != 0 {
		t.Fatalf("单层 * 不该跨目录: %v", rootOnly)
	}
	deepMD, err := box.Glob("life/notes", "*.md", 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(deepMD) != 1 {
		t.Fatalf("指定目录内应找到 a.md: %v", deepMD)
	}
}

// 模型习惯写 **/*.{png,jpg}；以前花括号被当字面量，直接说"没有匹配"（#96）。
func TestGlobSupportsBraceAlternation(t *testing.T) {
	box := NewSandbox(t.TempDir(), 10, true)
	if err := box.ensure(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := box.WriteText("office/tasks/96/downloads/a.png", "x", false); err != nil {
		t.Fatal(err)
	}
	if _, _, err := box.WriteText("office/tasks/96/downloads/b.jpg", "x", false); err != nil {
		t.Fatal(err)
	}
	got, err := box.Glob("", "**/*.{png,jpg}", 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("花括号应展开成 png|jpg，实际 %v", got)
	}
}

// tmp/harness 里的会话记录是给框架自己用的，不能让模型翻到、更不能读自己的记录。
func TestToolsHideHarnessSessionFiles(t *testing.T) {
	box := NewSandbox(t.TempDir(), 10, true)
	if err := box.ensure(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := box.WriteText("tmp/harness/session-96.jsonl", `{"type":"tool/result"}`, false); err != nil {
		t.Fatal(err)
	}
	if _, _, err := box.WriteText("tmp/obs/spill.txt", "保留", false); err != nil {
		t.Fatal(err)
	}
	entries, err := box.ListDir("tmp", 50)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name == "harness" {
			t.Fatalf("list_files 不该列出 tmp/harness: %+v", entries)
		}
	}
	if len(entries) != 1 || entries[0].Name != "obs" {
		t.Fatalf("tmp 下只该剩 obs: %+v", entries)
	}
	if got, _ := box.Glob("", "**/*.jsonl", 20); len(got) != 0 {
		t.Fatalf("glob 不该找到会话日志: %v", got)
	}
	if got, _ := box.SearchText("", "tool/result", 20); strings.Contains(got, "session-96") {
		t.Fatalf("search_text 不该扫会话日志: %s", got)
	}
	// 观测落盘 tmp/obs 仍然可见：它是 recall/读取超长输出的正常通道。
	if got, _ := box.Glob("", "tmp/obs/*", 20); len(got) != 1 {
		t.Fatalf("tmp/obs 不该被一起藏掉: %v", got)
	}
}

func TestSearchTextRegexAndInclude(t *testing.T) {
	box := NewSandbox(t.TempDir(), 10, true)
	if err := box.ensure(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := box.WriteText("life/notes/a.go", "func AddOne() {}\n// TODO: later\n", false); err != nil {
		t.Fatal(err)
	}
	if _, _, err := box.WriteText("life/notes/b.md", "TODO: 待补充\n", false); err != nil {
		t.Fatal(err)
	}
	all, err := box.SearchText("", "TODO", 10)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(all, "a.go") || !strings.Contains(all, "b.md") {
		t.Fatalf("普通文字应命中两个文件: %s", all)
	}
	onlyGo, err := box.SearchTextAdvanced("", "TODO", 10, false, "**/*.go")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(onlyGo, "b.md") || !strings.Contains(onlyGo, "a.go") {
		t.Fatalf("include 应只保留 .go: %s", onlyGo)
	}
	regexHits, err := box.SearchTextAdvanced("", `func\s+Add\w+`, 10, true, "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(regexHits, "a.go:1") {
		t.Fatalf("正则应命中函数定义: %s", regexHits)
	}
}

func TestApplyEditsMultiFileAtomic(t *testing.T) {
	box := NewSandbox(t.TempDir(), 10, true)
	if err := box.ensure(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := box.WriteText("life/notes/a.go", "package a\nvar X = 1\n", false); err != nil {
		t.Fatal(err)
	}
	if _, _, err := box.WriteText("life/notes/b.go", "package b\nvar Y = 2\n", false); err != nil {
		t.Fatal(err)
	}
	out, err := box.ApplyEdits([]EditOp{
		{Path: "life/notes/a.go", OldText: "var X = 1", NewText: "var X = 10"},
		{Path: "life/notes/b.go", OldText: "var Y = 2", NewText: "var Y = 20"},
		{Path: "life/notes/b.go", OldText: "package b", NewText: "package bee"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "3 处") || !strings.Contains(out, "2 个文件") {
		t.Fatalf("汇总不对: %s", out)
	}
	a, _ := box.ReadText("life/notes/a.go", 1000)
	b, _ := box.ReadText("life/notes/b.go", 1000)
	if !strings.Contains(a, "var X = 10") || !strings.Contains(b, "var Y = 20") || !strings.Contains(b, "package bee") {
		t.Fatalf("两个文件都该被改: a=%q b=%q", a, b)
	}
}

func TestApplyEditsFailsAtomically(t *testing.T) {
	box := NewSandbox(t.TempDir(), 10, true)
	if err := box.ensure(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := box.WriteText("life/notes/a.go", "package a\nvar X = 1\n", false); err != nil {
		t.Fatal(err)
	}
	if _, _, err := box.WriteText("life/notes/b.go", "package b\n", false); err != nil {
		t.Fatal(err)
	}
	// 第二条找不到原文：第一条也不能落盘。
	if _, err := box.ApplyEdits([]EditOp{
		{Path: "life/notes/a.go", OldText: "var X = 1", NewText: "var X = 10"},
		{Path: "life/notes/b.go", OldText: "var Missing = 3", NewText: "x"},
	}); err == nil {
		t.Fatal("有一条替换不成立时应该整体失败")
	}
	a, _ := box.ReadText("life/notes/a.go", 1000)
	if strings.Contains(a, "var X = 10") {
		t.Fatal("整体失败时不该留下改了一半的文件")
	}
	// 同一文件里重复出现且没开 replace_all：应当拒绝。
	if _, err := box.ApplyEdits([]EditOp{
		{Path: "life/notes/a.go", OldText: "a", NewText: "b"},
	}); err == nil {
		t.Fatal("重复匹配且没开 replace_all 时应拒绝")
	}
}

func TestReadImageAcceptsPngRejectsText(t *testing.T) {
	box := NewSandbox(t.TempDir(), 10, true)
	if err := box.ensure(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := box.WriteText("life/notes/a.md", "文本", false); err != nil {
		t.Fatal(err)
	}
	abs, err := box.Resolve("life/notes/pic.png")
	if err != nil {
		t.Fatal(err)
	}
	data := []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}
	if err := os.WriteFile(abs, data, 0o644); err != nil {
		t.Fatal(err)
	}
	got, name, err := box.ReadImage("life/notes/pic.png")
	if err != nil || name != "pic.png" || len(got) != len(data) {
		t.Fatalf("图片应能读到: name=%q len=%d err=%v", name, len(got), err)
	}
	if _, _, err := box.ReadImage("life/notes/a.md"); err == nil {
		t.Fatal("文本文件不该当图片读")
	}
}

func TestReadImageToolUsesVision(t *testing.T) {
	box := NewSandbox(t.TempDir(), 10, true)
	if err := box.ensure(); err != nil {
		t.Fatal(err)
	}
	abs, err := box.Resolve("life/notes/pic.png")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(abs, []byte{0x89, 'P', 'N', 'G'}, 0o644); err != nil {
		t.Fatal(err)
	}
	call := llm.ToolCall{Function: llm.ToolCallFunction{Name: "read_image", Arguments: `{"path":"life/notes/pic.png"}`}}
	r := &WorkRunner{vision: func(data []byte) (string, error) { return "一只橘猫趴在键盘上", nil }}
	out, ok := r.execTool(context.Background(), call, box)
	if !ok || !strings.Contains(out, "橘猫") {
		t.Fatalf("应返回视觉描述: ok=%v out=%s", ok, out)
	}
	// 没注入视觉模型：明确失败，而不是返回空描述。
	if out, ok := (&WorkRunner{}).execTool(context.Background(), call, box); ok {
		t.Fatalf("没有视觉模型时应失败: %s", out)
	}
}

func TestSendGroupMessageUsesTaskGroup(t *testing.T) {
	box := NewSandbox(t.TempDir(), 10, true)
	var gotGroup, gotText string
	r := &WorkRunner{sendText: func(g, txt string) error {
		gotGroup, gotText = g, txt
		return nil
	}}
	ctx := withTaskGroup(context.Background(), "12345")
	call := llm.ToolCall{Function: llm.ToolCallFunction{
		Name:      "send_group_message",
		Arguments: `{"text":"计划是把 a.go 的 X 改成 10，同意吗"}`,
	}}
	out, ok := r.execTool(ctx, call, box)
	if !ok || gotGroup != "12345" || !strings.Contains(gotText, "同意吗") {
		t.Fatalf("应发到任务来源群: ok=%v group=%q text=%q out=%s", ok, gotGroup, gotText, out)
	}
	// 没有来源群：拒绝，不能凭空挑一个群发。
	if out, ok := r.execTool(context.Background(), call, box); ok {
		t.Fatalf("没有来源群时应拒绝: %s", out)
	}
	// 本地私聊任务：来源是 local:<uid>，不是群号，不能发出去。
	if out, ok := r.execTool(withTaskGroup(context.Background(), "local:local_user"), call, box); ok {
		t.Fatalf("本地私聊任务不应发群消息: %s", out)
	}
	if gotGroup == "local:local_user" {
		t.Fatal("本地私聊任务不应触发发送")
	}
	// 没有发送通道：拒绝。
	if out, ok := (&WorkRunner{}).execTool(ctx, call, box); ok {
		t.Fatalf("没有发送通道时应拒绝: %s", out)
	}
}

func TestRunShellCommandRejectsOutsideDir(t *testing.T) {
	box := NewSandbox(t.TempDir(), 10, true)
	if err := box.ensure(); err != nil {
		t.Fatal(err)
	}
	if _, err := runShellCommandIn(context.Background(), box, "../outside", "echo hi", time.Second); err == nil {
		t.Fatal("越界的工作目录应被拒绝")
	}
	if _, err := runShellCommandIn(context.Background(), box, "not-exists", "echo hi", time.Second); err == nil {
		t.Fatal("不存在的工作目录应被拒绝")
	}
}

func TestTerminalOpenReadClose(t *testing.T) {
	box := NewSandbox(t.TempDir(), 10, true)
	if err := box.ensure(); err != nil {
		t.Fatal(err)
	}
	m := newTerminalManager()
	// 越界的起始目录必须先被拒绝，不能起进程。
	if _, err := m.open(box, "echo hi", "../outside", ""); err == nil {
		t.Fatal("越界的工作目录应被拒绝")
	}
	id, err := m.open(box, "echo terminal-ok", "", "test")
	if err != nil {
		t.Skipf("这台机器起不了后台终端: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	out := ""
	for time.Now().Before(deadline) {
		out, _ = m.read(id, 50)
		if strings.Contains(out, "terminal-ok") {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !strings.Contains(out, "terminal-ok") {
		t.Fatalf("没读到后台输出: %s", out)
	}
	if err := m.close(id); err != nil {
		t.Fatal(err)
	}
	if _, err := m.read(id, 10); err == nil {
		t.Fatal("关闭后不该还能读")
	}
}

func TestReadTextLinesReportsRemaining(t *testing.T) {
	box := NewSandbox(t.TempDir(), 10, true)
	if err := box.ensure(); err != nil {
		t.Fatal(err)
	}
	content := strings.Repeat("这一行是测试内容，用来把文件撑长一点。\n", 300)
	if _, _, err := box.WriteText("life/notes/long.md", content, false); err != nil {
		t.Fatal(err)
	}
	out, err := box.ReadTextLines("life/notes/long.md", 200)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "后面还有") || !strings.Contains(out, "start_line=") {
		t.Fatalf("截断时必须告诉模型还剩多少行、怎么接着读: %s", out)
	}
	if n := len([]rune(out)); n > 260 {
		t.Fatalf("返回长度应按字数受控，got %d", n)
	}
}
