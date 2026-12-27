package Painter

// painter_runtime_test.go 钉住绘制者的运行时画作行为：路径归一化、参考图绑定与运行时消息形态。

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"strings"
	"testing"

	"LunarSubsystem/LunarHarness/protocol/agentbase"
)

// fakeEnv 测试用的绘制环境：记录视觉副本生成结果，可按路径注入失败或原图字节。
type fakeEnv struct {
	fail    map[string]bool
	images  map[string][]byte
	pushLog *[]string
}

func (f fakeEnv) PushImages(images []string) []string {
	if f.pushLog != nil {
		*f.pushLog = append(*f.pushLog, images...)
	}
	return images
}

func (f fakeEnv) VisionCopy(relPath, tag string) (int, int, error) {
	if f.fail[relPath] {
		return 0, 0, fmt.Errorf("视觉副本生成失败")
	}
	return 640, 480, nil
}

func (f fakeEnv) VisionReference(handle, blobPath string) string {
	if handle != "" {
		return "vision:" + handle
	}
	return "vision:" + blobPath
}

func (f fakeEnv) ReadImageBytes(source string) ([]byte, error) {
	if data, ok := f.images[source]; ok {
		return data, nil
	}
	return nil, fmt.Errorf("图片不存在: %s", source)
}

// TestReferencePolicyOnlyForImageToImage 钉住参考图准入：只有图生图工具能携带 InitImg。
func TestReferencePolicyOnlyForImageToImage(t *testing.T) {
	params := GenerateImageParams{InitImg: "multimedia/images/a.png", Strength: 0.6}
	for _, toolName := range []string{"diffusion_generation", "portrait", "group_photo", "upscale_image"} {
		got := applyReferencePolicy(params, toolName)
		if got.InitImg != "" || got.Strength != 0 {
			t.Fatalf("%s 不允许携带参考图，实得 %#v", toolName, got)
		}
	}
	got := applyReferencePolicy(params, "image_to_image")
	if got.InitImg != params.InitImg || got.Strength != params.Strength {
		t.Fatalf("图生图工具应保留参考图与强度，实得 %#v", got)
	}
}

// TestExplicitReferenceBlocksGroupPhoto 显式参考图任务不得改用合照纯文生图绕过图生图。
func TestExplicitReferenceBlocksGroupPhoto(t *testing.T) {
	s := &session{forceImg2Img: true}
	out := s.handleGroupPhoto(map[string]any{"roles": []string{"月华"}})
	if !strings.Contains(out, "image_to_image") || !strings.Contains(out, "不会接收参考图") {
		t.Fatalf("带参考图时合照应被拒绝并指向图生图，实得 %q", out)
	}
}

// TestLocalPathToRel 钉住运行时画作的路径归一化规则。
func TestLocalPathToRel(t *testing.T) {
	cases := map[string]string{
		"/file/read/multimedia/images/a.png":                "multimedia/images/a.png",
		"D:\\data\\local_data\\multimedia\\images\\a.png":   "multimedia/images/a.png",
		"multimedia/images/a.png":                           "multimedia/images/a.png",
		"http://127.0.0.1:36789/file/read/multimedia/a.png": "multimedia/a.png",
		"":                "",
		"documents/a.mp3": "",
	}
	for raw, want := range cases {
		if got := localPathToRel(raw); got != want {
			t.Fatalf("localPathToRel(%q) = %q; want %q", raw, got, want)
		}
	}
}

// TestBindReferenceFallsBackToRuntimeArtwork 未显式声明参考图时沿用最近产出画作：
// 人格对话里的「把刚才那张图改成…」仍能拿到基座，且任务正文不再重复附图。
func TestBindReferenceFallsBackToRuntimeArtwork(t *testing.T) {
	s := &session{env: fakeEnv{}}
	s.artwork = ReferenceState{
		Image:  "multimedia/images/a.png",
		Handle: "@I.001",
		Vision: "http://127.0.0.1:36789/file/read/multimedia/images/a.png",
		Width:  512,
		Height: 512,
	}
	if err := s.bindReference(nil); err != nil {
		t.Fatalf("沿用运行时画作不应失败: %v", err)
	}

	if s.reference.Image != s.artwork.Image {
		t.Fatalf("应沿用运行时画作作为参考图，实得 %#v", s.reference)
	}
	if !s.fromRuntime {
		t.Fatal("参考图应标记为来自运行时画作")
	}
	if content, ok := s.buildTaskContent("把风格改成扁平化").(string); !ok || content != "把风格改成扁平化" {
		t.Fatalf("来自运行时画作时任务正文不应重复附图，实得 %#v", s.buildTaskContent("把风格改成扁平化"))
	}
}

// TestBindReferenceExplicitTextOnly 显式任务没有参考图时必须走纯文生图，不再沿用最近画作。
func TestBindReferenceExplicitTextOnly(t *testing.T) {
	s := &session{env: fakeEnv{}}
	s.artwork = ReferenceState{Image: "multimedia/images/a.png", Handle: "@I.001", Vision: "vision:@I.001"}
	if err := s.bindReference(&Reference{Explicit: true}); err != nil {
		t.Fatalf("显式纯文生图不应失败: %v", err)
	}
	if s.reference.Image != "" || s.fromRuntime {
		t.Fatalf("显式纯文生图不应沿用最近画作，实得 %#v（fromRuntime=%v）", s.reference, s.fromRuntime)
	}
	if !s.textOnly {
		t.Fatal("应标记为纯文生图任务")
	}
	if !strings.Contains(s.referenceStatus(), "纯文生图") {
		t.Fatalf("参考图状态应说明纯文生图，实得 %q", s.referenceStatus())
	}
}

// TestBindReferenceMultiple 单步多参考图：第一张作为视觉基准，其余作为附加对照。
func TestBindReferenceMultiple(t *testing.T) {
	s := &session{env: fakeEnv{}}
	err := s.bindReference(&Reference{
		Handle:   "@I.003",
		Source:   "multimedia/images/a.png",
		Explicit: true,
		Extras: []Reference{
			{Handle: "@I.004", Source: "multimedia/images/b.png"},
		},
	})
	if err != nil {
		t.Fatalf("多参考图不应失败: %v", err)
	}
	if s.reference.Image != "multimedia/images/a.png" || s.reference.Handle != "@I.003" {
		t.Fatalf("第一张参考图应作为视觉基准，实得 %#v", s.reference)
	}
	if len(s.extras) != 1 || s.extras[0].Image != "multimedia/images/b.png" {
		t.Fatalf("附加参考图未绑定，实得 %#v", s.extras)
	}
	items, ok := s.runtime[0].Content.([]agentbase.ContentPart)
	if !ok || len(items) != 3 {
		t.Fatalf("运行时消息应为文本+两张图片，实际 %#v", s.runtime[0].Content)
	}
	if !strings.Contains(items[0].Text, "@I.003") || !strings.Contains(items[0].Text, "@I.004") ||
		!strings.Contains(items[0].Text, "第一张是画面基准") || !strings.Contains(items[0].Text, "image_tag") {
		t.Fatalf("运行时文本未说明参考图职责: %q", items[0].Text)
	}
	for _, item := range items[1:] {
		if item.ImageURL == nil || item.ImageURL.Handle != "" {
			t.Fatalf("绘制者参考图不得携带句柄（避免媒体层叠印）: %#v", item)
		}
		if item.ImageURL.Detail != "low" {
			t.Fatalf("绘制者参考图应走缩略图档 detail=low，实际 %q", item.ImageURL.Detail)
		}
	}
}

// TestReferenceSizeUsesOriginalImage 参考图尺寸必须取原图，不能用视觉副本（缩影）的尺寸。
func TestReferenceSizeUsesOriginalImage(t *testing.T) {
	buf := &bytes.Buffer{}
	if err := png.Encode(buf, image.NewRGBA(image.Rect(0, 0, 1200, 800))); err != nil {
		t.Fatalf("构造测试图片失败: %v", err)
	}
	env := fakeEnv{images: map[string][]byte{"multimedia/images/a.png": buf.Bytes()}}
	s := &session{env: env}
	if err := s.bindReference(&Reference{Handle: "@I.003", Source: "multimedia/images/a.png", Explicit: true}); err != nil {
		t.Fatalf("参考图绑定不应失败: %v", err)
	}
	if s.reference.Width != 1200 || s.reference.Height != 800 {
		t.Fatalf("参考图尺寸应取原图 1200x800，实得 %dx%d", s.reference.Width, s.reference.Height)
	}
	if !strings.Contains(s.referenceStatus(), "1200x800") {
		t.Fatalf("参考图状态应报告原图尺寸，实得 %q", s.referenceStatus())
	}
}

// TestBindReferenceFailureNotSilent 显式参考图视觉副本失败时必须报错，禁止静默降级。
func TestBindReferenceFailureNotSilent(t *testing.T) {
	s := &session{env: fakeEnv{fail: map[string]bool{"multimedia/images/a.png": true}}}
	err := s.bindReference(&Reference{Handle: "@I.003", Source: "multimedia/images/a.png", Explicit: true})
	if err == nil || !strings.Contains(err.Error(), "@I.003") {
		t.Fatalf("参考图视觉副本失败应返回明确错误，实得 %v", err)
	}
}

// TestExplicitReferenceBlocksTextToImage 显式参考图任务必须走图生图，不能改成文生图重画。
func TestExplicitReferenceBlocksTextToImage(t *testing.T) {
	s := &session{forceImg2Img: true}
	if out := s.handleDiffusionGeneration(map[string]any{"prompt": "a cat"}); !strings.Contains(out, "image_to_image") {
		t.Fatalf("带参考图时文生图应被拒绝，实得 %q", out)
	}
	if out := s.handlePortrait(map[string]any{"character": "月华"}); !strings.Contains(out, "image_to_image") {
		t.Fatalf("带参考图时立绘应被拒绝，实得 %q", out)
	}
}

// TestTextOnlyBlocksImageToImage 显式纯文生图任务不得调用图生图。
func TestTextOnlyBlocksImageToImage(t *testing.T) {
	s := &session{textOnly: true}
	out := s.handleImageToImage(map[string]any{"prompt": "a cat"})
	if !strings.Contains(out, "纯文生图") || !strings.Contains(out, "diffusion_generation") {
		t.Fatalf("纯文生图任务调用图生图应被拒绝，实得 %q", out)
	}
}

// TestImageToolsRequireExplicitHandle 图生图与超分必须由模型显式指定图片句柄。
func TestImageToolsRequireExplicitHandle(t *testing.T) {
	s := &session{env: fakeEnv{}}
	if out := s.handleImageToImage(map[string]any{"prompt": "a cat"}); !strings.Contains(out, "image_tag") || !strings.Contains(out, "list_images") {
		t.Fatalf("图生图缺少 image_tag 时应拒绝，实得 %q", out)
	}
	if out := s.handleUpscaleImage(map[string]any{}); !strings.Contains(out, "image_tag") || !strings.Contains(out, "list_images") {
		t.Fatalf("超分缺少 image_tag 时应拒绝，实得 %q", out)
	}
}

// TestOnlyImageToolsExposeImageTag 除图生图与超分外，其他工具不得提供图片参数。
func TestOnlyImageToolsExposeImageTag(t *testing.T) {
	for _, tool := range toolDefinitions() {
		properties, ok := tool.Function.Parameters["properties"].(map[string]any)
		if !ok {
			t.Fatalf("%s 的参数不是对象结构", tool.Function.Name)
		}
		_, hasImageTag := properties["image_tag"]
		want := tool.Function.Name == "image_to_image" || tool.Function.Name == "upscale_image"
		if hasImageTag != want {
			t.Fatalf("%s 的 image_tag 暴露状态应为 %v，实得 %v", tool.Function.Name, want, hasImageTag)
		}
	}
}

// TestSetRuntimeImages 钉住运行时消息的形态：句柄写在文字里，图片不带句柄（不叠印）。
func TestSetRuntimeImages(t *testing.T) {
	s := &session{}
	vision := "http://127.0.0.1:36789/file/read/multimedia/images/a.png"
	s.setRuntimeImages(ReferenceState{Handle: "@I.001", Vision: vision}, nil, "最新作品")

	if len(s.runtime) != 1 {
		t.Fatalf("应只有一条运行时消息，实际 %d 条", len(s.runtime))
	}
	items, ok := s.runtime[0].Content.([]agentbase.ContentPart)
	if !ok || len(items) != 2 {
		t.Fatalf("运行时消息应为文本+图片两项，实际 %#v", s.runtime[0].Content)
	}
	if items[0].Type != "text" || !strings.Contains(items[0].Text, "@I.001") {
		t.Fatalf("运行时消息文本应包含句柄，实际 %q", items[0].Text)
	}
	if items[1].Type != "image_url" || items[1].ImageURL == nil || items[1].ImageURL.URL != vision {
		t.Fatalf("运行时消息图片地址不符: %#v", items[1])
	}
	if items[1].ImageURL.Handle != "" {
		t.Fatalf("绘制者的参考图不得携带句柄（媒体层会叠印进像素），实际 %q", items[1].ImageURL.Handle)
	}
	if items[1].ImageURL.Detail != "low" {
		t.Fatalf("绘制者的参考图应走缩略图档 detail=low，实际 %q", items[1].ImageURL.Detail)
	}
}
