package psyche

import (
	"testing"
)

func TestLooksLikeDownloadURL(t *testing.T) {
	downloads := []string{
		"https://gzc-download.ftn.qq.com/ftn_handler/abc/?fname=%E8%9B%99%E5%96%B7.zip",
		"https://pan.baidu.com/s/1abc",
		"https://example.com/download/file",
	}
	for _, u := range downloads {
		if !looksLikeDownloadURL(u) {
			t.Fatalf("应识别为下载链接: %s", u)
		}
	}
	if looksLikeDownloadURL("https://www.bilibili.com/video/BV1xx411c7mD") {
		t.Fatal("普通网页不应被当成下载链接")
	}
	if firstWebURL("看看这个 https://gzc-download.ftn.qq.com/ftn_handler/x/?fname=a.zip") != "" {
		t.Fatal("下载链接不应进入待看网页队列")
	}
}

// 心灵派任务时只写了文件名：工单要能回查待看池，把群文件真实链接补上。
func TestResolveTaskLinkedFileMatchesGroupFile(t *testing.T) {
	st := newTestStore(t, true)
	fileURL := "https://gzc-download.ftn.qq.com/ftn_handler/abc/?fname="
	if _, err := st.AddStimulus(Stimulus{
		Kind:    "file_link",
		RefID:   "file:/b4ecbc87-2134-461a-9b5f-c76be483bc0b",
		URL:     fileURL,
		Context: "钛宇星光阁发了文件：004-核心的真相.md",
		GroupID: "262221051",
	}); err != nil {
		t.Fatal(err)
	}
	webURL := "https://example.com/article"
	if _, err := st.AddStimulus(Stimulus{
		Kind:    "web_link",
		RefID:   "url:abc",
		URL:     webURL,
		Context: "某人分享了：一篇有意思的文章",
		GroupID: "g1",
	}); err != nil {
		t.Fatal(err)
	}
	w := &Watcher{store: st}

	if got, name := w.resolveTaskLinkedFile("004-核心的真相.md", "读一下钛宇星光阁发给我的 004-核心的真相.md"); got != fileURL || name != "004-核心的真相.md" {
		t.Fatalf("按文件名应补上群文件链接和文件名，got %q / %q", got, name)
	}
	if got, name := w.resolveTaskLinkedFile("一篇有意思的文章", ""); got != webURL || name != "" {
		t.Fatalf("按标题应补上网页链接，got %q / %q", got, name)
	}
	if got, name := w.resolveTaskLinkedFile("", "读一个根本不存在的文件.md"); got != "" || name != "" {
		t.Fatalf("不存在的文件不应乱配链接，got %q / %q", got, name)
	}
}

// 长文件名会被模型说成"关于 Escape From Tarkov 的文件"：整名匹配不上时，
// 要能按前几个有辨识度的词认出这条群文件，否则工单里没有链接，办公只能报找不到。
func TestResolveTaskLinkedFileMatchesShortenedName(t *testing.T) {
	st := newTestStore(t, true)
	fileURL := "https://gzc-download.ftn.qq.com/ftn_handler/tarkov/?fname="
	fullName := "Escape From Tarkov 2026.11.16 - 22.35.03.09.mp4"
	if _, err := st.AddStimulus(Stimulus{
		Kind:    "file_link",
		RefID:   "file:/74a04ce8-d752-4acc-bb06-7ec5e309b089",
		URL:     fileURL,
		Context: "菜的雅痞的屑无名发了文件：" + fullName,
		GroupID: "974149426",
	}); err != nil {
		t.Fatal(err)
	}
	w := &Watcher{store: st}
	got, name := w.resolveTaskLinkedFile("", "阅读一下菜的雅痞的屑无名发来的关于Escape From Tarkov的文件")
	if got != fileURL || name != fullName {
		t.Fatalf("简写文件名也应回查到群文件，got %q / %q", got, name)
	}
	if got, name := w.resolveTaskLinkedFile("", "聊聊 Escape From 的玩法"); got != "" || name != "" {
		t.Fatalf("只提到一两个词不应乱配，got %q / %q", got, name)
	}
}

func TestWebTitleSkipsMojibake(t *testing.T) {
	title := webTitleFromText("https://example.com/a", "«Í˜vÿÿôA��������\n真正的标题")
	if title != "真正的标题" {
		t.Fatalf("应跳过乱码行，got %q", title)
	}
	if got := webTitleFromText("https://example.com/a", "«Í˜vÿÿôA��������"); got != "example.com" {
		t.Fatalf("全部乱码时应回退域名，got %q", got)
	}
}

func TestFileCandidateURL(t *testing.T) {
	files := []string{
		"https://example.com/download/setup.exe",
		"https://example.com/a/模组.rar",
		"https://github.com/user/repo/releases/download/v1/pack.zip",
	}
	for _, u := range files {
		if !isFileCandidateURL(u) {
			t.Fatalf("应识别为文件链接: %s", u)
		}
	}
	if isFileCandidateURL("https://example.com/article/1") {
		t.Fatal("普通文章不应算文件链接")
	}
	// 群文件和网盘需要登录/提取码，裸 curl 下不了，不应进待看。
	for _, u := range []string{
		"https://gzc-download.ftn.qq.com/ftn_handler/x/?fname=a.zip",
		"https://pan.baidu.com/s/1abc",
		"https://cloud.189.cn/t/abc",
	} {
		if !isLoginWallURL(u) {
			t.Fatalf("应识别为需要登录的分享链接: %s", u)
		}
		if isFileCandidateURL(u) {
			t.Fatalf("登录墙链接不应进文件待看: %s", u)
		}
	}
	if firstWebURL("看看 https://example.com/a.zip") != "" {
		t.Fatal("压缩包不应进入网页阅读队列")
	}
}
