package resource

// register.go 文件实体 ↔ 句柄的同步原语（persistence 落盘观察者的实现）
//
// 新体系下本地资源的身份是 /file/read/<rel>：
//   - 登记 = 确保 url_master 有该 URL 的记录，并给它绑定一个对应类型的句柄；
//   - 同一路径重复登记复用同一句柄，不新增序号；
//   - 实体丢失时删除映射（只删索引，不删文件——文件已由调用方处理）。
//
// 写入 / 删除 / 移动 / 读取等所有入口都调用这里的函数，
// 句柄分配仍由 store.InsertResource 统一完成。

import (
	"LunarSubsystem/LunarHarness/engine/pathutil"
	"os"
	"path/filepath"
	"strings"

	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/imagefmt"
)

// RegisterPath 登记内容仓库内的文件并返回最终保留路径与句柄
func RegisterPath(rel string) (canonicalRel string, handle string, err error) {
	rel = pathutil.NormalizeRel(rel)
	if !IsStoragePath(rel) {
		return rel, "", nil
	}
	// 派生缓存与临时件不参与句柄体系
	if IsIgnoredStoragePath(rel) {
		return rel, "", nil
	}
	if err := EnsureReady(); err != nil {
		return rel, "", err
	}
	abs := filepath.Join(filepath.Clean(config.LocalDir), filepath.FromSlash(rel))
	info, statErr := os.Stat(abs)
	if statErr != nil || info.IsDir() {
		return rel, "", statErr
	}
	handle, canonicalRel, _, err = upsertHandleForPath(rel, abs, dedupeNewWrite)
	return canonicalRel, handle, err
}

// RegisterAbsPath 按绝对路径登记内容仓库内的文件，返回最终保留路径、句柄与错误
//
// 供「统一引擎直写产物」的衔接点使用（绘图引擎直接把图片写进 multimedia/generated）：
// 落在 LocalDir 之外的路径不登记，返回空路径与 nil error，由调用方保留原路径。
func RegisterAbsPath(path string) (canonicalRel string, handle string, err error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return "", "", nil
	}
	rel, ok := pathutil.RelativeToLocalDir(filepath.Clean(path))
	if !ok {
		// 也接受已是相对 LocalDir 的写法（少数调用方直接传相对路径）
		candidate := pathutil.NormalizeRel(path)
		if !IsStoragePath(candidate) {
			return "", "", nil
		}
		rel = candidate
	}
	return RegisterPath(rel)
}

// UpsertPath 为内容仓库内的文件登记 / 刷新句柄
func UpsertPath(rel string) (string, error) {
	_, handle, err := RegisterPath(rel)
	return handle, err
}

// ForPath 按实体路径查询句柄映射（不触发计算）
func ForPath(rel string) (Resource, bool) {
	rel = pathutil.NormalizeRel(rel)
	if rel == "" || EnsureReady() != nil {
		return Resource{}, false
	}
	return archiveDB.FindResourceByBlobPath(rel)
}

// FindActiveByHash 查找内容哈希命中且实体在位的资源
func FindActiveByHash(kind, hash string) (Resource, bool) {
	if hash == "" || EnsureReady() != nil {
		return Resource{}, false
	}
	existing, ok := archiveDB.FindResourceByHash(kind, hash)
	if !ok {
		return Resource{}, false
	}
	abs := localAbs(existing.BlobPath)
	if existing.State != StateActive || !fileExists(abs) {
		_ = archiveDB.preserveOrArchive(existing, gcOrphanReason(existing))
		return Resource{}, false
	}
	return existing, true
}

// upsertHandleForPath 登记单个实体
//
// 登记前先做哈希去重收敛：同一「内容哈希 + 扩展名」只保留一个实体与一个句柄。
// mode 决定收敛取向：运行期写入让既有实体优先；启动扫描在既存重复件之间裁决。
// 本次实体落败时会被销毁，返回既有实体的路径与句柄。
func upsertHandleForPath(rel, abs string, mode dedupeMode) (handle string, canonicalRel string, merged bool, err error) {
	canonicalRel = rel
	// 派生缓存与临时件不进句柄体系，也不参与哈希判重
	if IsIgnoredStoragePath(rel) {
		return "", rel, false, nil
	}
	if err := EnsureReady(); err != nil {
		return "", rel, false, err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return "", rel, false, err
	}
	ext := strings.ToLower(filepath.Ext(rel))
	// 存储扫描属于文件管理系统内部归位：按目录/字节确定类型，不参与入站信封分类
	cls := DetectStorageKind(ClassifyInput{
		SourceKind: SourceKindPath,
		Source:     rel,
		Name:       filepath.Base(rel),
		LocalPath:  abs,
	})
	kind := cls.Kind
	mimeType := resolveMIME(cls.MIME, ext)
	// 哈希采集：所有资源库文件一律记录内容哈希（判重唯一依据，不看文件名）
	hash, size, err := fileSHA16(abs)
	if err != nil {
		return "", rel, false, err
	}
	// 已有资源行的实体（既有文件被编辑 / 追加后自身登记）不得因内容与他处重复而被删除
	protectCandidate := false
	if mode == dedupeNewWrite {
		if _, hadRow := archiveDB.FindResourceByBlobPath(rel); hadRow {
			protectCandidate = true
		}
	}
	if kept, deduped, dedupeErr := reconcileDuplicateWithPolicy(rel, hash, ext, size, mode, protectCandidate); dedupeErr != nil {
		return "", rel, false, dedupeErr
	} else if deduped {
		merged = true
		canonicalRel = kept
	}
	if canonicalRel != rel {
		// 本次实体是重复件，已被销毁：登记沿用既有实体
		rel = canonicalRel
		if info, err = os.Stat(localAbs(rel)); err != nil {
			return "", rel, merged, err
		}
		size = info.Size()
	}
	rawURL := NormalizeURL(FileReadURL(rel))
	existing, found := archiveDB.FindResourceByURL(rawURL)
	if found && existing.State == StateActive && fileExists(localAbs(rel)) {
		if existing.Kind != kind {
			// 类型码变化：InsertResource 会作废旧句柄并重绑
			res := Resource{
				Kind: kind, Name: filepath.Base(rel), Ext: ext, MIME: mimeType,
				ContentHash: hash, BlobPath: rel, URL: FileReadURL(rel), SizeBytes: size,
				Title:  strings.TrimSuffix(filepath.Base(rel), ext),
				Origin: existing.Origin, Retain: existing.Retain, State: StateActive, BlobOwned: existing.BlobOwned,
			}
			if err := archiveDB.InsertResource(&res); err != nil {
				return "", rel, merged, err
			}
			return res.Handle, rel, merged, nil
		}
		if err := archiveDB.UpdateResourceScan(existing.ID, filepath.Base(rel), ext, mimeType, hash, size); err != nil {
			return "", rel, merged, err
		}
		archiveDB.TouchResource(existing.ID)
		return existing.Handle, rel, merged, nil
	}
	res := &Resource{
		Kind:        kind,
		Name:        filepath.Base(rel),
		Ext:         ext,
		MIME:        mimeType,
		ContentHash: hash,
		BlobPath:    rel,
		URL:         FileReadURL(rel),
		SizeBytes:   size,
		Title:       strings.TrimSuffix(filepath.Base(rel), ext),
		Origin:      OriginClientUpload,
		Retain:      RetainNormal,
		State:       StateActive,
	}
	if err := archiveDB.InsertResource(res); err != nil {
		return "", rel, merged, err
	}
	return res.Handle, rel, merged, nil
}

// isAnimatedFile 以字节探针判定图片是否动图（大文件直接按静态图处理，避免整读）
func isAnimatedFile(abs, ext string) bool {
	if !MayBeAnimated(ext) {
		return false
	}
	info, err := os.Stat(abs)
	if err != nil || info.Size() > 50*1024*1024 {
		return false
	}
	probed, err := imagefmt.ProbeFile(abs)
	return err == nil && probed.Animated
}

// TouchHandlesForRead 读路径命中时刷新句柄；实体已缺失则清除失效句柄
func TouchHandlesForRead(rel string) {
	rel = pathutil.NormalizeRel(rel)
	if !IsStoragePath(rel) || IsIgnoredStoragePath(rel) || EnsureReady() != nil {
		return
	}
	abs := localAbs(rel)
	info, statErr := os.Stat(abs)
	if statErr != nil || info.IsDir() {
		if existing, found := archiveDB.FindResourceByBlobPath(rel); found {
			_ = archiveDB.preserveOrArchive(existing, gcOrphanReason(existing))
		}
		return
	}
	if existing, found := archiveDB.FindResourceByBlobPath(rel); found {
		// 实体被外部改写（大小变化）时刷新哈希缓存，判重依据始终是实时内容哈希。
		// 重新登记可能因类型变化重绑句柄或因去重收敛到其他路径，必须使用最新结果续期。
		if existing.SizeBytes != info.Size() {
			_, canonicalRel, _, err := upsertHandleForPath(rel, abs, dedupeNewWrite)
			if err != nil {
				return
			}
			existing, found = archiveDB.FindResourceByBlobPath(canonicalRel)
			if !found {
				return
			}
		}
		archiveDB.TouchResource(existing.ID)
		// 读取即视为一次取用：资源库预览也会把「本轮已使用」记到 GC 档案，
		// 下次结算 +1，避免用户常看的媒体仍按未使用一路减分。
		archiveDB.markGCCurrentCall(existing.Handle)
	}
}

// RemoveHandlesForPath 删除实体对应的全部句柄（文件 / 目录删除）
func RemoveHandlesForPath(rel string) {
	rel = pathutil.NormalizeRel(rel)
	if rel == "" || EnsureReady() != nil {
		return
	}
	_ = archiveDB.DeleteResourcesByBlobPrefix(rel)
}

// RewriteHandlesForMove 把移动前的路径映射改写为移动后的路径
func RewriteHandlesForMove(oldRel, newRel string) {
	oldRel = pathutil.NormalizeRel(oldRel)
	newRel = pathutil.NormalizeRel(newRel)
	if oldRel == "" || newRel == "" || EnsureReady() != nil {
		return
	}
	if !IsStoragePath(newRel) {
		_ = archiveDB.DeleteResourcesByBlobPrefix(oldRel)
		return
	}
	_, _ = archiveDB.RewriteBlobPrefix(oldRel, newRel)
}
