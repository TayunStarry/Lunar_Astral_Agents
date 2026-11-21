package tool

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"math"
	"strings"

	"YaraFlow/internal/logger"
	"YaraFlow/internal/platform"

	"golang.org/x/image/draw"
	"golang.org/x/image/tiff"
)

const (
	// MinImageSide 图片最小边长，小于此尺寸的图片会被等比放大并 padding
	MinImageSide = 64

	// MaxGIFSimilarityThreshold GIF 帧相似度阈值（MSE），超过此值视为不同帧
	MaxGIFSimilarityThreshold = 1000.0

	// MaxGIFFrames GIF 最大抽取帧数
	MaxGIFFrames = 15

	// GIFStitchHeight GIF 拼接图每帧高度
	GIFStitchHeight = 200
)

// detectImageFormat 检测图片格式
func detectImageFormat(data []byte) string {
	if len(data) < 4 {
		return ""
	}
	switch {
	case data[0] == 0xFF && data[1] == 0xD8:
		return "jpeg"
	case data[0] == 0x89 && data[1] == 'P' && data[2] == 'N' && data[3] == 'G':
		return "png"
	case data[0] == 'G' && data[1] == 'I' && data[2] == 'F':
		return "gif"
	case platform.IsWebP(data):
		return "webp"
	default:
		return ""
	}
}

// PreprocessImage 图片预处理主流程
// 1. 格式归一化（WebP 转 PNG，其他格式统一转 PNG）
// 2. GIF 动图抽帧拼接
// 3. EXIF 方向修正
// 4. 最小尺寸补齐
// 返回预处理后的 PNG 格式图片数据
func PreprocessImage(data []byte) ([]byte, error) {
	format := detectImageFormat(data)
	if format == "" {
		return nil, fmt.Errorf("无法识别的图片格式")
	}

	// WebP 处理：先转成普通图片格式
	if format == "webp" {
		return preprocessWebP(data)
	}

	// GIF 处理：抽帧后拼接成静态图
	if format == "gif" {
		return preprocessGIF(data)
	}

	// 静态图处理（JPEG/PNG）
	return preprocessStatic(data, format)
}

// preprocessWebP 处理 WebP 图片：解码→预处理→输出 PNG
func preprocessWebP(data []byte) ([]byte, error) {
	img, err := platform.DecodeWebP(data)
	if err != nil {
		return nil, fmt.Errorf("WebP 解码失败: %w", err)
	}
	return normalizeAndEncode(img)
}

// preprocessGIF 处理 GIF 动图：抽帧拼接→输出 PNG
func preprocessGIF(data []byte) ([]byte, error) {
	gifImg, err := gif.DecodeAll(bytes.NewReader(data))
	if err != nil {
		// GIF 解码失败时，尝试作为静态图处理
		logger.Sugar.Warnw("GIF 解码失败，尝试作为静态图处理", "error", err)
		return preprocessStatic(data, "gif")
	}

	if len(gifImg.Image) == 0 {
		return nil, fmt.Errorf("GIF 无有效帧")
	}

	frames := extractKeyFrames(gifImg)
	if len(frames) == 0 {
		return nil, fmt.Errorf("GIF 无有效帧")
	}

	stitched := stitchFrames(frames)
	return normalizeAndEncode(stitched)
}

// MaxAnimatedFrameInputs 动图一次性喂给 VLM 的最大关键帧数
const MaxAnimatedFrameInputs = 5

// ExtractAnimationFrames 将图片转换为喂给 VLM 的多关键帧 PNG 数据。
// - 动图(GIF，多帧)：均匀抽取最多 MaxAnimatedFrameInputs 个关键帧，各自合成为完整画面并编码为 PNG，返回多张图；
// - 静态图或单帧动图：等价于 PreprocessImage，返回单张图。
// 调用方根据返回数量决定走多图（AnalyzeImages）还是单图（AnalyzeImage）。空切片表示处理失败。
func ExtractAnimationFrames(data []byte) ([][]byte, error) {
	format := detectImageFormat(data)
	if format != "gif" {
		single, err := PreprocessImage(data)
		if err != nil {
			return nil, err
		}
		return [][]byte{single}, nil
	}

	gifImg, err := gif.DecodeAll(bytes.NewReader(data))
	if err != nil {
		single, perr := preprocessStatic(data, "gif")
		if perr != nil {
			return nil, perr
		}
		return [][]byte{single}, nil
	}

	n := len(gifImg.Image)
	if n <= 1 {
		single, perr := normalizeAndEncode(compositeGIFFrame(gifImg, 0, 0))
		if perr != nil {
			return nil, perr
		}
		return [][]byte{single}, nil
	}

	count := n
	if count > MaxAnimatedFrameInputs {
		count = MaxAnimatedFrameInputs
	}
	step := (n + count - 1) / count
	if step < 1 {
		step = 1
	}

	var frames [][]byte
	for i := 0; i < n && len(frames) < count; i += step {
		composited := compositeGIFFrame(gifImg, 0, i)
		pngData, perr := normalizeAndEncode(composited)
		if perr != nil {
			logger.Sugar.Warnw("GIF 关键帧编码失败", "index", i, "error", perr)
			continue
		}
		frames = append(frames, pngData)
	}

	if len(frames) == 0 {
		return nil, fmt.Errorf("GIF 抽帧失败")
	}
	return frames, nil
}

// compositeGIFFrame 将 GIF [0..to] 帧叠加到透明画布，得到第 to 帧的完整可用画面
func compositeGIFFrame(g *gif.GIF, from, to int) image.Image {
	b := g.Image[to].Bounds()
	canvas := image.NewRGBA(b)
	for i := from; i <= to; i++ {
		draw.Draw(canvas, g.Image[i].Bounds(), g.Image[i], g.Image[i].Bounds().Min, draw.Over)
	}
	return canvas
}

// extractKeyFrames 从 GIF 中抽取不相似的关键帧
func extractKeyFrames(gifImg *gif.GIF) []*image.Paletted {
	if len(gifImg.Image) == 0 {
		return nil
	}

	var selected []*image.Paletted
	var lastFrame *image.RGBA

	for i, frame := range gifImg.Image {
		if i == 0 {
			selected = append(selected, frame)
			lastFrame = toRGBA(frame)
			continue
		}

		// 当前帧与上一选中帧的差异
		frameRGBA := toRGBA(frame)
		mse := computeMSE(lastFrame, frameRGBA)

		if mse > MaxGIFSimilarityThreshold {
			selected = append(selected, frame)
			lastFrame = frameRGBA
			if len(selected) >= MaxGIFFrames {
				break
			}
		}
	}

	return selected
}

// toRGBA 将 image.Image 转为 *image.RGBA
func toRGBA(img image.Image) *image.RGBA {
	bounds := img.Bounds()
	rgba := image.NewRGBA(bounds)
	draw.Draw(rgba, bounds, img, bounds.Min, draw.Src)
	return rgba
}

// computeMSE 计算两张图片的均方误差
func computeMSE(a, b *image.RGBA) float64 {
	bounds := a.Bounds()
	if bounds != b.Bounds() {
		bounds = b.Bounds()
	}

	var sum float64
	count := 0

	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			// 只比较 RGB，忽略 Alpha
			r1, g1, b1, _ := a.At(x, y).RGBA()
			r2, g2, b2, _ := b.At(x, y).RGBA()

			dr := float64(r1) - float64(r2)
			dg := float64(g1) - float64(g2)
			db := float64(b1) - float64(b2)

			sum += dr*dr + dg*dg + db*db
			count++
		}
	}

	if count == 0 {
		return 0
	}
	return sum / float64(count) / 3.0 // 除以 3 通道数
}

// stitchFrames 将多帧水平拼接成一幅大图
func stitchFrames(frames []*image.Paletted) image.Image {
	if len(frames) == 0 {
		return nil
	}

	// 确定每帧缩放后的尺寸
	frameWidth := frames[0].Bounds().Dx()
	frameHeight := frames[0].Bounds().Dy()
	if frameHeight == 0 {
		return frames[0]
	}

	targetHeight := GIFStitchHeight
	targetWidth := int(math.Round(float64(targetHeight) * float64(frameWidth) / float64(frameHeight)))
	if targetWidth == 0 {
		targetWidth = 1
	}
	totalWidth := targetWidth * len(frames)

	// 创建拼接画布
	canvas := image.NewRGBA(image.Rect(0, 0, totalWidth, targetHeight))

	for i, frame := range frames {
		// 缩放帧到目标尺寸
		resized := image.NewRGBA(image.Rect(0, 0, targetWidth, targetHeight))
		draw.BiLinear.Scale(resized, resized.Bounds(), frame, frame.Bounds(), draw.Src, nil)

		// 粘贴到画布
		draw.Draw(canvas, image.Rect(i*targetWidth, 0, (i+1)*targetWidth, targetHeight),
			resized, image.Point{}, draw.Src)
	}

	return canvas
}

// preprocessStatic 处理静态图片：EXIF 方向修正 → 最小尺寸补齐 → 输出 PNG
func preprocessStatic(data []byte, format string) ([]byte, error) {
	img, err := decodeImage(data, format)
	if err != nil {
		return nil, fmt.Errorf("图片解码失败: %w", err)
	}

	// EXIF 方向修正
	orientation := readEXIFOrientation(data)
	img = applyOrientation(img, orientation)

	return normalizeAndEncode(img)
}

// normalizeAndEncode 最小尺寸补齐 + 编码为 PNG
func normalizeAndEncode(img image.Image) ([]byte, error) {
	// 最小尺寸补齐
	normalized := normalizeMinSize(img)

	// 编码为 PNG
	var buf bytes.Buffer
	if err := png.Encode(&buf, normalized); err != nil {
		return nil, fmt.Errorf("PNG 编码失败: %w", err)
	}
	return buf.Bytes(), nil
}

// decodeImage 根据格式解码图片
func decodeImage(data []byte, format string) (image.Image, error) {
	reader := bytes.NewReader(data)

	switch format {
	case "jpeg":
		img, err := jpeg.Decode(reader)
		if err != nil {
			return nil, err
		}
		return img, nil
	case "png":
		img, err := png.Decode(reader)
		if err != nil {
			return nil, err
		}
		return img, nil
	case "gif":
		img, err := gif.Decode(reader)
		if err != nil {
			return nil, err
		}
		return img, nil
	case "tiff":
		img, err := tiff.Decode(reader)
		if err != nil {
			return nil, err
		}
		return img, nil
	default:
		// 尝试通用解码
		img, _, err := image.Decode(reader)
		if err != nil {
			return nil, fmt.Errorf("不支持的图片格式: %s", format)
		}
		return img, nil
	}
}

// readEXIFOrientation 从 JPEG 数据中读取 EXIF 方向信息
// 返回 1-8 的 Orientation 值，未找到则返回 1（正常方向）
func readEXIFOrientation(data []byte) int {
	// 只在 JPEG 中查找 EXIF
	if len(data) < 2 || data[0] != 0xFF || data[1] != 0xD8 {
		return 1
	}

	pos := 2
	for pos < len(data)-1 {
		if data[pos] != 0xFF {
			break
		}
		marker := data[pos+1]

		// SOS (Start of Scan) 标记，之后的都是压缩数据
		if marker == 0xDA {
			break
		}

		// SOI (0xD8) 和 EOI (0xD9) 没有长度
		if marker == 0xD8 || marker == 0xD9 {
			pos += 2
			continue
		}

		if pos+4 > len(data) {
			break
		}

		// APP1 (0xE1) 包含 EXIF 数据
		if marker == 0xE1 {
			length := int(data[pos+2])<<8 | int(data[pos+3])
			if pos+4+length > len(data) {
				break
			}
			exifData := data[pos+4 : pos+4+length]
			if orientation := parseEXIF(exifData); orientation >= 1 && orientation <= 8 {
				return orientation
			}
		}

		markerLen := int(data[pos+2])<<8 | int(data[pos+3])
		pos += 2 + markerLen
	}

	return 1 // 默认正常方向
}

// parseEXIF 解析 EXIF 数据中的 Orientation 标签 (0x0112)
// exifData 以 "Exif\0\0" 或 "Exif\0\0" 开头
func parseEXIF(exifData []byte) int {
	// 检查 "Exif\0\0" 头 (6字节)
	if len(exifData) < 14 {
		return 0
	}
	if !bytes.HasPrefix(exifData, []byte("Exif\x00\x00")) {
		return 0
	}

	// 偏移量：TIFF header 在 exifData[6:] 开始
	tiffData := exifData[6:]
	if len(tiffData) < 8 {
		return 0
	}

	// 字节序
	var bo byteOrder
	if string(tiffData[:2]) == "II" {
		bo = littleEndian{}
	} else if string(tiffData[:2]) == "MM" {
		bo = bigEndian{}
	} else {
		return 0
	}

	// TIFF header 中的偏移量
	if len(tiffData) < 8 {
		return 0
	}
	ifdOffset := bo.Uint32(tiffData[4:8])
	if int(ifdOffset) >= len(tiffData) {
		return 0
	}

	// 解析 IFD0
	return findOrientationInIFD(tiffData, int(ifdOffset), bo)
}

type byteOrder interface {
	Uint16([]byte) uint16
	Uint32([]byte) uint32
}

type littleEndian struct{}

func (littleEndian) Uint16(b []byte) uint16 {
	return uint16(b[0]) | uint16(b[1])<<8
}

func (littleEndian) Uint32(b []byte) uint32 {
	return uint32(b[0]) | uint32(b[1])<<8 | uint32(b[2])<<16 | uint32(b[3])<<24
}

type bigEndian struct{}

func (bigEndian) Uint16(b []byte) uint16 {
	return uint16(b[1]) | uint16(b[0])<<8
}

func (bigEndian) Uint32(b []byte) uint32 {
	return uint32(b[3]) | uint32(b[2])<<8 | uint32(b[1])<<16 | uint32(b[0])<<24
}

// findOrientationInIFD 在 IFD 中查找 Orientation 标签 (0x0112)
func findOrientationInIFD(data []byte, offset int, bo byteOrder) int {
	if offset+2 > len(data) {
		return 0
	}

	numEntries := int(bo.Uint16(data[offset : offset+2]))
	entrySize := 12
	if offset+2+numEntries*entrySize > len(data) {
		return 0
	}

	for i := 0; i < numEntries; i++ {
		entryOffset := offset + 2 + i*entrySize
		if entryOffset+entrySize > len(data) {
			break
		}
		tag := bo.Uint16(data[entryOffset : entryOffset+2])
		if tag == 0x0112 { // Orientation tag
			// Orientation 值在 data[entryOffset+8:entryOffset+10] (2字节，SHORT 类型)
			return int(bo.Uint16(data[entryOffset+8 : entryOffset+10]))
		}
	}

	return 0
}

// applyOrientation 根据 EXIF 方向值旋转/翻转图片
// 方向值说明：
//
//	1 = 正常          2 = 水平镜像       3 = 旋转180        4 = 垂直镜像
//	5 = 水平镜像+旋转270  6 = 旋转90      7 = 水平镜像+旋转90  8 = 旋转270
func applyOrientation(img image.Image, orientation int) image.Image {
	if orientation <= 1 {
		return img
	}

	var rotated image.Image

	switch orientation {
	case 2: // 水平镜像
		rotated = flipHorizontal(img)
	case 3: // 旋转180度
		rotated = rotate180(img)
	case 4: // 垂直镜像
		rotated = flipVertical(img)
	case 5: // 水平镜像 + 旋转270度（即先水平镜像再顺时针旋转90度）
		rotated = rotate270(flipHorizontal(img))
	case 6: // 顺时针旋转90度
		rotated = rotate90(img)
	case 7: // 水平镜像 + 顺时针旋转90度
		rotated = rotate90(flipHorizontal(img))
	case 8: // 旋转270度（即顺时针旋转270度）
		rotated = rotate270(img)
	default:
		return img
	}

	// 确保结果与 bounds 类型一致
	result := image.NewRGBA(rotated.Bounds())
	draw.Draw(result, result.Bounds(), rotated, rotated.Bounds().Min, draw.Src)
	return result
}

func flipHorizontal(img image.Image) image.Image {
	bounds := img.Bounds()
	result := image.NewRGBA(bounds)
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			result.Set(bounds.Max.X-1-(x-bounds.Min.X), y, img.At(x, y))
		}
	}
	return result
}

func flipVertical(img image.Image) image.Image {
	bounds := img.Bounds()
	result := image.NewRGBA(bounds)
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			result.Set(x, bounds.Max.Y-1-(y-bounds.Min.Y), img.At(x, y))
		}
	}
	return result
}

func rotate90(img image.Image) image.Image {
	bounds := img.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	result := image.NewRGBA(image.Rect(0, 0, h, w))
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			result.Set(h-1-(y-bounds.Min.Y), x-bounds.Min.X, img.At(x, y))
		}
	}
	return result
}

func rotate180(img image.Image) image.Image {
	bounds := img.Bounds()
	result := image.NewRGBA(bounds)
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			result.Set(bounds.Max.X-1-(x-bounds.Min.X), bounds.Max.Y-1-(y-bounds.Min.Y), img.At(x, y))
		}
	}
	return result
}

func rotate270(img image.Image) image.Image {
	bounds := img.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	result := image.NewRGBA(image.Rect(0, 0, h, w))
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			result.Set(y-bounds.Min.Y, w-1-(x-bounds.Min.X), img.At(x, y))
		}
	}
	return result
}

// normalizeMinSize 确保图片不小于最小尺寸
// 如果宽或高小于 MinImageSide，等比放大后用白色背景 padding 到 MinImageSide
func normalizeMinSize(img image.Image) image.Image {
	bounds := img.Bounds()
	w, h := bounds.Dx(), bounds.Dy()

	if w >= MinImageSide && h >= MinImageSide {
		// 如果图片模式是 RGBA，需要转换为 RGB 以节省空间
		// 但为了兼容性，统一转为 RGBA
		return img
	}

	// 计算缩放比例
	scale := math.Max(float64(MinImageSide)/float64(w), float64(MinImageSide)/float64(h))
	newW := int(math.Ceil(float64(w) * scale))
	newH := int(math.Ceil(float64(h) * scale))

	// 缩放
	resized := image.NewRGBA(image.Rect(0, 0, newW, newH))
	draw.BiLinear.Scale(resized, resized.Bounds(), img, bounds, draw.Src, nil)

	// 如果缩放后仍然小于最小尺寸，用白色背景 padding
	if newW < MinImageSide || newH < MinImageSide {
		canvas := image.NewRGBA(image.Rect(0, 0, MinImageSide, MinImageSide))
		// 填充白色背景
		draw.Draw(canvas, canvas.Bounds(), &image.Uniform{C: color.White}, image.Point{}, draw.Src)
		// 居中粘贴
		offsetX := (MinImageSide - newW) / 2
		offsetY := (MinImageSide - newH) / 2
		draw.Draw(canvas, image.Rect(offsetX, offsetY, offsetX+newW, offsetY+newH),
			resized, image.Point{}, draw.Src)
		return canvas
	}

	return resized
}

// IsImageFile 检查文件扩展名是否为支持的图片格式
func IsImageFile(filename string) bool {
	ext := strings.ToLower(filename)
	switch {
	case strings.HasSuffix(ext, ".jpg"),
		strings.HasSuffix(ext, ".jpeg"),
		strings.HasSuffix(ext, ".png"),
		strings.HasSuffix(ext, ".gif"),
		strings.HasSuffix(ext, ".webp"),
		strings.HasSuffix(ext, ".bmp"),
		strings.HasSuffix(ext, ".tiff"),
		strings.HasSuffix(ext, ".tif"):
		return true
	}
	return false
}
