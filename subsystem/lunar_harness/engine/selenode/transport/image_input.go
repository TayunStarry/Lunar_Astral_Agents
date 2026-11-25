package transport

// image_input.go 把消息里的图片地址统一成 data URI。
//
// 统一引擎的原生层只接受 data URI（不自行联网/读盘）。项目内部图片的标准形态是
// 本机视觉端点 `http://127.0.0.1:<port>/file/miniature/...`，这里按需取回字节并
// 转成 data URI；远程地址一律拒绝（原图不应进入模型上下文）。

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"LunarSubsystem/LunarHarness/engine/multimodal"
)

// imageFetchLimitBytes 单张图片的体积上限，避免把超大资源读进内存。
const imageFetchLimitBytes = 64 << 20

var imageHTTPClient = &http.Client{Timeout: 60 * time.Second}

// normalizeMessages 遍历消息数组，把 image_url 的值统一替换为 data URI。
func normalizeMessages(messages any) (any, error) {
	raw, err := json.Marshal(messages)
	if err != nil {
		return nil, err
	}
	var msgs []any
	if err := json.Unmarshal(raw, &msgs); err != nil {
		return messages, nil // 非数组结构原样返回，由原生层报错
	}
	for i := range msgs {
		m, ok := msgs[i].(map[string]any)
		if !ok {
			continue
		}
		parts, ok := m["content"].([]any)
		if !ok {
			continue
		}
		for j := range parts {
			part, ok := parts[j].(map[string]any)
			if !ok {
				continue
			}
			if typ, _ := part["type"].(string); typ != "image_url" {
				continue
			}
			switch v := part["image_url"].(type) {
			case string:
				uri, err := toDataURI(v)
				if err != nil {
					return nil, err
				}
				part["image_url"] = map[string]any{"url": uri}
			case map[string]any:
				rawURL, _ := v["url"].(string)
				uri, err := toDataURI(rawURL)
				if err != nil {
					return nil, err
				}
				v["url"] = uri
			}
		}
	}
	return msgs, nil
}

// toDataURI 把本机可读取的图片地址转换为 data URI。
func toDataURI(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", fmt.Errorf("图片地址为空")
	}
	if strings.HasPrefix(s, "data:") {
		marker := strings.Index(s, ",")
		if marker < 0 || !strings.Contains(s[:marker], "base64") {
			return "", fmt.Errorf("仅支持 base64 data URI 图片")
		}
		rawBytes, err := base64.StdEncoding.DecodeString(s[marker+1:])
		if err != nil {
			return "", fmt.Errorf("data URI 解码失败: %w", err)
		}
		return normalizeImageDataURI(rawBytes)
	}
	lower := strings.ToLower(s)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		u, err := url.Parse(s)
		if err != nil {
			return "", fmt.Errorf("图片地址无法解析: %w", err)
		}
		host := u.Hostname()
		if host != "127.0.0.1" && host != "localhost" && host != "::1" {
			return "", fmt.Errorf("仅支持本机图片地址（收到 %s）", host)
		}
		resp, err := imageHTTPClient.Get(s)
		if err != nil {
			return "", fmt.Errorf("读取本机图片失败: %w", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return "", fmt.Errorf("读取本机图片失败: HTTP %d", resp.StatusCode)
		}
		data, err := io.ReadAll(io.LimitReader(resp.Body, imageFetchLimitBytes+1))
		if err != nil {
			return "", fmt.Errorf("读取本机图片失败: %w", err)
		}
		if len(data) > imageFetchLimitBytes {
			return "", fmt.Errorf("图片超过 %d MB 上限", imageFetchLimitBytes>>20)
		}
		return normalizeImageDataURI(data)
	}
	path := s
	if strings.HasPrefix(lower, "file://") {
		u, err := url.Parse(s)
		if err != nil {
			return "", fmt.Errorf("图片路径无法解析: %w", err)
		}
		path = u.Path
		if len(path) > 2 && path[0] == '/' && path[2] == ':' {
			path = path[1:] // /D:/... -> D:/...
		}
	}
	if filepath.IsAbs(path) {
		data, err := os.ReadFile(path)
		if err != nil {
			return "", fmt.Errorf("读取图片失败: %w", err)
		}
		if len(data) > imageFetchLimitBytes {
			return "", fmt.Errorf("图片超过 %d MB 上限", imageFetchLimitBytes>>20)
		}
		return normalizeImageDataURI(data)
	}
	return "", fmt.Errorf("不支持的图片地址（需 data URI 或本机可读取）: %s", s)
}

// normalizeImageDataURI 是模型图片的最终出口：WebP/GIF 等一律取首帧重编码为
// JPEG/PNG，透明通道压白底，长边受视觉约束限制。模型绝不会收到原始 WebP。
func normalizeImageDataURI(raw []byte) (string, error) {
	data, mime, err := multimodal.NormalizeModelImage(raw, 0)
	if err != nil {
		return "", fmt.Errorf("图片归一化失败: %w", err)
	}
	return encodeDataURI(mime, data), nil
}

func encodeDataURI(contentType string, data []byte) string {
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	return "data:" + contentType + ";base64," + base64.StdEncoding.EncodeToString(data)
}
