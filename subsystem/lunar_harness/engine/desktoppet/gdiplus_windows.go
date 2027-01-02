//go:build windows

package desktoppet

// gdiplus_windows.go 超轻量 GDI+ 绘图封装：绑定、画布与基础图元绘制。

import (
	"fmt"
	"math"
	"sync"
	"syscall"
	"unsafe"
)

var (
	gdiplusDLL = syscall.NewLazyDLL("gdiplus.dll")

	procGdiplusStartup          = gdiplusDLL.NewProc("GdiplusStartup")
	procGdiCreateBitmapScan0    = gdiplusDLL.NewProc("GdipCreateBitmapFromScan0")
	procGdiDisposeImage         = gdiplusDLL.NewProc("GdipDisposeImage")
	procGdiGetImageGfx          = gdiplusDLL.NewProc("GdipGetImageGraphicsContext")
	procGdiDeleteGraphics       = gdiplusDLL.NewProc("GdipDeleteGraphics")
	procGdiGraphicsClear        = gdiplusDLL.NewProc("GdipGraphicsClear")
	procGdiFlush                = gdiplusDLL.NewProc("GdipFlush")
	procGdiSetSmoothingMode     = gdiplusDLL.NewProc("GdipSetSmoothingMode")
	procGdiSetTextRendering     = gdiplusDLL.NewProc("GdipSetTextRenderingHint")
	procGdiSetPixelOffsetMode   = gdiplusDLL.NewProc("GdipSetPixelOffsetMode")
	procGdiSetCompositingMode   = gdiplusDLL.NewProc("GdipSetCompositingMode")
	procGdiCreatePath           = gdiplusDLL.NewProc("GdipCreatePath")
	procGdiDeletePath           = gdiplusDLL.NewProc("GdipDeletePath")
	procGdiAddPathArc           = gdiplusDLL.NewProc("GdipAddPathArc")
	procGdiAddPathRect          = gdiplusDLL.NewProc("GdipAddPathRectangle")
	procGdiAddPathEllipse       = gdiplusDLL.NewProc("GdipAddPathEllipse")
	procGdiClosePathFigure      = gdiplusDLL.NewProc("GdipClosePathFigure")
	procGdiFillPath             = gdiplusDLL.NewProc("GdipFillPath")
	procGdiDrawPath             = gdiplusDLL.NewProc("GdipDrawPath")
	procGdiFillEllipse          = gdiplusDLL.NewProc("GdipFillEllipse")
	procGdiDrawEllipse          = gdiplusDLL.NewProc("GdipDrawEllipse")
	procGdiDrawLine             = gdiplusDLL.NewProc("GdipDrawLine")
	procGdiCreateSolidFill      = gdiplusDLL.NewProc("GdipCreateSolidFill")
	procGdiDeleteBrush          = gdiplusDLL.NewProc("GdipDeleteBrush")
	procGdiCreatePen1           = gdiplusDLL.NewProc("GdipCreatePen1")
	procGdiDeletePen            = gdiplusDLL.NewProc("GdipDeletePen")
	procGdiCreateFontFamily     = gdiplusDLL.NewProc("GdipCreateFontFamilyFromName")
	procGdiDeleteFontFamily     = gdiplusDLL.NewProc("GdipDeleteFontFamily")
	procGdiCreateStringFormat   = gdiplusDLL.NewProc("GdipCreateStringFormat")
	procGdiDeleteStringFormat   = gdiplusDLL.NewProc("GdipDeleteStringFormat")
	procGdiSetStringFormatFlags = gdiplusDLL.NewProc("GdipSetStringFormatFlags")
	procGdiAddPathString        = gdiplusDLL.NewProc("GdipAddPathString")
	procGdiGetPathWorldBounds   = gdiplusDLL.NewProc("GdipGetPathWorldBounds")
	procGdiTransformPath        = gdiplusDLL.NewProc("GdipTransformPath")
	procGdiCreateMatrix2        = gdiplusDLL.NewProc("GdipCreateMatrix2")
	procGdiDeleteMatrix         = gdiplusDLL.NewProc("GdipDeleteMatrix")
)

const (
	gdiPlusPixelFormat32bppARGB = 0x26200A
	gdiPlusUnitPixel            = 2
	gdiPlusFillModeWinding      = 1
	gdiPlusSmoothingAntiAlias   = 4
	gdiPlusTextHintAntiAlias    = 4
	gdiPlusPixelOffsetHighQual  = 2
	gdiPlusStringFormatNoWrap   = 0x00001000
	gdiPlusStringFormatNoClip   = 0x00004000
)

// gdiplusStartupInput GdiplusStartupInput（64 位下 24 字节）。
type gdiplusStartupInput struct {
	version                  uint32
	_                        uint32
	debugEventCallback       uintptr
	suppressBackgroundThread int32
	suppressExternalCodecs   int32
}

type gdiplusRectF struct {
	x      float32
	y      float32
	width  float32
	height float32
}

var (
	gdiplusOnce   sync.Once
	gdiplusToken  uintptr
	gdiplusErr    error
	gdiplusRender sync.Mutex
)

// ensureGdiplus 初始化 GDI+（进程内只初始化一次，常驻到进程结束）。
func ensureGdiplus() error {
	gdiplusOnce.Do(func() {
		input := gdiplusStartupInput{
			version:                1,
			suppressExternalCodecs: 1,
		}
		status, _, _ := procGdiplusStartup.Call(
			uintptr(unsafe.Pointer(&gdiplusToken)),
			uintptr(unsafe.Pointer(&input)),
			0,
		)
		if int32(status) != 0 {
			gdiplusErr = fmt.Errorf("GDI+ 初始化失败: status=%d", int32(status))
		}
	})
	return gdiplusErr
}

// argb 组装 GDI+ ARGB 颜色。
func argbColor(a, r, g, b uint8) uint32 {
	return uint32(a)<<24 | uint32(r)<<16 | uint32(g)<<8 | uint32(b)
}

// rgbBlend 在两色之间线性插值。
func rgbBlend(r1, g1, b1, r2, g2, b2, t float64) (uint8, uint8, uint8) {
	if t < 0 {
		t = 0
	}
	if t > 1 {
		t = 1
	}
	return uint8(float64(r1) + (float64(r2)-float64(r1))*t),
		uint8(float64(g1) + (float64(g2)-float64(g1))*t),
		uint8(float64(b1) + (float64(b2)-float64(b1))*t)
}

// gdiCanvas 一块由 Go 内存承载的 GDI+ 绘制画布（直通 alpha 的 BGRA）。
type gdiCanvas struct {
	width    int
	height   int
	pixels   []byte
	bitmap   uintptr
	graphics uintptr
}

// newGdiCanvas 创建画布并初始化抗锯齿绘制状态。
func newGdiCanvas(width, height int) (*gdiCanvas, error) {
	if width <= 0 || height <= 0 {
		return nil, fmt.Errorf("画布尺寸非法: %dx%d", width, height)
	}
	if err := ensureGdiplus(); err != nil {
		return nil, err
	}
	canvas := &gdiCanvas{
		width:  width,
		height: height,
		pixels: make([]byte, width*height*4),
	}
	status, _, _ := procGdiCreateBitmapScan0.Call(
		uintptr(width), uintptr(height), uintptr(width*4),
		uintptr(gdiPlusPixelFormat32bppARGB),
		uintptr(unsafe.Pointer(&canvas.pixels[0])),
		uintptr(unsafe.Pointer(&canvas.bitmap)),
	)
	if int32(status) != 0 || canvas.bitmap == 0 {
		return nil, fmt.Errorf("创建 GDI+ 位图失败: status=%d", int32(status))
	}
	status, _, _ = procGdiGetImageGfx.Call(canvas.bitmap, uintptr(unsafe.Pointer(&canvas.graphics)))
	if int32(status) != 0 || canvas.graphics == 0 {
		procGdiDeleteGraphics.Call(canvas.graphics)
		procGdiDisposeImage.Call(canvas.bitmap)
		return nil, fmt.Errorf("获取 GDI+ 绘图上下文失败: status=%d", int32(status))
	}
	procGdiSetSmoothingMode.Call(canvas.graphics, gdiPlusSmoothingAntiAlias)
	procGdiSetTextRendering.Call(canvas.graphics, gdiPlusTextHintAntiAlias)
	procGdiSetPixelOffsetMode.Call(canvas.graphics, gdiPlusPixelOffsetHighQual)
	procGdiSetCompositingMode.Call(canvas.graphics, 0)
	procGdiGraphicsClear.Call(canvas.graphics, 0)
	return canvas, nil
}

// finish 刷出绘制结果并释放 GDI+ 资源；返回的 BGRA 数据为直通 alpha。
func (c *gdiCanvas) finish() []byte {
	if c.graphics != 0 {
		procGdiFlush.Call(c.graphics, 1)
		procGdiDeleteGraphics.Call(c.graphics)
		c.graphics = 0
	}
	if c.bitmap != 0 {
		procGdiDisposeImage.Call(c.bitmap)
		c.bitmap = 0
	}
	return c.pixels
}

// dispose 异常路径释放资源。
func (c *gdiCanvas) dispose() {
	if c.graphics != 0 {
		procGdiDeleteGraphics.Call(c.graphics)
		c.graphics = 0
	}
	if c.bitmap != 0 {
		procGdiDisposeImage.Call(c.bitmap)
		c.bitmap = 0
	}
}

func f32(v float64) uintptr { return uintptr(math.Float32bits(float32(v))) }

func gdiNewPath() uintptr {
	var path uintptr
	procGdiCreatePath.Call(gdiPlusFillModeWinding, uintptr(unsafe.Pointer(&path)))
	return path
}

// addRoundRect 向路径追加圆角矩形。
func addRoundRect(path uintptr, x, y, w, h, radius float64) {
	r := math.Min(radius, math.Min(w, h)/2)
	if r <= 0 {
		procGdiAddPathRect.Call(path, f32(x), f32(y), f32(w), f32(h))
		return
	}
	procGdiAddPathArc.Call(path, f32(x), f32(y), f32(r*2), f32(r*2), f32(180), f32(90))
	procGdiAddPathArc.Call(path, f32(x+w-r*2), f32(y), f32(r*2), f32(r*2), f32(270), f32(90))
	procGdiAddPathArc.Call(path, f32(x+w-r*2), f32(y+h-r*2), f32(r*2), f32(r*2), f32(0), f32(90))
	procGdiAddPathArc.Call(path, f32(x), f32(y+h-r*2), f32(r*2), f32(r*2), f32(90), f32(90))
	procGdiClosePathFigure.Call(path)
}

func gdiFillPath(g, path uintptr, color uint32) {
	var brush uintptr
	procGdiCreateSolidFill.Call(uintptr(color), uintptr(unsafe.Pointer(&brush)))
	if brush == 0 {
		return
	}
	procGdiFillPath.Call(g, brush, path)
	procGdiDeleteBrush.Call(brush)
}

func gdiDrawPath(g, path uintptr, color uint32, width float64) {
	var pen uintptr
	procGdiCreatePen1.Call(uintptr(color), f32(width), gdiPlusUnitPixel, uintptr(unsafe.Pointer(&pen)))
	if pen == 0 {
		return
	}
	procGdiDrawPath.Call(g, pen, path)
	procGdiDeletePen.Call(pen)
}

// fillRoundRect 绘制填充圆角矩形。
func (c *gdiCanvas) fillRoundRect(x, y, w, h, radius float64, color uint32) {
	path := gdiNewPath()
	if path == 0 {
		return
	}
	addRoundRect(path, x, y, w, h, radius)
	gdiFillPath(c.graphics, path, color)
	procGdiDeletePath.Call(path)
}

// strokeRoundRect 绘制圆角矩形描边。
func (c *gdiCanvas) strokeRoundRect(x, y, w, h, radius, width float64, color uint32) {
	path := gdiNewPath()
	if path == 0 {
		return
	}
	addRoundRect(path, x, y, w, h, radius)
	gdiDrawPath(c.graphics, path, color, width)
	procGdiDeletePath.Call(path)
}

// fillCircle 绘制实心圆。
func (c *gdiCanvas) fillCircle(cx, cy, radius float64, color uint32) {
	var brush uintptr
	procGdiCreateSolidFill.Call(uintptr(color), uintptr(unsafe.Pointer(&brush)))
	if brush == 0 {
		return
	}
	procGdiFillEllipse.Call(c.graphics, brush, f32(cx-radius), f32(cy-radius), f32(radius*2), f32(radius*2))
	procGdiDeleteBrush.Call(brush)
}

// fillEllipse 绘制实心椭圆。
func (c *gdiCanvas) fillEllipse(cx, cy, rx, ry float64, color uint32) {
	var brush uintptr
	procGdiCreateSolidFill.Call(uintptr(color), uintptr(unsafe.Pointer(&brush)))
	if brush == 0 {
		return
	}
	procGdiFillEllipse.Call(c.graphics, brush, f32(cx-rx), f32(cy-ry), f32(rx*2), f32(ry*2))
	procGdiDeleteBrush.Call(brush)
}

// strokeCircle 绘制圆形描边。
func (c *gdiCanvas) strokeCircle(cx, cy, radius, width float64, color uint32) {
	var pen uintptr
	procGdiCreatePen1.Call(uintptr(color), f32(width), gdiPlusUnitPixel, uintptr(unsafe.Pointer(&pen)))
	if pen == 0 {
		return
	}
	procGdiDrawEllipse.Call(c.graphics, pen, f32(cx-radius), f32(cy-radius), f32(radius*2), f32(radius*2))
	procGdiDeletePen.Call(pen)
}

// line 绘制线段。
func (c *gdiCanvas) line(x1, y1, x2, y2, width float64, color uint32) {
	var pen uintptr
	procGdiCreatePen1.Call(uintptr(color), f32(width), gdiPlusUnitPixel, uintptr(unsafe.Pointer(&pen)))
	if pen == 0 {
		return
	}
	procGdiDrawLine.Call(c.graphics, pen, f32(x1), f32(y1), f32(x2), f32(y2))
	procGdiDeletePen.Call(pen)
}
