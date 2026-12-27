package memory

// image.go 记忆图片的读取与图片本体嵌入。
//
// 图片条目（Record.URL 非空）的向量直接由图片本体经先验路由工具生成，
// 与文本查询共用同一向量空间；记录上的 Content 只作为可选人工备注，不参与图片向量。

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"

	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/protocol/agentbase"
)

// isImageRecord 判断一条记录是否为图片记忆（以是否存在图片地址为准）。
func isImageRecord(rec Record) bool {
	return strings.TrimSpace(rec.URL) != ""
}

// resolveImagePath 把图片地址解析为 LocalDir 内的绝对路径与相对路径。
//
// 支持相对地址 /file/read/<rel> 以及本机地址 http://localhost:<port>/file/read/<rel>；
// 不读取远程图片。路径必须落在 LocalDir 内，拒绝目录穿越。
func resolveImagePath(rawURL string) (abs string, rel string, err error) {
	value := strings.TrimSpace(rawURL)
	if value == "" {
		return "", "", fmt.Errorf("图片地址为空")
	}
	parsed, err := url.Parse(value)
	if err != nil {
		return "", "", fmt.Errorf("图片地址无效: %w", err)
	}
	if parsed.Scheme != "" || parsed.Host != "" {
		scheme := strings.ToLower(parsed.Scheme)
		if scheme != "http" && scheme != "https" {
			return "", "", fmt.Errorf("不支持的图片地址协议: %s", parsed.Scheme)
		}
		host := strings.ToLower(parsed.Hostname())
		if host != "localhost" && host != "127.0.0.1" && host != "::1" {
			return "", "", fmt.Errorf("图片必须位于本机记忆库，不支持远程地址")
		}
	}
	cleaned := path.Clean("/" + parsed.Path)
	if !strings.HasPrefix(cleaned, "/file/read/") {
		return "", "", fmt.Errorf("仅支持 /file/read/ 本地图片地址")
	}
	rel = strings.TrimPrefix(cleaned, "/file/read/")
	if rel == "" || rel == "." || rel == ".." || strings.HasPrefix(rel, "../") || strings.Contains(rel, "\\") {
		return "", "", fmt.Errorf("图片地址路径无效")
	}
	prefix := EmojiFolderRel + "/"
	if !strings.HasPrefix(rel, prefix) {
		return "", "", fmt.Errorf("图片必须位于 %s/ 目录", EmojiFolderRel)
	}
	name := strings.TrimPrefix(rel, prefix)
	if name == "" || strings.Contains(name, "/") {
		return "", "", fmt.Errorf("图片必须直接位于 %s/ 目录，不能使用子文件夹", EmojiFolderRel)
	}
	root := filepath.Clean(config.LocalDir)
	abs = filepath.Join(root, filepath.FromSlash(rel))
	if abs != root && !strings.HasPrefix(abs, root+string(os.PathSeparator)) {
		return "", "", fmt.Errorf("图片地址越界")
	}
	return abs, rel, nil
}

// imageMimeOf 按扩展名返回图片 MIME；未知扩展名时用文件头探测兜底。
func imageMimeOf(rel string, raw []byte) string {
	switch strings.ToLower(filepath.Ext(rel)) {
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".png":
		return "image/png"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	case ".bmp":
		return "image/bmp"
	case ".avif":
		return "image/avif"
	case ".heic":
		return "image/heic"
	case ".heif":
		return "image/heif"
	case ".tif", ".tiff":
		return "image/tiff"
	case ".svg":
		return "image/svg+xml"
	case ".ico":
		return "image/x-icon"
	}
	if len(raw) > 0 {
		detected := strings.ToLower(strings.TrimSpace(strings.Split(http.DetectContentType(raw), ";")[0]))
		if strings.HasPrefix(detected, "image/") {
			return detected
		}
	}
	return ""
}

// embedImageURL 读取本地图片并直接生成图片嵌入向量。
func embedImageURL(ctx context.Context, rawURL string) ([]float32, error) {
	if !agentbase.NativePriorInvokeEnabled() {
		return nil, fmt.Errorf("统一推理引擎未启用先验路由")
	}
	abs, rel, err := resolveImagePath(rawURL)
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(abs)
	if err != nil {
		return nil, fmt.Errorf("读取图片失败: %w", err)
	}
	if len(raw) == 0 {
		return nil, fmt.Errorf("图片内容为空")
	}
	mime := imageMimeOf(rel, raw)
	if mime == "" {
		return nil, fmt.Errorf("不支持的图片格式: %s", filepath.Ext(rel))
	}
	vec, err := agentbase.PriorEmbedImage(ctx, raw, mime)
	if err != nil {
		return nil, fmt.Errorf("图片嵌入失败: %w", err)
	}
	return vec, nil
}

// embedRecordVector 按记录形态选择嵌入路径：图片条目用图片本体，文本条目用正文。
func (d *Store) embedRecordVector(ctx context.Context, content, imageURL string) ([]float32, error) {
	if strings.TrimSpace(imageURL) != "" {
		return embedImageURL(ctx, imageURL)
	}
	return d.embedText(ctx, content)
}
