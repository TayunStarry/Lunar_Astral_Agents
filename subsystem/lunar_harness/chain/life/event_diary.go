package life

// event_diary.go 日记分支：把最近 24 小时的记忆整理成一篇月华口吻的日记。
//
// 记忆来源是记忆库里的全部用户集合（表情包分区与日记集合自身除外），
// 按集合分组、按时间升序排版后交给日记书写智能体；写出的正文落「月华·日记」。
//
// 约束：
//   - 每天最多 1 次额度（跨自然日清零）；
//   - 距离上次写完不足 24 小时时，既不消耗额度也不编写，直接跳过本次触发。

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"LunarSubsystem/LunarHarness/engine/agentstatus"
	"LunarSubsystem/LunarHarness/engine/console/logger"
	"LunarSubsystem/LunarHarness/engine/memory"
)

type diaryEvent struct{ params eventParams }

func newDiaryEvent() Event { return &diaryEvent{params: paramsOf("diary")} }

func (e *diaryEvent) ID() string       { return "diary" }
func (e *diaryEvent) Weight() int      { return e.params.Weight }
func (e *diaryEvent) DailyQuota() int  { return e.params.Quota }
func (e *diaryEvent) NewRun() EventRun { return &diaryRun{} }

type diaryRun struct {
	activity string
}

func (r *diaryRun) Start(context.Context, Env) error { return nil }

func (r *diaryRun) Next(ctx context.Context, env Env) (EventStep, error) {
	if !memory.Ready() {
		return EventStep{}, skip("记忆库未就绪")
	}
	now := env.Now
	if now.IsZero() {
		now = time.Now()
	}
	material := recentMemoryDigest(now)
	if strings.TrimSpace(material) == "" {
		return EventStep{}, skip("最近 24 小时没有留下记忆")
	}
	agentstatus.Push(agentstatus.Diary)
	defer agentstatus.Clear(agentstatus.Diary)
	text, err := diaryWriteHook(ctx, material)
	if err != nil {
		return EventStep{}, err
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return EventStep{}, skip("这次没能写出日记")
	}
	record := memory.ContextRecord{
		Subject: "《" + now.Format("2006-01-02") + " 的日记》",
		Detail:  text,
	}
	if _, err := memory.StoreUserChatRecord(ctx, memory.GroupDiary, record.String()); err != nil {
		return EventStep{}, fmt.Errorf("写入日记记忆失败: %w", err)
	}
	markDiaryWritten(now)
	r.activity = "刚刚写了一篇日记，把今天记下来了"
	logger.Info(Module, "[日记] 已写入「%s」，正文 %d 字", memory.GroupDiary, len([]rune(text)))
	return EventStep{
		Done:   true,
		Record: r.activity,
		Detail: fmt.Sprintf("日记 %d 字", len([]rune(text))),
	}, nil
}

// ActivityText 返回日记分支自己的具体文案。
func (r *diaryRun) ActivityText() string { return r.activity }

func (r *diaryRun) Snapshot() json.RawMessage { return json.RawMessage("{}") }

func (r *diaryRun) Restore(json.RawMessage) error { return nil }

// diaryDueLocked 距离上次写完日记是否已满 24 小时；调用方需持有 life 锁。
func diaryDueLocked(now time.Time) bool {
	if state.DiaryAt <= 0 {
		return true
	}
	return now.Sub(time.Unix(state.DiaryAt, 0)) >= diaryWindow
}

// markDiaryWritten 记录本次写完日记的时间。
func markDiaryWritten(now time.Time) {
	mu.Lock()
	defer mu.Unlock()
	state.DiaryAt = now.Unix()
	saveStateLocked()
}

// recentMemoryDigest 汇总最近 24 小时的全部用户记忆，按月华自己的集合优先分组排版。
//
// 不做长度截断；表情包分区与日记集合自身不参与汇总，避免把表情描述和旧日记再喂回去。
func recentMemoryDigest(now time.Time) string {
	store := memory.Current()
	if store == nil {
		return ""
	}
	collections, err := store.ListCollections()
	if err != nil {
		logger.Warn(Module, "[日记] 读取记忆集合失败: %v", err)
		return ""
	}
	since := now.Add(-diaryDigestMaxLookback).Unix()
	sort.SliceStable(collections, func(i, j int) bool {
		return collectionRank(collections[i].Name) < collectionRank(collections[j].Name)
	})
	var builder strings.Builder
	for _, collection := range collections {
		name := strings.TrimSpace(collection.Name)
		if name == "" || name == memory.GroupDiary || name == memory.EmojiPartition {
			continue
		}
		records, err := store.CollectionRecords(name)
		if err != nil {
			continue
		}
		lines := make([]string, 0, len(records))
		// CollectionRecords 按时间倒序返回；日记材料按时间正序读起来更自然。
		for index := len(records) - 1; index >= 0; index-- {
			record := records[index]
			if record.Timestamp < since {
				continue
			}
			content := strings.TrimSpace(record.Content)
			if content == "" {
				continue
			}
			lines = append(lines, "- ["+time.Unix(record.Timestamp, 0).Format("01-02 15:04")+"] "+indentDigest(content))
		}
		if len(lines) == 0 {
			continue
		}
		builder.WriteString("## ")
		builder.WriteString(name)
		builder.WriteString("\n\n")
		builder.WriteString(strings.Join(lines, "\n"))
		builder.WriteString("\n\n")
	}
	return strings.TrimSpace(builder.String())
}

// collectionRank 记忆集合的排版顺序：月华自己的链路在前，其余集合按名称排序。
func collectionRank(name string) string {
	switch name {
	case memory.GroupWatch:
		return "0"
	case memory.GroupCreative:
		return "1"
	case memory.GroupStoryboard:
		return "2"
	case memory.GroupForum:
		return "3"
	case memory.UnclassifiedPartition:
		return "9"
	default:
		return "4" + name
	}
}

// indentDigest 多行正文的续行缩进两格，保证 Markdown 列表结构不被撑断。
func indentDigest(content string) string {
	content = strings.ReplaceAll(content, "\r\n", "\n")
	return strings.ReplaceAll(content, "\n", "\n  ")
}
