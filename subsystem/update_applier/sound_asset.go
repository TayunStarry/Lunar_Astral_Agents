package main

// sound_asset.go 更新器的失败提示音内嵌资源。
//
// 更新器是独立可执行文件，无法复用主程序的内嵌资源；它与主程序共用同一份
// cartoon-fail.mp3 语义，因此在自身构建时内嵌一份，避免依赖用户目录
// local_data/audios（提示音属于程序依赖，不是用户资源）。

import (
	"embed"
	"fmt"
	"os"
	"path/filepath"
)

//go:embed assets/cartoon-fail.mp3
var soundFS embed.FS

const (
	// failSoundAsset 内嵌失败提示音文件名
	failSoundAsset = "assets/cartoon-fail.mp3"
	// failSoundCacheDir 解出目录名（用户缓存目录下）
	failSoundCacheDir = "LunarHarness-voice"
)

// failSoundPath 取出内嵌失败提示音解出后的本地路径。
func failSoundPath() (string, error) {
	data, err := soundFS.ReadFile(failSoundAsset)
	if err != nil {
		return "", err
	}
	base, err := os.UserCacheDir()
	if err != nil || base == "" {
		base = os.TempDir()
	}
	dir := filepath.Join(base, failSoundCacheDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	target := filepath.Join(dir, filepath.Base(failSoundAsset))
	if info, statErr := os.Stat(target); statErr != nil || info.Size() != int64(len(data)) {
		if err := os.WriteFile(target, data, 0o644); err != nil {
			return "", fmt.Errorf("解出失败提示音失败: %w", err)
		}
	}
	return target, nil
}
