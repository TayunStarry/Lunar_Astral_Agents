package Crystal

// agent_test.go 覆盖工具声明、配置读写与参数失败路径。

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	engineconfig "LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/protocol/agentbase"
)

const validGeneralJSON = `{
  "system": {
    "developer": false,
    "character_renderer": "bedrock",
    "chat_vram_guard_mib": 1024
  },
  "agent": {
    "image_input": "url",
    "vision_max_side": 1280
  },
  "tts": {
    "engine": "Qwen",
    "speed": 1,
    "seed": 0,
    "ref_text": null
  },
  "web_search": {
    "max_pages": 3
  },
  "document_reader": {
    "scan_threshold": 20000
  }
}`

// withConfigDir 把琉璃的配置目录指向临时目录。
func withConfigDir(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("创建目录失败: %v", err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatalf("写入 %s 失败: %v", name, err)
		}
	}
	previous := configRootOverride
	configRootOverride = dir
	t.Cleanup(func() { configRootOverride = previous })
	return dir
}

func TestToolDefinitionsIncludeAllTools(t *testing.T) {
	names := map[string]bool{}
	for _, def := range toolDefinitions() {
		names[def.Function.Name] = true
	}
	for _, want := range []string{ToolConfigManage, ToolUseTheProgram, ToolFetchResources} {
		if !names[want] {
			t.Fatalf("工具定义缺少 %s：%v", want, names)
		}
	}
}

func TestConfigManageListAndRead(t *testing.T) {
	withConfigDir(t, map[string]string{"general.yaml": validGeneralJSON})

	list := executeConfigManage(map[string]any{"action": configActionList})
	if list.Error != "" {
		t.Fatalf("list 失败: %s", list.Error)
	}
	if !strings.Contains(list.Result, "general.yaml") {
		t.Fatalf("list 结果缺少 general.yaml: %q", list.Result)
	}

	read := executeConfigManage(map[string]any{"action": configActionRead, "file": "general.yaml"})
	if read.Error != "" {
		t.Fatalf("read 失败: %s", read.Error)
	}
	if !strings.Contains(read.Result, `"developer": false`) {
		t.Fatalf("read 未返回原配置: %q", read.Result)
	}
}

func TestConfigManageUpdateWritesBackup(t *testing.T) {
	dir := withConfigDir(t, map[string]string{"general.yaml": validGeneralJSON})

	result := executeConfigManage(map[string]any{
		"action": configActionUpdate,
		"file":   "general.yaml",
		"changes": []any{
			map[string]any{"path": "system.developer", "value": true},
		},
	})
	if result.Error != "" {
		t.Fatalf("update 失败: %s", result.Error)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "general.yaml"))
	if err != nil {
		t.Fatalf("读取写回结果失败: %v", err)
	}
	jsonData, err := engineconfig.YAMLToJSON(raw)
	if err != nil {
		t.Fatalf("写回结果不是合法 YAML: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(jsonData, &doc); err != nil {
		t.Fatalf("写回结果结构不正确: %v", err)
	}
	system, _ := doc["system"].(map[string]any)
	if system["developer"] != true {
		t.Fatalf("system.developer 未写入: %v", system)
	}
	backups, err := os.ReadDir(filepath.Join(dir, configBackupDir))
	if err != nil || len(backups) != 1 {
		t.Fatalf("应生成 1 份回退副本，实际 %d，错误 %v", len(backups), err)
	}
	if !strings.Contains(result.Result, configBackupDir) {
		t.Fatalf("结果未提示回退副本: %q", result.Result)
	}
}

func TestConfigManageUpdateRejectsInvalidValue(t *testing.T) {
	dir := withConfigDir(t, map[string]string{"general.yaml": validGeneralJSON})

	result := executeConfigManage(map[string]any{
		"action": configActionUpdate,
		"file":   "general.yaml",
		"changes": []any{
			map[string]any{"path": "system.character_renderer", "value": "Bad"},
		},
	})
	if result.Error == "" {
		t.Fatal("非法枚举值应被拒绝")
	}
	raw, err := os.ReadFile(filepath.Join(dir, "general.yaml"))
	if err != nil {
		t.Fatalf("读取配置失败: %v", err)
	}
	if strings.Contains(string(raw), "Bad") {
		t.Fatal("校验失败时不应写回磁盘")
	}
	if entries, _ := os.ReadDir(filepath.Join(dir, configBackupDir)); len(entries) != 0 {
		t.Fatal("校验失败时不应生成回退副本")
	}
}

func TestConfigManageRejectsUnknownFile(t *testing.T) {
	withConfigDir(t, map[string]string{configVersionFile: `{"version":"1.0"}`})
	result := executeConfigManage(map[string]any{"action": configActionRead, "file": configVersionFile})
	if result.Error == "" {
		t.Fatal("version.json 属只读信标，不应允许调控")
	}
}

func TestParseConfigChangesFailures(t *testing.T) {
	cases := []struct {
		name string
		raw  any
	}{
		{"缺少 changes", nil},
		{"空数组", []any{}},
		{"缺少 path", []any{map[string]any{"value": 1}}},
		{"缺少 value", []any{map[string]any{"path": "system.developer"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := parseConfigChanges(tc.raw); err == nil {
				t.Fatal("应返回参数错误")
			}
		})
	}
}

func TestExecuteUseTheProgramRejectsUnknownType(t *testing.T) {
	result := executeUseTheProgram(map[string]any{
		"type":        "not_a_program",
		"instruction": "",
		"handle":      []any{},
		"details":     false,
	})
	if result.Error == "" {
		t.Fatal("未知应用名应被拒绝")
	}
}

func TestSystemPromptIncludesHandles(t *testing.T) {
	prompt := systemPrompt([]string{"@D.012"})
	if strings.TrimSpace(prompt) == "" {
		t.Fatal("系统提示为空")
	}
	if !strings.Contains(prompt, "@D.012") {
		t.Fatalf("系统提示未带目标句柄: %q", prompt)
	}
}

// buildMessages 的顺序契约：系统提示 → 运行时状态 → 历史 → 当前指令，非法角色与空正文被过滤。
func TestBuildMessagesKeepsHistory(t *testing.T) {
	history := []agentbase.Message{
		{Role: "user", Content: "[用户: 钛宇]: 刚才说到哪了"},
		{Role: "assistant", Content: "在说扩展包的事"},
		{Role: "system", Content: "不应进入历史"},
		{Role: "user", Content: "   "},
	}
	messages := buildMessages("现在呢", history, nil, "")
	if len(messages) != 5 {
		t.Fatalf("消息条数应为 5（system + 运行时状态 + 2 条历史 + 当前指令），实际 %d", len(messages))
	}
	if messages[0].Role != "system" {
		t.Fatalf("首条应为系统提示，实际: %s", messages[0].Role)
	}
	if messages[1].Role != "user" || !strings.Contains(messages[1].Content.(string), "现在的时间") {
		t.Fatalf("第二条应为运行时状态，实际: %+v", messages[1])
	}
	if messages[2].Role != "user" || messages[3].Role != "assistant" {
		t.Fatalf("历史顺序被改变: %+v", messages[2:4])
	}
	if messages[4].Role != "user" || messages[4].Content != "现在呢" {
		t.Fatalf("当前指令应在末尾，实际: %+v", messages[4])
	}
}

// WithSpeakerPrefix 是琉璃前缀的唯一生成实现：补齐且幂等。
func TestWithSpeakerPrefix(t *testing.T) {
	cases := []struct {
		name string
		text string
		want string
	}{
		{name: "补前缀", text: "已经改好了", want: "[用户: 琉璃]: 已经改好了"},
		{name: "已是新前缀", text: "[用户: 琉璃]: 已经改好了", want: "[用户: 琉璃]: 已经改好了"},
		{name: "空文本", text: "  ", want: ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := WithSpeakerPrefix(c.text); got != c.want {
				t.Fatalf("WithSpeakerPrefix(%q) = %q，期望 %q", c.text, got, c.want)
			}
		})
	}
}
