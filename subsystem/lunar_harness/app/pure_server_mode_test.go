package app

import (
	"testing"

	"LunarSubsystem/AstralDeck/embedded"
	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/runmode"
)

func TestPureServerModeConfigFlattenEffectHot(t *testing.T) {
	if configPathNeedsRestart("system.pure_server_mode") {
		t.Fatal("system.pure_server_mode 支持实时切换，不应标记为重启项")
	}
	var out []embedded.ConfigEntry
	flattenHostConfig(&out, "general", "", map[string]any{
		"system": map[string]any{"pure_server_mode": true},
	}, nil, "config/general.yaml")
	if len(out) != 1 {
		t.Fatalf("flatten entries=%d, want 1", len(out))
	}
	if out[0].Path != "general.system.pure_server_mode" || out[0].Effect != "hot" {
		t.Fatalf("unexpected config entry: %+v", out[0])
	}
}

func TestInitPureServerModeSyncsGate(t *testing.T) {
	oldConfig := config.PureServerMode
	oldGate := runmode.PureServerMode()
	defer func() {
		config.PureServerMode = oldConfig
		runmode.SetPureServerMode(oldGate)
	}()
	config.PureServerMode = true
	InitPureServerMode()
	if !runmode.PureServerMode() {
		t.Fatal("InitPureServerMode 未把配置同步到运行门控")
	}
	config.PureServerMode = false
	InitPureServerMode()
	if runmode.PureServerMode() {
		t.Fatal("InitPureServerMode 未关闭纯服务器模式门控")
	}
}
