package assets_embed

// extract.go 内嵌资源的运行期解出与派生选择。
//
// 发布版只有可执行文件，不保证保留源码目录；而 Win32 的 LoadImageW、音频播放器、
// TTS 引擎这类 API 只能按文件路径读取，因此图标与音频必须先解出到用户缓存目录。
// 这些逻辑属于「资源怎么落到磁盘」，与资源本体一起放在统一资源模块里，
// 各子系统不再各自维护一份 assets 包。

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

// 解出目录在用户缓存目录下的子目录名（沿用历史名称，已解出的文件继续复用）。
const (
	iconCacheDir  = "LunarHarness-icons"
	voiceCacheDir = "LunarHarness-voice"
)

// extractedFile 一类资源的解出缓存（进程内共享）。
type extractedFile struct {
	mu    sync.Mutex
	dir   string            // 已解出的目录（空串表示尚未创建）
	paths map[string]string // 资源名 → 解出后的绝对路径
}

var (
	iconFiles  = extractedFile{paths: map[string]string{}}
	voiceFiles = extractedFile{paths: map[string]string{}}
)

// IconPath 返回内嵌图标解出后的本地文件路径。
// 首次调用写出文件，之后复用缓存；同一进程内同一图标只写一次。
func IconPath(name string) (string, error) {
	return iconFiles.ensure(iconCacheDir, "窗口图标", ReadIcon, name)
}

// VoicePath 返回内嵌音频解出后的本地文件路径。
// 首次调用写出文件，之后复用缓存；同一进程内同一音频只写一次。
func VoicePath(name string) (string, error) {
	return voiceFiles.ensure(voiceCacheDir, "内嵌音频", ReadVoice, name)
}

// ensure 解出单个资源并返回其路径。
func (c *extractedFile) ensure(dirName, label string, read func(string) ([]byte, error),
	name string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if target, ok := c.paths[name]; ok {
		return target, nil
	}
	data, err := read(name)
	if err != nil {
		return "", err
	}
	dir, err := c.ensureDir(dirName, label)
	if err != nil {
		return "", err
	}
	target := filepath.Join(dir, filepath.Base(name))
	// 内容一致时跳过重写：多次启动保持路径稳定，也不反复制造磁盘写入。
	if info, statErr := os.Stat(target); statErr != nil || info.Size() != int64(len(data)) {
		if writeErr := os.WriteFile(target, data, 0o644); writeErr != nil {
			return "", fmt.Errorf("解出%s失败: %w", label, writeErr)
		}
	}
	c.paths[name] = target
	return target, nil
}

// ensureDir 准备解出目录（用户缓存目录，不可用时回退系统临时目录）。
func (c *extractedFile) ensureDir(dirName, label string) (string, error) {
	if c.dir != "" {
		return c.dir, nil
	}
	base, err := os.UserCacheDir()
	if err != nil || base == "" {
		base = os.TempDir()
	}
	dir := filepath.Join(base, dirName)
	if mkErr := os.MkdirAll(dir, 0o755); mkErr != nil {
		return "", fmt.Errorf("创建%s目录失败: %w", label, mkErr)
	}
	c.dir = dir
	return dir, nil
}
