package resource

// register_test.go 外部程序直写产物的登记衔接（RegisterAbsPath）

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

// testPNG 生成一张 2×2 纯色 PNG（内容不同 → 哈希不同）
func testPNG(t *testing.T, r, g, b uint8) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	for x := 0; x < 2; x++ {
		for y := 0; y < 2; y++ {
			img.Set(x, y, color.RGBA{R: r, G: g, B: b, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("构造测试图片失败: %v", err)
	}
	return buf.Bytes()
}

// TestRegisterAbsPathGeneratedProduct 生成目录按绝对路径登记：
// 产物落盘即拿到句柄；同内容再落一次时写入件让位，返回实际存活路径。
func TestRegisterAbsPathGeneratedProduct(t *testing.T) {
	tmp := setupArchiveTest(t)
	dir := filepath.Join(tmp, "multimedia", "generated")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatalf("准备生成目录失败: %v", err)
	}
	// generated 不是派生缓存，必须参与登记与判重
	if IsIgnoredStoragePath("multimedia/generated/20260101_120000.png") {
		t.Fatalf("multimedia/generated 不应被派生缓存规则排除")
	}

	body := testPNG(t, 10, 20, 30)
	firstAbs := filepath.Join(dir, "20260101_120000.png")
	if err := os.WriteFile(firstAbs, body, 0644); err != nil {
		t.Fatalf("写入首个产物失败: %v", err)
	}
	rel, handle := RegisterAbsPath(firstAbs)
	if rel != "multimedia/generated/20260101_120000.png" {
		t.Errorf("首次登记应保留原路径: %s", rel)
	}
	if handle == "" {
		t.Fatalf("首个产物未拿到句柄")
	}
	t.Logf("首次登记：路径=%s 句柄=%s", rel, handle)

	// sd-cli 又生成了一张内容相同的图片（文件名不同）
	dupAbs := filepath.Join(dir, "20260102_120000.png")
	if err := os.WriteFile(dupAbs, body, 0644); err != nil {
		t.Fatalf("写入重复产物失败: %v", err)
	}
	dupRel, dupHandle := RegisterAbsPath(dupAbs)
	if dupRel != rel || dupHandle != handle {
		t.Errorf("重复产物应沿用既有实体: %s/%s → %s/%s", rel, handle, dupRel, dupHandle)
	}
	if fileExists(dupAbs) {
		t.Errorf("重复产物的写入件应被收回: %s", dupAbs)
	}
	t.Logf("重复登记：返回路径=%s 句柄=%s，写入件仍在=%v", dupRel, dupHandle, fileExists(dupAbs))
	t.Logf("实际存活文件=%s", filepath.Join(dir, "20260101_120000.png"))

	// LocalDir 之外的路径不登记，返回空路径由调用方保留原路径
	outside := filepath.Join(t.TempDir(), "outside.png")
	if err := os.WriteFile(outside, testPNG(t, 1, 2, 3), 0644); err != nil {
		t.Fatalf("写入外部文件失败: %v", err)
	}
	if outsideRel, outsideHandle := RegisterAbsPath(outside); outsideRel != "" || outsideHandle != "" {
		t.Errorf("LocalDir 之外的路径不应登记: %s/%s", outsideRel, outsideHandle)
	}
}
