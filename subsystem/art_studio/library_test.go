package main

import (
	"bytes"
	"testing"
)

// TestDecodeDataURLWithCodecsComma 验证带 codecs 逗号的视频 data URL 能正确解析基础 MIME 与字节。
func TestDecodeDataURLWithCodecsComma(t *testing.T) {
	data, mime, err := decodeDataURL("data:video/webm;codecs=vp8,opus;base64,AAAA")
	if err != nil || mime != "video/webm" || !bytes.Equal(data, []byte{0, 0, 0}) {
		t.Fatalf("decodeDataURL codecs 逗号失败：data=%v mime=%q err=%v", data, mime, err)
	}
	data, mime, err = decodeDataURL("data:image/png;base64,AAAA")
	if err != nil || mime != "image/png" || !bytes.Equal(data, []byte{0, 0, 0}) {
		t.Fatalf("decodeDataURL 普通 base64 失败：data=%v mime=%q err=%v", data, mime, err)
	}
	if _, _, err := decodeDataURL("data:text/plain,hello"); err == nil {
		t.Fatalf("非 base64 data URL 应返回错误")
	}
}
