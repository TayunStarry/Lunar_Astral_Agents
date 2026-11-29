package broadcaster

// reference_asr_test.go GPT-SoVITS 参考文本缺失时的 ASR 自动转写。
//
// 只验证转写适配层：用注入的假 ASR 替换原生实现，不加载模型，
// 覆盖「WAV 自动转写成功 / 非 WAV 拒绝 / ASR 未启用」三条路径。

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"strings"
	"testing"

	"LunarSubsystem/LunarHarness/protocol/agentbase"
)

// fakeWAV 生成一个 44 字节头的 PCM WAV（仅用于容器判定与 ASR 入参）。
func fakeWAV() []byte {
	data := make([]byte, 44)
	copy(data[0:4], "RIFF")
	binary.LittleEndian.PutUint32(data[4:8], 36)
	copy(data[8:12], "WAVE")
	copy(data[12:16], "fmt ")
	binary.LittleEndian.PutUint32(data[16:20], 16)
	binary.LittleEndian.PutUint16(data[20:22], 1)
	binary.LittleEndian.PutUint16(data[22:24], 1)
	binary.LittleEndian.PutUint32(data[24:28], 16000)
	binary.LittleEndian.PutUint32(data[28:32], 32000)
	binary.LittleEndian.PutUint16(data[32:34], 2)
	binary.LittleEndian.PutUint16(data[34:36], 16)
	copy(data[36:40], "data")
	binary.LittleEndian.PutUint32(data[40:44], 0)
	return data
}

func TestTranscribeReferenceUsesASR(t *testing.T) {
	var gotFormat string
	agentbase.SetNativeASR(func(_ context.Context, audio, format string) (string, error) {
		raw, err := base64.StdEncoding.DecodeString(audio)
		if err != nil {
			t.Fatalf("ASR 收到的参考音频不是 base64: %v", err)
		}
		if string(raw[0:4]) != "RIFF" {
			t.Fatalf("ASR 收到的音频不是 WAV")
		}
		gotFormat = format
		return "  参考音频内容  ", nil
	})
	defer agentbase.SetNativeASR(nil)

	text, err := transcribeReference(context.Background(), fakeWAV())
	if err != nil {
		t.Fatalf("转写失败: %v", err)
	}
	if text != "参考音频内容" {
		t.Fatalf("参考文本未去除首尾空白: %q", text)
	}
	if gotFormat != "wav" {
		t.Fatalf("ASR format = %q, want wav", gotFormat)
	}
}

func TestTranscribeReferenceRejectsNonWAV(t *testing.T) {
	agentbase.SetNativeASR(func(context.Context, string, string) (string, error) {
		t.Fatal("非 WAV 不应进入 ASR")
		return "", nil
	})
	defer agentbase.SetNativeASR(nil)

	_, err := transcribeReference(context.Background(), []byte("ID3 not a wav"))
	if err == nil || !strings.Contains(err.Error(), "不是 WAV") {
		t.Fatalf("非 WAV 应明确拒绝，得到: %v", err)
	}
}

func TestTranscribeReferenceRequiresASR(t *testing.T) {
	agentbase.SetNativeASR(nil)
	_, err := transcribeReference(context.Background(), fakeWAV())
	if err == nil || !strings.Contains(err.Error(), "未启用") {
		t.Fatalf("ASR 未启用时应返回明确错误，得到: %v", err)
	}
}
