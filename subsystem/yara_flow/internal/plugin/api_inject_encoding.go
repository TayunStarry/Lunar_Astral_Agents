package plugin

import (
	"encoding/base64"
	"encoding/hex"
	"net/url"
	"unicode/utf8"

	"github.com/dop251/goja"
)

// ─── EncodingInjector ───
// 向 JS 插件注入 yara.encoding 对象，提供 base64/hex/URL/UTF-8 编解码能力
// 纯计算，无副作用，无需网络或文件权限

type EncodingInjector struct {
	ctx *InjectorContext
}

func NewEncodingInjector(ctx *InjectorContext) *EncodingInjector {
	return &EncodingInjector{ctx: ctx}
}

func (ei *EncodingInjector) APIName() string { return "encoding" }

func (ei *EncodingInjector) Inject() error {
	if !ei.ctx.manifest.HasPermission("encoding.use") {
		return nil
	}

	encodingAPI := map[string]any{
		"base64Encode": ei.createBase64Encode(),
		"base64Decode": ei.createBase64Decode(),
		"hexEncode":    ei.createHexEncode(),
		"hexDecode":    ei.createHexDecode(),
		"urlEncode":    ei.createURLEncode(),
		"urlDecode":    ei.createURLDecode(),
		"utf8Encode":   ei.createUTF8Encode(),
		"utf8Decode":   ei.createUTF8Decode(),
	}

	ei.ctx.mergeIntoYara("encoding", encodingAPI)
	return nil
}

// ─── Base64 ───

func (ei *EncodingInjector) createBase64Encode() func(goja.FunctionCall) goja.Value {
	return func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) < 1 {
			panic(ei.ctx.sandbox.Runtime().NewTypeError("encoding.base64Encode(data) requires 1 argument"))
		}
		data := argToBytes(call.Arguments[0])
		encoded := base64.StdEncoding.EncodeToString(data)
		return ei.ctx.sandbox.Runtime().ToValue(encoded)
	}
}

func (ei *EncodingInjector) createBase64Decode() func(goja.FunctionCall) goja.Value {
	return func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) < 1 {
			panic(ei.ctx.sandbox.Runtime().NewTypeError("encoding.base64Decode(str) requires 1 argument"))
		}
		str := call.Arguments[0].String()
		decoded, err := base64.StdEncoding.DecodeString(str)
		if err != nil {
			panic(ei.ctx.sandbox.Runtime().NewTypeError("encoding.base64Decode: invalid base64 string: " + err.Error()))
		}
		// 返回整数数组，与 yara.network 的字节数组约定一致
		result := make([]int, len(decoded))
		for i, b := range decoded {
			result[i] = int(b)
		}
		return ei.ctx.sandbox.Runtime().ToValue(result)
	}
}

// ─── Hex ───

func (ei *EncodingInjector) createHexEncode() func(goja.FunctionCall) goja.Value {
	return func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) < 1 {
			panic(ei.ctx.sandbox.Runtime().NewTypeError("encoding.hexEncode(data) requires 1 argument"))
		}
		data := argToBytes(call.Arguments[0])
		encoded := hex.EncodeToString(data)
		return ei.ctx.sandbox.Runtime().ToValue(encoded)
	}
}

func (ei *EncodingInjector) createHexDecode() func(goja.FunctionCall) goja.Value {
	return func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) < 1 {
			panic(ei.ctx.sandbox.Runtime().NewTypeError("encoding.hexDecode(str) requires 1 argument"))
		}
		str := call.Arguments[0].String()
		decoded, err := hex.DecodeString(str)
		if err != nil {
			panic(ei.ctx.sandbox.Runtime().NewTypeError("encoding.hexDecode: invalid hex string: " + err.Error()))
		}
		result := make([]int, len(decoded))
		for i, b := range decoded {
			result[i] = int(b)
		}
		return ei.ctx.sandbox.Runtime().ToValue(result)
	}
}

// ─── URL ───

func (ei *EncodingInjector) createURLEncode() func(goja.FunctionCall) goja.Value {
	return func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) < 1 {
			panic(ei.ctx.sandbox.Runtime().NewTypeError("encoding.urlEncode(str) requires 1 argument"))
		}
		str := call.Arguments[0].String()
		encoded := url.QueryEscape(str)
		return ei.ctx.sandbox.Runtime().ToValue(encoded)
	}
}

func (ei *EncodingInjector) createURLDecode() func(goja.FunctionCall) goja.Value {
	return func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) < 1 {
			panic(ei.ctx.sandbox.Runtime().NewTypeError("encoding.urlDecode(str) requires 1 argument"))
		}
		str := call.Arguments[0].String()
		decoded, err := url.QueryUnescape(str)
		if err != nil {
			panic(ei.ctx.sandbox.Runtime().NewTypeError("encoding.urlDecode: invalid URL encoding: " + err.Error()))
		}
		return ei.ctx.sandbox.Runtime().ToValue(decoded)
	}
}

// ─── UTF-8 ───

func (ei *EncodingInjector) createUTF8Encode() func(goja.FunctionCall) goja.Value {
	return func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) < 1 {
			panic(ei.ctx.sandbox.Runtime().NewTypeError("encoding.utf8Encode(str) requires 1 argument"))
		}
		str := call.Arguments[0].String()
		result := make([]int, 0, len(str)*3)
		for _, r := range str {
			buf := make([]byte, utf8.UTFMax)
			n := utf8.EncodeRune(buf, r)
			for i := 0; i < n; i++ {
				result = append(result, int(buf[i]))
			}
		}
		return ei.ctx.sandbox.Runtime().ToValue(result)
	}
}

func (ei *EncodingInjector) createUTF8Decode() func(goja.FunctionCall) goja.Value {
	return func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) < 1 {
			panic(ei.ctx.sandbox.Runtime().NewTypeError("encoding.utf8Decode(bytes) requires 1 argument"))
		}
		bytes := argToBytes(call.Arguments[0])
		return ei.ctx.sandbox.Runtime().ToValue(string(bytes))
	}
}
