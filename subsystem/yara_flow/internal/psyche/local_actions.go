package psyche

import (
	"context"
	"fmt"
	"strings"
)

// 这些方法是本地聊天“本体”触发心灵活动的入口：复用已有的看视频/听歌/思考/写日记能力，
// 只把结果整理成一段可读文本返回，不另外设计一套心灵流程。

// WatchForLocal 看一个视频（空输入=随机），返回观后摘要。
func (w *Watcher) WatchForLocal(ctx context.Context, input string, random bool) (string, error) {
	result, err := w.Watch(ctx, input, random)
	if err != nil {
		return "", err
	}
	if result == nil {
		return "", fmt.Errorf("没有返回观看结果")
	}
	part := strings.TrimSpace(result.Video.Title)
	if part == "" {
		part = "一个视频"
	}
	if s := strings.TrimSpace(result.Summary.Summary); s != "" {
		part += "：" + cleanText(s, 220)
	}
	if f := strings.TrimSpace(result.Summary.Feeling); f != "" {
		part += "；感受：" + cleanText(f, 80)
	}
	return part, nil
}

// ListenForLocal 听一首歌（空输入=随机），返回听后感。
func (w *Watcher) ListenForLocal(ctx context.Context, input string, random bool) (string, error) {
	result, err := w.ListenMusic(ctx, input, random)
	if err != nil {
		return "", err
	}
	if result == nil {
		return "", fmt.Errorf("没有返回听歌结果")
	}
	name := strings.TrimSpace(result.Song.Name)
	if name == "" {
		name = "一首歌"
	}
	if artist := strings.TrimSpace(result.Song.Artist); artist != "" {
		name += "（" + artist + "）"
	}
	if s := strings.TrimSpace(result.Summary.Summary); s != "" {
		name += "：" + cleanText(s, 220)
	}
	if f := strings.TrimSpace(result.Summary.Feeling); f != "" {
		name += "；感受：" + cleanText(f, 80)
	}
	return name, nil
}

// ThinkForLocal 现在想一次，返回刚冒出的念头和接下来想做什么。
// sourceGroup 是本次本地会话的 scope（local:<session>），派出的办公任务结果据此回投。
func (w *Watcher) ThinkForLocal(ctx context.Context, sourceGroup string) (string, error) {
	result, err := w.ThinkNow(ctx, ThinkTrigger{Manual: true, RelaxThrottle: true, SourceGroup: sourceGroup})
	if err != nil {
		return "", err
	}
	if result == nil {
		return "", fmt.Errorf("没有返回思考结果")
	}
	parts := make([]string, 0, 3)
	if len(result.Thoughts) > 0 {
		parts = append(parts, "念头："+cleanText(strings.Join(result.Thoughts, "；"), 240))
	}
	if intent := strings.TrimSpace(result.Intent); intent != "" {
		parts = append(parts, "接下来："+cleanText(intent, 80))
	}
	if reason := strings.TrimSpace(result.BlockedReason); reason != "" {
		parts = append(parts, "这次没派任务："+cleanText(reason, 160))
	}
	if len(parts) == 0 {
		return "想了一会儿，没有形成明确的念头。", nil
	}
	return strings.Join(parts, "；"), nil
}

// DiaryForLocal 写一篇今天的日记，返回日记摘要。
func (w *Watcher) DiaryForLocal(ctx context.Context, manual bool) (string, error) {
	result, err := w.WriteDiaryNow(ctx, manual)
	if err != nil {
		return "", err
	}
	if result == nil {
		return "", fmt.Errorf("没有返回日记结果")
	}
	day := strings.TrimSpace(result.Diary.Day)
	if day == "" {
		day = "今天"
	}
	body := strings.TrimSpace(result.Diary.Content)
	if body == "" {
		return "写下了" + day + "的日记。", nil
	}
	return day + "的日记：" + cleanText(body, 260), nil
}
