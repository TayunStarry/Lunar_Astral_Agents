package broadcaster

// reference_test.go 参考音频字节解析：内联 data URI / 裸 base64 / 内嵌模板回退。

import (
	"bytes"
	"encoding/base64"
	"testing"

	"LunarSubsystem/LunarHarness/assets"
)

func TestDecodeInlineAudio(t *testing.T) {
	raw := []byte("RIFF-test-audio")
	encoded := base64.StdEncoding.EncodeToString(raw)

	decoded, err := decodeInlineAudio("data:audio/wav;base64," + encoded)
	if err != nil {
		t.Fatalf("data URI 解码失败: %v", err)
	}
	if !bytes.Equal(decoded, raw) {
		t.Fatalf("data URI 解码结果不一致: %q", decoded)
	}

	decoded, err = decodeInlineAudio(encoded)
	if err != nil {
		t.Fatalf("裸 base64 解码失败: %v", err)
	}
	if !bytes.Equal(decoded, raw) {
		t.Fatalf("裸 base64 解码结果不一致: %q", decoded)
	}

	if _, err := decodeInlineAudio("data:audio/wav;base64,%%%"); err == nil {
		t.Fatal("非法 base64 应被拒绝")
	}
}

func TestResolveReferenceAudioPrefersInline(t *testing.T) {
	inline := []byte("inline-audio")
	data := base64.StdEncoding.EncodeToString(inline)
	got, err := resolveReferenceAudio(TTSRequest{RefAudioData: data}, assets.VoiceLunarTemplate)
	if err != nil {
		t.Fatalf("解析内联参考音频失败: %v", err)
	}
	if !bytes.Equal(got, inline) {
		t.Fatalf("应优先使用内联数据，实得 %q", got)
	}

	// 未提供任何参考音频时回退到内嵌模板。
	got, err = resolveReferenceAudio(TTSRequest{}, assets.VoiceLunarTemplate)
	if err != nil {
		t.Fatalf("回退内嵌模板失败: %v", err)
	}
	if len(got) == 0 {
		t.Fatal("内嵌模板音频为空")
	}
}
