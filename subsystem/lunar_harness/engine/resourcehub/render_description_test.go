package resourcehub

// render_description_test.go 统一描述调度验收：单一写回、来源记录、定向问题隔离与占位不入库。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/resource"
)

func setupDescriptionTest(t *testing.T) {
	t.Helper()
	origLocal, origArchive := config.LocalDir, config.ArchiveDBPath
	config.LocalDir = t.TempDir()
	config.ArchiveDBPath = filepath.Join(config.LocalDir, "database", "db", "handles.db")
	Invalidate()
	SetHooks(Hooks{})
	t.Cleanup(func() {
		SetHooks(Hooks{})
		_ = resource.Close()
		Invalidate()
		config.LocalDir = origLocal
		config.ArchiveDBPath = origArchive
	})
	if err := resource.Init(config.ArchiveDBPath); err != nil {
		t.Fatalf("初始化句柄库失败: %v", err)
	}
}

func writeDescriptionBlob(t *testing.T, rel string, data []byte) {
	t.Helper()
	abs := filepath.Join(config.LocalDir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		t.Fatalf("创建测试目录失败: %v", err)
	}
	if err := os.WriteFile(abs, data, 0o644); err != nil {
		t.Fatalf("写入测试实体失败: %v", err)
	}
}

func admitDescriptionImage(t *testing.T, rel, name string) resource.AdmitResult {
	t.Helper()
	writeDescriptionBlob(t, rel, []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0x00})
	admitted, err := resource.Admit(resource.AdmitInput{
		SourceKind: resource.SourceKindPath,
		Source:     rel,
		Name:       name,
		KindHint:   resource.KindImage,
	})
	if err != nil {
		t.Fatalf("登记图片失败: %v", err)
	}
	return admitted
}

// TestRenderImageDescriptionWrittenOnce 图片描述只生成、写回一次；定向问题绕过缓存且不污染描述。
func TestRenderImageDescriptionWrittenOnce(t *testing.T) {
	setupDescriptionTest(t)
	admitted := admitDescriptionImage(t, "multimedia/cat.png", "cat.png")
	calls := 0
	SetHooks(Hooks{DescribeMedia: func(handle, ask string) string {
		if strings.TrimSpace(ask) != "" {
			return "定向回答：猫是橘色的"
		}
		calls++
		return "一只橘猫趴在窗台上晒太阳"
	}})

	text, handle, err := RenderHandle(admitted.Handle, "")
	if err != nil {
		t.Fatalf("渲染图片失败: %v", err)
	}
	if handle != admitted.Handle || !strings.Contains(text, "橘猫") || calls != 1 {
		t.Fatalf("首次渲染异常: handle=%s calls=%d text=%q", handle, calls, text)
	}
	res, ok := resource.Lookup(admitted.Handle)
	if !ok || resource.DescriptionOf(res) != "一只橘猫趴在窗台上晒太阳" {
		t.Fatalf("描述未统一写回: ok=%v desc=%q", ok, resource.DescriptionOf(res))
	}
	if res.ParseSource != resource.DescriptionSourceVisionImage {
		t.Fatalf("来源应为 %s，实际 %q", resource.DescriptionSourceVisionImage, res.ParseSource)
	}

	again, _, err := RenderHandle(admitted.Handle, "")
	if err != nil || !strings.Contains(again, "橘猫") || calls != 1 {
		t.Fatalf("第二次渲染应命中缓存且不调用生成器: calls=%d err=%v text=%q", calls, err, again)
	}

	targeted, _, err := RenderHandle(admitted.Handle, "猫是什么颜色？")
	if err != nil || !strings.Contains(targeted, "定向回答") {
		t.Fatalf("定向问题应返回定向回答: err=%v text=%q", err, targeted)
	}
	res, _ = resource.Lookup(admitted.Handle)
	if resource.DescriptionOf(res) != "一只橘猫趴在窗台上晒太阳" ||
		res.ParseSource != resource.DescriptionSourceVisionImage {
		t.Fatalf("定向回答不得覆盖共用描述: desc=%q source=%q", resource.DescriptionOf(res), res.ParseSource)
	}
}

// TestRenderImagePlaceholderNotPersisted 无生成能力时的占位文案不写入描述。
func TestRenderImagePlaceholderNotPersisted(t *testing.T) {
	setupDescriptionTest(t)
	admitted := admitDescriptionImage(t, "multimedia/plain.png", "plain.png")
	text, _, err := RenderHandle(admitted.Handle, "")
	if err != nil {
		t.Fatalf("渲染图片失败: %v", err)
	}
	if !strings.Contains(text, "暂无描述") {
		t.Fatalf("应返回占位说明，实际 %q", text)
	}
	res, _ := resource.Lookup(admitted.Handle)
	if resource.DescriptionOf(res) != "" || res.ParseState == resource.ParseReady {
		t.Fatalf("占位文案不得入库: desc=%q state=%q", resource.DescriptionOf(res), res.ParseState)
	}
}

// TestRenderVideoDescriptionSources 本地视频与 B 站页面描述按各自来源写回一次。
func TestRenderVideoDescriptionSources(t *testing.T) {
	setupDescriptionTest(t)
	writeDescriptionBlob(t, "multimedia/clip.mp4", []byte("fake-video"))
	local, err := resource.Admit(resource.AdmitInput{
		SourceKind: resource.SourceKindPath,
		Source:     "multimedia/clip.mp4",
		Name:       "clip.mp4",
		KindHint:   resource.KindVideo,
	})
	if err != nil {
		t.Fatalf("登记本地视频失败: %v", err)
	}
	bili, err := resource.AdmitURL(resource.URLAdmitInput{
		URL:      "https://www.bilibili.com/video/BV1DLpF6r6pH",
		Title:    "测试视频",
		Origin:   resource.OriginChannel,
		KindHint: resource.KindVideo,
	})
	if err != nil {
		t.Fatalf("登记 B 站页面失败: %v", err)
	}
	videoCalls := 0
	SetHooks(Hooks{
		DescribeVideo: func(rawURL, ask string) (string, error) {
			if strings.TrimSpace(ask) != "" {
				return "定向视频回答", nil
			}
			videoCalls++
			return "一段海边日落延时摄影", nil
		},
	})
	if err := resource.SetDescription(bili.ID, "UP 主分享本地部署模型实测，弹幕讨论显存占用。", resource.DescriptionSourceBilibiliWatch); err != nil {
		t.Fatalf("写入 B 站切片描述失败: %v", err)
	}

	text, _, err := RenderHandle(local.Handle, "")
	if err != nil || !strings.Contains(text, "延时摄影") || videoCalls != 1 {
		t.Fatalf("本地视频首次渲染异常: calls=%d err=%v text=%q", videoCalls, err, text)
	}
	localRes, _ := resource.Lookup(local.Handle)
	if resource.DescriptionOf(localRes) != "一段海边日落延时摄影" ||
		localRes.ParseSource != resource.DescriptionSourceVisionVideo {
		t.Fatalf("本地视频描述来源异常: desc=%q source=%q", resource.DescriptionOf(localRes), localRes.ParseSource)
	}
	_, _, _ = RenderHandle(local.Handle, "")
	if videoCalls != 1 {
		t.Fatalf("本地视频描述应命中缓存，实际调用 %d 次", videoCalls)
	}

	text, _, err = RenderHandle(bili.Handle, "")
	if err != nil || !strings.Contains(text, "显存占用") {
		t.Fatalf("B 站页面渲染异常: err=%v text=%q", err, text)
	}
	biliRes, _ := resource.Lookup(bili.Handle)
	if resource.DescriptionOf(biliRes) != "UP 主分享本地部署模型实测，弹幕讨论显存占用。" ||
		biliRes.ParseSource != resource.DescriptionSourceBilibiliWatch {
		t.Fatalf("B 站切片描述来源异常: desc=%q source=%q", resource.DescriptionOf(biliRes), biliRes.ParseSource)
	}
	targeted, _, err := RenderHandle(bili.Handle, "讲了什么？")
	if err != nil || !strings.Contains(targeted, "显存占用") {
		t.Fatalf("B 站定向问题应答: err=%v text=%q", err, targeted)
	}
	biliRes, _ = resource.Lookup(bili.Handle)
	if resource.DescriptionOf(biliRes) != "UP 主分享本地部署模型实测，弹幕讨论显存占用。" {
		t.Fatalf("B 站定向回答不得覆盖描述: desc=%q", resource.DescriptionOf(biliRes))
	}
	if videoCalls != 1 {
		t.Fatalf("B 站页面应直接读取切片描述，不应触发本地视频管线，calls=%d", videoCalls)
	}
}
