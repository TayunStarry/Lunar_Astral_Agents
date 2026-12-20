package runtime

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"LunarSubsystem/SelenodeRuntime/priorirouting"
)

func makeTestPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y += 32 {
		for x := 0; x < w; x += 32 {
			img.Set(x, y, color.RGBA{R: 200, G: 80, B: 40, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestPrepareImagePassthroughUnder768(t *testing.T) {
	data := makeTestPNG(t, 640, 480)
	b64 := base64.StdEncoding.EncodeToString(data)
	got, err := (runtimePriorBackend{}).PrepareImage(context.Background(), "", priorirouting.ImagePrepareRequest{
		ImageBase64: b64, ImageMime: "image/png", MaxEdge: 768,
	})
	if err != nil {
		t.Fatalf("小图预处理失败: %v", err)
	}
	if got.Info.Resized || got.Info.OriginalWidth != 640 || got.Info.Width != 640 || got.ImageBase64 != b64 || got.ImageMime != "image/png" {
		t.Fatalf("小图应原样透传: %+v", got.Info)
	}
}

func TestPrepareImageScalesOver768WithEngineFFmpeg(t *testing.T) {
	repoFFmpeg, _ := filepath.Abs(filepath.Join("..", "..", "..", "local_data", "engine", "ffmpeg", "ffmpeg.exe"))
	if _, err := os.Stat(repoFFmpeg); err != nil {
		t.Skipf("未找到引擎 FFmpeg，跳过真实缩放测试: %v", err)
	}
	t.Setenv("PRIOR_FFMPEG_PATH", repoFFmpeg)

	data := makeTestPNG(t, 1600, 1200)
	got, err := (runtimePriorBackend{}).PrepareImage(context.Background(), "", priorirouting.ImagePrepareRequest{
		ImageBase64: base64.StdEncoding.EncodeToString(data), ImageMime: "image/png", MaxEdge: 768,
	})
	if err != nil {
		t.Fatalf("大图预处理失败: %v", err)
	}
	if !got.Info.Resized {
		t.Fatalf("1600x1200 应触发缩放: %+v", got.Info)
	}
	if got.Info.OriginalWidth != 1600 || got.Info.OriginalHeight != 1200 {
		t.Fatalf("原图尺寸记录错误: %+v", got.Info)
	}
	if got.Info.Width > 768 || got.Info.Height > 768 || got.Info.Width <= 0 || got.Info.Height <= 0 {
		t.Fatalf("缩放后尺寸超限: %+v", got.Info)
	}
	if got.ImageMime != "image/png" {
		t.Fatalf("缩放输出应为 PNG: %q", got.ImageMime)
	}
	out, err := base64.StdEncoding.DecodeString(got.ImageBase64)
	if err != nil {
		t.Fatalf("缩放结果 base64 非法: %v", err)
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(out))
	if err != nil {
		t.Fatalf("缩放结果不是合法 PNG: %v", err)
	}
	if cfg.Width != got.Info.Width || cfg.Height != got.Info.Height {
		t.Fatalf("记录尺寸与图片实际尺寸不一致: info=%+v actual=%dx%d", got.Info, cfg.Width, cfg.Height)
	}
	// 等比缩放：4:3 输入应得到 768x576。
	if cfg.Width != 768 || cfg.Height != 576 {
		t.Fatalf("等比缩放结果应为 768x576，实得 %dx%d", cfg.Width, cfg.Height)
	}
}
