package persistence

import (
	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/fileops"
	"LunarSubsystem/LunarHarness/engine/logger"
	"LunarSubsystem/LunarHarness/engine/pathutil"
	"fmt"
	"os"
	"path/filepath"
)

// DeleteFile 删除指定路径的文件或目录
func DeleteFile(filePath string) (string, error) {
	// 检查文件路径是否为空
	if filePath == "" {
		return "", fmt.Errorf("未指定文件")
	}
	// 将配置中的本地目录和请求的文件路径拼接，并清理路径格式
	fullPath := filepath.Clean(filepath.Join(config.LocalDir, filePath))
	// 检查拼接后的完整路径是否在配置的本地目录下
	if !fileops.Within(config.LocalDir, fullPath) {
		return "", fmt.Errorf("访问被拒绝")
	}
	rel, _ := pathutil.RelativeToLocalDir(fullPath)
	// 检查文件或目录是否存在：缺失时同步清理失效句柄
	if _, err := os.Stat(fullPath); os.IsNotExist(err) {
		NotifyDelete(rel)
		return "", fmt.Errorf("文件未找到")
	}
	// 获取文件锁，用于保证文件操作的原子性
	lock := GetFileLock(fullPath)
	// 加锁，防止并发操作
	lock.Lock()
	// 函数返回时自动解锁
	defer lock.Unlock()
	// 尝试删除文件或目录
	if err := os.RemoveAll(fullPath); err != nil {
		return "", fmt.Errorf("删除文件失败: %w", err)
	}
	// 从文件锁映射中删除该文件的锁
	FileLocks.Delete(fullPath)
	// 句柄维护：文件或目录下的全部句柄随实体一并移除
	NotifyDelete(rel)
	logger.SubInfo("Persistence", "Delete", "成功删除: %s", fullPath)
	return fullPath, nil
}
