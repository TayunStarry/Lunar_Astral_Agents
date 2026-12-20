//go:build windows

package desktoppet

// gdiplus_text_windows.go GDI+ 字体族缓存、路径文字与文本测量绘制。

import (
	"sync"
	"syscall"
	"unsafe"
)

// fontFamily 加载字体族（按顺序尝试候选字体，返回第一个可用的）。
func loadFontFamily(names ...string) uintptr {
	// 字体族必须在 GDI+ 启动后再创建，否则返回空句柄。
	if err := ensureGdiplus(); err != nil {
		return 0
	}
	for _, name := range names {
		wide, err := syscall.UTF16FromString(name)
		if err != nil || len(wide) == 0 {
			continue
		}
		var family uintptr
		status, _, _ := procGdiCreateFontFamily.Call(
			uintptr(unsafe.Pointer(&wide[0])), 0, uintptr(unsafe.Pointer(&family)))
		if int32(status) == 0 && family != 0 {
			return family
		}
	}
	return 0
}

// addTextPath 把一段文本转成矢量路径并返回其墨迹边界。
func addTextPath(family uintptr, bold bool, pixelSize float64, text string) (uintptr, gdiplusRectF, bool) {
	if family == 0 || text == "" {
		return 0, gdiplusRectF{}, false
	}
	wide, err := syscall.UTF16FromString(text)
	if err != nil || len(wide) <= 1 {
		return 0, gdiplusRectF{}, false
	}
	var format uintptr
	procGdiCreateStringFormat.Call(0, 0, uintptr(unsafe.Pointer(&format)))
	if format == 0 {
		return 0, gdiplusRectF{}, false
	}
	defer procGdiDeleteStringFormat.Call(format)
	procGdiSetStringFormatFlags.Call(format, gdiPlusStringFormatNoWrap|gdiPlusStringFormatNoClip)

	path := gdiNewPath()
	if path == 0 {
		return 0, gdiplusRectF{}, false
	}
	style := uintptr(0)
	if bold {
		style = 1
	}
	layout := gdiplusRectF{x: 0, y: 0, width: 100000, height: 100000}
	status, _, _ := procGdiAddPathString.Call(
		path,
		uintptr(unsafe.Pointer(&wide[0])),
		uintptr(len(wide)-1),
		family,
		style,
		f32(pixelSize),
		uintptr(unsafe.Pointer(&layout)),
		format,
	)
	if int32(status) != 0 {
		procGdiDeletePath.Call(path)
		return 0, gdiplusRectF{}, false
	}
	var bounds gdiplusRectF
	status, _, _ = procGdiGetPathWorldBounds.Call(path, uintptr(unsafe.Pointer(&bounds)), 0, 0)
	if int32(status) != 0 || bounds.width <= 0 || bounds.height <= 0 {
		procGdiDeletePath.Call(path)
		return 0, gdiplusRectF{}, false
	}
	return path, bounds, true
}

func transformPathTranslate(path uintptr, dx, dy float64) {
	var matrix uintptr
	procGdiCreateMatrix2.Call(f32(1), 0, 0, f32(1), f32(dx), f32(dy), uintptr(unsafe.Pointer(&matrix)))
	if matrix == 0 {
		return
	}
	procGdiTransformPath.Call(path, matrix)
	procGdiDeleteMatrix.Call(matrix)
}

// 对齐常量（drawText 的锚点含义）。
const (
	alignNear   = 0
	alignCenter = 1
	alignFar    = 2
)

// measureText 测量文本墨迹尺寸。
func (c *gdiCanvas) measureText(family uintptr, bold bool, pixelSize float64, text string) (float64, float64) {
	path, bounds, ok := addTextPath(family, bold, pixelSize, text)
	if !ok {
		return 0, 0
	}
	procGdiDeletePath.Call(path)
	return float64(bounds.width), float64(bounds.height)
}

// drawText 按锚点与对齐方式绘制矢量文本（左/中/右，上/中/下）。
func (c *gdiCanvas) drawText(family uintptr, bold bool, pixelSize float64, text string, color uint32,
	anchorX, anchorY float64, hAlign, vAlign int) (float64, float64) {
	path, bounds, ok := addTextPath(family, bold, pixelSize, text)
	if !ok {
		return 0, 0
	}
	left := float64(bounds.x)
	top := float64(bounds.y)
	w := float64(bounds.width)
	h := float64(bounds.height)
	dx := anchorX - left
	dy := anchorY - top
	switch hAlign {
	case alignCenter:
		dx = anchorX - (left + w/2)
	case alignFar:
		dx = anchorX - (left + w)
	}
	switch vAlign {
	case alignCenter:
		dy = anchorY - (top + h/2)
	case alignFar:
		dy = anchorY - (top + h)
	}
	transformPathTranslate(path, dx, dy)
	gdiFillPath(c.graphics, path, color)
	procGdiDeletePath.Call(path)
	return w, h
}

// roundedRectPath 创建独立圆角矩形路径（供带变换的绘制复用）。
func roundedRectPath(x, y, w, h, radius float64) uintptr {
	path := gdiNewPath()
	if path == 0 {
		return 0
	}
	addRoundRect(path, x, y, w, h, radius)
	return path
}

var gdiFontMu sync.Mutex

// sharedFontFamily 按候选顺序加载并缓存字体族（状态胶囊 / 设置面板 / 键帽共用）。
func sharedFontFamily(names ...string) uintptr {
	gdiFontMu.Lock()
	defer gdiFontMu.Unlock()
	key := ""
	for i, name := range names {
		if i > 0 {
			key += "|"
		}
		key += name
	}
	if family, ok := gdiFontFamilies[key]; ok && family != 0 {
		return family
	}
	family := loadFontFamily(names...)
	if family != 0 {
		gdiFontFamilies[key] = family
	}
	return family
}

// measureTextGdi 用 GDI+ 矢量文本测量指定字号的文本宽度与高度。
func measureTextGdi(names []string, bold bool, pixelSize float64, text string) (float64, float64) {
	family := sharedFontFamily(names...)
	if family == 0 || text == "" {
		return 0, 0
	}
	path, bounds, ok := addTextPath(family, bold, pixelSize, text)
	if !ok {
		return 0, 0
	}
	procGdiDeletePath.Call(path)
	return float64(bounds.width), float64(bounds.height)
}

// premultiplyBGRA 把直通 alpha 的 BGRA 位图转成 UpdateLayeredWindow 需要的预乘格式。
func premultiplyBGRA(src []byte) []byte {
	dst := make([]byte, len(src))
	for i := 0; i+3 < len(src); i += 4 {
		a := uint32(src[i+3])
		if a == 0 {
			continue
		}
		dst[i+0] = byte(uint32(src[i+0]) * a / 255)
		dst[i+1] = byte(uint32(src[i+1]) * a / 255)
		dst[i+2] = byte(uint32(src[i+2]) * a / 255)
		dst[i+3] = byte(a)
	}
	return dst
}
