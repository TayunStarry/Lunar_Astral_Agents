package resource

// dedupe.go 内容仓库的哈希去重：同一份内容只保留一个实体与一个句柄。
//
// 判重键唯一：内容哈希 + 扩展名（文件名不参与判定，也不作为识别依据）。
// 视觉、音频、文档、源码、压缩包走同一套判定，不再按类型分家。
//
// 收敛规则按触发时机分两种：
//   - 运行期新写入（dedupeNewWrite）：已存盘实体优先，新写入的重复件让位，
//     绝不因为一次写入删掉用户已有的文件；入库时原地引用的用户实体（未复制）
//     即使命中重复也不删除，按独立资源登记；
//   - 启动扫描（dedupeExistingDuplicates）：多个既存重复件之间按「目录层级更深者保留 →
//     层级一致时留存时间更早者保留 → 仍并列按路径字典序」裁决，全部落败件先删文件再删行。
//
// 空文件不参与判重：空内容哈希完全相同，若参与会把不同用途的占位文件
// 互相当成重复。空文件的销毁由启动扫描统一处理（见 sync.go）。

import (
	"LunarSubsystem/LunarHarness/engine/pathutil"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// dedupeKey 判重键：内容哈希 + 扩展名（空键表示不参与判重）
func dedupeKey(hash, ext string) string {
	if hash == "" {
		return ""
	}
	return hash + "|" + strings.ToLower(ext)
}

// storageDepth 目录层级（路径中斜杠的数量，越深越大）
func storageDepth(rel string) int {
	return strings.Count(pathutil.NormalizeRel(rel), "/")
}

// storageModTime 实体留存时间（修改时间；取不到返回零值）
func storageModTime(rel string) time.Time {
	info, err := os.Stat(localAbs(rel))
	if err != nil {
		return time.Time{}
	}
	return info.ModTime()
}

// earlierRetained 判断 candidate 是否比 current 更应保留
func earlierRetained(candidateRel string, candidateMod time.Time, currentRel string, currentMod time.Time) bool {
	candidateDepth, currentDepth := storageDepth(candidateRel), storageDepth(currentRel)
	if candidateDepth != currentDepth {
		return candidateDepth > currentDepth
	}
	if !candidateMod.Equal(currentMod) {
		return candidateMod.Before(currentMod)
	}
	return candidateRel < currentRel
}

// dedupeMode 判重收敛的裁决取向
type dedupeMode int

const (
	// dedupeNewWrite 运行期新写入：已存盘实体优先，本次写入的重复件让位
	dedupeNewWrite dedupeMode = iota
	// dedupeExistingDuplicates 启动扫描：既存重复件之间按深度与留存时间裁决
	dedupeExistingDuplicates
)

// reconcileDuplicate 按默认策略收敛（通常用于运行期新写入件与启动扫描）。
func reconcileDuplicate(rel, hash, ext string, size int64, mode dedupeMode) (string, bool, error) {
	return reconcileDuplicateWithPolicy(rel, hash, ext, size, mode, false)
}

// removeDuplicateFile 删除被判重收敛掉的实体；实体不存在视为已删除成功。
// 删除失败时调用方不得删除资源行，避免留下「行没了、文件还在」的孤儿实体。
func removeDuplicateFile(rel string) error {
	err := os.Remove(localAbs(rel))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// reconcileDuplicateWithPolicy 把 rel 收敛到同一判重键的唯一实体，返回最终保留路径。
//
// mode 决定裁决取向：新写入时既有实体优先；启动扫描时按层级/留存时间裁决。
// protectCandidate 为 true 表示 rel 是入库时原地引用的用户实体（未经过系统复制），
// 任何情况下都不得删除其文件：运行期新写入命中既有重复件时直接跳过收敛，保留独立句柄。
// 收起重复件时必须先成功删除文件（或文件已不存在）再删资源行；扫描模式会同时清理全部落败件。
// merged 表示发生了收敛（本次内容已存在）。
func reconcileDuplicateWithPolicy(rel, hash, ext string, size int64, mode dedupeMode, protectCandidate bool) (string, bool, error) {
	rel = pathutil.NormalizeRel(rel)
	if dedupeKey(hash, ext) == "" || size <= 0 || !IsStoragePath(rel) || IsIgnoredStoragePath(rel) {
		return rel, false, nil
	}
	duplicates := archiveDB.ListResourcesByHash(hash)
	if len(duplicates) == 0 {
		return rel, false, nil
	}
	bets := make([]Resource, 0, len(duplicates))
	betsMod := make([]time.Time, 0, len(duplicates))
	for _, duplicate := range duplicates {
		other := pathutil.NormalizeRel(duplicate.BlobPath)
		if other == rel || !IsStoragePath(other) || IsIgnoredStoragePath(other) {
			continue
		}
		if dedupeKey(duplicate.ContentHash, duplicate.Ext) != dedupeKey(hash, ext) {
			continue
		}
		if duplicate.State != StateActive || !fileExists(localAbs(other)) {
			continue
		}
		// 空实体不参与判重（见文件头说明）
		if duplicate.SizeBytes == 0 {
			continue
		}
		bets = append(bets, duplicate)
		betsMod = append(betsMod, storageModTime(other))
	}
	if len(bets) == 0 {
		return rel, false, nil
	}
	if mode == dedupeNewWrite {
		if protectCandidate {
			// 用户原地实体不得删除：不收敛，按独立资源登记
			return rel, false, nil
		}
		// 已存盘实体优先：本次写入让位，路径与句柄沿用既有实体中最该保留的那份
		keepRel, keepMod := pathutil.NormalizeRel(bets[0].BlobPath), betsMod[0]
		for i := 1; i < len(bets); i++ {
			other := pathutil.NormalizeRel(bets[i].BlobPath)
			if earlierRetained(other, betsMod[i], keepRel, keepMod) {
				keepRel, keepMod = other, betsMod[i]
			}
		}
		if err := removeDuplicateFile(rel); err != nil {
			return rel, false, err
		}
		dropRelRow(rel)
		return keepRel, true, nil
	}
	keepRel, keepMod := rel, storageModTime(rel)
	losers := make([]Resource, 0, len(bets))
	for i, duplicate := range bets {
		other := pathutil.NormalizeRel(duplicate.BlobPath)
		if earlierRetained(other, betsMod[i], keepRel, keepMod) {
			keepRel, keepMod = other, betsMod[i]
		} else {
			losers = append(losers, duplicate)
		}
	}
	merged := len(losers) > 0
	if keepRel != rel {
		// 既有实体胜出：删除本次写入的重复实体，路径与句柄沿用既有实体
		if err := removeDuplicateFile(rel); err != nil {
			return rel, false, err
		}
		dropRelRow(rel)
		merged = true
	}
	// 无论谁胜出，所有落败的既存重复件都必须彻底清理（先删文件成功再删行）
	for _, loser := range losers {
		loserRel := pathutil.NormalizeRel(loser.BlobPath)
		if loserRel == keepRel || loserRel == rel {
			continue
		}
		if err := removeDuplicateFile(loserRel); err != nil {
			return keepRel, merged, err
		}
		if err := archiveDB.DeleteResource(loser.ID); err != nil {
			return keepRel, merged, err
		}
	}
	return keepRel, merged, nil
}

// dropRelRow 删除 rel 自身的资源行（该路径的文件已被判重收敛掉）
func dropRelRow(rel string) {
	if existing, ok := archiveDB.FindResourceByBlobPath(rel); ok {
		_ = archiveDB.DeleteResource(existing.ID)
	}
}

// isTransientName 判断文件名是否属于缓存 / 临时件（不入句柄、不参与判重）
func isTransientName(name string) bool {
	if name == "" {
		return false
	}
	if strings.HasPrefix(name, ".") || strings.HasPrefix(name, "~$") {
		return true
	}
	lower := strings.ToLower(name)
	return strings.HasSuffix(lower, ".tmp") || strings.HasSuffix(lower, ".part")
}

// isEmptyTextFile 判断空文件是否属于文本类（允许先建空文件的范畴）
//
// 媒体与二进制文档不在此列：媒体空文件由完整性校验处理，二进制文档的空壳
// 不应被悄悄删除。
func isEmptyTextFile(rel, abs string) bool {
	ext := strings.ToLower(filepath.Ext(rel))
	if IsMediaExtension(ext) || binaryExtensions[ext] || documentBinaryExtensions[ext] {
		return false
	}
	cls := DetectStorageKind(ClassifyInput{SourceKind: SourceKindPath, Source: rel, Name: filepath.Base(rel), LocalPath: abs})
	return cls.Kind == KindDocument
}
