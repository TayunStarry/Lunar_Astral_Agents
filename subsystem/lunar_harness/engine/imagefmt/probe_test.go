package imagefmt

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/gif"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

// appendPNGChunk 只拼块头与占位数据：嗅探只看长度与类型，不校验 CRC
func appendPNGChunk(dst []byte, chunkType string, dataLen int) []byte {
	dst = append(dst, byte(dataLen>>24), byte(dataLen>>16), byte(dataLen>>8), byte(dataLen))
	dst = append(dst, chunkType...)
	return append(dst, make([]byte, dataLen+4)...)
}

// samplePNG 构造最小 PNG：签名 + IHDR + (acTL) + IDAT + IEND
func samplePNG(withACTL bool) []byte {
	raw := append([]byte{}, pngSignature...)
	raw = appendPNGChunk(raw, "IHDR", 13)
	if withACTL {
		raw = appendPNGChunk(raw, "acTL", 8)
	}
	raw = appendPNGChunk(raw, "IDAT", 8)
	return appendPNGChunk(raw, "IEND", 0)
}

func TestSniffDistinguishesAPNG(t *testing.T) {
	apng := samplePNG(true)
	info := Sniff(apng)
	if info.Ext != ".apng" || info.MIME != "image/apng" {
		t.Fatalf("APNG 嗅探结果 = %q/%q，期望 .apng/image/apng", info.Ext, info.MIME)
	}
	if !IsAnimatedPNG(apng) {
		t.Fatal("带 acTL 的 PNG 应判为动图")
	}

	static := samplePNG(false)
	info = Sniff(static)
	if info.Ext != ".png" || info.MIME != "image/png" {
		t.Fatalf("普通 PNG 嗅探结果 = %q/%q，期望 .png/image/png", info.Ext, info.MIME)
	}
	if IsAnimatedPNG(static) {
		t.Fatal("不带 acTL 的 PNG 不应判为动图")
	}
}

func TestIsAnimatedPNGRejectsIncompleteChunks(t *testing.T) {
	// 签名正常但首个 chunk 声明长度越界：不能 panic，也不能误判为 APNG
	incomplete := append([]byte{}, pngSignature...)
	incomplete = append(incomplete, 0x00, 0x00, 0xFF, 0xFF, 'I', 'H', 'D', 'R')
	if IsAnimatedPNG(incomplete) {
		t.Fatal("数据不完整的 PNG 不应判为动图")
	}
	if IsAnimatedPNG([]byte{0x89, 'P', 'N', 'G'}) {
		t.Fatal("过短的 PNG 头不应判为动图")
	}
}

// riffChunk 构造 WebP 用的 RIFF chunk 声明
type riffChunk struct {
	Type string
	Size int
}

func appendLE32(dst []byte, value uint32) []byte {
	return append(dst, byte(value), byte(value>>8), byte(value>>16), byte(value>>24))
}

// sampleWebP 构造 RIFF/WEBP 容器：RIFF 长度按实际字节回填，奇数大小补 1 字节 padding
func sampleWebP(chunks ...riffChunk) []byte {
	body := []byte("WEBP")
	for _, chunk := range chunks {
		body = append(body, chunk.Type...)
		body = appendLE32(body, uint32(chunk.Size))
		body = append(body, make([]byte, chunk.Size)...)
		if chunk.Size%2 == 1 {
			body = append(body, 0)
		}
	}
	// RIFF 长度字段 = 文件总长 - 8，即 "WEBP" 及其后所有 chunk 的字节数
	raw := appendLE32([]byte("RIFF"), uint32(len(body)))
	return append(raw, body...)
}

// patchRIFFLength 按实际字节回填 RIFF 长度字段（= 总长 - 8）
func patchRIFFLength(raw []byte) []byte {
	if len(raw) >= 8 {
		binary.LittleEndian.PutUint32(raw[4:8], uint32(len(raw)-8))
	}
	return raw
}

func TestIsAnimatedWebP(t *testing.T) {
	animated := sampleWebP(riffChunk{"VP8X", 10}, riffChunk{"ANIM", 6}, riffChunk{"ANMF", 16})
	if !IsAnimatedWebP(animated) {
		t.Fatal("带 ANIM 块的 WebP 应判为动图")
	}

	static := sampleWebP(riffChunk{"VP8X", 10}, riffChunk{"VP8 ", 12})
	if IsAnimatedWebP(static) {
		t.Fatal("不带 ANIM 块的 WebP 不应判为动图")
	}

	// 奇数长度 chunk 后有 1 字节 padding，漏掉它就会错位到 ANIM 之前
	oddPadded := sampleWebP(riffChunk{"ICCP", 3}, riffChunk{"ANIM", 6})
	if !IsAnimatedWebP(oddPadded) {
		t.Fatal("奇数长度 chunk 的 padding 未被跳过")
	}
	if info := Sniff(oddPadded); info.MIME != "image/webp" {
		t.Fatalf("WebP 嗅探 MIME = %q，期望 image/webp", info.MIME)
	}
}

func TestIsAnimatedWebPRejectsMalformedInput(t *testing.T) {
	// 非 RIFF/WEBP：即使 offset 12 处恰好是 ANIM 也不能判为动图
	notRiff := make([]byte, 20)
	copy(notRiff[12:], "ANIM")
	if IsAnimatedWebP(notRiff) {
		t.Fatal("非 RIFF/WEBP 数据不应判为动图")
	}
	if IsAnimatedWebP([]byte("RIFF")) {
		t.Fatal("过短数据不应判为动图")
	}

	// chunk 声明长度超出容器：后面的 ANIM 字节不能被当作有效块
	truncated := sampleWebP(riffChunk{"VP8X", 10})
	truncated = append(truncated, "ICCP"...)
	truncated = appendLE32(truncated, 1000)
	truncated = append(truncated, "ANIM"...)
	truncated = append(truncated, make([]byte, 6)...)
	if IsAnimatedWebP(patchRIFFLength(truncated)) {
		t.Fatal("chunk 声明长度越界的数据不应判为动图")
	}

	// chunk 大小最高位为 1：按无符号读取会直接越界停止，不能回退 offset 继续扫
	overflow := sampleWebP(riffChunk{"VP8X", 10})
	overflow = append(overflow, "VP8 "...)
	overflow = appendLE32(overflow, 0x80000000)
	if IsAnimatedWebP(patchRIFFLength(overflow)) {
		t.Fatal("chunk 长度溢出时不应判为动图")
	}

	// RIFF 声明长度小于实际：写在容器之外的 ANIM 不应被采信
	declaredShort := append([]byte{}, sampleWebP(riffChunk{"VP8X", 10})...)
	declaredShort = appendLE32(declaredShort, 6)
	declaredShort = append(declaredShort, "ANIM"...)
	declaredShort = append(declaredShort, make([]byte, 6)...)
	if IsAnimatedWebP(declaredShort) {
		t.Fatal("超出 RIFF 声明长度的 ANIM 不应被采信")
	}
}

// writeTempFile 把测试字节落到临时目录并返回路径
func writeTempFile(t *testing.T, name string, data []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("写入临时文件失败: %v", err)
	}
	return path
}

// encodeTestPNG 生成指定宽高的合法 PNG 字节
func encodeTestPNG(t *testing.T, width, height int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	img.Set(0, 0, color.RGBA{R: 255, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("编码 PNG 失败: %v", err)
	}
	return buf.Bytes()
}

// encodeTestGIF 生成指定帧数的合法 GIF 字节（至少 2 帧才能形成多帧图）
func encodeTestGIF(t *testing.T, frames int) []byte {
	t.Helper()
	g := &gif.GIF{}
	for i := 0; i < frames; i++ {
		palette := color.Palette{color.Black, color.White}
		img := image.NewPaletted(image.Rect(0, 0, 16, 12), palette)
		g.Image = append(g.Image, img)
		g.Delay = append(g.Delay, 5)
	}
	var buf bytes.Buffer
	if err := gif.EncodeAll(&buf, g); err != nil {
		t.Fatalf("编码 GIF 失败: %v", err)
	}
	return buf.Bytes()
}

func TestDimensionsReadsHeaderOnlyFormats(t *testing.T) {
	pngPath := writeTempFile(t, "sample.png", encodeTestPNG(t, 37, 21))
	w, h, err := Dimensions(pngPath)
	if err != nil || w != 37 || h != 21 {
		t.Fatalf("PNG 尺寸 = %dx%d err=%v，期望 37x21", w, h, err)
	}

	gifPath := writeTempFile(t, "sample.gif", encodeTestGIF(t, 1))
	w, h, err = Dimensions(gifPath)
	if err != nil || w != 16 || h != 12 {
		t.Fatalf("GIF 尺寸 = %dx%d err=%v，期望 16x12", w, h, err)
	}

	// VP8X 动态 WebP：载荷为保留标志(4) + width-1(3) + height-1(3)，宽高均小端
	payload := []byte{
		0x00, 0x00, 0x00, 0x00,
		0x63, 0x00, 0x00, // width-1 = 99 -> 100
		0x31, 0x00, 0x00, // height-1 = 49 -> 50
	}
	webpData := sampleWebP(riffChunk{"VP8X", len(payload)})
	copy(webpData[20:], payload)
	webpPath := writeTempFile(t, "sample.webp", webpData)
	w, h, err = Dimensions(webpPath)
	if err != nil || w != 100 || h != 50 {
		t.Fatalf("WebP 尺寸 = %dx%d err=%v，期望 100x50", w, h, err)
	}
}

func TestProbeFileReportsAnimationAndDimensions(t *testing.T) {
	// GIF 两帧：ProbeFile 按多帧图判定（与 memory 表情包语义一致）
	gifPath := writeTempFile(t, "anim.gif", encodeTestGIF(t, 2))
	info, err := ProbeFile(gifPath)
	if err != nil {
		t.Fatalf("ProbeFile GIF 失败: %v", err)
	}
	if info.Format != "gif" || !info.Animated || info.Width != 16 || info.Height != 12 {
		t.Fatalf("GIF 探测结果 = %+v", info)
	}

	pngPath := writeTempFile(t, "anim.png", samplePNG(true))
	info, err = ProbeFile(pngPath)
	if err != nil {
		t.Fatalf("ProbeFile APNG 失败: %v", err)
	}
	if info.Format != "png" || !info.Animated {
		t.Fatalf("APNG 探测结果 = %+v", info)
	}

	webpPath := writeTempFile(t, "anim.webp", sampleWebP(riffChunk{"VP8X", 10}, riffChunk{"ANIM", 6}))
	info, err = ProbeFile(webpPath)
	if err != nil {
		t.Fatalf("ProbeFile WebP 失败: %v", err)
	}
	if info.Format != "webp" || !info.Animated {
		t.Fatalf("动态 WebP 探测结果 = %+v", info)
	}

	// 非图片文件：无法解析画幅时返回错误
	badPath := writeTempFile(t, "bad.bin", bytes.Repeat([]byte("not-an-image"), 4))
	if _, err := ProbeFile(badPath); err == nil {
		t.Fatal("非图片文件应返回错误")
	}
}
