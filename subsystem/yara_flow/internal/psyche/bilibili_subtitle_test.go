package psyche

import (
	"context"
	"strings"
	"testing"

	"YaraFlow/internal/config"
)

func TestPickSubtitlePrefersAIChinese(t *testing.T) {
	items := []biliSubtitleItem{
		{LAN: "en", LANDoc: "English", SubtitleURL: "//example.com/en.json"},
		{LAN: "zh-CN", LANDoc: "中文", SubtitleURL: "//example.com/zh.json"},
		{LAN: "ai-zh", LANDoc: "AI 中文", SubtitleURL: "//example.com/ai.json"},
	}
	got := pickSubtitle(items)
	if got == nil || got.LAN != "ai-zh" {
		t.Fatalf("应优先 AI 中文字幕，got %+v", got)
	}
	if got := pickSubtitle(nil); got != nil {
		t.Fatalf("空轨道应返回 nil，got %+v", got)
	}
}

func TestSubtitleTimelineSamplesAcrossWholeVideo(t *testing.T) {
	track := &SubtitleTrack{Lines: []SubtitleLine{
		{From: 0, To: 3, Text: "开头一句"},
		{From: 60, To: 63, Text: "中段一句"},
		{From: 180, To: 183, Text: "结尾一句"},
	}}
	out := subtitleTimeline(track, 1000)
	for _, want := range []string{"[00:00] 开头一句", "[01:00] 中段一句", "[03:00] 结尾一句"} {
		if !strings.Contains(out, want) {
			t.Fatalf("字幕时间轴缺少 %q:\n%s", want, out)
		}
	}
	if subtitleTimeline(nil, 1000) != "" {
		t.Fatal("没有字幕时应返回空串")
	}
}

func TestSubtitleAtFindsCurrentLine(t *testing.T) {
	track := &SubtitleTrack{Lines: []SubtitleLine{
		{From: 0, To: 2, Text: "a"},
		{From: 10, To: 12, Text: "b"},
	}}
	if got := subtitleAt(track, 11); got != "b" {
		t.Fatalf("应命中 b，got %q", got)
	}
	if got := subtitleAt(track, 5); got != "a" {
		t.Fatalf("时间点落在空档应回退到上一条，got %q", got)
	}
	if got := subtitleAt(nil, 5); got != "" {
		t.Fatalf("没有字幕轨道应返回空串，got %q", got)
	}
}

func TestSummarizeWatchWithoutNoteDoesNotAskForNote(t *testing.T) {
	f := &thinkLLM{reply: `{"summary":"看过了。","feeling":"还行。","tags":["生活"],"key_points":["一个片段"]}`}
	s := NewSummarizer(f)
	_, _, err := s.SummarizeWatch(context.Background(),
		&VideoInfo{Title: "一个视频", OwnerName: "UP", Duration: 60},
		watchMaterial{Subtitles: &SubtitleTrack{LAN: "ai-zh", Lines: []SubtitleLine{{From: 1, To: 2, Text: "台词"}}}},
		SelfCard{}, nil, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(f.last[0].Content, "note_title") {
		t.Fatalf("没要求学习时不该让模型写笔记:\n%s", f.last[0].Content)
	}
}

func TestSummarizeWatchUsesSubtitlesAndAsksForNote(t *testing.T) {
	old := config.AppConfig.Personality.BaseIdentity
	config.AppConfig.Personality.BaseIdentity = "你是语瞳，喜欢把学到的东西记下来。"
	defer func() { config.AppConfig.Personality.BaseIdentity = old }()

	f := &thinkLLM{reply: `{"summary":"这期讲了怎么把一件事拆成小块做。","feeling":"先记下来，回头试试。","tags":["方法"],"key_points":["拆成小块"],"note_title":"拆任务的方法","note":"## 步骤\n1. 先列清单\n2. 一次只做一块"}`}
	s := NewSummarizer(f)
	sum, tokens, err := s.SummarizeWatch(context.Background(),
		&VideoInfo{Title: "一个教程视频", OwnerName: "UP", Duration: 120},
		watchMaterial{
			Subtitles: &SubtitleTrack{LAN: "ai-zh", LANDoc: "AI 中文", Lines: []SubtitleLine{
				{From: 1, To: 3, Text: "今天讲任务拆分"},
				{From: 60, To: 63, Text: "一次只做一小块"},
			}},
			Danmaku: []DanmakuItem{{TimeSec: 61, Text: "这个有用"}, {TimeSec: 61, Text: "这个有用"}},
		}, SelfCard{}, nil, false, true)
	if err != nil {
		t.Fatal(err)
	}
	if sum.Note == "" || sum.NoteTitle != "拆任务的方法" {
		t.Fatalf("应解析出笔记: %+v", sum)
	}
	if tokens != 15 {
		t.Fatalf("token 应累加，got %d", tokens)
	}
	if len(f.last) < 2 {
		t.Fatal("应调用模型")
	}
	user := f.last[1].Content
	if !strings.Contains(user, "官方字幕") || !strings.Contains(user, "今天讲任务拆分") {
		t.Fatalf("看片提示应带字幕原文:\n%s", user)
	}
	if !strings.Contains(f.last[0].Content, "note_title") {
		t.Fatalf("允许写笔记时 schema 应包含 note_title:\n%s", f.last[0].Content)
	}
}
