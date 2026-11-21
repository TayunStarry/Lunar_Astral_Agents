package plugin

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"

	"github.com/dop251/goja"

	"YaraFlow/internal/logger"
)

// ─── ImageInjector ───

// ImageInjector 提供主程序已缓存图片的读取接口。
// 插件沙箱不能读主程序 data/images 目录（file.readData 受路径穿越限制），
// 由主程序代读自身缓存后返回 base64，避免参考图 QQ 临时链接过期后重新下载失败。
type ImageInjector struct {
	ctx *InjectorContext
}

func NewImageInjector(ctx *InjectorContext) *ImageInjector {
	return &ImageInjector{ctx: ctx}
}

func (ii *ImageInjector) APIName() string { return "image" }

func (ii *ImageInjector) Inject() error {
	// 读取参考图属于文件读取能力
	if !ii.ctx.manifest.HasPermission("plugin.file.read") {
		return nil
	}

	imageAPI := map[string]any{
		"getCached": ii.createGetCached(),
		"loadValid": ii.createLoadValid(),
		"isImage":   ii.createIsImage(),
	}

	ii.ctx.mergeIntoYara("image", imageAPI)
	return nil
}

// createGetCached 实现 JS: yara.image.getCached(url) → base64 字符串
// 返回主程序已缓存/能下载到的图片 base64；不可用时返回 null，由插件回退处理。
func (ii *ImageInjector) createGetCached() func(goja.FunctionCall) goja.Value {
	return func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) < 1 {
			panic(ii.ctx.sandbox.Runtime().NewTypeError("image.getCached(url) requires 1 argument"))
		}
		url := call.Arguments[0].String()
		if url == "" {
			return ii.ctx.sandbox.Runtime().ToValue(goja.Null())
		}

		// 实际的缓存读取由主程序注入的回调实现（见 plugin Manager 的 SetImageCacheFn），
		// 该回调在拥有图片缓存的 processor/tool 包中实现，避免 plugin→tool 导入循环。
		fn := ii.ctx.imageCacheFn
		if fn == nil {
			return ii.ctx.sandbox.Runtime().ToValue(goja.Null())
		}
		b64, err := fn(url)
		if err != nil || b64 == "" {
			logger.Sugar.Debugw("[Plugin] image.getCached 未取到图片", "id", ii.ctx.pluginID, "error", err)
			return ii.ctx.sandbox.Runtime().ToValue(goja.Null())
		}
		return ii.ctx.sandbox.Runtime().ToValue(b64)
	}
}

// createLoadValid 实现 JS: yara.image.loadValid(relativePath) → base64 字符串
// 读取插件自身目录下的图片文件（相对插件根目录，语义同 yara.file.read），
// 在 Go 侧按真实字节做图片头校验，值有效则返回 base64，否则返回 null。
// 说明：必须走这里而非 JS 侧 isImageContent —— 二进制经 Go→goja 字符串传递时，
// 非 UTF-8 头字节（如 PNG 的 0x89）会被替换成 U+FFFD，导致 JS 的 indexOf("\x89PNG") 永远失败。
func (ii *ImageInjector) createLoadValid() func(goja.FunctionCall) goja.Value {
	return func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) < 1 {
			panic(ii.ctx.sandbox.Runtime().NewTypeError("image.loadValid(path) requires 1 argument"))
		}
		relativePath := call.Arguments[0].String()
		if relativePath == "" {
			return ii.ctx.sandbox.Runtime().ToValue(goja.Null())
		}

		cleaned, ok := ii.resolvePluginPath(relativePath)
		if !ok {
			panic(ii.ctx.sandbox.Runtime().NewTypeError("image.loadValid: path traversal detected"))
		}
		data, err := os.ReadFile(cleaned)
		if err != nil {
			logger.Sugar.Warnw("[Plugin] image.loadValid 读取失败", "id", ii.ctx.pluginID, "path", relativePath, "error", err)
			return ii.ctx.sandbox.Runtime().ToValue(goja.Null())
		}
		if !isValidImageBytes(data) {
			logger.Sugar.Debugw("[Plugin] image.loadValid 内容非有效图片", "id", ii.ctx.pluginID, "path", relativePath, "size", len(data))
			return ii.ctx.sandbox.Runtime().ToValue(goja.Null())
		}
		return ii.ctx.sandbox.Runtime().ToValue(base64.StdEncoding.EncodeToString(data))
	}
}

// createIsImage 实现 JS: yara.image.isImage(base64) → boolean
// 校验一段 base64 原始字节是否以合法图片头开头（在 Go 侧校验，语义可靠）。
func (ii *ImageInjector) createIsImage() func(goja.FunctionCall) goja.Value {
	return func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) < 1 {
			panic(ii.ctx.sandbox.Runtime().NewTypeError("image.isImage(base64) requires 1 argument"))
		}
		b64 := call.Arguments[0].String()
		if b64 == "" {
			return ii.ctx.sandbox.Runtime().ToValue(false)
		}
		data, err := base64.StdEncoding.DecodeString(b64)
		if err != nil {
			return ii.ctx.sandbox.Runtime().ToValue(false)
		}
		return ii.ctx.sandbox.Runtime().ToValue(isValidImageBytes(data))
	}
}

// resolvePluginPath 将相对插件根目录的路径换算为清洗后的绝对路径，并做路径穿越防护
func (ii *ImageInjector) resolvePluginPath(relativePath string) (string, bool) {
	fullPath := filepath.Join(ii.ctx.pluginDir, relativePath)
	cleaned := filepath.Clean(fullPath)
	pluginDirClean := filepath.Clean(ii.ctx.pluginDir)
	rel, err := filepath.Rel(pluginDirClean, cleaned)
	if err != nil || strings.HasPrefix(rel, "..") {
		return "", false
	}
	return cleaned, true
}

// isValidImageBytes 按真实字节检查图片文件头（PNG/JPEG/GIF/WebP/BMP）
func isValidImageBytes(data []byte) bool {
	if len(data) == 0 {
		return false
	}
	// PNG
	if len(data) >= 8 && bytesAt(data, 0, "\x89PNG\r\n\x1a\n") {
		return true
	}
	// JPEG
	if len(data) >= 3 && data[0] == 0xFF && data[1] == 0xD8 && data[2] == 0xFF {
		return true
	}
	// GIF8
	if len(data) >= 4 && bytesAt(data, 0, "GIF8") {
		return true
	}
	// WebP: RIFF....WEBP
	if len(data) >= 12 && bytesAt(data, 0, "RIFF") && bytesAt(data, 8, "WEBP") {
		return true
	}
	// BMP
	if len(data) >= 2 && data[0] == 'B' && data[1] == 'M' {
		return true
	}
	return false
}

// bytesAt 判断 data[offset:] 是否以 s 开头
func bytesAt(data []byte, offset int, s string) bool {
	if offset+len(s) > len(data) {
		return false
	}
	return string(data[offset:offset+len(s)]) == s
}
