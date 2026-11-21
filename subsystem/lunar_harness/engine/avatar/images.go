package avatar

// images.go 头像图片的稳定归属：local_data/avatars/
//
// 头像图不能放内容仓库（multimedia/ 根目录）：那里的图片会被句柄回收器按调用积分
// 清理——启动 GC 与每 12 小时的运行期结算都会给「上一轮没被 /file/read/ 取用」的
// 媒体减 1 分，累计到 -20 就删除本体；配额回收也会清理系统自建的媒体副本。
// 映射里只有地址字符串，不持有句柄引用，因此头像图属于「无人使用」的一类。
//
// avatars/ 不在任何清理范围内，依据是：
//   - 存储扫描（SyncStorageHandles）只遍历 StorageRoots：documents / audios /
//     multimedia / unknown；
//   - GC 表 2 只登记 multimedia 根图片视频与 audios 根音频（gcTrackablePath）；
//   - 配额回收只处理 url_master 里已绑定句柄的资源，avatars/ 不登记句柄。
//
// 因此这里只在写入映射时把内容仓库地址复制进 avatars/ 并改写地址。
// 源文件保持原位，避免同内容被聊天记录等其它位置引用时失效。

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/console/logger"
)

// ImageDir 返回头像图片专用目录（local_data/avatars）。
func ImageDir() string {
	return filepath.Join(config.LocalDir, imageDirName)
}

// localizeImageURL 把本地 /file/read/ 地址迁入头像专用目录。
// 返回新地址与是否发生迁移；外部链接、非图片、已在专用目录的地址原样返回。
func localizeImageURL(raw string) (string, bool) {
	rel, ok := localImageRel(raw)
	if !ok || strings.HasPrefix(rel, ImagePrefix) {
		return raw, false
	}
	targetRel, err := copyIntoImageDir(rel)
	if err != nil {
		logger.Warn("Avatar", "[头像映射] 头像图迁入专用目录失败（%s）: %v", rel, err)
		return raw, false
	}
	return fileReadPrefix + targetRel, true
}

// localImageRel 从 /file/read/ 地址解析出可迁移的本地图片相对路径。
func localImageRel(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if !strings.HasPrefix(raw, fileReadPrefix) {
		return "", false
	}
	rel := filepath.ToSlash(filepath.Clean(strings.TrimPrefix(raw, fileReadPrefix)))
	if rel == "" || rel == "." || strings.HasPrefix(rel, "../") {
		return "", false
	}
	if !imageExts[strings.ToLower(filepath.Ext(rel))] {
		return "", false
	}
	return rel, true
}

// copyIntoImageDir 按内容哈希把图片复制进专用目录，返回相对路径。
// 同内容已在位时直接复用；源文件保持原位，不做移动或删除。
func copyIntoImageDir(rel string) (string, error) {
	src := filepath.Join(config.LocalDir, filepath.FromSlash(rel))
	info, err := os.Stat(src)
	if err != nil {
		return "", fmt.Errorf("源文件不可用: %w", err)
	}
	if info.IsDir() {
		return "", fmt.Errorf("源路径是目录")
	}
	if info.Size() > imageMaxBytes {
		return "", fmt.Errorf("图片过大: %d 字节", info.Size())
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return "", fmt.Errorf("读取源图片失败: %w", err)
	}
	sum := sha256.Sum256(data)
	targetRel := ImagePrefix + hex.EncodeToString(sum[:])[:imageHashLen] + strings.ToLower(filepath.Ext(rel))
	target := filepath.Join(config.LocalDir, filepath.FromSlash(targetRel))
	if _, err := os.Stat(target); err == nil {
		return targetRel, nil
	}
	if err := os.MkdirAll(ImageDir(), 0755); err != nil {
		return "", fmt.Errorf("创建头像目录失败: %w", err)
	}
	tmp, err := os.CreateTemp(ImageDir(), ".avatar-*.tmp")
	if err != nil {
		return "", fmt.Errorf("创建临时文件失败: %w", err)
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return "", fmt.Errorf("写入头像图片失败: %w", err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return "", fmt.Errorf("关闭临时文件失败: %w", err)
	}
	if err := os.Rename(tmpName, target); err != nil {
		os.Remove(tmpName)
		return "", fmt.Errorf("替换头像图片失败: %w", err)
	}
	return targetRel, nil
}
