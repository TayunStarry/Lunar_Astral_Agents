package fileops

// fileops.go 文件/目录移动、复制与路径包含判断的统一实现。
//
// persistence 的 ExecuteMove / ExecuteOrganize 与 library 的重命名 / 移动
// 共用这里的原语，避免三处各写一份 os.Rename + 跨盘回退 + 前缀判断。

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"LunarSubsystem/LunarHarness/engine/logger"
)

// Within 判断 target 是否位于 root 目录内（含 root 本身）。
// 以 filepath.Rel 按路径层级判断，避免 strings.HasPrefix 把 /local_data_evil 误判为 /local_data 的子路径。
func Within(root, target string) bool {
	rootAbs, errRoot := filepath.Abs(filepath.Clean(root))
	targetAbs, errTarget := filepath.Abs(filepath.Clean(target))
	if errRoot != nil || errTarget != nil {
		rootAbs = filepath.Clean(root)
		targetAbs = filepath.Clean(target)
	}
	rel, err := filepath.Rel(rootAbs, targetAbs)
	if err != nil || filepath.IsAbs(rel) {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

// ResolveWithin 解析相对 root 的路径并校验不越出 root；空路径直接拒绝。
func ResolveWithin(root, rel string) (string, error) {
	if strings.TrimSpace(rel) == "" {
		return "", fmt.Errorf("路径不能为空")
	}
	full := filepath.Clean(filepath.Join(root, rel))
	if !Within(root, full) {
		return "", fmt.Errorf("路径不在允许的范围内")
	}
	return full, nil
}

// MoveEntry 移动文件或目录：同文件系统直接 Rename，跨文件系统回退复制 + 删除。
func MoveEntry(srcPath, tgtPath string) error {
	// 源与目标相同（如移动到自身所在目录）视为成功
	if filepath.Clean(srcPath) == filepath.Clean(tgtPath) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(tgtPath), 0o755); err != nil {
		return fmt.Errorf("创建目标目录失败: %w", err)
	}
	if err := os.Rename(srcPath, tgtPath); err != nil {
		if copyErr := CopyFile(srcPath, tgtPath); copyErr != nil {
			return fmt.Errorf("移动失败: %w", copyErr)
		}
		if rmErr := os.RemoveAll(srcPath); rmErr != nil {
			logger.SubError("FileManager", "Move", "删除源失败: %s, %v", srcPath, rmErr)
		}
	}
	return nil
}

// CopyFile 复制单个文件并保留权限（用于跨文件系统移动）。
func CopyFile(src, dst string) error {
	srcFile, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("打开源文件失败: %w", err)
	}
	defer srcFile.Close()

	dstFile, err := os.Create(dst)
	if err != nil {
		return fmt.Errorf("创建目标文件失败: %w", err)
	}
	defer dstFile.Close()

	if _, copyErr := io.Copy(dstFile, srcFile); copyErr != nil {
		return fmt.Errorf("复制文件内容失败: %w", copyErr)
	}
	if info, statErr := os.Stat(src); statErr == nil {
		_ = os.Chmod(dst, info.Mode())
	}
	return dstFile.Sync()
}

// AutoRenamePath 为存在冲突的目标路径生成不冲突的新路径（追加 " (1)"、" (2)" 序号）。
func AutoRenamePath(tgtPath string) string {
	dir := filepath.Dir(tgtPath)
	name := filepath.Base(tgtPath)
	ext := filepath.Ext(name)
	base := strings.TrimSuffix(name, ext)
	for i := 1; ; i++ {
		candidate := filepath.Join(dir, fmt.Sprintf("%s (%d)%s", base, i, ext))
		if _, err := os.Stat(candidate); os.IsNotExist(err) {
			return candidate
		}
	}
}
