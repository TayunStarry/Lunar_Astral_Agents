package psyche

import (
	"strings"
	"testing"
	"time"
)

func TestLifeStateLineActiveMusic(t *testing.T) {
	got := lifeStateLine(State{ActivityKind: "music", ActivityTitle: "一半一半 - Top Barry"}, time.Now())
	if !strings.Contains(got, "在听歌") || !strings.Contains(got, "一半一半") {
		t.Fatalf("正在听歌的状态行不对: %q", got)
	}
	if len([]rune(got)) > 40 {
		t.Fatalf("状态行太长: %d 字", len([]rune(got)))
	}
}

func TestLifeStateLineRecentByKind(t *testing.T) {
	now := time.Now()
	cases := map[string]string{
		"music":      "听了",
		"bilibili":   "看完了视频",
		"web":        "看完了网页",
		"web_search": "查了",
		"file":       "弄完了",
	}
	for kind, want := range cases {
		st := State{
			RecentKind: kind, RecentTitle: "某个东西", RecentAt: now.Add(-10 * time.Minute).Unix(),
		}
		got := lifeStateLine(st, now)
		if !strings.Contains(got, want) || !strings.Contains(got, "某个东西") {
			t.Fatalf("%s 的最近状态行不对: %q", kind, got)
		}
	}
}

func TestLifeStateLineEmptyWhenNothing(t *testing.T) {
	if got := lifeStateLine(State{}, time.Now()); got != "" {
		t.Fatalf("没有活动时不该注入: %q", got)
	}
	// 超过 2 小时的最近活动也不再算"刚刚"。
	old := State{
		RecentKind: "music", RecentTitle: "老歌",
		RecentAt: time.Now().Add(-3 * time.Hour).Unix(),
	}
	if got := lifeStateLine(old, time.Now()); got != "" {
		t.Fatalf("过期的最近活动不该注入: %q", got)
	}
}

func TestLifeStateLineIgnoresFailedRecent(t *testing.T) {
	now := time.Now()
	st := State{
		RecentKind: "music", RecentTitle: "失败的那首",
		RecentAt:  now.Add(-5 * time.Minute).Unix(),
		LastError: "网络错误",
		UpdatedAt: now.Unix(),
	}
	if got := lifeStateLine(st, now); got != "" {
		t.Fatalf("失败后不该拿旧结果冒充刚刚: %q", got)
	}
}

func TestStatusContextReadsStore(t *testing.T) {
	st := newTestStore(t, true)
	if err := st.BeginActivity("music", "一半一半 - Top Barry", 0); err != nil {
		t.Fatal(err)
	}
	w := &Watcher{store: st}
	got := w.StatusContext()
	if !strings.Contains(got, "在听歌") || !strings.Contains(got, "一半一半") {
		t.Fatalf("StatusContext = %q", got)
	}
}
