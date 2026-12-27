package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestPersistPureServerModePreservesGeneralConfig(t *testing.T) {
	dir := t.TempDir()
	initial := "system:\n  developer: true\n  auto_https_proxy: true\nagent:\n  disable_thinking: true\n"
	if err := os.WriteFile(filepath.Join(dir, "general.yaml"), []byte(initial), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := persistPureServerModeIn(dir, true); err != nil {
		t.Fatalf("persist pure server mode: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "general.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	system, _ := doc["system"].(map[string]any)
	if system["pure_server_mode"] != true {
		t.Fatalf("pure_server_mode = %v, want true", system["pure_server_mode"])
	}
	if system["developer"] != true || system["auto_https_proxy"] != true {
		t.Fatalf("existing system fields changed: %v", system)
	}
	agent, _ := doc["agent"].(map[string]any)
	if agent["disable_thinking"] != true {
		t.Fatalf("agent fields changed: %v", agent)
	}

	// JSON 读取路径也应有同样结果（配置页与宿主读取共用）。
	jsonRaw, err := ReadConfigJSON(dir, "general")
	if err != nil {
		t.Fatal(err)
	}
	var jsonDoc struct {
		System struct {
			PureServerMode *bool `json:"pure_server_mode"`
			Developer      bool  `json:"developer"`
		} `json:"system"`
	}
	if err := json.Unmarshal(jsonRaw, &jsonDoc); err != nil {
		t.Fatal(err)
	}
	if jsonDoc.System.PureServerMode == nil || !*jsonDoc.System.PureServerMode || !jsonDoc.System.Developer {
		t.Fatalf("unexpected readback: %s", string(jsonRaw))
	}

	if err := persistPureServerModeIn(dir, false); err != nil {
		t.Fatalf("persist false: %v", err)
	}
	raw, _ = os.ReadFile(filepath.Join(dir, "general.yaml"))
	var doc2 map[string]any
	if err := yaml.Unmarshal(raw, &doc2); err != nil {
		t.Fatal(err)
	}
	system2, _ := doc2["system"].(map[string]any)
	if system2["pure_server_mode"] != false {
		t.Fatalf("pure_server_mode = %v, want false", system2["pure_server_mode"])
	}
}
