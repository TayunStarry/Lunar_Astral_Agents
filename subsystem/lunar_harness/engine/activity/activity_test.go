package activity

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"LunarSubsystem/LunarHarness/engine/config"
)

// resetActivity 隔离测试：临时 LocalDir + 清空内存状态（模拟冷启动）。
func resetActivity(t *testing.T) {
	t.Helper()
	oldDir := config.LocalDir
	config.LocalDir = t.TempDir()
	mu.Lock()
	state = State{}
	loaded = false
	mu.Unlock()
	t.Cleanup(func() {
		config.LocalDir = oldDir
		mu.Lock()
		state = State{}
		loaded = false
		mu.Unlock()
	})
}

func TestEmptyWhenUnset(t *testing.T) {
	resetActivity(t)
	if entries := Entries(); len(entries) != 0 {
		t.Fatalf("未设置时应没有活动条目，实际 %+v", entries)
	}
	if line := Line(); line != "" {
		t.Fatalf("未设置时 Line 应为空，实际 %q", line)
	}
}

func TestSetKeepsEventTypesSeparate(t *testing.T) {
	resetActivity(t)
	Set(KindWatch, "  刚看完一集  ")
	Set(KindForum, "刚回复了一条帖子")
	Set(KindWatch, "刚看完第二集")

	entries := Entries()
	if len(entries) != 2 {
		t.Fatalf("两个事件类型应各保留一条，实际 %+v", entries)
	}
	if entries[0].Kind != KindWatch || entries[0].Text != "刚看完第二集" {
		t.Fatalf("同类型再次写入应只更新自己，实际 %+v", entries[0])
	}
	if entries[1].Kind != KindForum || entries[1].Text != "刚回复了一条帖子" {
		t.Fatalf("其它事件类型不应被顶替，实际 %+v", entries[1])
	}
	if entries[0].Label != "看视频" || entries[1].Label != "逛论坛" {
		t.Fatalf("条目应带中文类型名，实际 %+v", entries)
	}
	if line := Line(); !strings.Contains(line, "看视频：刚看完第二集") ||
		!strings.Contains(line, "逛论坛：刚回复了一条帖子") {
		t.Fatalf("多行排版不正确: %q", line)
	}
}

func TestClearRemovesOnlyOneKind(t *testing.T) {
	resetActivity(t)
	Set(KindWatch, "看视频")
	Set(KindForum, "逛论坛")
	Clear(KindWatch)
	entries := Entries()
	if len(entries) != 1 || entries[0].Kind != KindForum {
		t.Fatalf("Clear 只应删除指定类型，实际 %+v", entries)
	}
}

func TestPersistsAcrossRestart(t *testing.T) {
	resetActivity(t)
	Set(KindCreative, "写完了第一章")
	// 模拟进程重启：只清内存，保留 LocalDir 下的状态文件。
	mu.Lock()
	state = State{}
	loaded = false
	mu.Unlock()
	entries := Entries()
	if len(entries) != 1 || entries[0].Kind != KindCreative || entries[0].Text != "写完了第一章" {
		t.Fatalf("重启后应读到上次的值，实际 %+v", entries)
	}
}

func TestDailyResetClearsPreviousDay(t *testing.T) {
	resetActivity(t)
	Set(KindWatch, "昨天看的")
	mu.Lock()
	state.Date = time.Now().AddDate(0, 0, -1).Format(dayLayout)
	saveLocked()
	mu.Unlock()
	if entries := Entries(); len(entries) != 0 {
		t.Fatalf("跨自然日应清空条目，实际 %+v", entries)
	}
}

func TestConcurrentSetAndEntries(t *testing.T) {
	resetActivity(t)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(2)
		go func(index int) {
			defer wg.Done()
			for round := 0; round < 10; round++ {
				Set(fmt.Sprintf("kind-%d", index), fmt.Sprintf("并发活动-%d-%d", index, round))
			}
		}(i)
		go func() {
			defer wg.Done()
			for round := 0; round < 50; round++ {
				for _, entry := range Entries() {
					if entry.Text == "" {
						t.Errorf("并发读取不应得到空描述")
						return
					}
				}
			}
		}()
	}
	wg.Wait()
	if len(Entries()) == 0 {
		t.Fatal("并发写入后状态不应为空")
	}
}
