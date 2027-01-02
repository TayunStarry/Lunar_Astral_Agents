package persona

// resource_convert_test.go 未读上下文的资源句柄化与 fetch_resources 分流
//
// 新体系：聊天里的 BV 号 / B 站链接 → 标准观看流程 → @V 视频句柄；普通网页 → @U 网页句柄；
// 已有解析文本直接返回，缺失才按类型触发解读。

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"LunarSubsystem/LunarHarness/agents/Watch"
	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/mediaobject"
	"LunarSubsystem/LunarHarness/engine/resource"
	"LunarSubsystem/LunarHarness/engine/resourcehub"
)

// setupConvertTest 准备隔离的统一句柄库（不触发任何模型调用）
func setupConvertTest(t *testing.T) {
	t.Helper()
	origLocal, origArchive := config.LocalDir, config.ArchiveDBPath
	config.LocalDir = t.TempDir()
	config.ArchiveDBPath = filepath.Join(config.LocalDir, "database", "db", "handles.db")
	t.Cleanup(func() {
		_ = resource.Close()
		config.LocalDir, config.ArchiveDBPath = origLocal, origArchive
	})
	if err := resource.Init(config.ArchiveDBPath); err != nil {
		t.Fatalf("初始化句柄库失败: %v", err)
	}
}

// TestVideoItemRetained 视频清洗后必须保留原始读取地址与句柄，交由引擎自动抽帧。
func TestVideoItemRetained(t *testing.T) {
	setupConvertTest(t)
	rel := "multimedia/inbox/test.mp4"
	abs := filepath.Join(config.LocalDir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(abs, []byte("mp4"), 0o644); err != nil {
		t.Fatal(err)
	}
	item := ContentItem{
		Type: ContentVideoURL,
		Video: &mediaobject.VideoPayload{
			Ref: mediaobject.Ref{
				Source: mediaobject.SourceClientUpload,
				URL:    config.LocalBaseURL() + "/file/read/" + rel,
			},
		},
		ResourceHandle: "@V.001",
	}
	converted := convertResourceItem(item)
	if converted.Type != ContentVideoURL || converted.Video == nil {
		t.Fatalf("视频内容项被丢弃: %#v", converted)
	}
	if converted.Video.URL != item.Video.URL || converted.ResourceHandle != "@V.001" {
		t.Fatalf("视频地址或句柄被改写: %#v", converted)
	}
	raw, err := json.Marshal(converted)
	if err != nil {
		t.Fatal(err)
	}
	var wire struct {
		Type  string           `json:"type"`
		Video *mediaobject.Ref `json:"video"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatal(err)
	}
	if wire.Type != "video" || wire.Video == nil || wire.Video.URL != item.Video.URL {
		t.Fatalf("视频模型侧片段不合法: %s", raw)
	}
}

// TestTextWithoutBVStaysPure 不含 BV 号的纯文本保持原样
func TestTextWithoutBVStaysPure(t *testing.T) {
	message := PostMessage{
		Role:    RoleUser,
		Content: "今天天气怎么样？",
	}
	converted := ResourcesConversionHandle([]PostMessage{message})
	if len(converted) != 1 {
		t.Fatalf("应保留 1 条消息，实际 %d", len(converted))
	}
	if converted[0].Content != message.Content {
		t.Fatalf("不含 BV 号的纯文本不应被改写，实际 %v", converted[0].Content)
	}
}

// TestBilibiliBVReplacedWithHandle 用户消息里的 BV 号 / B 站视频链接走标准观看流程并替换为 @V 句柄
func TestBilibiliBVReplacedWithHandle(t *testing.T) {
	old := bilibiliWatchHook
	var called []string
	bilibiliWatchHook = func(bvid string) (Watch.Result, error) {
		called = append(called, bvid)
		switch bvid {
		case "BV1DLpF6r6pH":
			return Watch.Result{Handle: "@V.101"}, nil
		case "BV1xx411c7mD":
			return Watch.Result{Handle: "@V.102"}, nil
		default:
			return Watch.Result{}, errors.New("unknown")
		}
	}
	t.Cleanup(func() { bilibiliWatchHook = old })

	raw := PostMessage{Role: RoleUser, Content: "看看 BV1DLpF6r6pH 和 https://www.bilibili.com/video/BV1xx411c7mD?t=3，讲了啥，BV1DLpF6r6pH"}
	converted := ResourcesConversionHandle([]PostMessage{raw})
	if len(converted) != 1 {
		t.Fatalf("应保留 1 条消息，实际 %d", len(converted))
	}
	got, _ := converted[0].Content.(string)
	if !strings.Contains(got, "@V.101") || !strings.Contains(got, "@V.102") {
		t.Fatalf("应替换为句柄，实际 %q", got)
	}
	if !strings.Contains(got, "，讲了啥") {
		t.Fatalf("链接后的中文标点不应被吞掉，实际 %q", got)
	}
	if strings.Contains(got, "BV1DLpF6r6pH") || strings.Contains(got, "BV1xx411c7mD") || strings.Contains(got, "bilibili.com") {
		t.Fatalf("原文中的 BV 号与链接应被替换，实际 %q", got)
	}
	if len(called) != 2 {
		t.Fatalf("同一 BV 号应只观看一次，实际调用 %v", called)
	}
}

// TestBilibiliWatchFailureKeepsOriginal 观看失败时保留原文，不阻断消息入上下文
func TestBilibiliWatchFailureKeepsOriginal(t *testing.T) {
	old := bilibiliWatchHook
	bilibiliWatchHook = func(string) (Watch.Result, error) {
		return Watch.Result{}, errors.New("timeout")
	}
	t.Cleanup(func() { bilibiliWatchHook = old })

	content := "看看 BV1DLpF6r6pH"
	converted := ResourcesConversionHandle([]PostMessage{{Role: RoleUser, Content: content}})
	if converted[0].Content != content {
		t.Fatalf("观看失败应保留原文，实际 %v", converted[0].Content)
	}
}

// TestBilibiliBVNotConvertedForNonUser 非用户消息不触发观看替换
func TestBilibiliBVNotConvertedForNonUser(t *testing.T) {
	old := bilibiliWatchHook
	bilibiliWatchHook = func(string) (Watch.Result, error) {
		t.Fatalf("非用户消息不应触发观看")
		return Watch.Result{}, nil
	}
	t.Cleanup(func() { bilibiliWatchHook = old })

	content := "BV1DLpF6r6pH"
	for _, role := range []string{RoleTool, RoleAssistant} {
		converted := ResourcesConversionHandle([]PostMessage{{Role: role, Content: content}})
		if converted[0].Content != content {
			t.Fatalf("%s 消息不应被改写，实际 %v", role, converted[0].Content)
		}
	}
}

// TestBilibiliBVNotWatchedOnHistoryReplay 重启恢复历史缓存时不触发 B 站观看，避免阻塞启动
func TestBilibiliBVNotWatchedOnHistoryReplay(t *testing.T) {
	old := bilibiliWatchHook
	bilibiliWatchHook = func(string) (Watch.Result, error) {
		t.Fatalf("历史重放不应触发 B 站观看流程")
		return Watch.Result{}, nil
	}
	t.Cleanup(func() { bilibiliWatchHook = old })

	content := "【铁：我们细胞里的远祖残躯】https://www.bilibili.com/video/BV1qxBiBRENm/?share_source=copy_web"
	record := CachedMessage{ID: "m-replay", Role: RoleUser, Content: content, Sender: "钛宇星光阁", Timestamp: 1797945129781}
	message := cachedToContext(record)
	if message == nil {
		t.Fatal("历史消息不应被丢弃")
	}
	got, _ := message.Content.(string)
	if !strings.Contains(got, "BV1qxBiBRENm") {
		t.Fatalf("历史重放应保留原文，实际 %q", got)
	}
}

// containsBV 判断文本除句柄之外的正文里是否仍残留 BV 号
func containsBV(text, bvid string) bool {
	cleaned := strings.ReplaceAll(text, "@V.", "")
	return strings.Contains(cleaned, bvid)
}

// TestUseResourceLinkReturnsParsedText 已有解析文本的链接直接返回，不再触发读取
func TestUseResourceLinkReturnsParsedText(t *testing.T) {
	setupConvertTest(t)
	old := readPageHook
	readPageHook = func(string, string) (string, string, error) {
		t.Fatalf("已有解析文本时不应再次读取页面")
		return "", "", nil
	}
	t.Cleanup(func() { readPageHook = old })

	admitted, err := resource.AdmitURL(resource.URLAdmitInput{
		URL:    "https://example.com/a",
		Title:  "海边的日落",
		Origin: channelOrigin,
	})
	if err != nil {
		t.Fatalf("链接入仓失败: %v", err)
	}
	if err := resource.SetDescription(admitted.ID, "讲的是海边日落与潮汐。", resource.DescriptionSourceWeb); err != nil {
		t.Fatalf("写入链接描述失败: %v", err)
	}
	if admitted.Kind != resource.KindURL {
		t.Fatalf("普通网页应为 @U，实际 %s", admitted.Kind)
	}
	text := renderHandleForTest(t, admitted.Handle, "")
	if !strings.Contains(text, "海边日落与潮汐") {
		t.Fatalf("应直接返回解析文本，实际 %q", text)
	}
}

// TestUseResourceBilibiliWithoutDescription 未生成切片描述的 B 站视频句柄只给占位说明
func TestUseResourceBilibiliWithoutDescription(t *testing.T) {
	setupConvertTest(t)

	admitted, err := resource.AdmitURL(resource.URLAdmitInput{
		URL:      "https://www.bilibili.com/video/BV1DLpF6r6pH",
		Title:    "分享一个视频",
		Origin:   channelOrigin,
		KindHint: resource.KindVideo,
	})
	if err != nil {
		t.Fatalf("链接入仓失败: %v", err)
	}
	if admitted.Kind != resource.KindVideo {
		t.Fatalf("B 站链接应为 @V，实际 %s", admitted.Kind)
	}
	text := renderHandleForTest(t, admitted.Handle, "")
	if !strings.Contains(text, "视频暂无可用描述") {
		t.Fatalf("缺描述时应明确说明，实际 %q", text)
	}
}

// TestUseResourceWatchedBilibiliKeepsSummary 已有解析文本的视频直接返回，不重复观看
func TestUseResourceWatchedBilibiliKeepsSummary(t *testing.T) {
	setupConvertTest(t)

	admitted, err := resource.AdmitURL(resource.URLAdmitInput{
		URL:      "https://www.bilibili.com/video/BV1DLpF6r6pH",
		Title:    "分享一个视频",
		Origin:   channelOrigin,
		KindHint: resource.KindVideo,
	})
	if err != nil {
		t.Fatalf("链接入仓失败: %v", err)
	}
	if err := resource.SetDescription(admitted.ID, "讲的是本地部署模型实测。", resource.DescriptionSourceBilibiliWatch); err != nil {
		t.Fatalf("写入视频描述失败: %v", err)
	}
	text := renderHandleForTest(t, admitted.Handle, "")
	if !strings.Contains(text, "本地部署模型实测") {
		t.Fatalf("应直接返回已有解析文本，实际 %q", text)
	}
}

// TestUseResourceUnreadPageFetchesOnDemand 没读过的普通网页现场读取一次并回填解析文本
func TestUseResourceUnreadPageFetchesOnDemand(t *testing.T) {
	setupConvertTest(t)
	old := readPageHook
	calls := 0
	readPageHook = func(string, string) (string, string, error) {
		calls++
		return "示例页", "页面摘要：讲的是本地部署模型实测。", nil
	}
	t.Cleanup(func() { readPageHook = old })

	admitted, err := resource.AdmitURL(resource.URLAdmitInput{
		URL:    "https://example.com/news/2026/10/28",
		Title:  "示例页",
		Origin: channelOrigin,
	})
	if err != nil {
		t.Fatalf("链接入仓失败: %v", err)
	}

	text := renderHandleForTest(t, admitted.Handle, "")
	if !strings.Contains(text, "本地部署模型实测") {
		t.Fatalf("未读过的网页应现场读取并返回摘要，实际 %q", text)
	}

	again := renderHandleForTest(t, admitted.Handle, "")
	if calls != 1 {
		t.Fatalf("解析文本回填后不应重复开页面，实际调用 %d 次", calls)
	}
	if !strings.Contains(again, "本地部署模型实测") {
		t.Fatalf("第二次读取应命中已回填摘要，实际 %q", again)
	}
}

// TestUseResourceUnreadPageFetchFailure 现场读取失败时只给一句说明，不冒充摘要
func TestUseResourceUnreadPageFetchFailure(t *testing.T) {
	setupConvertTest(t)
	old := readPageHook
	readPageHook = func(string, string) (string, string, error) {
		return "", "", errors.New("打开页面失败: timeout")
	}
	t.Cleanup(func() { readPageHook = old })

	admitted, err := resource.AdmitURL(resource.URLAdmitInput{
		URL:    "https://example.com/news/2026/10/28",
		Title:  "示例页",
		Origin: channelOrigin,
	})
	if err != nil {
		t.Fatalf("链接入仓失败: %v", err)
	}

	text := renderHandleForTest(t, admitted.Handle, "")
	if !strings.Contains(text, "打不开") {
		t.Fatalf("读取失败时应明确说明，实际 %q", text)
	}
}

// TestTargetedAskBypassesCacheAndDoesNotPersist 定向问题绕过缓存、不覆盖也不写回共用描述
func TestTargetedAskBypassesCacheAndDoesNotPersist(t *testing.T) {
	setupConvertTest(t)
	old := readPageHook
	calls := 0
	readPageHook = func(string, string) (string, string, error) {
		calls++
		return "示例页", "定向回答：只针对本次问题。", nil
	}
	t.Cleanup(func() { readPageHook = old })

	admitted, err := resource.AdmitURL(resource.URLAdmitInput{
		URL:    "https://example.com/targeted",
		Title:  "示例页",
		Origin: channelOrigin,
	})
	if err != nil {
		t.Fatalf("链接入仓失败: %v", err)
	}
	if err := resource.SetDescription(admitted.ID, "既有的共用描述。", resource.DescriptionSourceWeb); err != nil {
		t.Fatalf("写入既有描述失败: %v", err)
	}

	text := renderHandleForTest(t, admitted.Handle, "这篇具体在讲什么？")
	if calls != 1 || !strings.Contains(text, "定向回答") {
		t.Fatalf("定向问题应现场生成定向回答，calls=%d text=%q", calls, text)
	}
	if got := resource.ParseTextOf(admitted.URL); got != "既有的共用描述。" {
		t.Fatalf("定向回答不得覆盖共用描述，got %q", got)
	}
	again := renderHandleForTest(t, admitted.Handle, "")
	if calls != 1 || !strings.Contains(again, "既有的共用描述") {
		t.Fatalf("无定向问题时应命中既有描述且不再调用读取，calls=%d text=%q", calls, again)
	}
}

// TestWebpageEnvelopeRespectsPlatformDeclaration 网页信封按发送侧声明分流 U / V，不做平台识别
func TestWebpageEnvelopeRespectsPlatformDeclaration(t *testing.T) {
	setupConvertTest(t)
	raw := json.RawMessage(`{"type":"webpage","webpage":{"source":"qq_group","url":"https://www.bilibili.com/video/BV1xx411c7mD","platform":"web_page"}}`)
	var item ContentItem
	if err := json.Unmarshal(raw, &item); err != nil {
		t.Fatalf("解析网页信封失败: %v", err)
	}
	if _, _, err := mediaobject.ValidateEnvelope(toEnvelope(item)); err == nil {
		t.Fatalf("web_page 声明与视频平台域名不一致时应判定无效")
	}
}

// TestContentItemTextKeyAlwaysPresent 空文本项也必须带 text 键
func TestContentItemTextKeyAlwaysPresent(t *testing.T) {
	raw, err := json.Marshal(ContentItem{Type: ContentText})
	if err != nil {
		t.Fatalf("序列化文本项失败: %v", err)
	}
	if string(raw) != `{"type":"text","text":""}` {
		t.Fatalf("空文本项应保留 text 键，实际 %s", raw)
	}

	raw, err = json.Marshal(ContentItem{Type: ContentImageURL, ImageURL: &URLPayload{URL: "http://example.com/a.jpg"}})
	if err != nil {
		t.Fatalf("序列化图片项失败: %v", err)
	}
	if strings.Contains(string(raw), `"text"`) {
		t.Fatalf("图片项不应带 text 键，实际 %s", raw)
	}
}

// renderHandleForTest 用统一资源基座取回单个句柄，替代 Dialogue 内的旧薄封装。
func renderHandleForTest(t *testing.T, handle, ask string) string {
	t.Helper()
	text, _, err := resourcehub.RenderHandle(handle, ask)
	if err != nil {
		t.Fatalf("资源取回失败（%s）: %v", handle, err)
	}
	return text
}

// TestReclaimedImageReferenceDegrades 句柄引用的图片本体被配额回收后，
// 只降级为文字说明；不能让整轮模型请求卡在视觉读取 404 上。
func TestReclaimedImageReferenceDegrades(t *testing.T) {
	setupConvertTest(t)
	source := "http://127.0.0.1:1" + fileReadPath + "multimedia/gone.jpg"
	converted := ResourcesConversionHandle([]PostMessage{{
		Role:    RoleUser,
		Content: []ContentItem{{Type: ContentImageURL, ImageURL: &URLPayload{URL: source}, ResourceHandle: "@I.001"}},
	}})
	if len(converted) != 1 {
		t.Fatalf("应保留 1 条消息，实际 %d", len(converted))
	}
	items := asItems(converted[0].Content)
	if len(items) != 1 || items[0].Type != ContentText {
		t.Fatalf("失效图片引用应降级为文字说明，实际 %+v", items)
	}
	if !strings.Contains(items[0].Text, "配额回收") {
		t.Fatalf("说明里应写明回收原因，实际 %q", items[0].Text)
	}
}

// TestLiveImageReferenceKept 本体还在时保持视觉引用，模型才能真正看到图片。
func TestLiveImageReferenceKept(t *testing.T) {
	setupConvertTest(t)
	abs := filepath.Join(config.LocalDir, "multimedia", "keep.jpg")
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		t.Fatalf("创建目录失败: %v", err)
	}
	if err := os.WriteFile(abs, []byte{0xff, 0xd8, 0xff, 0xd9}, 0o644); err != nil {
		t.Fatalf("写入图片失败: %v", err)
	}
	source := "http://127.0.0.1:1" + fileReadPath + "multimedia/keep.jpg"
	converted := ResourcesConversionHandle([]PostMessage{{
		Role:    RoleUser,
		Content: []ContentItem{{Type: ContentImageURL, ImageURL: &URLPayload{URL: source}, ResourceHandle: "@I.002"}},
	}})
	items := asItems(converted[0].Content)
	if len(items) != 1 || items[0].Type != ContentImageURL {
		t.Fatalf("本体在位时应保留视觉引用，实际 %+v", items)
	}
	if items[0].ImageURL == nil || items[0].ImageURL.URL != source {
		t.Fatalf("视觉引用应原样保留，实际 %+v", items[0].ImageURL)
	}
}

// TestBilibiliWebpageEnvelopeDefersWatchToContextConversion B 站分享链接入站只登记并透传，
// 等消息进入模型上下文前统一资源转换时再走一次标准观看流程，不在 HTTP 入站阶段阻塞或并发观看。
func TestBilibiliWebpageEnvelopeDefersWatchToContextConversion(t *testing.T) {
	setupConvertTest(t)
	raw := json.RawMessage(`{"type":"webpage","webpage":{"source":"qq_group","url":"https://www.bilibili.com/video/BV1xx411c7mD","name":"分享视频","platform":"web_video"}}`)
	var item ContentItem
	if err := json.Unmarshal(raw, &item); err != nil {
		t.Fatalf("解析网页信封失败: %v", err)
	}
	old := bilibiliWatchHook
	var called []string
	bilibiliWatchHook = func(bvid string) (Watch.Result, error) {
		called = append(called, bvid)
		return Watch.Result{Handle: "@V.200"}, nil
	}
	t.Cleanup(func() { bilibiliWatchHook = old })

	prepared := prepareInboundMessages([]PostMessage{{Role: RoleUser, Content: []ContentItem{item}}})
	if len(called) != 0 {
		t.Fatalf("入站阶段不应触发观看流程，实际调用 %v", called)
	}
	if len(prepared.Messages) != 1 {
		t.Fatalf("应保留 1 条消息，实际 %d", len(prepared.Messages))
	}
	items := asItems(prepared.Messages[0].Content)
	if len(items) != 1 || items[0].Type != ContentText || items[0].Text != "https://www.bilibili.com/video/BV1xx411c7mD" {
		t.Fatalf("B 站链接在入站阶段应原样透传，实际 %+v", items)
	}
	admitted, found := resource.FindByURL("https://www.bilibili.com/video/BV1xx411c7mD")
	if !found || admitted.Handle == "" || admitted.Title != "分享视频" {
		t.Fatalf("入站阶段应完成本地句柄登记并保留分享标题，实际 found=%v res=%+v", found, admitted)
	}

	converted := ResourcesConversionHandle(prepared.Messages)
	if len(called) != 1 || called[0] != "BV1xx411c7mD" {
		t.Fatalf("进入上下文前应只观看一次，实际调用 %v", called)
	}
	convertedItems := asItems(converted[0].Content)
	if len(convertedItems) != 1 || convertedItems[0].Type != ContentText || convertedItems[0].Text != "@V.200" {
		t.Fatalf("标准观看后应替换为视频句柄，实际 %+v", convertedItems)
	}
}
