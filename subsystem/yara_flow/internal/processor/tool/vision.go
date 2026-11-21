package tool

import (
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"YaraFlow/internal/config"
	"YaraFlow/internal/llm"
	"YaraFlow/internal/logger"
	"YaraFlow/internal/paths"
	"YaraFlow/internal/platform"
	"YaraFlow/internal/processor/types"
	"YaraFlow/internal/storage"
)

const (
	// ImageDataDir 图片文件存储目录，相对于 data 目录
	ImageDataDir = "images"

	// ImageCacheRetentionDays 图片文件缓存保留天数
	ImageCacheRetentionDays = 7

	// ImageCacheCleanupInterval 图片缓存清理间隔
	ImageCacheCleanupInterval = 24 * time.Hour
)

// urlToLocalPath 登记 图片URL → 主程序已下载保存的本地文件路径。
// 图片到达（URL 有效）时视觉分析会下载并存盘，这里记录内存快路径映射，
// 同时持久化到数据库（vision_image_ref），供插件参考图直接复用本地文件，
// 避免 URL 过期后重新下载失败、程序重启后映射不丢失。
var (
	urlToLocalPathMu sync.RWMutex
	urlToLocalPath   = make(map[string]string)
)

// rememberURLImage 登记 图片URL → 本地文件路径（视觉分析成功保存后调用）
// filePath 为相对 images 目录的文件名，hashStr 为图片内容哈希
func rememberURLImage(url, hashStr, filePath string) {
	if url == "" || filePath == "" {
		return
	}
	// 内存快路径：换算为绝对路径
	urlToLocalPathMu.Lock()
	urlToLocalPath[url] = fileStoragePath(filePath)
	urlToLocalPathMu.Unlock()

	// 持久化到数据库（重启不丢），并刷新访问时间（引用续期）
	db := storage.GetDB()
	if db == nil {
		return
	}
	_, _ = db.Exec(
		`INSERT INTO vision_image_ref (url, hash, file_path, created_at, accessed_at)
		 VALUES (?, ?, ?, datetime('now'), datetime('now'))
		 ON CONFLICT(url) DO UPDATE SET
		   hash=excluded.hash, file_path=excluded.file_path, accessed_at=datetime('now')`,
		url, hashStr, filePath,
	)
}

// LookupLocalImagePath 返回主程序已下载保存的图片本地文件路径（绝对路径）。
// 优先查内存快路径；未命中或文件已丢失时回查数据库持久化映射。
func LookupLocalImagePath(url string) string {
	url = trimURL(url)
	if url == "" {
		return ""
	}

	urlToLocalPathMu.RLock()
	abs := urlToLocalPath[url]
	urlToLocalPathMu.RUnlock()
	if abs != "" {
		if _, err := os.Stat(abs); err == nil {
			return abs
		}
	}

	// 内存未命中或文件已丢：查数据库映射
	db := storage.GetDB()
	if db == nil {
		return ""
	}
	var relPath string
	if err := db.QueryRow("SELECT file_path FROM vision_image_ref WHERE url = ?", url).Scan(&relPath); err != nil || relPath == "" {
		return ""
	}
	abs = fileStoragePath(relPath)
	if abs == "" {
		return ""
	}
	if _, err := os.Stat(abs); err != nil {
		return ""
	}

	// 回填内存快路径，并刷新访问时间（引用续期，避免被过早清理）
	urlToLocalPathMu.Lock()
	urlToLocalPath[url] = abs
	urlToLocalPathMu.Unlock()
	_, _ = db.Exec("UPDATE vision_image_ref SET accessed_at=datetime('now') WHERE url = ?", url)
	return abs
}

// GetRecentCachedImageURLs 返回最近使用过（按 accessed_at 降序）的主程序缓存图片 URL。
// 当会话上下文（RecentMessages）已压缩导致 [图片N] 序号拿不到 URL 时兜底，
// 让插件能通过 yara.image.getCached(url) 直接复用仍在磁盘缓存里的参考图。
func GetRecentCachedImageURLs(limit int) []string {
	if limit <= 0 {
		limit = 10
	}
	db := storage.GetDB()
	if db == nil {
		return nil
	}
	rows, err := db.Query(
		`SELECT url FROM vision_image_ref
		 WHERE file_path IS NOT NULL AND file_path != ''
		 ORDER BY accessed_at DESC LIMIT ?`, limit)
	if err != nil {
		return nil
	}
	defer rows.Close()

	var urls []string
	for rows.Next() {
		var url string
		if err := rows.Scan(&url); err != nil {
			continue
		}
		// 仅保留磁盘文件仍存在的缓存条目
		if LookupLocalImagePath(url) == "" {
			continue
		}
		urls = append(urls, url)
	}
	return urls
}

// GetCachedImageBase64 返回主程序已缓存图片的 base64，供插件参考图复用。
// 优先用存量本地文件；文件缺失（被清理/重启）时尝试重新下载并重新落盘登记；
// URL 过期且文件也不存在时返回错误，交由插件降级处理。
func GetCachedImageBase64(url string) (string, error) {
	url = trimURL(url)
	if url == "" {
		return "", fmt.Errorf("图片URL为空")
	}

	if abs := LookupLocalImagePath(url); abs != "" {
		if b64, err := imageFileToBase64(abs); err == nil {
			return b64, nil
		}
	}

	// 重新下载（QQ 临时链接在有效期内可再次获取）
	data, err := DownloadImageBytes(url)
	if err != nil {
		return "", fmt.Errorf("下载图片失败: %w", err)
	}
	processedData, err := PreprocessImage(data)
	if err != nil {
		return "", fmt.Errorf("下载内容不是有效图片: %w", err)
	}
	hash := sha256.Sum256(processedData)
	hashStr := hex.EncodeToString(hash[:])
	relPath := saveImageFile(hashStr, processedData)
	rememberURLImage(url, hashStr, relPath)
	return imageFileToBase64(fileStoragePath(relPath))
}

// imageFileToBase64 读取本地图片文件并转为 base64 字符串（供插件参考图复用）
func imageFileToBase64(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	if len(data) == 0 {
		return "", fmt.Errorf("图片文件为空: %s", path)
	}
	return base64.StdEncoding.EncodeToString(data), nil
}

// ExecuteVisionTools 同步执行视觉分析（阻塞等待）
func (te *ToolExecutor) ExecuteVisionTools(processedMsg *platform.ProcessedMessage) ([]types.ToolResult, error) {
	if !processedMsg.HasImage {
		return nil, nil
	}

	if !config.AppConfig.Vision.Enabled {
		logger.Info("视觉分析功能已关闭，跳过图片分析")
		return nil, nil
	}

	if te.visionDone {
		logger.Debug("视觉分析已完成，返回缓存结果")
		results := make([]types.ToolResult, len(te.lastVisionDescriptions))
		for i, desc := range te.lastVisionDescriptions {
			results[i] = types.ToolResult{
				Success:  true,
				ToolName: "vision",
				Result:   desc,
			}
		}
		return results, nil
	}

	return te.analyzeAllImages(processedMsg.Images)
}

// SyncAnalyzeImages 同步执行视觉分析（阻塞等待），返回所有图片的描述结果
func (te *ToolExecutor) SyncAnalyzeImages(imageURLs []string) ([]types.ToolResult, error) {
	if !config.AppConfig.Vision.Enabled || len(imageURLs) == 0 {
		return nil, nil
	}
	return te.analyzeAllImages(imageURLs)
}

// LaunchAsyncVision 异步启动视觉分析，不阻塞主流程
func (te *ToolExecutor) LaunchAsyncVision(msgID string, imageURLs []string) {
	if !config.AppConfig.Vision.Enabled {
		return
	}
	if len(imageURLs) == 0 {
		return
	}

	globalVisionCache.SetPending(msgID, len(imageURLs))

	go func() {
		results, err := te.analyzeAllImages(imageURLs)
		if err != nil {
			logger.Sugar.Warnw("异步视觉分析失败",
				"msg_id", msgID, "image_count", len(imageURLs), "error", err)
			return
		}

		descriptions := make([]string, len(results))
		for i, r := range results {
			descriptions[i] = r.Result
		}

		globalVisionCache.SetResults(msgID, results, nil)
		logger.Sugar.Infow("异步视觉分析完成",
			"msg_id", msgID, "image_count", len(imageURLs), "succeed", len(results))
	}()
}

// analyzeAllImages 实际执行所有图片的 VLM 分析（并行分析）
// 流程：下载图片→保存到磁盘→预处理→查缓存→调 VLM→保存缓存
func (te *ToolExecutor) analyzeAllImages(images []string) ([]types.ToolResult, error) {
	logger.Sugar.Debugw("开始视觉分析",
		"image_count", len(images), "vision_enabled", config.AppConfig.Vision.Enabled)

	results := make([]types.ToolResult, len(images))
	var wg sync.WaitGroup

	for i, imageURL := range images {
		wg.Add(1)
		go func(idx int, url string) {
			defer wg.Done()
			defer func() {
				if r := recover(); r != nil {
					logger.Sugar.Errorw("[PANIC] 图片分析崩溃，已恢复",
						"index", idx+1, "panic", r)
					results[idx] = types.ToolResult{
						Success:  false,
						ToolName: "vision",
						Result:   "网络不佳，图片加载失败",
					}
				}
			}()

			// 1. 下载图片数据
			data, err := DownloadImageBytes(url)
			if err != nil {
				logger.Sugar.Debugw("图片下载失败，跳过分析", "index", idx+1, "error", err)
				results[idx] = types.ToolResult{
					Success:  false,
					ToolName: "vision",
					Result:   "网络不佳，图片加载失败",
				}
				return
			}

			// 2. 预处理图片。动图(GIF)抽帧成多张关键帧，静态图则为单张，
			//    避免老式"横向拼接条带"让 VLM 把动作残影误判成噪点/马赛克
			frames, frameErr := ExtractAnimationFrames(data)
			if frameErr != nil {
				logger.Sugar.Warnw("图片预处理失败，回退原始数据", "index", idx+1, "error", frameErr)
				frames = [][]byte{data}
			}

			// 3. 计算 hash（基于所有帧内容拼接，动图关键帧增减会影响缓存键）
			hasher := sha256.New()
			for _, f := range frames {
				hasher.Write(f)
			}
			hashStr := hex.EncodeToString(hasher.Sum(nil))

			// 4. 保存预处理后首帧到磁盘，并登记 URL→本地路径（含数据库持久化），供插件参考图复用
			filePath := saveImageFile(hashStr, frames[0])
			rememberURLImage(url, hashStr, filePath)

			// 5. 查 vision_cache 缓存（检查文件是否存在）
			if desc := te.checkVisionCache(hashStr, filePath); desc != "" {
				results[idx] = types.ToolResult{
					Success:  true,
					ToolName: "vision",
					Result:   desc,
				}
				return
			}

			// 6. 未命中缓存，调 VLM 分析（多帧动图走多图接口，单帧静态图走单图接口）
			var description string
			var analyzeErr error
			if len(frames) > 1 {
				description, analyzeErr = te.visionProvider.AnalyzeImages(frames, te.config.VisionRules)
			} else {
				description, analyzeErr = te.visionProvider.AnalyzeImage(frames[0], te.config.VisionRules)
			}
			if analyzeErr != nil {
				description = "网络不佳，图片加载失败"
			} else {
				// 7. 保存到缓存（含文件路径）
				te.saveVisionCache(hashStr, description, filePath)
			}

			results[idx] = types.ToolResult{
				Success:  true,
				ToolName: "vision",
				Result:   description,
			}
		}(i, imageURL)
	}
	wg.Wait()

	te.lastVisionDescriptions = make([]string, len(results))
	for i, r := range results {
		te.lastVisionDescriptions[i] = r.Result
	}
	te.visionDone = true

	return results, nil
}

// fileStoragePath 将相对 images 目录的文件名转为绝对路径
func fileStoragePath(fileName string) string {
	if fileName == "" {
		return ""
	}
	imageDir := getImageDir()
	if imageDir == "" {
		return ""
	}
	return filepath.Join(imageDir, fileName)
}

// saveImageFile 保存图片数据到 data/images/{hash}.png
// 返回相对于 images 目录的文件名（如  abc123.png）
func saveImageFile(hashStr string, data []byte) string {
	fileName := hashStr + ".png"

	// 获取 images 目录路径
	imageDir := getImageDir()
	if imageDir == "" {
		logger.Sugar.Warnw("无法找到 images 目录，跳过图片文件保存")
		return fileName
	}

	fullPath := filepath.Join(imageDir, fileName)
	if err := os.MkdirAll(imageDir, 0755); err != nil {
		logger.Sugar.Warnw("创建图片目录失败", "path", imageDir, "error", err)
		return fileName
	}

	if err := os.WriteFile(fullPath, data, 0644); err != nil {
		logger.Sugar.Warnw("保存图片文件失败", "path", fullPath, "error", err)
		return fileName
	}

	logger.Sugar.Debugw("图片文件已保存", "path", fullPath, "size", len(data))
	return fileName
}

// findDataDir 返回运行时 data 目录。
func findDataDir() string {
	return paths.Join("data")
}

// checkVisionCache 查缓存，同时检查磁盘文件是否存在
// 如果缓存命中但文件缺失，返回空字符串触发重新处理
func (te *ToolExecutor) checkVisionCache(hashStr, filePath string) string {
	db := storage.GetDB()
	if db == nil {
		return ""
	}

	var description, storedPath string
	var accessedAt sql.NullString
	err := db.QueryRow(
		"SELECT description, file_path, accessed_at FROM vision_cache WHERE hash = ?",
		hashStr,
	).Scan(&description, &storedPath, &accessedAt)
	if err != nil {
		return ""
	}

	// 检查磁盘文件是否存在
	if storedPath != "" {
		imageDir := getImageDir()
		if imageDir != "" {
			fullPath := filepath.Join(imageDir, storedPath)
			if _, err := os.Stat(fullPath); os.IsNotExist(err) {
				logger.Sugar.Debugw("图片文件已丢失，重新下载", "hash", hashStr[:8], "file", storedPath)
				return ""
			}
		}
	}

	// 更新访问时间
	_, _ = db.Exec(
		"UPDATE vision_cache SET accessed_at = datetime('now') WHERE hash = ?",
		hashStr,
	)

	logger.Sugar.Debugw("图片缓存命中", "hash", hashStr[:8], "file_path", storedPath)
	return description
}

// saveVisionCache 保存 vision_cache 缓存，含文件路径
func (te *ToolExecutor) saveVisionCache(hashStr, description, filePath string) {
	db := storage.GetDB()
	if db == nil {
		return
	}

	_, err := db.Exec(
		`INSERT OR REPLACE INTO vision_cache (hash, description, file_path, created_at, accessed_at)
		 VALUES (?, ?, ?, datetime('now'), datetime('now'))`,
		hashStr, description, filePath,
	)
	if err != nil {
		logger.Sugar.Warnw("保存图片缓存失败", "error", err)
		return
	}
	logger.Sugar.Debugw("图片缓存已保存", "hash", hashStr[:8], "desc_len", len(description), "file_path", filePath)
}

// GetAsyncVisionResults 获取异步视觉分析结果
func GetAsyncVisionResults(msgID string) (*AsyncVisionEntry, bool) {
	return globalVisionCache.GetResults(msgID)
}

// WaitAsyncVision 等待异步视觉分析完成（最多等待 timeout）
func WaitAsyncVision(msgID string, timeout time.Duration) *AsyncVisionEntry {
	return globalVisionCache.WaitForResult(msgID, timeout)
}

func (te *ToolExecutor) ResetVisionCache() {
	te.lastVisionDescriptions = nil
	te.visionDone = false
}

// DownloadImageBytes 下载图片数据，不做预处理（预处理由 analyzeAllImages 统一处理）
func DownloadImageBytes(url string) ([]byte, error) {
	url = trimURL(url)
	if url == "" {
		return nil, fmt.Errorf("图片URL为空")
	}

	// 本地私聊图片直接给本地文件路径，不需要再走 HTTP。
	if !strings.HasPrefix(url, "http://") && !strings.HasPrefix(url, "https://") {
		data, err := os.ReadFile(url)
		if err != nil {
			return nil, fmt.Errorf("读取本地图片失败: %w", err)
		}
		if len(data) == 0 {
			return nil, fmt.Errorf("图片数据为空")
		}
		return data, nil
	}

	resp, err := llm.NewPooledClient(30 * time.Second).Get(url)
	if err != nil {
		return nil, fmt.Errorf("下载图片失败: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("下载图片失败，HTTP状态码: %d", resp.StatusCode)
	}

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("读取图片数据失败: %w", err)
	}

	if len(data) == 0 {
		return nil, fmt.Errorf("图片数据为空")
	}

	return data, nil
}

// trimURL 清理 URL 前后空格
func trimURL(url string) string {
	url = strings.TrimSpace(url)
	return url
}

// getImageDir 获取图片文件存储目录的绝对路径
func getImageDir() string {
	dataDir := findDataDir()
	if dataDir == "" {
		return ""
	}
	return filepath.Join(dataDir, ImageDataDir)
}

// CleanupVisionCache 清理过期图片文件：只删磁盘文件，不写数据库。
// 记录留着不影响使用——所有取用路径（LookupLocalImagePath / GetRecentCachedImageURLs）
// 都会校验文件是否存在，文件已删的记录会自然失效，下次同图到达再重新落盘。
func CleanupVisionCache(retentionDays int) {
	if retentionDays <= 0 {
		retentionDays = ImageCacheRetentionDays
	}

	db := storage.GetDB()
	if db == nil {
		return
	}

	// 查询所有需要清理的记录（含 file_path）
	rows, err := db.Query(
		`SELECT file_path FROM vision_cache
		 WHERE accessed_at < datetime('now', '-' || ? || ' days')
		    OR (accessed_at IS NULL AND created_at < datetime('now', '-' || ? || ' days'))`,
		retentionDays, retentionDays,
	)
	if err != nil {
		logger.Sugar.Warnw("查询过期图片记录失败", "error", err)
		return
	}
	defer rows.Close()

	imageDir := getImageDir()
	var deletedCount int

	for rows.Next() {
		var filePath string
		if err := rows.Scan(&filePath); err != nil {
			continue
		}

		// 只删除磁盘文件，保留数据库记录
		fullPath := ""
		if filePath != "" && imageDir != "" {
			fullPath = filepath.Join(imageDir, filePath)
			if err := os.Remove(fullPath); err != nil && !os.IsNotExist(err) {
				logger.Sugar.Warnw("删除过期图片文件失败", "file", filePath, "error", err)
			}
			deletedCount++
		}

		// 文件已删，内存里的 URL→本地文件 快路径映射同步失效（纯内存清理，不动数据库）
		if fullPath != "" {
			urlToLocalPathMu.Lock()
			for u, p := range urlToLocalPath {
				if p == fullPath {
					delete(urlToLocalPath, u)
				}
			}
			urlToLocalPathMu.Unlock()
		}
	}

	if deletedCount > 0 {
		logger.Sugar.Infow("清理过期图片文件",
			"deleted_files", deletedCount,
			"retention_days", retentionDays)
	}
}

// StartVisionCacheCleanup 定期清理过期的图片文件
// 使用 7 天保留期，每 24h 执行一次（仅删文件，保留数据库记录）
func StartVisionCacheCleanup(interval time.Duration, retentionDays int) {
	if interval <= 0 {
		interval = ImageCacheCleanupInterval
	}
	if retentionDays <= 0 {
		retentionDays = ImageCacheRetentionDays
	}

	CleanupVisionCache(retentionDays) // 启动时立即清理一次

	ticker := time.NewTicker(interval)
	go func() {
		defer ticker.Stop()
		for range ticker.C {
			CleanupVisionCache(retentionDays)
		}
	}()

	logger.Sugar.Infow("图片缓存定期清理已启动",
		"interval", interval,
		"retention_days", retentionDays,
		"image_dir", ImageDataDir)
}

// CleanupImageCacheFiles 按磁盘文件清理图片缓存：先删超过 maxAge 的，
// 再按最旧优先删到总量不超过 maxBytes。只处理 .png，防止误删目录里的其它文件。
func CleanupImageCacheFiles(maxAge time.Duration, maxBytes int64) (int, int64) {
	dir := getImageDir()
	if dir == "" {
		return 0, 0
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, 0
	}

	type fileInfo struct {
		path string
		size int64
		mod  time.Time
	}
	var files []fileInfo
	var total int64
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".png") {
			continue
		}
		info, ierr := e.Info()
		if ierr != nil {
			continue
		}
		files = append(files, fileInfo{path: filepath.Join(dir, e.Name()), size: info.Size(), mod: info.ModTime()})
		total += info.Size()
	}

	var (
		deleted int
		freed   int64
		cutoff  = time.Now().Add(-maxAge)
	)
	kept := files[:0]
	for _, f := range files {
		if maxAge > 0 && f.mod.Before(cutoff) {
			if err := os.Remove(f.path); err == nil {
				deleted++
				freed += f.size
			}
			continue
		}
		kept = append(kept, f)
	}

	if maxBytes > 0 && total-freed > maxBytes {
		sort.Slice(kept, func(i, j int) bool { return kept[i].mod.Before(kept[j].mod) })
		for _, f := range kept {
			if total-freed <= maxBytes {
				break
			}
			if err := os.Remove(f.path); err == nil {
				deleted++
				freed += f.size
			}
		}
	}

	if deleted > 0 {
		logger.Sugar.Infow("清理图片缓存文件",
			"deleted_files", deleted,
			"freed_mb", float64(freed)/1024/1024,
			"max_age_days", maxAge.Hours()/24,
			"max_mb", float64(maxBytes)/1024/1024)
	}
	return deleted, freed
}
