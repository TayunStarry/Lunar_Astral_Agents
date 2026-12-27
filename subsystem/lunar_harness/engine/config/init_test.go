package config

// init_test.go 命令行开关与 YAML 配置的优先级契约。

import "testing"

func TestApplyConfigCLIOverridesYAML(t *testing.T) {
	prevDev, prevAllow, prevSet := Developer, AllowLAN, cliFlagsSet
	defer func() {
		Developer, AllowLAN, cliFlagsSet = prevDev, prevAllow, prevSet
	}()

	falseValue := false
	cfg := &ModelConfig{}
	cfg.System.Developer = false
	cfg.System.AllowLAN = &falseValue

	// 显式传入 --developer / --allow-lan 时，YAML 的 false 不得覆盖命令行值。
	Developer, AllowLAN = true, true
	cliFlagsSet = map[string]bool{"developer": true, "allow-lan": true}
	applyConfig(cfg)
	if !Developer || !AllowLAN {
		t.Fatalf("CLI 开关被 YAML 覆盖: developer=%v allow_lan=%v", Developer, AllowLAN)
	}

	// 未传命令行开关时，以 YAML 值为准。
	Developer, AllowLAN = true, true
	cliFlagsSet = nil
	applyConfig(cfg)
	if Developer || AllowLAN {
		t.Fatalf("未传 CLI 时应采用 YAML: developer=%v allow_lan=%v", Developer, AllowLAN)
	}
}