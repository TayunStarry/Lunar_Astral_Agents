package webui

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"YaraFlow/internal/emoji"
	"YaraFlow/internal/logger"
)

// handleEmojiList 返回所有表情包列表
func (s *Server) handleEmojiList(w http.ResponseWriter, r *http.Request) {
	if emoji.DefaultEmojiManager == nil {
		jsonResponse(w, map[string]any{
			"success": false,
			"message": "表情包管理器未初始化",
		})
		return
	}

	emojis := emoji.DefaultEmojiManager.GetAllEmojis()
	type EmojiItem struct {
		Hash         string   `json:"hash"`
		FileName     string   `json:"file_name"`
		Emotions     []string `json:"emotions"`
		QueryCount   int      `json:"query_count"`
		IsRegistered bool     `json:"is_registered"`
	}

	items := make([]EmojiItem, 0, len(emojis))
	for _, e := range emojis {
		items = append(items, EmojiItem{
			Hash:         e.Hash,
			FileName:     e.FileName,
			Emotions:     e.Emotions,
			QueryCount:   e.QueryCount,
			IsRegistered: e.IsRegistered,
		})
	}

	jsonResponse(w, map[string]any{
		"success": true,
		"count":   len(items),
		"emojis":  items,
	})
}

// handleEmojiAdd 手动添加表情包：上传图片（base64）→ VLM 打标签 → 直接注册入库
func (s *Server) handleEmojiAdd(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		jsonError(w, http.StatusMethodNotAllowed, "仅支持 POST 请求")
		return
	}

	if emoji.DefaultEmojiManager == nil {
		jsonError(w, http.StatusInternalServerError, "表情包管理器未初始化")
		return
	}

	var body struct {
		Images []string `json:"images"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Images) == 0 {
		jsonError(w, http.StatusBadRequest, "请提供图片数据")
		return
	}

	type addResult struct {
		Hash     string   `json:"hash"`
		Emotions []string `json:"emotions"`
		Message  string   `json:"message,omitempty"`
		Success  bool     `json:"success"`
	}

	added := make([]addResult, 0, len(body.Images))
	successCount := 0
	for _, b64 := range body.Images {
		data, err := decodeImageBase64(b64)
		if err != nil {
			added = append(added, addResult{Success: false, Message: err.Error()})
			continue
		}
		hash, tags, err := emoji.DefaultEmojiManager.AddEmoji(data)
		if err != nil {
			logger.Sugar.Warnw("[表情包API] 添加表情包失败", "error", err)
			added = append(added, addResult{Success: false, Message: err.Error()})
			continue
		}
		successCount++
		added = append(added, addResult{Hash: hash, Emotions: tags, Success: true})
	}

	jsonResponse(w, map[string]any{
		"success": successCount > 0,
		"count":   successCount,
		"added":   added,
	})
}

// decodeImageBase64 解码图片 base64 数据（兼容 data URL 前缀）
func decodeImageBase64(b64 string) ([]byte, error) {
	s := strings.TrimSpace(b64)
	if idx := strings.Index(s, ";base64,"); idx != -1 {
		s = s[idx+8:]
	}
	data, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return nil, fmt.Errorf("解码图片base64失败: %w", err)
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("图片数据为空")
	}
	return data, nil
}

// handleEmojiDelete 删除指定表情包
func (s *Server) handleEmojiDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		jsonError(w, http.StatusMethodNotAllowed, "仅支持 POST 请求")
		return
	}

	var body struct {
		Hash string `json:"hash"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Hash == "" {
		jsonError(w, http.StatusBadRequest, "请提供有效的 hash 参数")
		return
	}

	if emoji.DefaultEmojiManager == nil {
		jsonError(w, http.StatusInternalServerError, "表情包管理器未初始化")
		return
	}

	if err := emoji.DefaultEmojiManager.DeleteEmoji(body.Hash); err != nil {
		hashPreview := body.Hash
		if len(hashPreview) > 8 {
			hashPreview = hashPreview[:8]
		}
		logger.Sugar.Errorw("[表情包API] 删除失败", "error", err, "hash", hashPreview)
		jsonError(w, http.StatusInternalServerError, "删除失败: "+err.Error())
		return
	}

	jsonResponse(w, map[string]any{
		"success": true,
		"message": "已删除表情包并清理存储文件",
	})
}

// handleEmojiBatchDelete 批量删除指定表情包
func (s *Server) handleEmojiBatchDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		jsonError(w, http.StatusMethodNotAllowed, "仅支持 POST 请求")
		return
	}

	var body struct {
		Hashes []string `json:"hashes"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Hashes) == 0 {
		jsonError(w, http.StatusBadRequest, "请提供有效的 hashes 参数")
		return
	}

	if emoji.DefaultEmojiManager == nil {
		jsonError(w, http.StatusInternalServerError, "表情包管理器未初始化")
		return
	}

	if err := emoji.DefaultEmojiManager.DeleteEmojis(body.Hashes); err != nil {
		logger.Sugar.Errorw("[表情包API] 批量删除失败", "error", err, "count", len(body.Hashes))
		jsonError(w, http.StatusInternalServerError, "删除失败: "+err.Error())
		return
	}

	jsonResponse(w, map[string]any{
		"success": true,
		"message": "已批量删除表情包并清理存储文件",
		"deleted": len(body.Hashes),
	})
}

// handleEmojiCleanup 运行表情包清理
func (s *Server) handleEmojiCleanup(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		jsonError(w, http.StatusMethodNotAllowed, "仅支持 POST 请求")
		return
	}

	if emoji.DefaultEmojiManager == nil {
		jsonError(w, http.StatusInternalServerError, "表情包管理器未初始化")
		return
	}

	beforeCount := emoji.DefaultEmojiManager.GetEmojiCount()
	emoji.DefaultEmojiManager.CleanupAll()
	afterCount := emoji.DefaultEmojiManager.GetEmojiCount()

	jsonResponse(w, map[string]any{
		"success":      true,
		"message":      "清理完成",
		"before_count": beforeCount,
		"after_count":  afterCount,
		"removed":      beforeCount - afterCount,
	})
}

// handleEmojiFile 提供表情包图片文件，前端通过 hash 查询后渲染显示
func (s *Server) handleEmojiFile(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" {
		jsonError(w, http.StatusMethodNotAllowed, "仅支持 GET 请求")
		return
	}

	hash := r.URL.Query().Get("hash")
	if hash == "" {
		jsonError(w, http.StatusBadRequest, "缺少 hash 参数")
		return
	}

	if emoji.DefaultEmojiManager == nil {
		jsonError(w, http.StatusInternalServerError, "表情包管理器未初始化")
		return
	}

	info := emoji.DefaultEmojiManager.GetEmojiByHash(hash)
	if info == nil {
		jsonError(w, http.StatusNotFound, "表情包不存在")
		return
	}

	if info.FullPath == "" {
		jsonError(w, http.StatusNotFound, "表情包文件路径为空")
		return
	}

	data, err := os.ReadFile(info.FullPath)
	if err != nil {
		jsonError(w, http.StatusNotFound, "表情包文件读取失败")
		return
	}

	ext := filepath.Ext(info.FullPath)
	contentType := "image/png"
	switch ext {
	case ".jpg", ".jpeg":
		contentType = "image/jpeg"
	case ".gif":
		contentType = "image/gif"
	case ".webp":
		contentType = "image/webp"
	case ".bmp":
		contentType = "image/bmp"
	}

	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "public, max-age=86400")
	w.Write(data)
}
