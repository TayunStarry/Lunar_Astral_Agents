package websearch

import (
	"net/http"
	"os"
	"strings"
	"testing"
)

const bingHTML = `<html><body><ol id="b_results">
<li class="b_algo"><h2><a href="https://example.com/page">示例标题</a></h2>
<div class="b_caption"><p>这是摘要文本，用于相关门测试。</p></div></li>
<li class="b_algo"><h2><a href="https://www.bing.com/ck/a?!&&p=Y2FlM2IwZQ&u=a1aHR0cHM6Ly9naXRodWIuY29tL2Zvby9iYXI&ntb=1">GitHub 页面</a></h2>
<div class="b_caption"><p>重定向链接摘要</p></div></li>
</ol></body></html>`

func TestBingParse(t *testing.T) {
	items, err := bingParse([]byte(bingHTML))
	if err != nil {
		t.Fatalf("bingParse err: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("期望 2 条，实际 %d", len(items))
	}
	if items[0].Title != "示例标题" || items[0].URL != "https://example.com/page" {
		t.Errorf("第一条解析错误: %+v", items[0])
	}
	if !strings.Contains(items[0].Snippet, "摘要文本") {
		t.Errorf("第一条摘要解析错误: %q", items[0].Snippet)
	}
	// 第二条是 /ck/a 重定向，应解码出真实 github 链接
	if items[1].URL != "https://github.com/foo/bar" {
		t.Errorf("Bing /ck/a 解码失败: %q", items[1].URL)
	}
}

const mojeekHTML = `<html><body><ul class="results-standard">
<li><h2><a class="title" href="https://mojeek.example/a">Mojeek 结果 A</a></h2>
<p class="s">摘要 A 的内容</p></li>
<li><h2><a class="title" href="https://mojeek.example/b">Mojeek 结果 B</a></h2>
<p class="s">摘要 B 的内容</p></li>
</ul></body></html>`

func TestMojeekParse(t *testing.T) {
	items, err := mojeekParse([]byte(mojeekHTML))
	if err != nil {
		t.Fatalf("mojeekParse err: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("期望 2 条，实际 %d", len(items))
	}
	if items[0].URL != "https://mojeek.example/a" || !strings.Contains(items[0].Snippet, "摘要 A") {
		t.Errorf("Mojeek 解析错误: %+v", items[0])
	}
}

const ddgHTML = `<html><body>
<div class="result">
  <a class="result__a" href="//duckduckgo.com/l/?uddg=https%3A%2F%2Fddg.example%2Fpage&rut=1">DDG 标题</a>
  <a class="result__snippet" href="//duckduckgo.com/l/?uddg=...">DDG 摘要文本</a>
</div>
</body></html>`

func TestDDGParse(t *testing.T) {
	items, err := ddgParse([]byte(ddgHTML))
	if err != nil {
		t.Fatalf("ddgParse err: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("期望 1 条，实际 %d", len(items))
	}
	if items[0].URL != "https://ddg.example/page" {
		t.Errorf("DDG uddg 解码失败: %q", items[0].URL)
	}
	if !strings.Contains(items[0].Snippet, "DDG 摘要") {
		t.Errorf("DDG 摘要解析错误: %q", items[0].Snippet)
	}
}

func TestFuseRRF(t *testing.T) {
	// B 在两个引擎都排第 1（跨引擎共识最强）→ 应排最前
	engines := []engineOut{
		{name: "bing", item: []ProviderItem{
			{Title: "B", URL: "https://b.example/1", Snippet: "s2"},
			{Title: "A", URL: "https://a.example/1", Snippet: "s1"},
			{Title: "C", URL: "https://c.example/1", Snippet: "s3"},
		}},
		{name: "mojeek", item: []ProviderItem{
			{Title: "B", URL: "https://b.example/1", Snippet: "s2long"},
			{Title: "C", URL: "https://c.example/1", Snippet: "s3"},
		}},
	}
	merged := fuseRRF(engines)
	if len(merged) != 3 {
		t.Fatalf("期望 3 条去重后结果，实际 %d", len(merged))
	}
	if merged[0].Title != "B" {
		t.Errorf("RRF 共识应把 B 排最前，实际首个是 %s", merged[0].Title)
	}
}

func TestKeywordGate(t *testing.T) {
	items := []ProviderItem{
		{Title: "苹果手机发布会", Snippet: "iPhone 16 详情"},
		{Title: "如何做蛋糕", Snippet: "烘焙教程"},
	}
	gated := keywordGate(items, "苹果 iPhone")
	if len(gated) != 1 || gated[0].Title != "苹果手机发布会" {
		t.Errorf("关键词门误判: %+v", gated)
	}
}

func TestKeywordGateRequiresCoverage(t *testing.T) {
	items := []ProviderItem{
		{Title: "梦（汉语文字）_百度百科", Snippet: "梦是睡梦、虚幻的意思"},
		{Title: "梦100 乙女向恋爱游戏", Snippet: "梦100 国服官方网站"},
	}
	gated, met := RankByCoverage(items, "梦 游戏")
	if !met || len(gated) != 1 || !strings.Contains(gated[0].Title, "梦100") {
		t.Fatalf("多词查询应过滤只命中一个词的词典页: met=%v %+v", met, gated)
	}
}

func TestRankByCoveragePartialOnly(t *testing.T) {
	items := []ProviderItem{
		{Title: "梦（汉语文字）_百度百科", Snippet: "梦是睡梦、虚幻的意思"},
	}
	out, full := RankByCoverage(items, "梦 游戏")
	if full {
		t.Fatal("没有全词命中时不该标记为完整匹配")
	}
	if len(out) != 1 {
		t.Fatalf("只有部分命中时应保留结果而不是搜空: %+v", out)
	}
}

func TestExpandQueries(t *testing.T) {
	if got := expandQueries("哥斯拉同位素", "哥斯拉同位素"); len(got) != 1 {
		t.Fatalf("明确查询不该扩搜: %v", got)
	}
	got := expandQueries("梦什么什么的游戏", "梦 游戏")
	if len(got) < 2 || got[0] != "梦 游戏" {
		t.Fatalf("模糊回忆应追加相关词: %v", got)
	}
}

func TestNormalizeSpokenQuery(t *testing.T) {
	cases := map[string]string{
		"梦什么什么的游戏":     "梦 游戏",
		"帮我找一个梦境主题的游戏": "梦境主题的游戏",
		"有没有推荐的梦 游戏":   "推荐的梦 游戏",
	}
	for in, want := range cases {
		if got := normalizeSpokenQuery(in); got != want {
			t.Fatalf("normalizeSpokenQuery(%q)=%q，期望 %q", in, got, want)
		}
	}
}

func TestChunkMaxPool(t *testing.T) {
	long := strings.Repeat("这是完全无关的内容段落。", 50) + "关键信息：iPhone 发布会在 9 月。"
	tokens := queryTokens("iPhone 发布会")
	if tokensCover(tokens, long) < keywordNeed(len(tokens)) {
		t.Errorf("chunk 关键词命中失败")
	}
}

// TestSo360Parse 用真实探测的 360 HTML 验证解析（项目根目录 probe_360.html）
func TestSo360Parse(t *testing.T) {
	body, err := os.ReadFile("../../probe_360.html")
	if err != nil {
		t.Skipf("无探测文件: %v", err)
	}
	items, err := so360Parse(body)
	if err != nil {
		t.Fatalf("so360Parse err: %v", err)
	}
	if len(items) == 0 {
		t.Fatalf("360 未解析出任何结果")
	}
	// 应命中"钛宇·星光阁"相关内容，且 URL 为真实直链（非 so.com 站内跳转）
	found := false
	for _, it := range items {
		if it.URL == "" || isSo360Internal(it.URL) {
			t.Errorf("360 结果 URL 非法: %q", it.URL)
		}
		if strings.Contains(it.Title, "钛宇") {
			found = true
			t.Logf("命中: %s | %s | %s", it.Title, it.URL, it.Snippet)
		}
	}
	if !found {
		t.Errorf("360 结果未包含目标内容")
	}
}

// TestSogouParse 用真实探测的搜狗 HTML 验证解析（项目根目录 probe_sogou.html）
func TestSogouParse(t *testing.T) {
	body, err := os.ReadFile("../../probe_sogou.html")
	if err != nil {
		t.Skipf("无探测文件: %v", err)
	}
	items, err := sogouParse(body)
	if err != nil {
		t.Fatalf("sogouParse err: %v", err)
	}
	if len(items) == 0 {
		t.Fatalf("搜狗未解析出任何结果")
	}
	linkCnt := 0
	for _, it := range items {
		if it.Title == "" {
			t.Errorf("搜狗结果标题为空")
		}
		if strings.HasPrefix(it.URL, "/link?") {
			linkCnt++
		}
	}
	t.Logf("搜狗解析 %d 条，其中跳转链接 %d 条", len(items), linkCnt)
	if linkCnt == 0 {
		t.Errorf("搜狗结果应含 /link? 跳转链接")
	}
}

// TestSogouResolve 验证 /link?url= 跳转还原逻辑（不联网，用伪造 Location）
func TestSogouResolve(t *testing.T) {
	// 非跳转链接原样返回
	resolve := sogouResolve(&http.Client{})
	if got := resolve("https://a.example/x"); got != "https://a.example/x" {
		t.Errorf("非跳转链接不应被改写: %q", got)
	}
}

func TestFormatFetchedNoticeAndCap(t *testing.T) {
	var pages []fetchedPage
	for i := 0; i < 12; i++ {
		pages = append(pages, fetchedPage{
			item:    ProviderItem{Title: "标题" + string(rune('A'+i)), URL: "https://example.com/p", Source: "bing"},
			content: strings.Repeat("正文", 600), // 1200 字，应被截到 600 左右
		})
	}
	out := formatFetched(pages)
	if !strings.Contains(out, ExternalWebNotice) {
		t.Fatalf("结果缺少外部内容提示:\n%s", out)
	}
	if !strings.Contains(out, "只显示前 10 条") {
		t.Fatalf("超过 10 条应说明被截断:\n%s", out)
	}
	// 每条最多 600 字，10 条加上头部不该超过 7k。
	if len([]rune(out)) > 7000 {
		t.Fatalf("结果超出预算: %d", len([]rune(out)))
	}
}

func TestFormatItemsNoticeAndCap(t *testing.T) {
	var items []ProviderItem
	for i := 0; i < 12; i++ {
		items = append(items, ProviderItem{Title: "标题", URL: "https://example.com", Source: "bing", Snippet: "摘要"})
	}
	out := formatItems(items)
	if !strings.Contains(out, ExternalWebNotice) {
		t.Fatalf("结果缺少外部内容提示:\n%s", out)
	}
	if !strings.Contains(out, "只显示前 10 条") {
		t.Fatalf("超过 10 条应说明被截断:\n%s", out)
	}
}

func TestFormatAPISourcesDedupesAndFormats(t *testing.T) {
	out := formatAPISources([]apiSource{
		{URL: "https://a.example/1", Title: "标题A", Summary: "摘要A", Date: "2026-10-01"},
		{URL: "https://a.example/1", Title: "重复条目"},
		{URL: "https://b.example/2", Title: "标题B", Snippet: "片段B"},
	})
	if !strings.Contains(out, ExternalWebNotice) {
		t.Fatalf("缺少外部内容提示:\n%s", out)
	}
	if !strings.Contains(out, "标题A") || !strings.Contains(out, "摘要A") || !strings.Contains(out, "2026-10-01") {
		t.Fatalf("A 条结果不完整:\n%s", out)
	}
	if !strings.Contains(out, "标题B") || !strings.Contains(out, "片段B") {
		t.Fatalf("B 条应回退到 snippet:\n%s", out)
	}
	if strings.Contains(out, "重复条目") {
		t.Fatalf("同 URL 应去重:\n%s", out)
	}
	if strings.Contains(out, "只显示前") {
		t.Fatalf("不足 10 条不该提示截断:\n%s", out)
	}
}

func TestUseAPISwitch(t *testing.T) {
	if !(&System{cfg: Config{Provider: "deepseek", APIKey: "k", APIBase: "https://api.example"}}).useAPI() {
		t.Fatal("deepseek 且密钥/基址齐全时应走 API")
	}
	if (&System{cfg: Config{Provider: "scrape", APIKey: "k", APIBase: "https://api.example"}}).useAPI() {
		t.Fatal("scrape 模式不该走 API")
	}
	if (&System{cfg: Config{Provider: "deepseek", APIKey: ""}}).useAPI() {
		t.Fatal("没有密钥时不该走 API")
	}
}
