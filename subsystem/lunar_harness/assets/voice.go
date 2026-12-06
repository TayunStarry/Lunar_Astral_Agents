// voice.go 承载随可执行文件发布的内嵌音频资源（提示音与 TTS 参考音色）的运行期解出。
//
// 这些音频属于程序依赖而不是用户资源：不能散落在 local_data/multimedia（用户资源目录），
// 发布版也不保证保留源码目录。音频本体统一由 subsystem/assets_embed 嵌入，本包只负责
// 按需解出到用户缓存目录，再交给播放 / TTS 引擎这类只能按文件路径读取的 API。
package assets

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"LunarSubsystem/AssetsEmbed"
)

// 内嵌音频名（相对 assets_embed 的 voice 域）
//
// 月华 TTS 的参考音色（lunar-template.wav）不在本包：它由推理运行时经
// assets_embed 读取（VoiceLunarTemplate），因为运行时自己按默认参考音色解出。
const (
	// VoiceFailure 失败提示音
	VoiceFailure = assets_embed.VoiceFailure
	// VoiceNotify 资源产出完成提示音
	VoiceNotify = assets_embed.VoiceNotify
	// VoiceCrystalTemplate 琉璃 TTS 参考音色
	VoiceCrystalTemplate = assets_embed.VoiceCrystalTemplate
)

const (
	// voiceCacheDir 解出音频在用户缓存目录下的子目录名
	voiceCacheDir = "LunarHarness-voice"
)

// voiceCacheState 内嵌音频的落盘缓存状态（进程内共享）
type voiceCacheState struct {
	mu    sync.Mutex
	dir   string
	paths map[string]string
}

var voiceCache = voiceCacheState{paths: map[string]string{}}

// VoicePath 返回内嵌音频解出后的本地文件路径。
// 首次调用写出文件，之后复用缓存；同一进程内同一音频只写一次。
func VoicePath(name string) (string, error) {
	voiceCache.mu.Lock()
	defer voiceCache.mu.Unlock()

	if path, ok := voiceCache.paths[name]; ok {
		return path, nil
	}
	data, err := ReadVoice(name)
	if err != nil {
		return "", err
	}
	dir, err := voiceCache.ensureDir()
	if err != nil {
		return "", err
	}
	target := filepath.Join(dir, filepath.Base(name))
	// 内容一致时跳过重写：多次启动保持路径稳定，也不反复制造磁盘写入。
	if info, statErr := os.Stat(target); statErr != nil || info.Size() != int64(len(data)) {
		if writeErr := os.WriteFile(target, data, 0o644); writeErr != nil {
			return "", fmt.Errorf("解出内嵌音频失败: %w", writeErr)
		}
	}
	voiceCache.paths[name] = target
	return target, nil
}

// ReadVoice 返回内嵌音频的原始字节（测试与需要字节的调用方使用）。
// 资源名与越界检查由统一资源模块负责，本包不再自行拼路径。
func ReadVoice(name string) ([]byte, error) {
	return assets_embed.ReadVoice(name)
}

// ensureDir 准备解出目录（用户缓存目录，不可用时回退系统临时目录）
func (c *voiceCacheState) ensureDir() (string, error) {
	if c.dir != "" {
		return c.dir, nil
	}
	base, err := os.UserCacheDir()
	if err != nil || base == "" {
		base = os.TempDir()
	}
	dir := filepath.Join(base, voiceCacheDir)
	if mkErr := os.MkdirAll(dir, 0o755); mkErr != nil {
		return "", fmt.Errorf("创建内嵌音频目录失败: %w", mkErr)
	}
	c.dir = dir
	return dir, nil
}
