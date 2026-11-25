package transport

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chai2010/webp"
)

var testPNG = []byte{
	0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A,
	0x00, 0x00, 0x00, 0x0D, 0x49, 0x48, 0x44, 0x52,
	0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
	0x08, 0x06, 0x00, 0x00, 0x00, 0x1F, 0x15, 0xC4,
	0x89, 0x00, 0x00, 0x00, 0x0A, 0x49, 0x44, 0x41,
	0x54, 0x78, 0x9C, 0x63, 0x00, 0x01, 0x00, 0x00,
	0x05, 0x00, 0x01, 0x0D, 0x0A, 0x2D, 0xB4, 0x00,
	0x00, 0x00, 0x00, 0x49, 0x45, 0x4E, 0x44, 0xAE,
	0x42, 0x60, 0x82,
}

func TestToDataURIPassthrough(t *testing.T) {
	in := "data:image/png;base64," + base64.StdEncoding.EncodeToString(testPNG)
	out, err := toDataURI(in)
	if err != nil || out != in {
		t.Fatalf("合规的静态 PNG data URI 应原样返回: out=%q err=%v", out, err)
	}
}

func TestToDataURIReencodesWebP(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 16, 16))
	for y := 6; y < 10; y++ {
		for x := 6; x < 10; x++ {
			src.SetNRGBA(x, y, color.NRGBA{R: 220, G: 40, B: 40, A: 255})
		}
	}
	var raw bytes.Buffer
	if err := webp.Encode(&raw, src, &webp.Options{Lossless: true}); err != nil {
		t.Fatalf("编码测试 WebP 失败: %v", err)
	}
	in := "data:image/webp;base64," + base64.StdEncoding.EncodeToString(raw.Bytes())
	out, err := toDataURI(in)
	if err != nil {
		t.Fatalf("WebP 归一化失败: %v", err)
	}
	if !strings.HasPrefix(out, "data:image/jpeg;base64,") {
		t.Fatalf("WebP 必须以 JPEG 进入模型，实际前缀: %q", out[:min(40, len(out))])
	}
	payload, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(out, "data:image/jpeg;base64,"))
	if err != nil {
		t.Fatalf("解码归一化 JPEG 失败: %v", err)
	}
	img, err := jpeg.Decode(bytes.NewReader(payload))
	if err != nil {
		t.Fatalf("归一化产物不是合法 JPEG: %v", err)
	}
	// 透明底必须压成白底；若按黑底压平，角点会接近纯黑。
	r, g, b, _ := img.At(0, 0).RGBA()
	if r>>8 < 240 || g>>8 < 240 || b>>8 < 240 {
		t.Fatalf("透明区域未压成白底: RGB=(%d,%d,%d)", r>>8, g>>8, b>>8)
	}
}

func TestToDataURIFromLocalHTTP(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(testPNG)
	}))
	defer srv.Close()

	out, err := toDataURI(srv.URL + "/file/miniature/multimedia/a.png?tag=@I.001")
	if err != nil {
		t.Fatalf("本机图片转换失败: %v", err)
	}
	want := "data:image/png;base64," + base64.StdEncoding.EncodeToString(testPNG)
	if out != want {
		t.Fatalf("data URI 不匹配: %q", out)
	}
}

func TestToDataURIFromFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.png")
	if err := os.WriteFile(path, testPNG, 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := toDataURI(path)
	if err != nil {
		t.Fatalf("本地文件转换失败: %v", err)
	}
	if !strings.HasPrefix(out, "data:image/png;base64,") {
		t.Fatalf("data URI 前缀错误: %q", out)
	}
}

func TestToDataURIRejectsRemote(t *testing.T) {
	if _, err := toDataURI("https://example.com/a.png"); err == nil {
		t.Fatal("远程地址应当被拒绝")
	}
}

func TestNormalizeMessages(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(testPNG)
	}))
	defer srv.Close()

	msgs := []any{
		map[string]any{
			"role": "user",
			"content": []any{
				map[string]any{"type": "text", "text": "看看这张图"},
				map[string]any{"type": "image_url", "image_url": map[string]any{"url": srv.URL + "/file/miniature/multimedia/a.png"}},
			},
		},
	}
	out, err := normalizeMessages(msgs)
	if err != nil {
		t.Fatalf("规范化失败: %v", err)
	}
	first := out.([]any)[0].(map[string]any)
	part := first["content"].([]any)[1].(map[string]any)
	uri := part["image_url"].(map[string]any)["url"].(string)
	if !strings.HasPrefix(uri, "data:image/png;base64,") {
		t.Fatalf("图片未转为 data URI: %q", uri)
	}
}
