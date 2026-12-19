package host

// store.go 本地数据根目录下的状态文件读写：临时文件 → rename 的原子落盘。
//
// 运行时状态（TTS 参考缓存、音频产物索引等）必须避免进程在写一半时被杀导致的
// 半截文件。这里只负责字节落盘，不做句柄登记与内容哈希——需要进资源库的产物
// 走 RegisterMedia，因此两者不能互相替代。

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// resolveLocalPath 把本地数据根下的 relPath 规整为绝对路径，拒绝绝对路径与越界片段。
func resolveLocalPath(relPath string) (string, error) {
	rel := filepath.ToSlash(strings.TrimSpace(relPath))
	if rel == "" || rel == ".." || strings.HasPrefix(rel, "../") || filepath.IsAbs(rel) {
		return "", fmt.Errorf("无效的文件名: %q", relPath)
	}
	localDir := filepath.Clean(LocalDir())
	fullPath := filepath.Clean(filepath.Join(localDir, filepath.FromSlash(rel)))
	if fullPath != localDir && !strings.HasPrefix(fullPath, localDir+string(os.PathSeparator)) {
		return "", fmt.Errorf("访问被拒绝: %s", relPath)
	}
	return fullPath, nil
}

// WriteFileAtomic 把 data 原子写入本地数据根目录下的 relPath。
func WriteFileAtomic(relPath string, data []byte) error {
	fullPath, err := resolveLocalPath(relPath)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
		return fmt.Errorf("创建目录失败: %w", err)
	}
	tmpPath := fullPath + ".tmp"
	if err := os.WriteFile(tmpPath, data, 0o644); err != nil {
		return fmt.Errorf("写入临时文件失败: %w", err)
	}
	if err := os.Rename(tmpPath, fullPath); err != nil {
		// Windows 上目标已存在时部分文件系统会拒绝 rename；退回 remove + rename。
		_ = os.Remove(fullPath)
		if retryErr := os.Rename(tmpPath, fullPath); retryErr != nil {
			_ = os.Remove(tmpPath)
			return fmt.Errorf("替换状态文件失败: %w", retryErr)
		}
	}
	return nil
}

// ReadFileBytes 读取本地数据根目录下的状态文件；路径非法或不存在时返回 (nil, false)。
func ReadFileBytes(relPath string) ([]byte, bool) {
	fullPath, err := resolveLocalPath(relPath)
	if err != nil {
		return nil, false
	}
	raw, err := os.ReadFile(fullPath)
	if err != nil {
		return nil, false
	}
	return raw, true
}
