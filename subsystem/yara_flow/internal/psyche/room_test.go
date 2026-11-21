package psyche

import (
	"strings"
	"testing"
	"time"
)

func TestRoomSnapshotShowsLastBlocked(t *testing.T) {
	st := newTestStore(t, true)
	box := NewSandbox(t.TempDir(), 10, true)
	w := &Watcher{store: st, lifeSandbox: box}

	w.noteActionBlocked("愿望 #6 已经暂停，这次不派任务。想继续先用 wish 动作 resume，不想做就 drop，别重复派同一个任务。")
	got := w.roomSnapshot()
	if !strings.Contains(got, "上一轮想做但被拦住了") {
		t.Fatalf("房间现状应告诉模型上一轮被拦过:\n%s", got)
	}
	if !strings.Contains(got, "resume") {
		t.Fatalf("愿望暂停时应给出 resume 这个下一步:\n%s", got)
	}

	// 真做成一件别的事以后，旧提示要清掉，不能一直背着。
	w.clearLastBlocked()
	if strings.Contains(w.roomSnapshot(), "上一轮想做但被拦住了") {
		t.Fatal("成功后应清掉被拦提示")
	}
}

func TestLastBlockedHintExpires(t *testing.T) {
	w := &Watcher{}
	w.stateMu.Lock()
	w.lastBlocked = "旧的拦截"
	w.lastBlockedAt = 1
	w.stateMu.Unlock()
	if got := w.lastBlockedHint(time.Now()); got != "" {
		t.Fatalf("超过 6 小时的拦截提示不该再出现，got %q", got)
	}
}
