package resource

// cache.go 统一缓存表：视频抽帧缓存 + 图片缩影缓存与源文件 URL 的映射
//
// 主键 (kind, source_url, variant)：
//   - image-thumbnail 的 variant 为缩放边长（有句柄时追加 :句柄）；
//   - video-slice 的 variant 为 segN（第 N 个 60 秒切片）。
//
// 缓存产物真实落盘到 local_data/cache/ 的子目录（四棵内容仓库树之外），表只做簿记与 LRU。
// 缩影路径 cache/vision/<内容哈希>_<句柄哈希>_s<边长>_v3.jpg，
// 切片抽帧路径 cache/slice/<内容哈希>/seg<N>/f<序号>.jpg。

import (
	"database/sql"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"LunarSubsystem/LunarHarness/engine/config"
)

// cacheVariant 生成缓存变体键
func cacheVariant(base string, number int) string {
	return base + strconv.Itoa(number)
}

// cacheGet 读取一条缓存记录
func (d *store) cacheGet(kind, sourceURL, variant string) (CacheEntry, bool) {
	var entry CacheEntry
	entry.Kind, entry.SourceURL, entry.Variant = kind, NormalizeURL(sourceURL), variant
	err := d.db.QueryRow(`SELECT path, bytes FROM cache WHERE kind = ? AND source_url = ? AND variant = ?`, entry.Kind, entry.SourceURL, variant).Scan(&entry.Path, &entry.Bytes)
	if err != nil {
		return CacheEntry{}, false
	}
	return entry, true
}

// cachePut 写入 / 覆写一条缓存记录
func (d *store) cachePut(entry CacheEntry) error {
	now := time.Now().Unix()
	_, err := d.db.Exec(`INSERT INTO cache (kind, source_url, variant, path, bytes, created_at, used_at)
		VALUES (?,?,?,?,?,?,?)
		ON CONFLICT(kind, source_url, variant) DO UPDATE SET
			path = excluded.path, bytes = excluded.bytes, used_at = excluded.used_at`,
		entry.Kind, NormalizeURL(entry.SourceURL), entry.Variant, entry.Path, entry.Bytes, now, now)
	return err
}

// cacheTouch 缓存命中续期
func (d *store) cacheTouch(kind, sourceURL, variant string) {
	_, _ = d.db.Exec(`UPDATE cache SET used_at = ? WHERE kind = ? AND source_url = ? AND variant = ?`, time.Now().Unix(), kind, NormalizeURL(sourceURL), variant)
}

// cacheEvict 容量超限时按 LRU 淘汰（连簿记行与磁盘文件一起清理）
func (d *store) cacheEvict(maxBytes int64) (int, int64) {
	if maxBytes <= 0 {
		return 0, 0
	}
	removed, freed := 0, int64(0)
	for {
		var total int64
		if err := d.db.QueryRow(`SELECT COALESCE(SUM(bytes),0) FROM cache`).Scan(&total); err != nil {
			return removed, freed
		}
		if total <= maxBytes {
			return removed, freed
		}
		row := d.db.QueryRow(`SELECT kind, source_url, variant, path, bytes FROM cache
			ORDER BY used_at ASC, created_at ASC LIMIT 1`)
		var kind, sourceURL, variant, cachePath string
		var bytes int64
		if err := row.Scan(&kind, &sourceURL, &variant, &cachePath, &bytes); err != nil {
			if err == sql.ErrNoRows {
				return removed, freed
			}
			return removed, freed
		}
		if cachePath != "" {
			abs := filepath.Join(filepath.Clean(config.LocalDir), filepath.FromSlash(cachePath))
			if kind == CacheKindVideoSlice {
				// 一张切片的抽帧同处一个目录，淘汰时整目录删除，避免留下孤儿帧
				removeSliceDir(abs)
			} else {
				_ = os.Remove(abs)
			}
		}
		if _, err := d.db.Exec(`DELETE FROM cache WHERE kind = ? AND source_url = ? AND variant = ?`,
			kind, sourceURL, variant); err != nil {
			return removed, freed
		}
		removed++
		freed += bytes
	}
}

// removeSliceDir 删除一张切片缓存所在的切片目录
//
// 缓存行只记首帧路径（如 cache/slice/<哈希>/seg1/f1.jpg），该片全部抽帧都在同一目录；
// 整目录删除后，源目录（<哈希>）删空时一并移除，不留空壳。
// 只删 cache/slice 内的目录；路径越界时退回只删该文件，避免误删缓存根目录。
func removeSliceDir(firstAbs string) {
	dir := filepath.Dir(firstAbs)
	sliceRoot := filepath.Join(filepath.Clean(config.LocalDir), config.CacheDirName, config.CacheSliceDirName)
	if rel, err := filepath.Rel(sliceRoot, dir); err != nil || rel == "." || !filepath.IsLocal(rel) {
		_ = os.Remove(firstAbs)
		return
	}
	_ = os.RemoveAll(dir)
	_ = os.Remove(filepath.Dir(dir))
}

// visionCacheVariant 图片缩影缓存的变体键：边长 + 句柄。
// 句柄会改变叠印后的图片像素，同一内容不同句柄是不同缓存实体，
// 必须分开记账，否则缓存淘汰会漏掉按句柄生成的副本。
func visionCacheVariant(side int, tag string) string {
	variant := cacheVariant("s", side)
	if strings.TrimSpace(tag) != "" {
		variant += ":" + strings.TrimSpace(tag)
	}
	return variant
}

// VisionCacheGet 按源文件 URL、边长与可选句柄查图片缩影
func VisionCacheGet(sourceURL string, side int, tag ...string) (VisionCacheEntry, bool) {
	if EnsureReady() != nil {
		return VisionCacheEntry{}, false
	}
	tagKey := ""
	if len(tag) > 0 {
		tagKey = tag[0]
	}
	entry, ok := archiveDB.cacheGet(CacheKindImageThumb, sourceURL, visionCacheVariant(side, tagKey))
	if !ok {
		return VisionCacheEntry{}, false
	}
	out := VisionCacheEntry{
		SourceURL: entry.SourceURL, Side: side, CachePath: entry.Path, Bytes: entry.Bytes, Tag: tagKey,
	}
	if out.Tag == "" {
		if res, found := archiveDB.FindResourceByURL(sourceURL); found {
			out.Tag = res.Handle
		}
	}
	return out, true
}

// VisionCachePut 写入图片缩影缓存
func VisionCachePut(entry VisionCacheEntry) error {
	if EnsureReady() != nil {
		return nil
	}
	return archiveDB.cachePut(CacheEntry{
		Kind: CacheKindImageThumb, SourceURL: entry.SourceURL,
		Variant: visionCacheVariant(entry.Side, entry.Tag), Path: entry.CachePath, Bytes: entry.Bytes,
	})
}

// VisionCacheTouch 图片缩影命中续期
func VisionCacheTouch(sourceURL string, side int, tag ...string) {
	if EnsureReady() != nil {
		return
	}
	tagKey := ""
	if len(tag) > 0 {
		tagKey = tag[0]
	}
	archiveDB.cacheTouch(CacheKindImageThumb, sourceURL, visionCacheVariant(side, tagKey))
}

// VisionCacheEvict 缓存池超限时按 LRU 淘汰
func VisionCacheEvict(maxBytes int64) (int, int64) {
	if EnsureReady() != nil {
		return 0, 0
	}
	return archiveDB.cacheEvict(maxBytes)
}

// SliceCacheGet 读取某视频第 seg 片的抽帧缓存目录
func SliceCacheGet(sourceURL string, seg int) (string, bool) {
	if EnsureReady() != nil {
		return "", false
	}
	entry, ok := archiveDB.cacheGet(CacheKindVideoSlice, sourceURL, cacheVariant("seg", seg))
	if !ok || entry.Path == "" {
		return "", false
	}
	archiveDB.cacheTouch(CacheKindVideoSlice, sourceURL, entry.Variant)
	return entry.Path, true
}

// SliceCachePut 写入一张切片缓存（path 为该片首帧的相对路径，用于命中探测）
func SliceCachePut(sourceURL string, seg int, cachePath string, bytes int64) error {
	if EnsureReady() != nil || cachePath == "" {
		return nil
	}
	return archiveDB.cachePut(CacheEntry{
		Kind: CacheKindVideoSlice, SourceURL: sourceURL,
		Variant: cacheVariant("seg", seg), Path: cachePath, Bytes: bytes,
	})
}
