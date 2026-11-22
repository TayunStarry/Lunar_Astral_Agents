package multimodal

import (
	"bytes"
	"image"
	"image/color"
	"image/gif"
	"image/png"
	"path/filepath"
	"testing"
)

// TestVisionThumbnailStaticAndCache 缩略图必须是 JPEG，且第二次请求命中缓存。
func TestVisionThumbnailStaticAndCache(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 1200, 800))
	for y := 0; y < 800; y++ {
		for x := 0; x < 1200; x++ {
			src.Set(x, y, color.RGBA{R: uint8(x % 255), G: uint8(y % 255), B: 180, A: 255})
		}
	}
	var raw bytes.Buffer
	if err := png.Encode(&raw, src); err != nil {
		t.Fatalf("生成测试 PNG 失败: %v", err)
	}
	cache := filepath.Join(t.TempDir(), "thumb.jpg")
	data, mime, cached, err := VisionThumbnail(raw.Bytes(), cache, 320)
	if err != nil {
		t.Fatalf("生成缩略图失败: %v", err)
	}
	if cached {
		t.Fatal("首次生成不应命中缓存")
	}
	if mime != "image/jpeg" {
		t.Fatalf("缩略图 MIME = %q，期望 image/jpeg", mime)
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("解析缩略图失败: %v", err)
	}
	if cfg.Width > 320 || cfg.Height > 320 {
		t.Fatalf("缩略图尺寸 %dx%d 超过 320", cfg.Width, cfg.Height)
	}
	again, _, cachedAgain, err := VisionThumbnail(raw.Bytes(), cache, 320)
	if err != nil || !cachedAgain {
		t.Fatalf("第二次请求应命中缓存，err=%v cached=%v", err, cachedAgain)
	}
	if !bytes.Equal(data, again) {
		t.Fatal("缓存命中后返回内容不一致")
	}
}

// TestVisionThumbnailAnimatedGifUsesFirstFrame 动图缩略图必须转成静态 JPEG。
func TestVisionThumbnailAnimatedGifUsesFirstFrame(t *testing.T) {
	palette := color.Palette{color.Black, color.White}
	frames := make([]*image.Paletted, 2)
	for index := range frames {
		frame := image.NewPaletted(image.Rect(0, 0, 64, 64), palette)
		value := uint8(index)
		for y := 0; y < 64; y++ {
			for x := 0; x < 64; x++ {
				frame.SetColorIndex(x, y, value)
			}
		}
		frames[index] = frame
	}
	var raw bytes.Buffer
	if err := gif.EncodeAll(&raw, &gif.GIF{Image: frames, Delay: []int{10, 10}}); err != nil {
		t.Fatalf("生成测试 GIF 失败: %v", err)
	}
	data, mime, _, err := VisionThumbnail(raw.Bytes(), filepath.Join(t.TempDir(), "thumb.jpg"), 128)
	if err != nil {
		t.Fatalf("生成 GIF 缩略图失败: %v", err)
	}
	if mime != "image/jpeg" {
		t.Fatalf("GIF 缩略图 MIME = %q，期望 image/jpeg", mime)
	}
	if _, format, err := image.Decode(bytes.NewReader(data)); err != nil || format != "jpeg" {
		t.Fatalf("GIF 缩略图应为 JPEG，实际 format=%q err=%v", format, err)
	}
}
