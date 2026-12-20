package imagefmt

// probe.go 图片头嗅探、动图判定与文件级尺寸/格式探测入口。

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/gif"
	"io"
	"os"

	"golang.org/x/image/webp"
)

// Sniff 按文件头魔数识别图片真实格式，返回规范扩展名、MIME 与格式短名。
// 无法识别时返回零值，由调用方决定兜底策略。
//
// 为什么必须嗅探内容：QQ 等渠道经常把 GIF / 动态 WebP 命名为 .png、.jpg，
// data URI 里的 MIME 声明也随之失真。扩展名与声明都不可信，只有字节可信。
func Sniff(raw []byte) Info {
	switch {
	case len(raw) >= 3 && raw[0] == 0xFF && raw[1] == 0xD8 && raw[2] == 0xFF:
		return Info{Ext: ".jpg", MIME: "image/jpeg", Format: "jpeg"}
	case len(raw) >= 4 && raw[0] == 0x89 && raw[1] == 'P' && raw[2] == 'N' && raw[3] == 'G':
		if IsAnimatedPNG(raw) {
			return Info{Ext: ".apng", MIME: "image/apng", Format: "png", Animated: true}
		}
		return Info{Ext: ".png", MIME: "image/png", Format: "png"}
	case len(raw) >= 4 && raw[0] == 'G' && raw[1] == 'I' && raw[2] == 'F' && raw[3] == '8':
		return Info{Ext: ".gif", MIME: "image/gif", Format: "gif"}
	case len(raw) >= 12 && string(raw[0:4]) == "RIFF" && string(raw[8:12]) == "WEBP":
		return Info{Ext: ".webp", MIME: "image/webp", Format: "webp"}
	case len(raw) >= 2 && raw[0] == 'B' && raw[1] == 'M':
		return Info{Ext: ".bmp", MIME: "image/bmp", Format: "bmp"}
	case len(raw) >= 4 && (bytes.HasPrefix(raw, []byte("II*\x00")) || bytes.HasPrefix(raw, []byte("MM\x00*"))):
		return Info{Ext: ".tiff", MIME: "image/tiff", Format: "tiff"}
	default:
		return Info{}
	}
}

// SniffMIME 按魔数嗅探图片 MIME；未知格式回退 image/png（data URI 重建场景）。
func SniffMIME(raw []byte) string {
	if info := Sniff(raw); info.MIME != "" {
		return info.MIME
	}
	return defaultMIME
}

// IsAnimatedPNG 判断 PNG 字节是否携带 acTL（Animation Control）块，即 APNG。
//
// 按 APNG 规范 acTL 必须出现在 IDAT 之前，因此扫到 IDAT/IEND 即可停止；
// 任一 chunk 的声明长度越界视为数据不完整，同样判为非 APNG。
func IsAnimatedPNG(raw []byte) bool {
	if len(raw) < len(pngSignature) || !bytes.HasPrefix(raw, pngSignature) {
		return false
	}
	offset := len(pngSignature)
	for i := 0; i < maxProbeChunks && offset+8 <= len(raw); i++ {
		length := int(binary.BigEndian.Uint32(raw[offset : offset+4]))
		switch string(raw[offset+4 : offset+8]) {
		case "acTL":
			return true
		case "IDAT", "IEND":
			return false
		}
		if offset+12+length > len(raw) {
			return false
		}
		offset += 12 + length
	}
	return false
}

// IsAnimatedWebP 判断 WebP 字节是否携带 ANIM 块（动态 WebP）。
//
// RIFF 的长度字段与 chunk 大小都是小端无符号数：先按 RIFF 声明的容器长度裁出
// 可扫描区间（超过实际字节数则按实际长度），再逐 chunk 前进；chunk 大小为奇数时
// 后随 1 字节 padding。chunk 声明长度超出容器即视为数据不完整，停止扫描。
// 长度一律按 uint64 参与运算，避免 32 位平台上最高位置 1 时溢出成负数。
func IsAnimatedWebP(raw []byte) bool {
	if len(raw) < 12 || string(raw[0:4]) != "RIFF" || string(raw[8:12]) != "WEBP" {
		return false
	}
	fileEnd := 8 + uint64(binary.LittleEndian.Uint32(raw[4:8]))
	if fileEnd > uint64(len(raw)) {
		fileEnd = uint64(len(raw))
	}
	offset := uint64(12)
	for i := 0; i < maxProbeChunks && offset+8 <= fileEnd; i++ {
		chunkType := string(raw[offset : offset+4])
		chunkSize := uint64(binary.LittleEndian.Uint32(raw[offset+4 : offset+8]))
		if chunkType == "ANIM" {
			return true
		}
		if offset+8+chunkSize > fileEnd {
			return false
		}
		offset += 8 + chunkSize
		if chunkSize%2 == 1 {
			offset++
		}
	}
	return false
}

// IsAnimated 判断图片数据是否为动态图（多帧 GIF / APNG / 动态 WebP）。
// 非动态图（含单帧与双帧 GIF）返回 false，由静态图链路处理；
// 超过 maxAnimatedBytes 的数据直接按非动图处理，避免整读超大文件。
func IsAnimated(imgData []byte) bool {
	if len(imgData) == 0 || len(imgData) > maxAnimatedBytes {
		return false
	}
	switch Sniff(imgData).Format {
	case "gif":
		// GIF 帧数需完整解码统计，单帧与双帧 GIF 按静态图处理
		gifImg, err := gif.DecodeAll(bytes.NewReader(imgData))
		if err != nil {
			return false
		}
		return len(gifImg.Image) > 2
	case "png":
		return IsAnimatedPNG(imgData)
	case "webp":
		return IsAnimatedWebP(imgData)
	default:
		return false
	}
}

// Dimensions 解析图片文件的宽高（支持 PNG / JPEG / GIF / WebP / BMP），
// 不引入整图解码、不把整图读入内存。
func Dimensions(path string) (width, height int, err error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, 0, err
	}
	defer f.Close()
	head := make([]byte, 32)
	n, readErr := io.ReadFull(f, head)
	if readErr != nil && readErr != io.ErrUnexpectedEOF && readErr != io.EOF {
		return 0, 0, readErr
	}
	head = head[:n]
	if len(head) < 16 {
		return 0, 0, fmt.Errorf("文件过短，无法解析图片头")
	}
	info := Sniff(head)
	switch info.Format {
	case "png":
		// PNG 签名(8) + IHDR 长度(4) + "IHDR"(4) 之后，宽度/高度位于偏移 16..24（大端）
		if len(head) >= 24 {
			return int(binary.BigEndian.Uint32(head[16:20])), int(binary.BigEndian.Uint32(head[20:24])), nil
		}
	case "gif":
		return int(binary.LittleEndian.Uint16(head[6:8])), int(binary.LittleEndian.Uint16(head[8:10])), nil
	case "bmp":
		if len(head) >= 26 {
			return int(int32(binary.LittleEndian.Uint32(head[18:22]))), int(int32(binary.LittleEndian.Uint32(head[22:26]))), nil
		}
	case "webp":
		return webPDimensions(path)
	case "jpeg":
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return 0, 0, err
		}
		return jpegDimensions(f)
	}
	return 0, 0, fmt.Errorf("不支持的图片格式")
}

// ProbeFile 读取图片文件的格式、画幅与是否多帧（GIF 多帧、APNG、动态 WebP）。
//
// 静态图与多帧图使用同一套探测入口；动图判定基于块扫描（GIF 需统计帧数），
// 不依赖扩展名。
func ProbeFile(path string) (Info, error) {
	f, err := os.Open(path)
	if err != nil {
		return Info{}, fmt.Errorf("打开图片失败: %w", err)
	}
	defer f.Close()
	head := make([]byte, 12)
	if _, err := io.ReadFull(f, head); err != nil {
		return Info{}, fmt.Errorf("读取图片头失败: %w", err)
	}
	info := Sniff(head)
	if info.Format == "" {
		// 未知格式交给标准解码器识别画幅（与原 memory 探测行为保持一致）
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return Info{}, err
		}
		cfg, _, cfgErr := image.DecodeConfig(f)
		if cfgErr != nil {
			return Info{}, fmt.Errorf("解析图片画幅失败: %w", cfgErr)
		}
		info.Width, info.Height = cfg.Width, cfg.Height
		return info, nil
	}
	w, h, err := Dimensions(path)
	if err != nil {
		// 部分动图 WebP 的 DecodeConfig/头部解析可能失败，退回 stdlib 配置解码
		if _, seekErr := f.Seek(0, io.SeekStart); seekErr != nil {
			return Info{}, err
		}
		cfg, cfgErr := webp.DecodeConfig(f)
		if cfgErr != nil {
			return Info{}, fmt.Errorf("解析图片画幅失败: %w", err)
		}
		w, h = cfg.Width, cfg.Height
	}
	info.Width, info.Height = w, h

	switch info.Format {
	case "gif":
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return Info{}, err
		}
		g, gifErr := gif.DecodeAll(f)
		if gifErr == nil && len(g.Image) > 1 {
			info.Animated = true
		}
	case "png":
		info.Animated = IsAnimatedPNGFile(path)
	case "webp":
		info.Animated = IsAnimatedWebPFile(path)
	}
	return info, nil
}
