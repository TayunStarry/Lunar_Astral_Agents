package multimodal

// image_native_test.go 钉住生成/放大的像素入口：参考图与放大输入必须是原图字节。
//
// 这两条路径直接读 image_tag 对应的原图并 base64 交给原生层，
// 不经过媒体层 LoadFrames，因此不叠印句柄、不按视觉理解默认长边缩放。

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/protocol/agentbase"
)

// largeReferencePNG 生成一张长边明显超过视觉理解默认值 1024 的参考图。
func largeReferencePNG(t *testing.T, width, height int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			img.SetRGBA(x, y, color.RGBA{R: uint8(x % 251), G: uint8(y % 241), B: 0x5a, A: 0xff})
		}
	}
	buf := &bytes.Buffer{}
	if err := png.Encode(buf, img); err != nil {
		t.Fatalf("构造参考图失败: %v", err)
	}
	return buf.Bytes()
}

func TestGenerateImageNativeKeepsReferencePixelsRaw(t *testing.T) {
	orig := config.LocalDir
	config.LocalDir = t.TempDir()
	t.Cleanup(func() {
		agentbase.SetNativeImage(nil)
		config.LocalDir = orig
	})

	const width, height = 1600, 900
	raw := largeReferencePNG(t, width, height)
	rel := "multimedia/images/ref.png"
	path := filepath.Join(config.LocalDir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("创建参考图目录失败: %v", err)
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatalf("写入参考图失败: %v", err)
	}

	var captured string
	agentbase.SetNativeImage(func(_ context.Context, reqJSON string, _ func(step, total int)) (string, error) {
		captured = reqJSON
		return `{"images":["` + base64.StdEncoding.EncodeToString(largeReferencePNG(t, 8, 8)) + `"]}`, nil
	})

	task := GenerateTask{
		Prompt:    "图生图",
		BatchSize: 1,
		Width:     width,
		Height:    height,
		Steps:     8,
		Seed:      4242,
		CfgScale:  3.5,
		InitImg:   rel,
		Strength:  0.6,
	}
	if _, err := generateImageNative(task, width, height, 8, filepath.Join(config.LocalDir, "out.png"), nil); err != nil {
		t.Fatalf("生成失败: %v", err)
	}

	var req struct {
		InitImage string  `json:"init_image"`
		Width     int     `json:"width"`
		Height    int     `json:"height"`
		Seed      int64   `json:"seed"`
		Strength  float64 `json:"strength"`
	}
	if err := json.Unmarshal([]byte(captured), &req); err != nil {
		t.Fatalf("请求不是合法 JSON: %v", err)
	}
	if req.Width != width || req.Height != height {
		t.Fatalf("生成尺寸应由调用方给出，实得 %dx%d", req.Width, req.Height)
	}
	if req.Seed != task.Seed || req.Strength != task.Strength {
		t.Fatalf("seed/strength 丢失: %+v", req)
	}
	if strings.Contains(captured, "@I.") {
		t.Fatalf("生成请求不得出现图片句柄: %s", captured)
	}
	got, err := base64.StdEncoding.DecodeString(req.InitImage)
	if err != nil {
		t.Fatalf("init_image 不是合法 base64: %v", err)
	}
	if !bytes.Equal(got, raw) {
		t.Fatalf("init_image 必须是原图字节（不叠印、不缩放）")
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(got))
	if err != nil {
		t.Fatalf("init_image 解码失败: %v", err)
	}
	if cfg.Width != width || cfg.Height != height {
		t.Fatalf("init_image 被改尺寸: %dx%d，want %dx%d", cfg.Width, cfg.Height, width, height)
	}
	if sha256.Sum256(got) != sha256.Sum256(raw) {
		t.Fatal("init_image sha256 与原图不一致")
	}
}

func TestUpscaleNativeKeepsInputPixelsRaw(t *testing.T) {
	t.Cleanup(func() { agentbase.SetNativeImageUpscale(nil) })

	const width, height = 1600, 900
	raw := largeReferencePNG(t, width, height)

	var captured string
	agentbase.SetNativeImageUpscale(func(_ context.Context, reqJSON string) (string, error) {
		captured = reqJSON
		return `{"images":["` + base64.StdEncoding.EncodeToString(largeReferencePNG(t, 8, 8)) + `"]}`, nil
	})

	if _, err := upscaleNative(raw); err != nil {
		t.Fatalf("放大失败: %v", err)
	}

	var req struct {
		Image string `json:"image"`
	}
	if err := json.Unmarshal([]byte(captured), &req); err != nil {
		t.Fatalf("请求不是合法 JSON: %v", err)
	}
	if strings.Contains(captured, "@I.") {
		t.Fatalf("放大请求不得出现图片句柄: %s", captured)
	}
	got, err := base64.StdEncoding.DecodeString(req.Image)
	if err != nil {
		t.Fatalf("image 不是合法 base64: %v", err)
	}
	if !bytes.Equal(got, raw) {
		t.Fatalf("放大输入必须是原图字节（不叠印、不缩放）")
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(got))
	if err != nil {
		t.Fatalf("放大输入解码失败: %v", err)
	}
	if cfg.Width != width || cfg.Height != height {
		t.Fatalf("放大输入被改尺寸: %dx%d，want %dx%d", cfg.Width, cfg.Height, width, height)
	}
	if sha256.Sum256(got) != sha256.Sum256(raw) {
		t.Fatal("放大输入 sha256 与原图不一致")
	}
}
