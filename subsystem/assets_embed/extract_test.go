package assets_embed

import (
	"os"
	"testing"
)

// TestIconPathExtractsEmbeddedIcons 内嵌图标必须能独立于源码目录解出可用文件：
// 发布版只有可执行文件，这条路径一旦破坏，窗口就会没有图标。
func TestIconPathExtractsEmbeddedIcons(t *testing.T) {
	for _, name := range []string{IconDefault, IconCrystal} {
		path, err := IconPath(name)
		if err != nil {
			t.Fatalf("解出内嵌图标 %s 失败: %v", name, err)
		}
		info, statErr := os.Stat(path)
		if statErr != nil {
			t.Fatalf("内嵌图标 %s 解出后不存在（%s）: %v", name, path, statErr)
		}
		if info.Size() == 0 {
			t.Fatalf("内嵌图标 %s 解出后为空文件: %s", name, path)
		}
		if again, againErr := IconPath(name); againErr != nil || again != path {
			t.Fatalf("内嵌图标 %s 的缓存路径不稳定: %q → %q（%v）", name, path, again, againErr)
		}
	}

	if _, err := IconPath("missing.ico"); err == nil {
		t.Fatal("不存在的图标名应返回错误")
	}
}

// TestVoicePathExtractsEmbeddedAudio 提示音与参考音色都能从可执行文件解出，
// 且解出文件与内嵌内容一致。
func TestVoicePathExtractsEmbeddedAudio(t *testing.T) {
	names := []string{VoiceFailure, VoiceNotify, VoiceCrystalTemplate, VoiceLunarTemplate}
	for _, name := range names {
		data, err := ReadVoice(name)
		if err != nil {
			t.Fatalf("内嵌音频 %s 读取失败: %v", name, err)
		}
		if len(data) == 0 {
			t.Fatalf("内嵌音频 %s 内容为空", name)
		}
		path, err := VoicePath(name)
		if err != nil {
			t.Fatalf("内嵌音频 %s 解出失败: %v", name, err)
		}
		if info, statErr := os.Stat(path); statErr != nil || info.Size() != int64(len(data)) {
			t.Fatalf("解出文件与内嵌内容不一致: %s", path)
		}
	}
	if _, err := ReadVoice("../icons/icon.ico"); err == nil {
		t.Fatal("不允许读取 voice 目录之外的文件")
	}
}

// TestBackgroundPresetsEmbedded 背景预设必须来自内嵌公共图库，
// 发布版没有 local_data 图片目录也能取到画面，且拒绝越界名称。
func TestBackgroundPresetsEmbedded(t *testing.T) {
	for _, name := range []string{"tree-water.webp", "tree-fire.webp", "mist.webp", "moonsea.webp", "starfield.webp", "ink.webp"} {
		data, err := ReadBackgroundPreset(name)
		if err != nil || len(data) == 0 {
			t.Fatalf("内嵌背景预设 %s 不可用: %v", name, err)
		}
	}
	if _, err := ReadBackgroundPreset("../icon/icon.ico"); err == nil {
		t.Fatal("ReadBackgroundPreset 接受了越界路径")
	}
}
