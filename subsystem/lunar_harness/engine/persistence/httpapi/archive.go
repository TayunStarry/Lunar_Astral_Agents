package httpapi

import (
	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/fileops"
	"LunarSubsystem/LunarHarness/engine/logger"
	"LunarSubsystem/LunarHarness/engine/persistence"
	"LunarSubsystem/LunarHarness/engine/sound"
	"LunarSubsystem/LunarHarness/internal/httpjson"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// ArchiveHandler 处理 ZIP 压缩和解压请求
func ArchiveHandler(w http.ResponseWriter, r *http.Request) {
	// 根据请求方法进行分支处理
	switch r.Method {

	case "POST":
		// 处理创建 ZIP 文件的请求
		createZip(w, r)

	case "PUT":
		// 处理解压 ZIP 文件的请求
		extractZip(w, r)

	default:
		// 处理不允许的请求方法，返回错误响应
		http.Error(w, "Archive请求[ERROR] -> 不允许的请求方法", http.StatusMethodNotAllowed)
	}
}

// createZip 创建 ZIP 压缩文件并直接返回给客户端
func createZip(w http.ResponseWriter, r *http.Request) {
	// 解析多部分表单数据，设置最大内存为 32MB
	err := r.ParseMultipartForm(32 << 20)
	if err != nil {
		// 若解析失败，返回错误响应给客户端
		http.Error(w, "Archive请求[ERROR] -> 解析表单失败: "+err.Error(), http.StatusBadRequest)
		return
	}
	// 从表单中获取名为 "files" 的文件列表
	files := r.MultipartForm.File["files"]
	if len(files) == 0 {
		// 若未选择文件，返回错误响应给客户端
		http.Error(w, "Archive请求[ERROR] -> 未选择文件", http.StatusBadRequest)
		return
	}
	// 从表单中获取 ZIP 文件名，若未提供则使用默认名 "archive.zip"
	zipName := r.FormValue("zip_name")
	if zipName == "" {
		zipName = "archive.zip"
	}
	// 调用 execute 模块创建 ZIP 文件
	zipData, err := persistence.CreateZip(files, zipName)
	if err != nil {
		// 若创建失败，返回错误响应给客户端
		http.Error(w, "Archive请求[ERROR] -> "+err.Error(), http.StatusInternalServerError)
		return
	}
	// 确保 ZIP 文件名以 ".zip" 结尾
	if !strings.HasSuffix(strings.ToLower(zipName), ".zip") {
		zipName += ".zip"
	}
	// 若提供了 save_path（相对 LocalDir 的目录路径），则将 ZIP 保存到服务器并返回 JSON
	savePath := r.FormValue("save_path")
	if savePath != "" {
		saveDir := filepath.Clean(filepath.Join(config.LocalDir, savePath))
		if !fileops.Within(config.LocalDir, saveDir) {
			http.Error(w, "Archive请求[ERROR] -> 保存路径越界", http.StatusBadRequest)
			return
		}
		if err1 := os.MkdirAll(saveDir, 0755); err1 != nil {
			http.Error(w, "Archive请求[ERROR] -> 创建保存目录失败: "+err1.Error(), http.StatusInternalServerError)
			return
		}
		fullSavePath := filepath.Join(saveDir, zipName)
		if err2 := os.WriteFile(fullSavePath, zipData, 0644); err2 != nil {
			http.Error(w, "Archive请求[ERROR] -> 保存ZIP文件失败: "+err2.Error(), http.StatusInternalServerError)
			return
		}
		relPath, relErr := filepath.Rel(config.LocalDir, fullSavePath)
		if relErr != nil {
			relPath = zipName
		}
		relPath = filepath.ToSlash(relPath)
		// 保存位置若落在内容仓库三棵树内，同样纳入句柄追踪
		persistence.NotifyWrite(relPath)
		logger.SubInfo("FileManager", "Archive", "ZIP已保存到服务器: %s (%d 字节)", fullSavePath, len(zipData))
		// 打包归档产出成品：统一播放完成提示音
		sound.Notify()
		httpjson.Write(w, http.StatusOK, map[string]any{
			"success": true,
			"path":    relPath,
			"name":    zipName,
			"size":    len(zipData),
		})
		return
	}
	// 设置响应头，指定响应内容类型为 ZIP 文件
	w.Header().Set("Content-Type", "application/zip")
	// 设置响应头，指定文件下载时的文件名
	w.Header().Set("Content-Disposition", "attachment; filename="+zipName)
	// 设置响应头，指定响应内容的长度
	w.Header().Set("Content-Length", fmt.Sprintf("%d", len(zipData)))
	// 将 ZIP 文件数据写入响应
	_, err = w.Write(zipData)
	if err != nil {
		// 若发送文件失败，返回错误响应给客户端
		http.Error(w, "Archive请求[ERROR] -> 发送ZIP文件失败: "+err.Error(), http.StatusInternalServerError)
		return
	}
	// 客户端下载归档同样视为一次打包产出
	sound.Notify()
}

// CreateZipHandler 服务端压缩：根据相对 LocalDir 的路径列表在服务器本地创建 ZIP 并保存
// 支持文件与文件夹（递归打包，保留目录层级），返回压缩包相对路径
func CreateZipHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "仅支持 POST 请求", http.StatusMethodNotAllowed)
		return
	}

	var req persistence.CreateZipRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpjson.Write(w, http.StatusBadRequest, map[string]any{"success": false, "error": "请求体解析失败: " + err.Error()})
		return
	}
	if len(req.Paths) == 0 {
		httpjson.Write(w, http.StatusBadRequest, map[string]any{"success": false, "error": "未选择文件"})
		return
	}

	zipName := req.ZipName
	if zipName == "" {
		zipName = "archive.zip"
	}
	if !strings.HasSuffix(strings.ToLower(zipName), ".zip") {
		zipName += ".zip"
	}

	localDir := filepath.Clean(config.LocalDir)
	zipData, err := persistence.CreateZipFromPaths(localDir, req.Paths, zipName)
	if err != nil {
		httpjson.Write(w, http.StatusBadRequest, map[string]any{"success": false, "error": err.Error()})
		return
	}

	// 保存目录（相对 LocalDir，空则保存到 LocalDir 根目录）
	saveDir := localDir
	if req.SavePath != "" {
		saveDir = filepath.Clean(filepath.Join(localDir, filepath.FromSlash(req.SavePath)))
		if saveDir != localDir && !strings.HasPrefix(saveDir, localDir+string(os.PathSeparator)) {
			httpjson.Write(w, http.StatusBadRequest, map[string]any{"success": false, "error": "保存路径越界"})
			return
		}
	}
	if err := os.MkdirAll(saveDir, 0755); err != nil {
		httpjson.Write(w, http.StatusInternalServerError, map[string]any{"success": false, "error": "创建保存目录失败: " + err.Error()})
		return
	}
	fullSavePath := filepath.Join(saveDir, zipName)
	if err := os.WriteFile(fullSavePath, zipData, 0644); err != nil {
		httpjson.Write(w, http.StatusInternalServerError, map[string]any{"success": false, "error": "保存ZIP文件失败: " + err.Error()})
		return
	}
	relPath, relErr := filepath.Rel(localDir, fullSavePath)
	if relErr != nil {
		relPath = zipName
	}
	relPath = filepath.ToSlash(relPath)
	// 保存位置若落在内容仓库三棵树内，同样纳入句柄追踪
	persistence.NotifyWrite(relPath)
	logger.SubInfo("FileManager", "Archive", "服务端ZIP已保存: %s (%d 字节)", fullSavePath, len(zipData))
	// 服务端压缩产出成品：统一播放完成提示音
	sound.Notify()
	httpjson.Write(w, http.StatusOK, persistence.ZipCreateResponse{
		Success: true,
		Path:    relPath,
		Name:    zipName,
		Size:    len(zipData),
	})
}

// extractZip 解压 ZIP 文件并返回文件列表给客户端
func extractZip(w http.ResponseWriter, r *http.Request) {
	// 解析多部分表单，设置最大内存为 32MB
	err := r.ParseMultipartForm(32 << 20)
	if err != nil {
		// 若解析失败，返回错误响应给客户端
		http.Error(w, "Archive请求[ERROR] -> 解析表单失败: "+err.Error(), http.StatusBadRequest)
		return
	}
	// 从表单中获取名为 "zip_file" 的 ZIP 文件
	file, header, err := r.FormFile("zip_file")
	if err != nil {
		// 若获取文件失败，返回错误响应给客户端
		http.Error(w, "Archive请求[ERROR] -> 获取ZIP文件失败: "+err.Error(), http.StatusBadRequest)
		return
	}
	// 函数结束时关闭文件，防止资源泄漏
	defer file.Close()
	// 调用 execute 模块解压 ZIP 文件
	extractedFiles, _, err := persistence.ExtractZip(file)
	if err != nil {
		// 若解压失败，返回错误响应给客户端
		http.Error(w, "Archive请求[ERROR] -> "+err.Error(), http.StatusInternalServerError)
		return
	}
	// 设置响应头，指定响应内容类型为 JSON
	w.Header().Set("Content-Type", "application/json")
	// 设置响应状态码为 200 OK
	w.WriteHeader(http.StatusOK)
	// 构建响应数据
	response := map[string]any{
		"total_files":     len(extractedFiles), // 解压出的文件总数
		"extracted_files": extractedFiles,      // 解压出的文件信息列表
		"original_zip":    header.Filename,     // 原始 ZIP 文件名
	}
	// 将响应数据编码为 JSON 并写入响应
	if err := json.NewEncoder(w).Encode(response); err != nil {
		http.Error(w, "Archive请求[ERROR] -> 生成响应失败: "+err.Error(), http.StatusInternalServerError)
		return
	}
}

// ExtractZipHandler 将服务器上的 ZIP 文件解压到指定目录
func ExtractZipHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "仅支持 POST 请求", http.StatusMethodNotAllowed)
		return
	}

	var req persistence.ExtractZipRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpjson.Write(w, http.StatusBadRequest, map[string]any{"success": false, "error": "请求体解析失败: " + err.Error()})
		return
	}
	if req.Path == "" {
		httpjson.Write(w, http.StatusBadRequest, map[string]any{"success": false, "error": "路径不能为空"})
		return
	}

	localDir := filepath.Clean(config.LocalDir)
	// 校验 ZIP 路径在 LocalDir 内且为 .zip 文件
	zipPath := filepath.Clean(filepath.Join(localDir, filepath.FromSlash(req.Path)))
	if !fileops.Within(localDir, zipPath) {
		httpjson.Write(w, http.StatusBadRequest, map[string]any{"success": false, "error": "ZIP路径越界"})
		return
	}
	if strings.ToLower(filepath.Ext(zipPath)) != ".zip" {
		httpjson.Write(w, http.StatusBadRequest, map[string]any{"success": false, "error": "仅支持 .zip 压缩包"})
		return
	}
	if stat, err := os.Stat(zipPath); err != nil || stat.IsDir() {
		httpjson.Write(w, http.StatusNotFound, map[string]any{"success": false, "error": "文件不存在"})
		return
	}

	// 校验目标目录在 LocalDir 内
	targetDir := filepath.Clean(filepath.Join(localDir, filepath.FromSlash(req.TargetDir)))
	if !fileops.Within(localDir, targetDir) {
		httpjson.Write(w, http.StatusBadRequest, map[string]any{"success": false, "error": "解压路径越界"})
		return
	}

	fileCount, err := persistence.ExtractZipToDir(zipPath, targetDir)
	if err != nil {
		httpjson.Write(w, http.StatusInternalServerError, map[string]any{"success": false, "error": err.Error()})
		return
	}

	relTarget, _ := filepath.Rel(localDir, targetDir)
	logger.SubInfo("FileManager", "Archive", "ZIP解压完成: %s -> %s (%d 个文件)", zipPath, targetDir, fileCount)
	httpjson.Write(w, http.StatusOK, persistence.ExtractZipResponse{
		Success:   true,
		TargetDir: filepath.ToSlash(relTarget),
		FileCount: fileCount,
	})
}
