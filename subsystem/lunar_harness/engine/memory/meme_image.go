package memory

// meme_image.go 表情包本体的画幅 / 体积探测与质量折算。
//
// 静态图与多帧图使用同一套探测入口，但判定阈值分开：
// 多帧图天生更大，套用静态图标准会把正常动图全部判成超限。

import (
	"bytes"
	"fmt"
	"image"
	"image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"

	"LunarSubsystem/LunarHarness/engine/config"

	"golang.org/x/image/webp"
)

// EmojiAssetInfo 读取表情包本体的画幅与体积。
func (d *Store) EmojiAssetInfo(rel string) (EmojiAssetInfo, error) {
	rel = filepath.ToSlash(strings.TrimSpace(rel))
	abs := filepath.Join(filepath.Clean(config.LocalDir), filepath.FromSlash(rel))
	info, err := os.Stat(abs)
	if err != nil {
		return EmojiAssetInfo{}, fmt.Errorf("读取表情包本体失败: %w", err)
	}
	width, height, animated, err := probeImageMeta(abs)
	if err != nil {
		return EmojiAssetInfo{}, err
	}
	return EmojiAssetInfo{
		Rel:       rel,
		Animated:  animated,
		Width:     width,
		Height:    height,
		SizeBytes: info.Size(),
	}, nil
}

// EmojiOversized 按静态图 / 多帧图两套标准判断是否超过硬上限。
func EmojiOversized(info EmojiAssetInfo) bool {
	side := info.Width
	if info.Height > side {
		side = info.Height
	}
	hardSide := staticHardSide
	hardBytes := int64(staticHardBytes)
	if info.Animated {
		hardSide = animatedHardSide
		hardBytes = animatedHardBytes
	}
	return side > hardSide || info.SizeBytes > hardBytes
}

// EmojiQuality 画幅与体积的综合质量：警戒值内为满分，硬上限处降为 0。
func EmojiQuality(info EmojiAssetInfo) float32 {
	side := info.Width
	if info.Height > side {
		side = info.Height
	}
	warnSide := float64(staticWarnSide)
	hardSide := float64(staticHardSide)
	warnBytes := float64(staticWarnBytes)
	hardBytes := float64(staticHardBytes)
	if info.Animated {
		warnSide = animatedWarnSide
		hardSide = animatedHardSide
		warnBytes = animatedWarnBytes
		hardBytes = animatedHardBytes
	}
	return float32(math.Min(penalty(float64(side), warnSide, hardSide), penalty(float64(info.SizeBytes), warnBytes, hardBytes)))
}

// penalty 小于警戒值返回 1，达到硬上限返回 0，中间线性衰减。
func penalty(value, warn, hard float64) float64 {
	if hard <= warn {
		return 1
	}
	if value <= warn {
		return 1
	}
	if value >= hard {
		return 0
	}
	return 1 - (value-warn)/(hard-warn)
}

// probeImageMeta 读取图片画幅与是否为多帧图。
func probeImageMeta(abs string) (int, int, bool, error) {
	f, err := os.Open(abs)
	if err != nil {
		return 0, 0, false, fmt.Errorf("打开图片失败: %w", err)
	}
	defer f.Close()

	head := make([]byte, 12)
	if _, err := io.ReadFull(f, head); err != nil {
		return 0, 0, false, fmt.Errorf("读取图片头失败: %w", err)
	}
	switch {
	case bytes.HasPrefix(head, []byte("GIF8")):
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return 0, 0, false, err
		}
		cfg, _, err := image.DecodeConfig(f)
		if err != nil {
			return 0, 0, false, fmt.Errorf("解析 GIF 画幅失败: %w", err)
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return 0, 0, false, err
		}
		return cfg.Width, cfg.Height, gifFrameCount(f) > 1, nil
	case bytes.HasPrefix(head, []byte("RIFF")) && string(head[8:12]) == "WEBP":
		animated := hasChunk(f, "ANMF")
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return 0, 0, false, err
		}
		cfg, err := webp.DecodeConfig(f)
		if err == nil {
			return cfg.Width, cfg.Height, animated, nil
		}
		// 动图 WebP 的 DecodeConfig 可能失败，退回 VP8X 头直接取画幅
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return 0, 0, false, err
		}
		w, h, vpErr := vp8xMeta(f)
		if vpErr != nil {
			return 0, 0, false, err
		}
		return w, h, animated, nil
	case bytes.HasPrefix(head, []byte("\x89PNG")):
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return 0, 0, false, err
		}
		cfg, _, err := image.DecodeConfig(f)
		if err != nil {
			return 0, 0, false, fmt.Errorf("解析 PNG 画幅失败: %w", err)
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return 0, 0, false, err
		}
		return cfg.Width, cfg.Height, hasChunk(f, "acTL"), nil
	default:
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return 0, 0, false, err
		}
		cfg, _, err := image.DecodeConfig(f)
		if err != nil {
			return 0, 0, false, fmt.Errorf("解析图片画幅失败: %w", err)
		}
		return cfg.Width, cfg.Height, false, nil
	}
}

// gifFrameCount 统计 GIF 帧数；解析失败按单帧处理。
func gifFrameCount(r io.Reader) int {
	g, err := gif.DecodeAll(r)
	if err != nil || len(g.Image) <= 0 {
		return 1
	}
	return len(g.Image)
}

// hasChunk 判断 RIFF/PNG 数据中是否含指定块（用于识别动图）。
func hasChunk(r io.Reader, name string) bool {
	data, err := io.ReadAll(r)
	if err != nil {
		return false
	}
	return bytes.Contains(data, []byte(name))
}

// vp8xMeta 从 VP8X 块读取动图 WebP 的画幅。
func vp8xMeta(r io.Reader) (int, int, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return 0, 0, err
	}
	idx := bytes.Index(data, []byte("VP8X"))
	if idx < 0 || idx+18 > len(data) {
		return 0, 0, fmt.Errorf("无法解析 WebP 画幅")
	}
	// VP8X: 4 字节块名 + 4 字节长度 + 4 字节标志 + 3 字节宽 + 3 字节高（小端，值减一）
	base := idx + 12
	w := int(data[base]) | int(data[base+1])<<8 | int(data[base+2])<<16
	h := int(data[base+3]) | int(data[base+4])<<8 | int(data[base+5])<<16
	return w + 1, h + 1, nil
}
