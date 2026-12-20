package memory

// meme_image.go 表情包本体的画幅 / 体积探测与质量折算。
//
// 静态图与多帧图使用同一套探测入口，但判定阈值分开：
// 多帧图天生更大，套用静态图标准会把正常动图全部判成超限。

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"

	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/imagefmt"
)

// EmojiAssetInfo 读取表情包本体的画幅与体积。
func (d *Store) EmojiAssetInfo(rel string) (EmojiAssetInfo, error) {
	rel = filepath.ToSlash(strings.TrimSpace(rel))
	abs := filepath.Join(filepath.Clean(config.LocalDir), filepath.FromSlash(rel))
	info, err := os.Stat(abs)
	if err != nil {
		return EmojiAssetInfo{}, fmt.Errorf("读取表情包本体失败: %w", err)
	}
	probe, err := imagefmt.ProbeFile(abs)
	if err != nil {
		return EmojiAssetInfo{}, err
	}
	return EmojiAssetInfo{
		Rel:       rel,
		Animated:  probe.Animated,
		Width:     probe.Width,
		Height:    probe.Height,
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
