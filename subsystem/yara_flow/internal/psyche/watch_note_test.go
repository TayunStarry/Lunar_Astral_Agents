package psyche

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSaveWatchNoteWritesNoteAndTranscript(t *testing.T) {
	box := NewSandbox(t.TempDir(), 10, true)
	w := &Watcher{lifeSandbox: box, learnNotes: true}
	info := &VideoInfo{
		BVID: "BV1abc123456", Title: "怎么拆任务", OwnerName: "UP",
		URL: "https://www.bilibili.com/video/BV1abc123456",
	}
	sum := &Summary{
		Summary: "讲的是任务拆分。", Feeling: "可以试试。",
		Tags: []string{"方法"}, KeyPoints: []string{"拆成小块"},
		NoteTitle: "拆任务的方法",
		Note:      "## 步骤\n1. 先列清单\n2. 一次只做一块",
	}
	mat := watchMaterial{Subtitles: &SubtitleTrack{LAN: "ai-zh", Lines: []SubtitleLine{
		{From: 1, To: 3, Text: "今天讲任务拆分"},
	}}}

	got := w.saveWatchNote(info, mat, sum)
	if got == "" {
		t.Fatal("应写出笔记路径")
	}
	noteAbs := filepath.Join(box.home, filepath.FromSlash(got))
	data, err := os.ReadFile(noteAbs)
	if err != nil {
		t.Fatalf("读不到笔记: %v", err)
	}
	text := string(data)
	for _, want := range []string{"## 学习笔记", "1. 先列清单", "讲的是任务拆分", "台词原文"} {
		if !strings.Contains(text, want) {
			t.Fatalf("笔记缺少 %q:\n%s", want, text)
		}
	}

	subsAbs := filepath.Join(filepath.Dir(noteAbs), strings.TrimSuffix(filepath.Base(noteAbs), ".md")+"-字幕.md")
	if data, err := os.ReadFile(subsAbs); err != nil {
		t.Fatalf("应写出字幕原文: %v", err)
	} else if !strings.Contains(string(data), "[00:01] 今天讲任务拆分") {
		t.Fatalf("字幕原文缺少时间轴:\n%s", data)
	}
}

func TestSaveWatchNoteFallsBackToSummaryWhenModelMissesNote(t *testing.T) {
	box := NewSandbox(t.TempDir(), 10, true)
	w := &Watcher{lifeSandbox: box, learnNotes: true}
	info := &VideoInfo{BVID: "BV1fallback01", Title: "没有 note 的视频"}
	sum := &Summary{Summary: "这期讲了三个重点。", Feeling: "还行。", KeyPoints: []string{"重点一", "重点二"}}
	mat := watchMaterial{Subtitles: &SubtitleTrack{Lines: []SubtitleLine{{From: 1, Text: "台词"}}}}
	got := w.saveWatchNote(info, mat, sum)
	if got == "" {
		t.Fatal("被要求学习时，模型漏写 note 也应该兜底写出文档")
	}
	data, err := os.ReadFile(filepath.Join(box.home, filepath.FromSlash(got)))
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, want := range []string{"## 学习笔记", "这期讲了三个重点", "- 重点一", "- 重点二"} {
		if !strings.Contains(text, want) {
			t.Fatalf("兜底笔记缺少 %q:\n%s", want, text)
		}
	}
}

func TestSaveWatchNoteSkipsEmptyNoteAndDisabled(t *testing.T) {
	box := NewSandbox(t.TempDir(), 10, true)
	w := &Watcher{lifeSandbox: box, learnNotes: true}
	info := &VideoInfo{BVID: "BV1abc123456", Title: "随手刷的视频"}
	if got := w.saveWatchNote(info, watchMaterial{}, &Summary{Summary: "看过了。"}); got != "" {
		t.Fatalf("没有 note 不该写文件，got %q", got)
	}
	mat := watchMaterial{Subtitles: &SubtitleTrack{Lines: []SubtitleLine{{From: 1, Text: "台词"}}}}
	w.learnNotes = false
	if got := w.saveWatchNote(info, mat, &Summary{Note: "有内容"}); got != "" {
		t.Fatalf("关掉 learn_notes 后不该写文件，got %q", got)
	}
	// 没有字幕/画面时，不把标题+评论硬写成"学习笔记"。
	if got := (&Watcher{lifeSandbox: box, learnNotes: true}).saveWatchNote(info, watchMaterial{}, &Summary{Note: "有内容"}); got != "" {
		t.Fatalf("没有真实素材时不该写文件，got %q", got)
	}
	// 家目录沙箱不可写（terminal=false）时也不应 panic。
	box.terminal = false
	if got := (&Watcher{lifeSandbox: box, learnNotes: true}).saveWatchNote(info, mat, &Summary{Note: "有内容"}); got != "" {
		t.Fatalf("沙箱不可写时应跳过，got %q", got)
	}
}

func TestNoteFilePartKeepsReadableChinese(t *testing.T) {
	if got := noteFilePart("怎么/拆:任务？", 20); got != "怎么拆任务" {
		t.Fatalf("应去掉文件名非法字符，got %q", got)
	}
}
