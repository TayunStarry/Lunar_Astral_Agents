package speech

import (
	"fmt"
	"strings"

	hconfig "LunarSubsystem/SelenodeRuntime/config"
	"LunarSubsystem/SelenodeRuntime/runtime"
)

// normalizeEngine 把上层引擎名归一化为 (engine, voiceDesign)。
// 空串返回空 engine，由调用方回退默认 TTS 模型。
func normalizeEngine(name string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "qwen", "clone", "qwenclone":
		return EngineQwen, false
	case "qwendesign", "design", "voicedesign":
		return EngineQwen, true
	case "omnivoice", "omni":
		return EngineOmniVoice, false
	default:
		return "", false
	}
}

// Resolve 按上层引擎名解析本次要用的 TTS 模型。
//
// 解析规则全部落在配置侧（config.File.SpeechModel）：克隆引擎取 voice_cloning，
// 音色设计取 voice_design，OmniVoice 取 voice_fallback；未配置时按引擎特征
// 回退到同类的 tts 模型。
func Resolve(name string) (hconfig.Model, bool) {
	engine, voiceDesign := normalizeEngine(name)
	return runtime.SpeechModel(engine, voiceDesign)
}

// Ensure 预加载指定引擎（槽位对齐；已加载时幂等）。
func Ensure(name string) error {
	m, ok := Resolve(name)
	if !ok {
		return fmt.Errorf("未找到语音模型: %s", name)
	}
	s := runtime.Scheduler()
	if s == nil {
		return fmt.Errorf("统一推理引擎未初始化")
	}
	_, release, err := s.Acquire(m.ID)
	if err != nil {
		return err
	}
	release()
	return nil
}

// Release 卸载指定引擎（幂等）。
func Release(name string) error {
	m, ok := Resolve(name)
	if !ok {
		return fmt.Errorf("未找到语音模型: %s", name)
	}
	s := runtime.Scheduler()
	if s == nil {
		return fmt.Errorf("统一推理引擎未初始化")
	}
	_, err := s.Unload(m.ID)
	return err
}

// DefaultEngineName 返回默认模型的引擎名（用于 /broadcaster/status 展示）。
func DefaultEngineName() string {
	m, ok := runtime.DefaultTTSModel()
	if !ok {
		return ""
	}
	if m.VoiceDesign {
		return "QwenDesign"
	}
	if m.Engine == EngineOmniVoice {
		return "OmniVoice"
	}
	return "Qwen"
}
