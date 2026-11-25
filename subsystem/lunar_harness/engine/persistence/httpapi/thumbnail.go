package httpapi

// thumbnail.go 聊天图片缩略图出口。
//
// GET /file/thumb/<相对 LocalDir 路径>?size=<边长>
//
// 仅允许 multimedia/ 下的图片；返回只取首帧、不叠印句柄的 JPEG 缩略图。
// 安卓聊天列表默认请求这里，只有用户点开大图时才读取 /file/read/ 原图。

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/console/logger"
	multimodal "LunarSubsystem/LunarHarness/engine/multimodal"
)

var thumbnailImageExts = map[string]bool{
	".jpg": true, ".jpeg": true, ".png": true, ".gif": true,
	".webp": true, ".bmp": true,
}

// ThumbnailHandler 输出聊天缩略图（GET /file/thumb/<文件名>?size=<边长>）
func ThumbnailHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	rel := strings.TrimPrefix(r.URL.Path, "/file/thumb/")
	if rel == "" {
		http.Error(w, "未指定文件路径", http.StatusBadRequest)
		return
	}
	clean := filepath.ToSlash(filepath.Clean(rel))
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") || filepath.IsAbs(clean) {
		http.Error(w, "非法路径", http.StatusBadRequest)
		return
	}
	if !strings.HasPrefix(clean, "multimedia/") {
		http.Error(w, "缩略图仅允许 multimedia/ 下的文件", http.StatusForbidden)
		return
	}
	if !thumbnailImageExts[strings.ToLower(filepath.Ext(clean))] {
		http.Error(w, "缩略图仅允许图片类文件", http.StatusForbidden)
		return
	}

	side := config.ThumbnailDefaultSide
	if raw := r.URL.Query().Get("size"); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil {
			side = parsed
		}
	}
	if side < 64 {
		side = 64
	}
	if side > config.ThumbnailMaxSide {
		side = config.ThumbnailMaxSide
	}

	abs := filepath.Join(config.LocalDir, filepath.FromSlash(clean))
	raw, err := os.ReadFile(abs)
	if err != nil {
		logger.SubInfo("FileManager", "Thumbnail", "读取源图失败 %s: %v", clean, err)
		http.Error(w, "图片不存在", http.StatusNotFound)
		return
	}
	sum := sha256.Sum256(raw)
	cacheRel := config.CacheDirName + "/" + config.CacheThumbDirName + "/" +
		hex.EncodeToString(sum[:8]) + "_s" + strconv.Itoa(side) + "_v2.jpg"
	cacheAbs := filepath.Join(config.LocalDir, filepath.FromSlash(cacheRel))

	data, mime, _, err := multimodal.VisionThumbnail(raw, cacheAbs, side)
	if err != nil {
		logger.Warn("FileManager", "生成缩略图失败 %s: %v", clean, err)
		http.Error(w, "缩略图生成失败", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", mime)
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}
