package runtime

// speech_role_test.go 语音用途绑定必须在真实配置上成立。
//
// 只读配置、不装载权重：语音只占 default_voice 一个用途键（默认克隆引擎）；
// 音色设计与备用引擎按模型形态在 tts 条目中匹配，三个条目都可装载。
// 配置写错时这里会先失败，而不是等到第一次合成才发现找不到模型。

import (
	"path/filepath"
	"testing"

	hconfig "LunarSubsystem/SelenodeRuntime/config"
)

func TestSpeechRoleBindingOnRealConfig(t *testing.T) {
	root := repoRoot(t)
	file, err := hconfig.Load(filepath.Join(root, "local_data/config/models.yaml"))
	if err != nil {
		t.Skipf("跳过：读不到模型配置（%v）", err)
	}

	defaultModel, ok := file.SpeechModel(hconfig.EngineQwenTTS, false)
	if !ok {
		t.Fatal("未解析出默认语音模型")
	}
	if defaultModel.ID != hconfig.RoleDefaultVoice {
		t.Fatalf("默认语音应取 %s 用途条目，实际 %s", hconfig.RoleDefaultVoice, defaultModel.ID)
	}
	if defaultModel.Kind != hconfig.KindTTS || defaultModel.Engine != hconfig.EngineQwenTTS {
		t.Fatalf("默认语音模型形态不对: %+v", defaultModel)
	}

	design, ok := file.SpeechModel(hconfig.EngineQwenTTS, true)
	if !ok || !design.VoiceDesign || design.ID != "qwen-tts-voicedesign-3" {
		t.Fatalf("音色设计模型未按形态解析: %+v ok=%v", design, ok)
	}
	omni, ok := file.SpeechModel(hconfig.EngineOmniVoice, false)
	if !ok || omni.Engine != hconfig.EngineOmniVoice || omni.ID != "omnivoice-base" {
		t.Fatalf("OmniVoice 模型未按形态解析: %+v ok=%v", omni, ok)
	}

	loadable := map[string]bool{}
	for _, m := range file.ActiveModels() {
		loadable[m.ID] = true
	}
	for _, id := range []string{hconfig.RoleDefaultVoice, design.ID, omni.ID} {
		if !loadable[id] {
			t.Fatalf("%s 不在可装载名单里: %v", id, loadable)
		}
	}
	t.Logf("默认=%s 设计=%s 备用=%s", defaultModel.ID, design.ID, omni.ID)
}
