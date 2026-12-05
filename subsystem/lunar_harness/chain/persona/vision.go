package persona

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/netsource"
	"LunarSubsystem/LunarHarness/engine/resource"
)

// visionCopy 返回图片原始像素尺寸。
//
// 模型侧的缩放、压白底与句柄叠印统一由原生媒体层完成，这里不再生成第二份副本。
func visionCopy(relPath, tag string) (width, height int, err error) {
	_ = tag
	data, err := resolveImageBytes(fileReadPath + relPath)
	if err != nil {
		return 0, 0, err
	}
	cfg, _, decodeErr := image.DecodeConfig(bytes.NewReader(data))
	if decodeErr != nil {
		return 0, 0, fmt.Errorf("读取图片尺寸失败: %w", decodeErr)
	}
	return cfg.Width, cfg.Height, nil
}

// visionReference 生成图片的人格回合消费引用：原始资源 URL，句柄由 ResourceHandle 单独携带。
func visionReference(handle, blobPath string) string {
	_ = handle
	return config.LocalBaseURL() + fileReadPath + blobPath
}

// isFileReadReference 判断地址是否为本机原图读取引用。
func isFileReadReference(source string) bool {
	return strings.HasPrefix(strings.TrimSpace(source), config.LocalBaseURL()+fileReadPath)
}

// visionSourceMissing 视觉读取地址指向的本体是否已被回收。
//
// 引用是登记那一刻生成的，而资源实体可能随后被配额回收删除（GC 只保证句柄与描述，
// 不保证实体永远在位）。调用方据此把「引用还在、实体没了」降级成文字说明，
// 而不是让整轮模型请求卡在 404 上。
func visionSourceMissing(source string) bool {
	trimmed := strings.TrimSpace(source)
	if trimmed == "" || strings.HasPrefix(strings.ToLower(trimmed), "data:") {
		return false
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return false
	}
	if !strings.HasPrefix(parsed.Path, fileReadPath) {
		return false
	}
	rel := strings.TrimPrefix(parsed.Path, fileReadPath)
	if rel == "" || !strings.HasPrefix(rel, "multimedia/") {
		return false
	}
	_, statErr := os.Stat(filepath.Join(config.LocalDir, filepath.FromSlash(rel)))
	return statErr != nil
}

// resolveImageBytes 把来源地址解析为图片字节（支持 data URI、/file/read/、multimedia/ 相对路径与本地文件）
func resolveImageBytes(source string) ([]byte, error) {
	if source == "" {
		return nil, fmt.Errorf("图片数据为空")
	}
	lower := strings.ToLower(source)
	if strings.HasPrefix(lower, "data:") {
		marker := strings.Index(source, "base64,")
		if marker < 0 {
			return nil, fmt.Errorf("不支持的 data URI")
		}
		return base64.StdEncoding.DecodeString(source[marker+len("base64,"):])
	}
	rel := source
	if strings.HasPrefix(rel, fileReadPath) {
		rel = strings.TrimPrefix(rel, fileReadPath)
	}
	if cut := strings.IndexAny(rel, "?#"); cut >= 0 {
		rel = rel[:cut]
	}
	// 本机服务地址可能来自回环，也可能来自手机端使用的局域网地址（经自签 HTTPS 代理访问）。
	// 文件已在本机 local_data 下时直接读盘，避免回源时因证书校验失败而丢掉整张图。
	if local, ok := resource.LocalPathURL(rel); ok {
		return os.ReadFile(local)
	}
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		// 腾讯图床只接受 https：以 http 直链 GET 会被边缘节点直接拒绝（400）。
		return readRemoteImage(resource.UpgradeCDNScheme(source), maxRemoteImageBytes)
	}
	path := rel
	if !filepath.IsAbs(path) {
		path = filepath.Join(config.LocalDir, path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return data, nil
}

// readRemoteImage 回源读取远程图片；超过上限时明确报错，不返回半张图。
func readRemoteImage(rawURL string, maxBytes int64) ([]byte, error) {
	resp, err := netsource.Open(rawURL, remoteImageTimeout)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	buf := &bytes.Buffer{}
	if err := netsource.CopyLimited(buf, resp.Body, maxBytes); err != nil {
		return nil, fmt.Errorf("图片下载失败: %w", err)
	}
	return buf.Bytes(), nil
}
