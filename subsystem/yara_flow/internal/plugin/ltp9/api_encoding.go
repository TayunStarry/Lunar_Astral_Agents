package ltp9

// ==== engine.encoding 编解码（常驻基础能力，不参与 allow-* 开关） ====
// 提供 base64 / hex / url / utf8 四种编解码。base64/hex/url 入参与返回均为字符串；
// utf8Encode 返回字节整数数组、utf8Decode 接受整数数组/Uint8Array/ArrayBuffer/字符串，供二进制协议使用。

import (
	"encoding/base64"
	"encoding/hex"
	"net/url"
	"unicode/utf8"

	"github.com/dop251/goja"
)

// bindEncoding engine.encoding.*：纯编解码工具，常驻注入。
func bindEncoding(vm *goja.Runtime) *goja.Object {
	e := vm.NewObject()
	e.Set("base64Encode", func(data string) string { return base64.StdEncoding.EncodeToString([]byte(data)) })
	e.Set("base64Decode", func(s string) (string, error) {
		b, err := base64.StdEncoding.DecodeString(s)
		if err != nil {
			return "", err
		}
		return string(b), nil
	})
	e.Set("hexEncode", func(data string) string { return hex.EncodeToString([]byte(data)) })
	e.Set("hexDecode", func(s string) (string, error) {
		b, err := hex.DecodeString(s)
		if err != nil {
			return "", err
		}
		return string(b), nil
	})
	e.Set("urlEncode", func(s string) string { return url.QueryEscape(s) })
	e.Set("urlDecode", func(s string) (string, error) {
		out, err := url.QueryUnescape(s)
		if err != nil {
			return "", err
		}
		return out, nil
	})
	// utf8 编解码：utf8Encode 返回字节整数数组（供二进制协议打包字符串），
	// utf8Decode 接受整数数组/Uint8Array/ArrayBuffer/字符串并还原为 UTF-8 文本。
	e.Set("utf8Encode", func(s string) []int {
		out := make([]int, 0, len(s))
		for _, r := range s {
			buf := make([]byte, utf8.RuneLen(r))
			n := utf8.EncodeRune(buf, r)
			for i := 0; i < n; i++ {
				out = append(out, int(buf[i]))
			}
		}
		return out
	})
	e.Set("utf8Decode", func(v goja.Value) string { return string(valueToBytes(v)) })
	return e
}
