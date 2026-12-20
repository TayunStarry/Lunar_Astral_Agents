package persistence

import (
	"LunarSubsystem/LunarHarness/engine/logger"
	"LunarSubsystem/LunarHarness/engine/pathutil"
	"fmt"
	"io"
	"mime"
	"os"
	"path/filepath"
	"strings"
)

// PreviewMIME 返回预览白名单中该扩展名的 MIME 类型；不在白名单内时返回 false。
func PreviewMIME(ext string) (string, bool) {
	entry, ok := previewAllowlist[strings.ToLower(ext)]
	if !ok || entry.MIME == "" {
		return "", false
	}
	return entry.MIME, true
}

// PreviewFile 预览指定绝对路径的文件内容，不受本地目录限制
// 仅允许读取图片、视频、文本三种类型文件
func PreviewFile(filePath string) (io.ReadCloser, int64, string, string, error) {
	// 1. 检查路径是否为空
	if filePath == "" {
		return nil, 0, "", "", fmt.Errorf("未指定文件路径")
	}

	// 2. 清理路径并检测路径遍历攻击
	cleanPath := filepath.Clean(filePath)
	if strings.Contains(cleanPath, "..") {
		// 在已清理的路径中再次检测，防止编码绕过
		logger.SubWarn("FileManager", "Preview", "检测到路径遍历尝试: %s", filePath)
		return nil, 0, "", "", fmt.Errorf("路径包含非法字符")
	}

	// 句柄维护：内容仓库内的文件读取时续期；实体缺失则清除失效句柄
	if rel, ok := pathutil.RelativeToLocalDir(cleanPath); ok {
		NotifyRead(rel)
	}

	// 3. 获取文件信息，检查是否为目录
	fileInfo, err := os.Stat(cleanPath)
	if os.IsNotExist(err) {
		return nil, 0, "", "", fmt.Errorf("文件未找到")
	}
	if err != nil {
		logger.SubError("FileManager", "Preview", "获取文件信息失败: %s, %v", cleanPath, err)
		return nil, 0, "", "", fmt.Errorf("获取文件信息失败")
	}

	// 4. 拒绝目录
	if fileInfo.IsDir() {
		return nil, 0, "", "", fmt.Errorf("不允许读取目录")
	}

	// 5. 文件大小限制（最大 500MB，防止内存溢出）
	const maxFileSize int64 = 500 * 1024 * 1024
	if fileInfo.Size() > maxFileSize {
		logger.SubWarn("FileManager", "Preview", "文件过大被拒绝: %s, 大小: %d", cleanPath, fileInfo.Size())
		return nil, 0, "", "", fmt.Errorf("文件大小超过限制 (最大 500MB)")
	}

	// 6. 检查文件扩展名是否在白名单中，同时获取 MIME 和类别
	ext := strings.ToLower(filepath.Ext(cleanPath))
	entry, ok := previewAllowlist[ext]
	if !ok {
		logger.SubWarn("FileManager", "Preview", "文件类型不被允许: %s (扩展名: %s)", cleanPath, ext)
		return nil, 0, "", "", fmt.Errorf("不允许的文件类型: %s", ext)
	}

	// 7. 获取 MIME 类型（白名单优先，标准库兜底）
	mimeType := entry.MIME
	if mimeType == "" {
		if mt := mime.TypeByExtension(ext); mt != "" {
			mimeType = mt
		} else {
			mimeType = "application/octet-stream"
		}
	}

	// 8. 打开文件
	file, err := os.Open(cleanPath)
	if err != nil {
		logger.SubError("FileManager", "Preview", "打开文件失败: %s, %v", cleanPath, err)
		return nil, 0, "", "", fmt.Errorf("打开文件失败")
	}

	logger.SubInfo("FileManager", "Preview", "预览成功: %s, 类别: %s, 大小: %d 字节", cleanPath, entry.Category, fileInfo.Size())
	return file, fileInfo.Size(), mimeType, entry.Category, nil
}
