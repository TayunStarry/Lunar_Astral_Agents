// Package assets 承载随可执行文件发布的内嵌资源（当前为窗口图标）。
//
// 发布版不包含源码目录，因此窗口图标不能按「源码目录相对路径」读取：
// ico 经 go:embed 打进可执行文件，运行期按需解出到用户缓存目录，
// 再交给 Win32 LoadImageW 这类只能从文件加载图标的 API。
package assets

import (
	"embed"
	"fmt"
	"os"
	"path/filepath"
)

//go:embed icons/*.ico
var iconFS embed.FS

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
// 仅接受 icons 目录下的文件名，避免把 embed 文件系统当成任意文件读取入口。
func ReadIcon(name string) ([]byte, error) {
	if name == "" || name != filepath.Base(name) {
		return nil, fmt.Errorf("内嵌图标名称非法: %q", name)
	}
	data, err := iconFS.ReadFile(iconsDir + name)
	if err != nil {
		return nil, fmt.Errorf("内嵌图标 %s 不存在: %w", name, err)
	}
	return data, nil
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
