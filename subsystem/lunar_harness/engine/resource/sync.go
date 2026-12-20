package resource

// sync.go 内容仓库启动同步 —— 把磁盘实体自动纳入句柄体系
//
// 扫描 documents / multimedia / unknown 及其全部子目录：
//   - 图片按真实字节区分静图（I）与动图（G）；
//   - 视频 / 音频 / 文件分别落 V / A / D；
//   - 派生缓存已扁平到 local_data/cache/（三棵树之外），不再参与扫描；
//     仅当历史目录删除失败时，旧子树的残留文件才靠派生路径判定跳过；
//   - 全部实体按「内容哈希 + 扩展名」判重，重复件只留层级最深的一份，
//     其余实体与句柄一并销毁；
//   - 空文本文件写入时允许先建空壳，重启扫描时仍为空则销毁实体与句柄；
//   - 实体丢失的句柄在同步时清理，目录中不留失效映射。

import (
	"io/fs"
	"os"
	"path/filepath"

	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/imagefmt"
	"LunarSubsystem/LunarHarness/engine/logger"
)

// SyncStorageHandles 扫描内容仓库并把全部实体纳入句柄映射（幂等）
func SyncStorageHandles() error {
	if err := EnsureReady(); err != nil {
		return err
	}
	storageScanMu.Lock()
	defer storageScanMu.Unlock()
	return syncStorageHandles()
}

// syncStorageHandles 执行一次完整对齐
func syncStorageHandles() error {
	localDir := filepath.Clean(config.LocalDir)
	present := map[string]bool{}
	scanned, cleaned, skippedDerived, skippedTransient := 0, 0, 0, 0
	deduped, removedEmpty := 0, 0

	for _, root := range StorageRoots {
		rootAbs := filepath.Join(localDir, root)
		walkErr := filepath.WalkDir(rootAbs, func(path string, entry fs.DirEntry, err error) error {
			if err != nil || entry == nil || entry.IsDir() {
				return nil
			}
			rel, relErr := filepath.Rel(localDir, path)
			if relErr != nil {
				return nil
			}
			rel = filepath.ToSlash(rel)
			if IsDerivedStoragePath(rel) {
				skippedDerived++
				return nil
			}
			if IsIgnoredStoragePath(rel) {
				skippedTransient++
				return nil
			}
			info, infoErr := entry.Info()
			// 空文本文件：允许写入时先建空壳，重启后仍为空则销毁实体与句柄。
			// 空文件不参与哈希判重（空内容哈希相同），因此这里先于登记处理。
			if infoErr == nil && info.Size() == 0 && isEmptyTextFile(rel, path) {
				if rmErr := os.Remove(path); rmErr != nil {
					logger.SubWarn("Persistence", "Scan", "销毁空文本失败(%s): %v", rel, rmErr)
					return nil
				}
				RemoveHandlesForPath(rel)
				removedEmpty++
				return nil
			}
			present[rel] = true
			if validateErr := validateStorageFile(rel, path); validateErr != nil {
				logger.SubWarn("Persistence", "Scan", "扫描校验失败(%s): %v", rel, validateErr)
				archiveUnusablePath(rel, "扫描校验失败: "+validateErr.Error())
				cleaned++
				return nil
			}
			if _, _, merged, syncErr := upsertHandleForPath(rel, path, dedupeExistingDuplicates); syncErr != nil {
				logger.SubWarn("Persistence", "Scan", "扫描登记失败(%s): %v", rel, syncErr)
				archiveUnusablePath(rel, "扫描登记失败: "+syncErr.Error())
				cleaned++
				return nil
			} else if merged {
				deduped++
			}
			scanned++
			return nil
		})
		if walkErr != nil && !os.IsNotExist(walkErr) {
			logger.SubWarn("Persistence", "Scan", "扫描目录失败(%s): %v", root, walkErr)
		}
	}

	// 清理「记录仍在、实体已丢失」的句柄（仅限内容仓库树）
	rows, err := archiveDB.ListAllResources()
	if err != nil {
		return err
	}
	for _, res := range rows {
		if !IsStoragePath(res.BlobPath) {
			continue
		}
		if present[res.BlobPath] {
			continue
		}
		// 有文本描述的句柄永不因源丢失被移除，只降级为 lost；无描述者进入 GC 表 1。
		if err := archiveDB.preserveOrArchive(res, gcOrphanReason(res)); err != nil {
			logger.SubWarn("Persistence", "Scan", "处置失效句柄失败(%s): %v", res.Handle, err)
			continue
		}
		cleaned++
	}
	// 历史遗留的派生缓存 / 临时件索引行一并清理（只删行，不删文件）
	archiveDB.cleanupDerivedRows()

	logger.Info("Persistence", "内容仓库句柄同步完成：登记 %d 个实体，哈希去重合并 %d 个重复件，销毁 %d 个空文本，清理 %d 个失效项，跳过 %d 个派生缓存 / %d 个临时件",
		scanned, deduped, removedEmpty, cleaned, skippedDerived, skippedTransient)
	return nil
}

// archiveUnusablePath 扫描期无法登记 / 校验失败的实体：有描述保留句柄，无描述进入 GC 表 1。
func archiveUnusablePath(rel, reason string) {
	res, found := archiveDB.FindResourceByBlobPath(rel)
	if !found {
		return
	}
	_ = archiveDB.preserveOrArchive(res, reason)
}

// validateStorageFile 扫描期的完整性校验：图片必须能解析出宽高（SVG 除外）
func validateStorageFile(rel, abs string) error {
	cls := DetectStorageKind(ClassifyInput{
		SourceKind: SourceKindPath,
		Source:     rel,
		LocalPath:  abs,
	})
	if cls.Kind != KindImage || cls.Ext == ".svg" {
		return nil
	}
	if _, _, err := imagefmt.Dimensions(abs); err != nil {
		return err
	}
	return nil
}
