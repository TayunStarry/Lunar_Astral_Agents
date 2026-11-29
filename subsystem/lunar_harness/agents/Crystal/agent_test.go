package Crystal

// agent_test.go 覆盖工具声明、配置读写与参数失败路径。

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"LunarSubsystem/LunarHarness/agents/Diary"
	engineconfig "LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/protocol/agentdispatch"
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
	want := []string{
		ToolConfigManage, ToolUseTheProgram, ToolFetchResources,
		ToolFileEdit, ToolStory, ToolDesktop, ToolDiary,
	}
	for _, name := range want {
		if !names[name] {
			t.Fatalf("工具定义缺少 %s：%v", name, names)
		}
	}
}

// 统一契约工具：缺少 instruction、type 越界、能力未接入都必须如实报错。
func TestAggregateToolsRejectInvalidCalls(t *testing.T) {
	cases := []struct {
		name string
		exec func(context.Context, agentdispatch.Call) agentdispatch.Result
		call agentdispatch.Call
		want string
	}{
		{"file_edit 缺 instruction", executeFileEdit, agentdispatch.Call{Type: fileEditTypeEdit}, "instruction"},
		{"story 缺 instruction", executeStory, agentdispatch.Call{Type: storyTypeStory}, "instruction"},
		{"desktop 缺 instruction", executeDesktop, agentdispatch.Call{Type: desktopTypeOperate}, "instruction"},
		{"diary 越界分支", diaryExec, agentdispatch.Call{Type: "erase", Instruction: "清空"}, "type"},
		{"diary 缺 instruction", diaryExec, agentdispatch.Call{Type: Diary.TypeRead}, "instruction"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			result := tc.exec(context.Background(), tc.call)
			if result.Error == "" || !strings.Contains(result.Error, tc.want) {
				t.Fatalf("应返回包含 %q 的错误，实际 %+v", tc.want, result)
			}
		})
	}
}

// details=true 只返回职能范围，不执行任何实际操作。
func TestAggregateToolsDetailsOnly(t *testing.T) {
	results := []agentdispatch.Result{
		executeFileEdit(context.Background(), agentdispatch.Call{Type: fileEditTypeEdit, Details: true}),
		executeStory(context.Background(), agentdispatch.Call{Type: storyTypeStory, Details: true}),
		executeDiaryDetails(agentdispatch.Call{Type: Diary.TypeWrite, Details: true}),
		executeDiaryDetails(agentdispatch.Call{Type: Diary.TypeRead, Details: true}),
	}
	for index, result := range results {
		if result.Error != "" || strings.TrimSpace(result.Result) == "" {
			t.Fatalf("第 %d 个 details 查询不符: %+v", index, result)
		}
	}
}

// 桌面操作未注入编排实现时必须明确报未接入，而不是假装完成。
func TestDesktopWithoutWiring(t *testing.T) {
	previous := DesktopRun
	DesktopRun = nil
	t.Cleanup(func() { DesktopRun = previous })

	result := executeDesktop(context.Background(), agentdispatch.Call{Type: desktopTypeOperate, Instruction: "打开记事本"})
	if !strings.Contains(result.Error, "未接入") {
		t.Fatalf("未注入时应报未接入，实际 %+v", result)
	}
}

// 桌面操作注入后原样回传编排结果。
func TestDesktopDelegatesToInjectedRunner(t *testing.T) {
	previous := DesktopRun
	t.Cleanup(func() { DesktopRun = previous })
	var got string
	DesktopRun = func(_ context.Context, instruction string) (string, error) {
		got = instruction
		return "已经打开记事本", nil
	}

	result := executeDesktop(context.Background(), agentdispatch.Call{Type: desktopTypeOperate, Instruction: "打开记事本"})
	if result.Error != "" || result.Result != "已经打开记事本" {
		t.Fatalf("应回传编排结果，实际 %+v", result)
	}
	if got != "打开记事本" {
		t.Fatalf("应把指令原样交给编排层，实际 %q", got)
	}
}

// 没有近期记忆时写日记应直接失败，不调用模型。
func TestDiaryWriteWithoutMaterial(t *testing.T) {
	result := diaryExec(context.Background(), agentdispatch.Call{Type: Diary.TypeWrite, Instruction: "记一下今天"})
	if !strings.Contains(result.Error, "没有可写的记忆") {
		t.Fatalf("无素材时应报错，实际 %+v", result)
	}
}

// diaryExec 绑定琉璃身份调用共享日记执行器。
func diaryExec(ctx context.Context, call agentdispatch.Call) agentdispatch.Result {
	return Diary.Execute(ctx, SpeakerName, call)
}

// executeDiaryDetails 只查日记分支的职能说明。
func executeDiaryDetails(call agentdispatch.Call) agentdispatch.Result {
	return Diary.Execute(context.Background(), SpeakerName, call)
}

func TestConfigManageListAndRead(t *testing.T) {
	withConfigDir(t, map[string]string{"general.yaml": `# 星月智能 · 通用配置
system:
  # 开发者模式：输出调试日志
  developer: false
  # 桌宠角色渲染器：atlas / bedrock / live2d / gif
  character_renderer: bedrock
`})

	list := executeConfigManage(map[string]any{"action": configActionList})
	if list.Error != "" {
		t.Fatalf("list 失败: %s", list.Error)
	}
	if !strings.Contains(list.Result, "general.yaml") {
		t.Fatalf("list 结果缺少 general.yaml: %q", list.Result)
	}
	// 清单必须列出文件内的配置项与其说明，否则智能体只能看到文件名、看不到具体项
	if !strings.Contains(list.Result, "system.developer：开发者模式：输出调试日志") {
		t.Fatalf("list 未列出 general.yaml 的配置项: %q", list.Result)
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

func TestSystemPromptNotEmpty(t *testing.T) {
	if strings.TrimSpace(SystemPrompt()) == "" {
		t.Fatal("琉璃的系统提示词为空")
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
