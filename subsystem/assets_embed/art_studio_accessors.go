package assets_embed

import (
	"fmt"
	"io/fs"
	"path"
	"strings"
)

// 艺术工坊资源访问器：界面静态资源位于 assets/clients/art_studio，
// 演出体系运行期静态资源位于 assets/performance，均由本文件统一读取。
//
// 演出资源目录约定（assets/performance/ 下）：
//   - hosts/manifest.json、hosts/<frameDir>/<action>.webp 主持团清单与透明动作帧
//     （frameDir 为 lunar-frames / crystal-frames / yutong-frames，与 hosts/manifest.json 的 frame_dirs 一致）
//   - backgrounds/manifest.json、backgrounds/16x9/<scene>_<style>.webp 背景与站位布局
//   - music/*.ogg + music/manifest.json 预生成 BGM 曲库
//
// 调用方只通过本文件读取，不直接拼 embed 路径，也不依赖开发期 environment/resource 目录。

const (
	artStudioClientPrefix         = "assets/clients/art_studio"
	artStudioPerformancePlayerRel = "performance_player.html"
	artStudioPerformancePrefix    = "performance"
	artStudioHostManifestRel      = "hosts/manifest.json"
	artStudioBackgroundsRelAll    = "backgrounds/manifest.json"
	artStudioBackgroundRatio      = "16x9"
	artStudioHostFrameExt         = ".webp"
	artStudioBackgroundExt        = ".webp"
)

// ArtStudioWebFS 返回艺术工坊界面静态资源树（clients/art_studio：index.html、styles.css、js/、图标与演出播放器模板）。
// 使用独立的子资源嵌入变量，艺术工坊二进制不会携带其余前端站点。
func ArtStudioWebFS() fs.FS {
	return mustSubEmbed(artStudioClientAssets, artStudioClientPrefix)
}

// ReadArtStudioPerformancePlayerHTML 返回演出 HTML 播放器模板（performance_player.html）。
func ReadArtStudioPerformancePlayerHTML() (string, error) {
	data, err := fs.ReadFile(artStudioClientAssets, path.Join(artStudioClientPrefix, artStudioPerformancePlayerRel))
	if err != nil {
		return "", fmt.Errorf("assets_embed: 演出 HTML 播放器模板不存在: %w", err)
	}
	if len(data) == 0 {
		return "", fmt.Errorf("assets_embed: 演出 HTML 播放器模板为空")
	}
	return string(data), nil
}

// 主持团 ID 到动作帧目录的映射由 hosts/manifest.json 的 frame_dirs 维护；
// 这里保留与清单一致的只读表，读取动作帧时无需反复解析 JSON。
var artStudioHostFrameDirs = map[string]string{
	"yuehua": "lunar-frames",
	"liuli":  "crystal-frames",
	"yutong": "yutong-frames",
}

// ArtStudioPerformanceFS 返回演出体系运行期静态资源根树。
func ArtStudioPerformanceFS() fs.FS {
	return mustSubEmbed(artStudioPerformanceAssets, "assets/performance")
}

// ArtStudioPerformanceHostsFS 返回主持团资源树（manifest.json 与各角色动作帧目录）。
func ArtStudioPerformanceHostsFS() fs.FS {
	return mustSubEmbed(artStudioPerformanceAssets, "assets/performance/hosts")
}

// ArtStudioPerformanceMusicFS 返回内嵌 BGM 曲库资源树。
func ArtStudioPerformanceMusicFS() fs.FS {
	return mustSubEmbed(artStudioPerformanceAssets, "assets/performance/music")
}

// ArtStudioPerformanceBackgroundsFS 返回内嵌背景资源树（manifest.json 与各比例背景）。
func ArtStudioPerformanceBackgroundsFS() fs.FS {
	return mustSubEmbed(artStudioPerformanceAssets, "assets/performance/backgrounds")
}

// ReadArtStudioHostManifest 读取主持团素材清单。
func ReadArtStudioHostManifest() ([]byte, error) {
	data, err := fs.ReadFile(artStudioPerformanceAssets, path.Join("assets/performance", artStudioHostManifestRel))
	if err != nil {
		return nil, fmt.Errorf("assets_embed: 主持团素材清单不存在: %w", err)
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("assets_embed: 主持团素材清单为空")
	}
	return data, nil
}

// ReadArtStudioBackgroundManifest 读取背景与站位布局清单。
func ReadArtStudioBackgroundManifest() ([]byte, error) {
	data, err := fs.ReadFile(artStudioPerformanceAssets, path.Join("assets/performance", artStudioBackgroundsRelAll))
	if err != nil {
		return nil, fmt.Errorf("assets_embed: 背景素材清单不存在: %w", err)
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("assets_embed: 背景素材清单为空")
	}
	return data, nil
}

// ReadArtStudioHostFrame 读取主持人透明动作帧 WebP。
func ReadArtStudioHostFrame(host, action string) ([]byte, error) {
	if isUnsafeFlatPart(host) || isUnsafeFlatPart(action) {
		return nil, fmt.Errorf("assets_embed: 主持动作帧名称非法: %q/%q", host, action)
	}
	frameDir, ok := artStudioHostFrameDirs[host]
	if !ok {
		return nil, fmt.Errorf("assets_embed: 未知主持动作目录: %q", host)
	}
	rel := path.Join(artStudioPerformancePrefix, "hosts", frameDir, action+artStudioHostFrameExt)
	data, err := fs.ReadFile(artStudioPerformanceAssets, "assets/"+rel)
	if err != nil {
		return nil, fmt.Errorf("assets_embed: 主持动作帧 %s/%s 不存在: %w", host, action, err)
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("assets_embed: 主持动作帧 %s/%s 为空", host, action)
	}
	return data, nil
}

// ReadArtStudioBackground 读取 16:9 演出舞台背景 WebP。
func ReadArtStudioBackground(scene, style string) ([]byte, error) {
	if isUnsafeFlatPart(scene) || isUnsafeFlatPart(style) {
		return nil, fmt.Errorf("assets_embed: 背景名称非法: %q/%q", scene, style)
	}
	rel := path.Join(artStudioPerformancePrefix, "backgrounds", artStudioBackgroundRatio, scene+"_"+style+artStudioBackgroundExt)
	data, err := fs.ReadFile(artStudioPerformanceAssets, "assets/"+rel)
	if err != nil {
		return nil, fmt.Errorf("assets_embed: 演出背景 %s/%s 不存在: %w", scene, style, err)
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("assets_embed: 演出背景 %s/%s 为空", scene, style)
	}
	return data, nil
}

// ReadArtStudioMusicManifest 读取内嵌 BGM 曲库清单（安全文件名与展示名映射）。
func ReadArtStudioMusicManifest() ([]byte, error) {
	data, err := fs.ReadFile(artStudioPerformanceAssets, "assets/performance/music/manifest.json")
	if err != nil {
		return nil, fmt.Errorf("assets_embed: BGM 曲库清单不存在: %w", err)
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("assets_embed: BGM 曲库清单为空")
	}
	return data, nil
}

// ReadArtStudioMusic 读取内嵌 BGM 曲库中的单曲（只接受平铺文件名）。
func ReadArtStudioMusic(name string) ([]byte, error) {
	data, err := readFlat(artStudioPerformanceAssets, artStudioPerformancePrefix+"/music", name, "内嵌背景音乐")
	if err != nil {
		return nil, err
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("assets_embed: 内嵌背景音乐 %s 为空", name)
	}
	return data, nil
}

func isUnsafeFlatPart(value string) bool {
	trimmed := strings.TrimSpace(value)
	return trimmed == "" || trimmed != value || trimmed != path.Base(trimmed) ||
		strings.ContainsAny(trimmed, `/\`) || strings.Contains(trimmed, "..")
}
