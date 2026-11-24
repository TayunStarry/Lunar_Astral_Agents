package native

// speech_abi_test.go 语音库 ABI 冒烟测试：不加载模型，只验证导出与 JSON 形状。
// 两个 DLL 缺失时跳过（离线环境仍可运行其余测试）。

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestSpeechAbiExports(t *testing.T) {
	root, err := filepath.Abs("../../../../..")
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string]string{
		"holistic_thinking_3.dll": "qwen3-tts",
		"holistic_thinking_4.dll": "",
	}
	for name, wantVersion := range cases {
		path := filepath.Join(root, "local_data/engine", name)
		if _, err := os.Stat(path); err != nil {
			t.Skipf("语音库缺失: %s", path)
		}
		lib, err := LoadSecondary(path)
		if err != nil {
			t.Fatalf("加载 %s 失败: %v", name, err)
		}
		if err := lib.Init("{}"); err != nil {
			lib.Shutdown()
			t.Fatalf("初始化 %s 失败: %v", name, err)
		}
		if !lib.SupportsSpeech() {
			lib.Shutdown()
			t.Fatalf("%s 未导出 ht_speech_*", name)
		}
		raw, err := lib.SpeechVersion(0)
		if err != nil {
			lib.Shutdown()
			t.Fatalf("%s 版本查询失败: %v", name, err)
		}
		var ver struct {
			Version string `json:"version"`
		}
		if err := json.Unmarshal([]byte(raw), &ver); err != nil || ver.Version == "" {
			lib.Shutdown()
			t.Fatalf("%s 版本 JSON 非法: %q (%v)", name, raw, err)
		}
		if wantVersion != "" && ver.Version != wantVersion {
			lib.Shutdown()
			t.Fatalf("%s 版本 = %q, want %q", name, ver.Version, wantVersion)
		}
		langs, err := lib.SpeechLanguages(0)
		if err != nil {
			lib.Shutdown()
			t.Fatalf("%s 语言列表失败: %v", name, err)
		}
		var payload struct {
			Languages []struct {
				Id   string `json:"id"`
				Name string `json:"name"`
			} `json:"languages"`
		}
		if err := json.Unmarshal([]byte(langs), &payload); err != nil {
			lib.Shutdown()
			t.Fatalf("%s 语言 JSON 非法: %q (%v)", name, langs, err)
		}
		lib.Shutdown()
	}
}
