package assets

// voice_test.go 内嵌参考音色契约：默认 TTS 参考音色必须随模块一起发布。

import "testing"

func TestVoiceReferenceEmbedded(t *testing.T) {
	data, err := ReadVoice(VoiceReference)
	if err != nil {
		t.Fatalf("内嵌参考音色 %s 读取失败: %v", VoiceReference, err)
	}
	if len(data) == 0 {
		t.Fatalf("内嵌参考音色 %s 内容为空", VoiceReference)
	}
	// 只接受 voice 目录下的文件名：不能变成任意路径读取入口。
	if _, err := ReadVoice("../host/host.go"); err == nil {
		t.Fatal("不允许读取 voice 目录之外的文件")
	}
}
