package websearch

import (
	"strings"
	"testing"
)

func TestIsReadableContentType(t *testing.T) {
	cases := map[string]bool{
		"text/html; charset=utf-8": true,
		"application/xhtml+xml":    true,
		"application/json":         true,
		"":                         true,
		"application/zip":          false,
		"application/octet-stream": false,
		"application/pdf":          false,
		"image/jpeg":               false,
		"application/vnd.ms-excel": false,
	}
	for ct, want := range cases {
		if got := isReadableContentType(ct); got != want {
			t.Fatalf("content-type %q: got %v want %v", ct, got, want)
		}
	}
}

func TestLooksBinary(t *testing.T) {
	if looksBinary([]byte("<!doctype html><html><body>正常网页</body></html>")) {
		t.Fatal("正常 HTML 不应判为二进制")
	}
	if !looksBinary([]byte{0x50, 0x4b, 0x03, 0x04, 0x00, 0x00, 0x08, 0x00}) {
		t.Fatal("zip 文件头应判为二进制")
	}
}

func TestDecodeWebBodyGBK(t *testing.T) {
	// "中文测试" 的 GBK 编码
	gbk := []byte{0xd6, 0xd0, 0xce, 0xc4, 0xb2, 0xe2, 0xca, 0xd4}
	got := decodeWebBody(gbk, "text/html; charset=gbk")
	if !strings.Contains(got, "中文测试") {
		t.Fatalf("GBK 解码失败: %q", got)
	}
	// 未声明 charset 时按 GB18030 兜底
	if got := decodeWebBody(gbk, "text/html"); !strings.Contains(got, "中文测试") {
		t.Fatalf("GB18030 兜底失败: %q", got)
	}
}
