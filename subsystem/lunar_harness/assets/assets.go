// Package assets 承载内嵌资源的运行期投影（窗口图标解出、前端资源树转发）。
//
// 发布版不包含源码目录，因此窗口图标不能按「源码目录相对路径」读取：
// ico 由 subsystem/assets_embed 打进可执行文件，运行期按需解出到用户缓存目录，
// 再交给 Win32 LoadImageW 这类只能从文件加载图标的 API。
package assets

import (
	"fmt"
	"os"
	"path/filepath"

	"LunarSubsystem/AssetsEmbed"
)

// IconPath 返回内嵌图标解出后的本地文件路径。
// 首次调用写出文件，之后复用缓存；同一进程内同一图标只写一次。
func IconPath(name string) (string, error) {
	iconCache.mu.Lock()
	defer iconCache.mu.Unlock()

	if path, ok := iconCache.paths[name]; ok {
		return path, nil
	}
	data, err := ReadIcon(name)
	if err != nil {
		return "", err
	}
	dir, err := iconCache.ensureDir()
	if err != nil {
		return "", err
	}
	target := filepath.Join(dir, filepath.Base(name))
	// 内容一致时跳过重写：多次启动保持路径稳定，也不反复制造磁盘写入。
	if info, statErr := os.Stat(target); statErr != nil || info.Size() != int64(len(data)) {
		if writeErr := os.WriteFile(target, data, 0o644); writeErr != nil {
			return "", fmt.Errorf("解出窗口图标失败: %w", writeErr)
		}
	}
	iconCache.paths[name] = target
	return target, nil
}

// ReadIcon 返回内嵌图标的原始字节（HTTP 端点直接输出给前端，不落盘）。
// 资源名与越界检查由统一资源模块负责。
func ReadIcon(name string) ([]byte, error) {
	return assets_embed.ReadIcon(name)
}

// ensureDir 准备解出目录（用户缓存目录，不可用时回退系统临时目录）
func (c *iconCacheState) ensureDir() (string, error) {
	if c.dir != "" {
		return c.dir, nil
	}
	base, err := os.UserCacheDir()
	if err != nil || base == "" {
		base = os.TempDir()
	}
	dir := filepath.Join(base, iconCacheDir)
	if mkErr := os.MkdirAll(dir, 0o755); mkErr != nil {
		return "", fmt.Errorf("创建窗口图标目录失败: %w", mkErr)
	}
	c.dir = dir
	return dir, nil
}
