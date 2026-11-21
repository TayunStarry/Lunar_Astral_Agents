package assets

// voice_test.go 内嵌音频资源契约：四个程序依赖音频都能从可执行文件解出。

import (
	"os"
	"testing"
)

func TestVoiceAssetsEmbedded(t *testing.T) {
	names := []string{VoiceFailure, VoiceNotify, VoiceLunarTemplate, VoiceCrystalTemplate}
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
