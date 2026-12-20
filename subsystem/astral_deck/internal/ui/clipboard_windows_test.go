//go:build windows

package ui

import (
	"testing"
	"unicode/utf16"
)

func TestClipboardUTF16RoundTripChinese(t *testing.T) {
	text := "思考过程 · 琉璃立绘：夜晚星空下的银发少女"
	units := clipboardUTF16(text)
	if len(units) == 0 || units[len(units)-1] != 0 {
		t.Fatalf("UTF-16 序列必须以 NUL 结尾：%v", units)
	}
	got := string(utf16.Decode(units[:len(units)-1]))
	if got != text {
		t.Fatalf("中文往返不一致：%q != %q", got, text)
	}
	// 确认没有走 UTF-8 字节直传（那正是剪贴板乱码的根因）。
	for _, u := range units[:len(units)-1] {
		if u > 0x7f {
			return
		}
	}
	t.Fatalf("中文文本不应只包含 ASCII 码元：%v", units)
}
