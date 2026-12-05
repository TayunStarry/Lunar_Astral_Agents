package persona

import (
	"strings"
	"testing"

	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/internal/testenv"
)

func TestParseContentSeparatesBlocks(t *testing.T) {
	raw := "<think>先想一想</think>\n你好呀（挥手）(^_^)\n```go\nfmt.Println(1)\n```\n今天天气不错。"
	parsed := parseContent(raw)
	// 思考区只剥离不外露：不留在解析结果里，更不能混进正文。
	if strings.Contains(parsed.DisplayText, "先想一想") {
		t.Fatalf("思考内容混进了正文: %q", parsed.DisplayText)
	}
	if len(parsed.CodeBlocks) != 1 || !strings.Contains(parsed.CodeBlocks[0], "fmt.Println") {
		t.Fatalf("代码块解析异常: %#v", parsed.CodeBlocks)
	}
	if len(parsed.ActionBlocks) == 0 {
		t.Fatalf("动作区/情感区未提取: %#v", parsed.ActionBlocks)
	}
	if !strings.Contains(parsed.DisplayText, "你好呀") || !strings.Contains(parsed.DisplayText, "今天天气不错") {
		t.Fatalf("正文清洗异常: %q", parsed.DisplayText)
	}
}

func TestHandleGrammarRoundTrip(t *testing.T) {
	cases := []string{"@D.003", "@I.007", "@D.003|§4", "@V.001|L120-168"}
	for _, raw := range cases {
		handle := parseHandle(raw)
		if handle == nil {
			t.Fatalf("句柄解析失败: %s", raw)
		}
		if got := formatHandle(*handle); got != raw {
			t.Fatalf("句柄格式化不一致: %s -> %s", raw, got)
		}
	}
	if parseHandle("@X.001") != nil {
		t.Fatal("非法类型码不应解析成功")
	}
}

func TestNormalizeTime(t *testing.T) {
	if got := normalizeTime("2026年6月14日 15:30"); got != "2026-06-14T15:30:00" {
		t.Fatalf("中文时间解析异常: %s", got)
	}
	if got := normalizeTime("2026-06-14T15:30:00"); got != "2026-06-14T15:30:00" {
		t.Fatalf("ISO 时间解析异常: %s", got)
	}
	if normalizeTime("不是时间") != "" {
		t.Fatal("非法时间应返回空串")
	}
}

// 回归：QQ 桥接给出的多模态内容是 []map[string]any，必须能被识别为内容项。
// asItems 同时接受 []ContentItem / []any / []map[string]any；否则图文消息静默退化为「无内容项」：
// 图片赋签与媒体入库被跳过，原图直送模型，随后每轮模型都只回空内容。
func TestAsItemsAcceptsQQContentSlice(t *testing.T) {
	content := []map[string]any{
		{"type": "text", "text": "[用户: 钛宇星光阁]: "},
		{"type": "image_url", "image_url": map[string]any{"url": "http://example.com/a.jpg"}},
	}
	items := asItems(content)
	if len(items) != 2 {
		t.Fatalf("内容项数量应为 2，实得 %d", len(items))
	}
	if items[0].Type != ContentText || items[1].ImageURL == nil {
		t.Fatalf("内容项解析异常: %#v", items)
	}
	if items[1].ImageURL.URL != "http://example.com/a.jpg" {
		t.Fatalf("图片地址解析异常: %s", items[1].ImageURL.URL)
	}
}

// 出站闸门只拦明显无效的图片项：空地址或把视频塞进图片位。
// 远程 URL 与原图读取地址都由引擎媒体层统一取回、缩放与叠印，因此放行。
func TestGuardRequestImagesBlocksInvalidSources(t *testing.T) {
	messages := []PostMessage{{
		Role: RoleUser,
		Content: []ContentItem{
			{Type: ContentText, Text: "看看这个"},
			{Type: ContentImageURL, ImageURL: &URLPayload{URL: "  "}},
			{Type: ContentImageURL, ImageURL: &URLPayload{URL: "data:video/mp4;base64,AAAA"}},
		},
	}}
	guarded, blocked := guardRequestImages(messages)
	if len(blocked) != 2 {
		t.Fatalf("应拦截 2 个无效图片项，实得 %d", len(blocked))
	}
	items := asItems(guarded[0].Content)
	for _, item := range items[1:] {
		if item.Type != ContentText || item.Text != blockedImagePlaceholder {
			t.Fatalf("被拦截的图片应替换为文本占位: %#v", item)
		}
	}
}

// 原图读取地址与远程地址必须放行，由引擎媒体层处理。
func TestGuardRequestImagesAllowsRawSources(t *testing.T) {
	messages := []PostMessage{{
		Role: RoleUser,
		Content: []ContentItem{
			{Type: ContentImageURL, ImageURL: &URLPayload{URL: config.LocalBaseURL() + "/file/read/multimedia/demo.jpg"}},
			{Type: ContentImageURL, ImageURL: &URLPayload{URL: "https://gchat.qpic.cn/gchatpic_new/0/0-0-abc/0"}},
		},
	}}
	guarded, blocked := guardRequestImages(messages)
	if len(blocked) != 0 {
		t.Fatalf("原始图片地址不应被拦截: %#v", blocked)
	}
	items := asItems(guarded[0].Content)
	if len(items) != 2 {
		t.Fatalf("放行的图片被改写: %#v", items)
	}
}

// 回归：运行时消息必须带时间与所在地。
// 这两项由代码按轮拼接，不写进共享提示词文件，也不依赖系统提示词占位符。
func TestRuntimeGlobalMessageCarriesTimeAndAddress(t *testing.T) {
	testenv.Isolate(t)

	original := config.ServerAddress
	config.ServerAddress = []string{"示例省", "示例市"}
	t.Cleanup(func() { config.ServerAddress = original })

	content, _ := buildRuntimeGlobalMessage(PersonaLunar).Content.(string)
	if !strings.Contains(content, "现在的时间") {
		t.Fatalf("运行时消息缺少时间: %q", content)
	}
	if !strings.Contains(content, "示例省 示例市") {
		t.Fatalf("运行时消息缺少所在地: %q", content)
	}
	if !strings.Contains(content, "- 月华的心情") {
		t.Fatalf("运行时消息应按当前人格取心情: %q", content)
	}
}
