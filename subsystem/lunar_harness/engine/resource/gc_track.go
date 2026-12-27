package resource

// gc_track.go GC 专用表 1 / 表 2 的读写原语。
//
// 表 1（gc_orphan_handle）：源文件不存在且没有任何文本描述的句柄归档记录。
// 启动时从主表移除并登记在此处；序号永不复用，归档记录仅用于审计与孤儿统计，
// 新资源不会拿回已归档的旧句柄/旧序号（避免历史引用静默指向新内容）。
//
// 表 2（gc_media_score）：可清理的根目录媒体档案（multimedia 根的图片 / 动图 /
// 视频 / 音频），记录调用积分与本轮是否被查询。

import (
	"LunarSubsystem/LunarHarness/engine/pathutil"
	"fmt"
	"strings"
	"time"
)

// pointsOf 读取句柄的调用积分（无记录返回 0）。
func (d *store) pointsOf(handle string) int {
	if handle == "" {
		return 0
	}
	var points int
	_ = d.db.QueryRow(`SELECT call_points FROM gc_media_score WHERE handle = ?`, handle).Scan(&points)
	return points
}

// takeFreeOrNextSeqLocked 为资源分配全新序号与句柄。
// 序号永不复用：gc_orphan_handle 只做归档记录，不作为可复用句柄池。
// 调用方须持有 archiveMu。
func (d *store) takeFreeOrNextSeqLocked(kind string) (seq int64, handle string, err error) {
	seq, err = d.nextSeqLocked(kind)
	if err != nil {
		return 0, "", err
	}
	return seq, FormatHandle(kind, seq), nil
}

// rollbackSeqLocked 保留给历史调用点：序号高水位只增不减，分配失败也不回收序号，
// 确保任何情况下都不会重新发放已用过的 @X.nnn。
func (d *store) rollbackSeqLocked(kind string, seq int64) {
	_ = kind
	_ = seq
}

// addOrphanLocked 把「源丢失且无文本描述」的资源移出句柄体系，并保留一条归档记录。
// 归档不等于可复用：新资源始终分配全新序号。调用方须持有 archiveMu。
func (d *store) addOrphanLocked(res Resource, reason string) error {
	if res.Handle == "" || hasTextDescription(res) {
		return nil
	}
	now := time.Now().Unix()
	tx, err := d.db.Begin()
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO gc_orphan_handle
		(handle, kind, seq, url, blob_path, reason, created_at) VALUES (?,?,?,?,?,?,?)
		ON CONFLICT(handle) DO UPDATE SET kind = excluded.kind, seq = excluded.seq,
		url = excluded.url, blob_path = excluded.blob_path, reason = excluded.reason`,
		res.Handle, res.Kind, res.Seq, res.URL, res.BlobPath, reason, now); err != nil {
		rollbackTx(tx)
		return err
	}
	if _, err := tx.Exec(`DELETE FROM `+handleTable(res.Kind)+` WHERE seq = ?`, res.Seq); err != nil {
		rollbackTx(tx)
		return err
	}
	if _, err := tx.Exec(`DELETE FROM doc_sections WHERE url = ?`, res.URL); err != nil {
		rollbackTx(tx)
		return err
	}
	if _, err := tx.Exec(`DELETE FROM gc_media_score WHERE handle = ?`, res.Handle); err != nil {
		rollbackTx(tx)
		return err
	}
	if _, err := tx.Exec(`DELETE FROM url_master WHERE id = ?`, res.ID); err != nil {
		rollbackTx(tx)
		return err
	}
	return tx.Commit()
}

// ArchiveOrphan 对一个已定位的资源执行孤儿归档（加锁入口）。
func (d *store) ArchiveOrphan(res Resource, reason string) error {
	archiveMu.Lock()
	defer archiveMu.Unlock()
	return d.addOrphanLocked(res, reason)
}

// preserveOrArchive 源不可用时统一处置：
// 有文本描述 → 只标记 lost；无描述 → 移出主表并写入孤儿归档。
func (d *store) preserveOrArchive(res Resource, reason string) error {
	archiveMu.Lock()
	defer archiveMu.Unlock()
	if hasTextDescription(res) {
		_, err := d.db.Exec(`UPDATE url_master SET state = ? WHERE id = ?`, StateLost, res.ID)
		return err
	}
	return d.addOrphanLocked(res, reason)
}

// markGCCurrentCall 记录「本轮该句柄被文件查询调用过」，供下次启动结算积分。
func (d *store) markGCCurrentCall(handle string) {
	if handle == "" {
		return
	}
	_, _ = d.db.Exec(`UPDATE gc_media_score SET current_call = ?, updated_at = ?
		WHERE handle = ?`, gcCurrentCallUsed, time.Now().Unix(), handle)
}

// upsertGCMediaScoreLocked 在入库 / 扫描登记 / 路径变化时同步 GC 表 2。
//   - 目标路径属于可清理范围：新增或刷新类型与路径，已有积分保持不变；
//   - 目标路径不在可清理范围：删除该句柄的追踪记录（移出即不再计数）。
func (d *store) upsertGCMediaScoreLocked(res *Resource) {
	if res.Handle == "" {
		return
	}
	if !gcTrackablePath(res.BlobPath, res.Kind) {
		d.removeGCScoreLocked(res.Handle)
		return
	}
	now := time.Now().Unix()
	_, _ = d.db.Exec(`INSERT INTO gc_media_score
		(handle, kind, blob_path, call_points, current_call, created_at, updated_at)
		VALUES (?,?,?,?,0,?,?)
		ON CONFLICT(handle) DO UPDATE SET kind = excluded.kind, blob_path = excluded.blob_path,
		updated_at = excluded.updated_at`,
		res.Handle, res.Kind, res.BlobPath, GCPointsInit, now, now)
}

// removeGCScoreLocked 资源被显式删除 / 移出追踪范围时同步移除 GC 表 2 记录。
func (d *store) removeGCScoreLocked(handle string) {
	if handle == "" {
		return
	}
	_, _ = d.db.Exec(`DELETE FROM gc_media_score WHERE handle = ?`, handle)
}

// syncGCMediaScoreAfterPathLocked 文件移动 / 改路径后的实时同步：
// 进入追踪范围且实体在位的补登记；离开范围或实体缺失的退表。
func (d *store) syncGCMediaScoreAfterPathLocked(res *Resource) {
	if res.Handle == "" {
		return
	}
	if !gcTrackablePath(res.BlobPath, res.Kind) || !fileExists(localAbs(res.BlobPath)) {
		d.removeGCScoreLocked(res.Handle)
		return
	}
	d.upsertGCMediaScoreLocked(res)
}

// gcTrackablePath 是否属于 GC 表 2 的可清理范围：
//   - multimedia 根目录下的任意媒体（图片 / 动图 / 视频 / 音频）；
//   - TTS 合成音、上传媒体等一次性产物都直接落在该根目录，可被回收。
//
// 只认根目录：子目录（如 multimedia/generated/<标题>/）属于作品目录，不参与自动回收。
func gcTrackablePath(rel, kind string) bool {
	rel = pathutil.NormalizeRel(rel)
	parts := strings.Split(rel, "/")
	if len(parts) != 2 || parts[1] == "" {
		return false
	}
	return parts[0] == StorageRootMultimedia && isMediaKind(kind)
}

// hasTextDescription 句柄是否已关联文本描述（解析文本 / 摘要）。
// 只要存在描述，该句柄永远不会因源文件丢失被移除。
func hasTextDescription(res Resource) bool {
	return HasDescription(res)
}

// sourceMissing 资源的本地源是否不存在；外部链接（无本地实体）不按源丢失处理。
func sourceMissing(res Resource) bool {
	if strings.TrimSpace(res.BlobPath) == "" {
		return false
	}
	abs := localAbs(res.BlobPath)
	return !fileExists(abs)
}

// isOrphanCandidate 是否满足 GC 表 1 的全部条件。
func isOrphanCandidate(res Resource) bool {
	return res.Handle != "" && sourceMissing(res) && !hasTextDescription(res)
}

// gcOrphanReason 孤儿判定原因（写入表 1，便于运维排查）。
func gcOrphanReason(res Resource) string {
	if strings.TrimSpace(res.BlobPath) == "" {
		return "源地址不可用"
	}
	return fmt.Sprintf("源文件不存在: %s", res.BlobPath)
}
