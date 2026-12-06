package broadcaster

// reference.go 参考音频解析：路径 / 内联数据 / 内嵌模板统一转成字节。
//
// C++ TTS 引擎只接收 WAV 字节，不再读取文件路径；HTTP 请求可以直接携带
// data:audio/...;base64 或裸 base64，后端解码后原样注入引擎。
// 相同的参考音频由各引擎按内容哈希缓存（Qwen 缓存 embedding，OmniVoice 缓存采样）。

import (
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"LunarSubsystem/SelenodeRuntime/assets"
)

// resolveAssetPath 解析资源相对路径为绝对路径（以可执行文件目录为基准）；
// 绝对路径与空串原样返回。
func resolveAssetPath(p string) string {
	if p == "" || filepath.IsAbs(p) {
		return p
	}
	if exe, err := os.Executable(); err == nil {
		cand := filepath.Join(filepath.Dir(exe), p)
		if _, err := os.Stat(cand); err == nil {
			return cand
		}
	}
	return p
}

// resolveReferenceAudio 解析本次合成使用的参考音频字节。
// 优先级：进程内字节 → 内联数据 → 文件路径 → 内嵌模板。
func resolveReferenceAudio(req TTSRequest, fallbackAsset string) ([]byte, error) {
	if len(req.RefAudioBytes) > 0 {
		return req.RefAudioBytes, nil
	}
	if data := strings.TrimSpace(req.RefAudioData); data != "" {
		decoded, err := decodeInlineAudio(data)
		if err != nil {
			return nil, err
		}
		return decoded, nil
	}
	if path := strings.TrimSpace(req.RefAudio); path != "" {
		data, err := os.ReadFile(resolveAssetPath(path))
		if err != nil {
			return nil, fmt.Errorf("读取参考音频失败: %w", err)
		}
		return data, nil
	}
	if fallbackAsset == "" {
		return nil, fmt.Errorf("未提供参考音频")
	}
	return assets.ReadVoice(fallbackAsset)
}

// decodeInlineAudio 解码 data URI 或裸 base64 音频。
func decodeInlineAudio(raw string) ([]byte, error) {
	payload := raw
	if strings.HasPrefix(strings.ToLower(raw), "data:") {
		comma := strings.Index(raw, ",")
		if comma < 0 {
			return nil, fmt.Errorf("参考音频 data URI 缺少数据段")
		}
		payload = raw[comma+1:]
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(payload))
	if err != nil {
		return nil, fmt.Errorf("参考音频 base64 解码失败: %w", err)
	}
	if len(decoded) == 0 {
		return nil, fmt.Errorf("参考音频为空")
	}
	return decoded, nil
}
