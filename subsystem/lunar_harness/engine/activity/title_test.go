package activity

// title_test.go 统一运行时标题的模板、回退与长度边界。

import (
	"strings"
	"testing"
)

func TestTitleFormats(t *testing.T) {
	cases := []struct {
		name string
		got  string
		want string
	}{
		{
			name: "观看",
			got:  WatchTitle("雨夜旧书店"),
			want: "月华刚刚观看了《雨夜旧书店》的内容，不记得了就回忆一下",
		},
		{
			name: "回复",
			got:  ReplyTitle("雨夜旧书店", "小A"),
			want: "月华刚刚回复了《雨夜旧书店》的小A的消息，不记得了就回忆一下",
		},
		{
			name: "创作",
			got:  CreateTitle("雨夜旧书店", DetailWrite),
			want: "月华刚刚创作了《雨夜旧书店》的编写，不记得了就回忆一下",
		},
		{
			name: "演绎",
			got:  PerformTitle("雨夜旧书店", DetailRefine),
			want: "月华刚刚演绎了《雨夜旧书店》的完善，不记得了就回忆一下",
		},
	}
	for _, item := range cases {
		if item.got != item.want {
			t.Fatalf("%s 标题不符\n期望: %s\n实际: %s", item.name, item.want, item.got)
		}
	}
}

func TestTitleFallbacks(t *testing.T) {
	if got := WatchTitle("  "); got != "月华刚刚观看了《这段视频》的内容，不记得了就回忆一下" {
		t.Fatalf("空对象回退不符: %s", got)
	}
	if got := ReplyTitle("某条动态", " "); got != "月华刚刚回复了《某条动态》的这位用户的消息，不记得了就回忆一下" {
		t.Fatalf("空用户回退不符: %s", got)
	}
	if got := CreateTitle("", ""); got != "月华刚刚创作了《这次作品》的内容，不记得了就回忆一下" {
		t.Fatalf("创作回退不符: %s", got)
	}
	if got := PerformTitle("", ""); got != "月华刚刚演绎了《这段故事》的内容，不记得了就回忆一下" {
		t.Fatalf("演绎回退不符: %s", got)
	}
}

func TestTitleTruncatesSubjectNotSuffix(t *testing.T) {
	got := WatchTitle(strings.Repeat("长", subjectMaxRunes+10))
	if !strings.HasSuffix(got, titleSuffix) {
		t.Fatalf("模板后缀不能被截掉: %s", got)
	}
	if !strings.Contains(got, "…") {
		t.Fatalf("超长对象应带省略号: %s", got)
	}
	if runeLen(got) > 80 {
		t.Fatalf("标题超出状态字段上限: %d", runeLen(got))
	}
}

func runeLen(text string) int {
	return len([]rune(text))
}
