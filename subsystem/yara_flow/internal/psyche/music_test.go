package psyche

import (
	"strings"
	"testing"
)

func TestCleanLyrics(t *testing.T) {
	raw := `[00:00.000] 作词 : 小 A
[00:01.00]故事的小黄花

[00:05.123]从出生那年就飘着
[00:10.000]纯音乐，请欣赏
[00:12.000]随记忆一直晃到现在`
	lines := cleanLyrics(raw, 10)
	want := []string{"故事的小黄花", "从出生那年就飘着", "随记忆一直晃到现在"}
	if len(lines) != len(want) {
		t.Fatalf("cleanLyrics = %#v, want %#v", lines, want)
	}
	for i := range want {
		if lines[i] != want[i] {
			t.Fatalf("line %d = %q, want %q", i, lines[i], want[i])
		}
	}
}

func TestParseSongID(t *testing.T) {
	cases := []struct {
		in   string
		id   int64
		ok   bool
		desc string
	}{
		{"https://music.163.com/song?id=186016", 186016, true, "普通歌曲链接"},
		{"https://music.163.com/#/song?id=12345", 12345, true, "带 # 的链接"},
		{"186016", 186016, true, "纯数字 id"},
		{"晴天 周杰伦", 0, false, "歌名不是 id"},
		{"https://www.bilibili.com/video/BV1xx", 0, false, "B 站链接不是歌"},
	}
	for _, c := range cases {
		id, ok := parseSongID(c.in)
		if ok != c.ok || id != c.id {
			t.Fatalf("%s: parseSongID(%q) = %d,%v want %d,%v", c.desc, c.in, id, ok, c.id, c.ok)
		}
	}
}

func TestUsefulMusicComment(t *testing.T) {
	if usefulMusicComment("求") {
		t.Fatal("刷屏短评应被过滤")
	}
	if usefulMusicComment("我我我我") {
		t.Fatal("重复字刷屏应被过滤")
	}
	if !usefulMusicComment("高一听的，那时候遇到了孩儿他妈") {
		t.Fatal("正常评论应保留")
	}
}

func TestPickBestSongPrefersOriginal(t *testing.T) {
	songs := []Song{
		{ID: 1, Name: "晴天(深情版)", Artist: "Lucky小爱"},
		{ID: 2, Name: "晴天", Artist: "梦里啥都有"},
		{ID: 3, Name: "晴天 (原唱 周杰伦)", Artist: "RyaVocal"},
	}
	best := pickBestSong(songs, "晴天")
	if best == nil || best.ID != 2 {
		t.Fatalf("应优先歌名完全匹配的版本，got %+v", best)
	}
	best = pickBestSong(songs, "晴天 周杰伦")
	if best == nil || best.ID == 1 {
		t.Fatalf("带歌手的查询不应选深情版，got %+v", best)
	}
}

func TestWbiSignEscapesSpaces(t *testing.T) {
	got := wbiSign("mixin", map[string]string{
		"keyword":     "晴天 周杰伦",
		"search_type": "video",
	})
	if !strings.Contains(got, "keyword=%E6%99%B4%E5%A4%A9%20%E5%91%A8%E6%9D%B0%E4%BC%A6") {
		t.Fatalf("空格应编码成 %%20: %s", got)
	}
	if !strings.Contains(got, "wts=") || !strings.Contains(got, "w_rid=") {
		t.Fatalf("签名参数缺失: %s", got)
	}
	if strings.Index(got, "keyword=") > strings.Index(got, "search_type=") {
		t.Fatalf("参数应按 key 排序: %s", got)
	}
}

func TestMusicTitle(t *testing.T) {
	if got := musicTitle(Song{Name: "晴天", Artist: "周杰伦"}); got != "晴天 - 周杰伦" {
		t.Fatalf("musicTitle = %q", got)
	}
	if got := musicTitle(Song{Name: "晴天"}); got != "晴天" {
		t.Fatalf("musicTitle = %q", got)
	}
}
