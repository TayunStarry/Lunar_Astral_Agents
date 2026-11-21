package psyche

import "testing"

func TestParseBVID(t *testing.T) {
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"BV1Qpa86DErX", "BV1Qpa86DErX", true},
		{"https://www.bilibili.com/video/BV1Qpa86DErX/?spm_id_from=333.337", "BV1Qpa86DErX", true},
		{"https://b23.tv/BV1Qpa86DErX", "BV1Qpa86DErX", true},
		{"  bv1qpa86derx  ", "bv1qpa86derx", true},
		{"https://example.com/BV1Qpa86DErX", "BV1Qpa86DErX", true},
		{"没有 BV 号", "", false},
	}
	for _, c := range cases {
		got, ok := ParseBVID(c.in)
		if ok != c.ok || got != c.want {
			t.Fatalf("ParseBVID(%q) = (%q,%v), want (%q,%v)", c.in, got, ok, c.want, c.ok)
		}
	}
}

func TestSafeCategory(t *testing.T) {
	safe := []string{"动画", "音乐", "游戏", "知识", "生活", "美食", "科技", "数码", "科学科普"}
	for _, s := range safe {
		if !safeCategory(s) {
			t.Fatalf("safeCategory(%q) = false, want true", s)
		}
	}
	for _, s := range []string{"", "政治", "新闻"} {
		if safeCategory(s) {
			t.Fatalf("safeCategory(%q) = true, want false", s)
		}
	}
}

func TestVideoInterestHitsAndJunkFilter(t *testing.T) {
	v := VideoInfo{Title: "一个关于猫咪的科技视频", TName: "科技", Desc: "猫咪和机器人"}
	if got := videoInterestHits(v, []string{"猫咪", "科技", "音乐"}); got != 2 {
		t.Fatalf("兴趣命中数 = %d, want 2", got)
	}
	junk := VideoInfo{BVID: "BVjunk", Title: "无人问津", View: 10, Danmaku: 0, Duration: 100}
	good := VideoInfo{BVID: "BVgood", Title: "猫咪科技", View: 1000, Danmaku: 50, Duration: 100}
	for i := 0; i < 20; i++ {
		pick := pickScoredVideo([]VideoInfo{junk, good}, []string{"猫咪"})
		if pick == nil || pick.BVID != "BVgood" {
			t.Fatalf("碎屑候选不该被选中: %+v", pick)
		}
	}
}

func TestPlayInfoPreferredStreams(t *testing.T) {
	info := &PlayInfo{
		Videos: []PlayStream{
			{BaseURL: "hevc", Bandwidth: 100, Codecs: "hvc1.1.6.L120.90"},
			{BaseURL: "avc-hd", Bandwidth: 900, Codecs: "avc1.640033"},
			{BaseURL: "avc-low", Bandwidth: 300, Codecs: "avc1.640033"},
		},
		Audios: []PlayStream{
			{BaseURL: "a-high", Bandwidth: 900},
			{BaseURL: "a-low", Bandwidth: 100},
		},
	}
	if v := info.PreferredVideo(); v == nil || v.BaseURL != "avc-low" {
		t.Fatalf("应选最低码率的 avc 流: %+v", v)
	}
	if a := info.PreferredAudio(); a == nil || a.BaseURL != "a-low" {
		t.Fatalf("应选最低码率的音频流: %+v", a)
	}
	if (*PlayInfo)(nil).PreferredVideo() != nil {
		t.Fatal("空 playinfo 应返回 nil")
	}
}

func TestMediaAssetURL(t *testing.T) {
	a := &MediaAsset{RelPath: "psyche/x.mp4"}
	if got := a.URL(); got != "file://psyche/x.mp4" {
		t.Fatalf("URL = %q", got)
	}
	if (*MediaAsset)(nil).URL() != "" {
		t.Fatal("nil asset URL 应为空")
	}
	if got := safeMediaName("BV1pGnn67EC2/../坏名字"); got != "BV1pGnn67EC2" {
		t.Fatalf("safeMediaName 没有清掉非法字符: %q", got)
	}
}

func TestCommentHidden(t *testing.T) {
	cases := []struct {
		state  int
		attr   int64
		hidden bool
	}{
		{0, 0, false},           // 正常公开
		{17, 0, true},           // 阿瓦隆仅自己可见
		{0, 274877906944, true}, // 风控隐藏位（实测值）
		{0, 1 << 27, false},     // 带图等其他属性位不算隐藏
		{17, 1 << 27, true},
	}
	for _, c := range cases {
		if got := commentHidden(c.state, c.attr); got != c.hidden {
			t.Fatalf("commentHidden(%d,%d) = %v, want %v", c.state, c.attr, got, c.hidden)
		}
	}
}
