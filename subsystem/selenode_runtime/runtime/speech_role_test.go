package runtime

// speech_role_test.go 语音用途绑定必须在真实配置上成立。
//
// 只读配置、不装载权重：语音占 voice_cloning / voice_design / voice_fallback
// 三个用途键，各绑定一个物理模型；解析按引擎名落到对应用途，三个条目都可装载。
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
	if defaultModel.ID != hconfig.RoleVoiceCloning {
		t.Fatalf("默认语音应取 %s 用途条目，实际 %s", hconfig.RoleVoiceCloning, defaultModel.ID)
	}
	if defaultModel.Kind != hconfig.KindTTS || defaultModel.Engine != hconfig.EngineQwenTTS {
		t.Fatalf("默认语音模型形态不对: %+v", defaultModel)
	}

	design, ok := file.SpeechModel(hconfig.EngineQwenTTS, true)
	if !ok || !design.VoiceDesign || design.ID != hconfig.RoleVoiceDesign {
		t.Fatalf("音色设计模型未按用途解析: %+v ok=%v", design, ok)
	}
	omni, ok := file.SpeechModel(hconfig.EngineOmniVoice, false)
	if !ok || omni.Engine != hconfig.EngineOmniVoice || omni.ID != hconfig.RoleVoiceFallback {
		t.Fatalf("OmniVoice 模型未按用途解析: %+v ok=%v", omni, ok)
	}

	loadable := map[string]bool{}
	for _, m := range file.ActiveModels() {
		loadable[m.ID] = true
	}
	for _, id := range []string{hconfig.RoleVoiceCloning, hconfig.RoleVoiceDesign, hconfig.RoleVoiceFallback} {
		if !loadable[id] {
			t.Fatalf("%s 不在可装载名单里: %v", id, loadable)
		}
	}
	t.Logf("克隆=%s 设计=%s 备用=%s", defaultModel.ID, design.ID, omni.ID)
}
