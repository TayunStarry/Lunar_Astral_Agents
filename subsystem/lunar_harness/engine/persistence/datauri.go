package persistence

// datauri.go data URI 解析与重建（格式嗅探统一由 engine/imagefmt 提供）。

import (
	"encoding/base64"
	"fmt"
	"strings"

	"LunarSubsystem/LunarHarness/engine/imagefmt"
)

// StripDataURI 剥离图片/音频的 data URI 前缀，返回 mime 与原始字节。
// 兼容「data:image/...;base64,<payload>」与裸 base64（按魔数嗅探 mime）。
func StripDataURI(base64Image string) (mimeType string, raw []byte, err error) {
	s := strings.TrimSpace(base64Image)
	if s == "" {
		return "", nil, fmt.Errorf("图片数据为空")
	}
	if strings.HasPrefix(s, "data:") {
		before, after, ok := strings.Cut(s, ",")
		if !ok {
			return "", nil, fmt.Errorf("data URI 格式非法（缺少逗号分隔）")
		}
		header := before
		mimeType = strings.TrimPrefix(strings.Split(header, ";")[0], "data:")
		raw, err = base64.StdEncoding.DecodeString(after)
		if err != nil {
			return "", nil, fmt.Errorf("base64 解码失败: %v", err)
		}
		return mimeType, raw, nil
	}
	// 裸 base64：解码后按魔数嗅探
	raw, err = base64.StdEncoding.DecodeString(s)
	if err != nil {
		return "", nil, fmt.Errorf("base64 解码失败: %v", err)
	}
	return imagefmt.SniffMIME(raw), raw, nil
}

// RebuildDataURI 重组为完整 data URI；原始串已带前缀且 mime 与内容一致时直接复用，避免无谓的重编码。
func RebuildDataURI(mimeType string, raw []byte, original string) string {
	trimmed := strings.TrimSpace(original)
	if mimeType == "" {
		mimeType = imagefmt.SniffMIME(raw)
	}
	if strings.HasPrefix(trimmed, "data:") {
		// 声明 MIME 可能与内容不符（QQ 常把 GIF 动图标成 image/png）：
		// 只有声明与嗅探结果一致时才原样复用，否则按真实格式重建。
		if comma := strings.Index(trimmed, ","); comma > 0 {
			declared := strings.TrimPrefix(strings.Split(trimmed[:comma], ";")[0], "data:")
			if strings.EqualFold(declared, mimeType) {
				return trimmed
			}
		}
	}
	return "data:" + mimeType + ";base64," + base64.StdEncoding.EncodeToString(raw)
}
