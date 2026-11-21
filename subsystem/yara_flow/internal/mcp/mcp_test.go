package mcp

import (
	"strings"
	"testing"

	mcpgo "github.com/mark3labs/mcp-go/mcp"
)

// 按工具覆盖环境：显式空数组表示两边都不投放；没写的工具跟随服务器。
func TestToolInEnvOverride(t *testing.T) {
	cfg := Server{Environments: []string{EnvGroup, EnvOffice}, ToolEnvironments: map[string][]string{
		"only_office": {EnvOffice},
		"nowhere":     {},
	}}
	if toolInEnv(cfg, "only_office", EnvGroup) {
		t.Fatal("only_office 不该进群环境")
	}
	if !toolInEnv(cfg, "only_office", EnvOffice) {
		t.Fatal("only_office 应进办公环境")
	}
	if toolInEnv(cfg, "nowhere", EnvGroup) || toolInEnv(cfg, "nowhere", EnvOffice) {
		t.Fatal("空覆盖应在两边都不投放")
	}
	if !toolInEnv(cfg, "other", EnvGroup) || !toolInEnv(cfg, "other", EnvOffice) {
		t.Fatal("没覆盖的工具应跟随服务器环境")
	}
}

// 没填服务器名称时用 ID 当前缀，避免和内置工具重名（例如 read_file）。
func TestToolPrefixFallsBackToID(t *testing.T) {
	tool := mcpgo.Tool{Name: "read_file", Description: "读文件"}
	td := toolToDefData(Server{ID: "fs1", Name: ""}, tool)
	if td.Name != "fs1_read_file" {
		t.Fatalf("没名称时应退回 ID 前缀: %q", td.Name)
	}
	if !strings.Contains(td.Description, "[来源: fs1]") {
		t.Fatalf("描述里应标出来源: %q", td.Description)
	}
	if got := toolPrefix(Server{ID: "fs1", Name: "本地文件"}); got != "本地文件" {
		t.Fatalf("有名称时应优先用名称: %q", got)
	}
}

// 旧配置没有 environments：按旧行为只投放到群环境。
func TestServerEnvironmentsDefaultGroup(t *testing.T) {
	got := serverEnvironments(Server{})
	if len(got) != 1 || got[0] != EnvGroup {
		t.Fatalf("空 environments 应视为仅群环境: %+v", got)
	}
	if serverInEnv(Server{}, EnvOffice) {
		t.Fatal("空 environments 不该出现在办公环境")
	}
}

// 环境值要规范化：大小写、空白、去重、丢弃未知值。
func TestServerEnvironmentsNormalize(t *testing.T) {
	cfg := Server{Environments: []string{" GROUP ", "office", "Office", "bad"}}
	got := serverEnvironments(cfg)
	if len(got) != 2 || got[0] != EnvGroup || got[1] != EnvOffice {
		t.Fatalf("环境规范化不对: %+v", got)
	}
	if !serverInEnv(cfg, EnvOffice) || !serverInEnv(cfg, EnvGroup) {
		t.Fatalf("两个环境都应命中: %+v", got)
	}
}

// LocalEnabled 单独控制本地投放：false 时即使 environments 里有 local 也不进。
func TestLocalEnabledOverride(t *testing.T) {
	disabled := false
	cfg := Server{Environments: []string{EnvGroup, EnvLocal}, LocalEnabled: &disabled}
	if serverInEnv(cfg, EnvLocal) {
		t.Fatal("LocalEnabled=false 时不应进入本地环境")
	}
	if !serverInEnv(cfg, EnvGroup) {
		t.Fatal("LocalEnabled=false 不应影响群环境")
	}

	enabled := true
	cfg = Server{Environments: []string{EnvGroup}, LocalEnabled: &enabled}
	if !serverInEnv(cfg, EnvLocal) {
		t.Fatal("LocalEnabled=true 时应进入本地环境")
	}
	if !toolInEnv(cfg, "other", EnvLocal) {
		t.Fatal("没有工具级覆盖时应跟随 LocalEnabled")
	}
	cfg.ToolEnvironments = map[string][]string{"only_group": {EnvGroup}}
	if toolInEnv(cfg, "only_group", EnvLocal) {
		t.Fatal("工具级环境覆盖应优先于 LocalEnabled")
	}
}

// MCP 工具名带服务器前缀，避免多个服务器同名工具互相覆盖。
func TestToolToDefDataUsesServerPrefix(t *testing.T) {
	tool := mcpgo.Tool{Name: "read_file", Description: "读文件"}
	plain := toolToDefData(Server{ID: "s1", Name: "fs"}, tool)
	if plain.Name != "fs_read_file" {
		t.Fatalf("工具名应带服务器前缀: %q", plain.Name)
	}
	if plain.Group != "mcp:s1" {
		t.Fatalf("工具组应标服务器: %q", plain.Group)
	}
}
