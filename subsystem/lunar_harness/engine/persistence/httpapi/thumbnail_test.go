package httpapi

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"LunarSubsystem/LunarHarness/engine/config"
)

// TestThumbnailHandler 校验路径、JPEG 输出与磁盘缓存。
func TestThumbnailHandler(t *testing.T) {
	oldDir := config.LocalDir
	root := t.TempDir()
	config.LocalDir = root
	t.Cleanup(func() { config.LocalDir = oldDir })

	imageDir := filepath.Join(root, "multimedia")
	if err := os.MkdirAll(imageDir, 0o755); err != nil {
		t.Fatalf("创建媒体目录失败: %v", err)
	}
	src := image.NewRGBA(image.Rect(0, 0, 800, 600))
	for y := 0; y < 600; y++ {
		for x := 0; x < 800; x++ {
			src.Set(x, y, color.RGBA{R: uint8(x % 255), G: uint8(y % 255), B: 120, A: 255})
		}
	}
	var raw bytes.Buffer
	if err := png.Encode(&raw, src); err != nil {
		t.Fatalf("生成测试图片失败: %v", err)
	}
	if err := os.WriteFile(filepath.Join(imageDir, "sample.png"), raw.Bytes(), 0o644); err != nil {
		t.Fatalf("写入测试图片失败: %v", err)
	}

	req := httptest.NewRequest("GET", "/file/thumb/multimedia/sample.png?size=200", nil)
	rec := httptest.NewRecorder()
	ThumbnailHandler(rec, req)
	if rec.Code != 200 {
		t.Fatalf("状态码 = %d，响应 %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Type"); got != "image/jpeg" {
		t.Fatalf("Content-Type = %q，期望 image/jpeg", got)
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(rec.Body.Bytes()))
	if err != nil {
		t.Fatalf("解析缩略图失败: %v", err)
	}
	if cfg.Width > 200 || cfg.Height > 200 {
		t.Fatalf("缩略图尺寸 %dx%d 超过 200", cfg.Width, cfg.Height)
	}

	matches, _ := filepath.Glob(filepath.Join(root, "cache", "thumb", "*.jpg"))
	if len(matches) == 0 {
		t.Fatal("缩略图未落盘缓存")
	}

	bad := httptest.NewRequest("GET", "/file/thumb/documents/sample.png", nil)
	badRec := httptest.NewRecorder()
	ThumbnailHandler(badRec, bad)
	if badRec.Code != 403 {
		t.Fatalf("非 multimedia 路径应拒绝，实际 %d", badRec.Code)
	}
}
