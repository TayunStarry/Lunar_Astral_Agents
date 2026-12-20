package httpapi

// list_images.go 列出文件夹内可转换图片的处理器。

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	module "LunarSubsystem/LunarHarness/engine/media"
	"LunarSubsystem/LunarHarness/internal/httpjson"
)

// ListImagesHandler 列出文件夹中所有支持的图片文件
// 请求体: {"folder": "..."}
func ListImagesHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var req struct {
		Folder string `json:"folder"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpjson.Write(w, http.StatusBadRequest, module.ListImagesResponse{
			Success: false,
			Error:   "无效的请求体",
		})
		return
	}

	if req.Folder == "" {
		httpjson.Write(w, http.StatusBadRequest, module.ListImagesResponse{
			Success: false,
			Error:   "folder 为必填项",
		})
		return
	}

	folderPath := module.ResolvePath(req.Folder)
	if !module.IsWithinLocalDir(folderPath) {
		httpjson.Write(w, http.StatusForbidden, module.ListImagesResponse{
			Success: false,
			Error:   "访问被拒绝：路径超出本地目录范围",
		})
		return
	}

	info, err := os.Stat(folderPath)
	if err != nil || !info.IsDir() {
		httpjson.Write(w, http.StatusBadRequest, module.ListImagesResponse{
			Success: false,
			Error:   fmt.Sprintf("文件夹不存在: %s", folderPath),
		})
		return
	}

	entries, err := os.ReadDir(folderPath)
	if err != nil {
		httpjson.Write(w, http.StatusInternalServerError, module.ListImagesResponse{
			Success: false,
			Error:   fmt.Sprintf("读取文件夹失败: %v", err),
		})
		return
	}

	var files []module.ImageFileInfo
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		ext := strings.ToLower(filepath.Ext(entry.Name()))
		if !module.SupportedFormats[ext] {
			continue
		}
		format := ext[1:] // 去掉点号
		if format == "jpg" {
			format = "jpeg"
		}
		files = append(files, module.ImageFileInfo{
			Name:   entry.Name(),
			Path:   filepath.Join(folderPath, entry.Name()),
			Format: format,
		})
	}

	httpjson.Write(w, http.StatusOK, module.ListImagesResponse{
		Success: true,
		Files:   files,
		Folder:  folderPath,
	})
}

// sameLocalFile 判断两个路径是否指向同一实体（兼容大小写差异与符号链接）
func sameLocalFile(a, b string) bool {
	cleanA, cleanB := filepath.Clean(a), filepath.Clean(b)
	if cleanA == cleanB || strings.EqualFold(cleanA, cleanB) {
		return true
	}
	infoA, errA := os.Stat(cleanA)
	infoB, errB := os.Stat(cleanB)
	return errA == nil && errB == nil && os.SameFile(infoA, infoB)
}
