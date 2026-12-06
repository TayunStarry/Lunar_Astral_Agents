package assets

// voice_test.go 内嵌音频资源契约：主程序依赖的提示音与琉璃参考音色都能从可执行文件解出。
// 月华的参考音色随统一推理运行时发布，由运行时模块自己的资源测试覆盖。

import (
	"os"
	"testing"
)

func TestVoiceAssetsEmbedded(t *testing.T) {
	names := []string{VoiceFailure, VoiceNotify, VoiceCrystalTemplate}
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
