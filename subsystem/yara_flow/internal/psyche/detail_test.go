package psyche

import (
	"testing"
)

func TestParseActDetailNested(t *testing.T) {
	a := Act{
		ID:       1,
		TS:       1700000000,
		Activity: "bilibili",
		OK:       true,
		Result:   `{"video":{"title":"中文已死？","url":"https://www.bilibili.com/video/BV1X"},"summary":{"summary":"聊聊中文表达的变化。","feeling":"有点被戳中。","key_points":["语言在变简单","表达被压缩"]},"note_path":"life/notes/视频笔记/2026-10-29-中文已死-BV1X.md","subtitle_lines":42}`,
	}
	d := parseActDetail(a)
	if d.Title != "中文已死？" || d.URL == "" || d.Summary == "" {
		t.Fatalf("nested parse failed: %+v", d)
	}
	if len(d.KeyPoints) != 2 || d.Feeling != "有点被戳中。" {
		t.Fatalf("nested key points/feeling failed: %+v", d)
	}
	if d.NotePath != "life/notes/视频笔记/2026-10-29-中文已死-BV1X.md" {
		t.Fatalf("note path parse failed: %+v", d)
	}
}

func TestParseActDetailFlat(t *testing.T) {
	a := Act{
		ID:       2,
		TS:       1700000001,
		Activity: "web",
		OK:       true,
		Result:   `{"title":"某篇文章","url":"https://example.com/a","summary":"文章讲了三个要点。","key_points":["要点一","要点二"],"feeling":"挺有用"}`,
	}
	d := parseActDetail(a)
	if d.Title != "某篇文章" || d.Summary == "" || len(d.KeyPoints) != 2 {
		t.Fatalf("flat parse failed: %+v", d)
	}
	if d.Feeling != "挺有用" {
		t.Fatalf("flat feeling failed: %+v", d)
	}
}

func TestRecentDetailsSkipsEmpty(t *testing.T) {
	st := newTestStore(t, true)
	if _, err := st.InsertAct(Act{Activity: "bilibili", Title: "有效的", OK: true,
		Result: `{"summary":{"summary":"有内容"}}`}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.InsertAct(Act{Activity: "bilibili", OK: false, Error: "失败"}); err != nil {
		t.Fatal(err)
	}

	list, err := st.RecentDetails(5)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Title != "有效的" {
		t.Fatalf("empty/failed acts should be skipped: %+v", list)
	}
}
