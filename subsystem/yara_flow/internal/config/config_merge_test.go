package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// models/TTS 等相对路径必须按 YaraFlow 目录解析，而不是按 exe 当前目录。
func TestResolvePathUsesConfigBaseDir(t *testing.T) {
	resetConfig()
	defer resetConfig()
	tmpDir := t.TempDir()
	configDir := filepath.Join(tmpDir, "YaraFlow", "configs")
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(configDir, "config.yaml")
	raw := `logger:
  console_level: info
  file_level: info
bot:
  nickname: "助手"
personality:
  base_identity: "你是助手"
  default_style: "自然回复"
bus:
  buffer_size: 100
decision:
  decision_timeout: 120
tts:
  engine_dir: models/TTS/engines
  voices_dir: models/TTS/voices
`
	if err := os.WriteFile(configPath, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(configDir, "config_template.yaml"), []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	origWd, _ := os.Getwd()
	if err := os.Chdir(tmpDir); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(origWd)
	if err := Init(configPath); err != nil {
		t.Fatalf("Init: %v", err)
	}
	want := filepath.Join(tmpDir, "YaraFlow", "models", "TTS", "engines")
	if got := ResolvePath("models/TTS/engines"); got != want {
		t.Fatalf("ResolvePath = %q, want %q", got, want)
	}
}

// 缺字段只补默认值，已有值（模型池、TTS、语音映射）必须原样保留。
func TestMergeMissingConfigPreservesExistingValues(t *testing.T) {
	dir := t.TempDir()
	templatePath := filepath.Join(dir, "template.yaml")
	configPath := filepath.Join(dir, "config.yaml")
	template := `tts:
  enabled: false
  default_language: zh
  voice_map:
    zh:
      voice: ""
      enabled: false
    ja:
      voice: ""
      enabled: false
  translate_dir: models/translate
local_chat:
  user_name: "用户"
  voice_language: zh
`
	config := `tts:
  enabled: true
  default_language: ja
  voice_map:
    ja:
      voice: my_voice
      enabled: true
local_chat:
  user_name: "阿明"
`
	if err := os.WriteFile(templatePath, []byte(template), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(configPath, []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := mergeMissingConfig(configPath, templatePath); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	tts := doc["tts"].(map[string]any)
	if tts["enabled"] != true {
		t.Fatalf("enabled 被覆盖: %v", tts["enabled"])
	}
	if tts["default_language"] != "ja" {
		t.Fatalf("default_language 被覆盖: %v", tts["default_language"])
	}
	voiceMap := tts["voice_map"].(map[string]any)
	ja := voiceMap["ja"].(map[string]any)
	if ja["voice"] != "my_voice" || ja["enabled"] != true {
		t.Fatalf("ja 音色映射被覆盖: %+v", ja)
	}
	if _, ok := voiceMap["zh"]; !ok {
		t.Fatal("应补齐缺失的 zh 映射")
	}
	if tts["translate_dir"] != "models/translate" {
		t.Fatalf("translate_dir 未补齐: %v", tts["translate_dir"])
	}
	local := doc["local_chat"].(map[string]any)
	if local["user_name"] != "阿明" {
		t.Fatalf("user_name 被覆盖: %v", local["user_name"])
	}
	if local["voice_language"] != "zh" {
		t.Fatalf("voice_language 未补齐: %v", local["voice_language"])
	}
}

// 补全必须保留原有注释、空行、顺序，并且第二次运行完全幂等。
func TestMergeMissingConfigKeepsCommentsAndIsIdempotent(t *testing.T) {
	dir := t.TempDir()
	templatePath := filepath.Join(dir, "template.yaml")
	configPath := filepath.Join(dir, "config.yaml")
	template := `bot:
  nickname: default
  aliases: []
  qq: 0
logger:
  console_level: info
  max_log_days: 30
webui:
  allow_takeover: false
`
	config := `# 顶层注释：机器人
bot:
  nickname: "树" # 行内注释
  # 名字说明（保留）

  qq: 123

logger:
  console_level: debug
  # 日志说明

# 文件末尾注释
`
	if err := os.WriteFile(templatePath, []byte(template), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(configPath, []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := mergeMissingConfig(configPath, templatePath); err != nil {
		t.Fatalf("首次补全: %v", err)
	}
	first, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	out := string(first)

	for _, want := range []string{"aliases: []", "max_log_days: 30", "webui:", "allow_takeover: false"} {
		if !strings.Contains(out, want) {
			t.Fatalf("缺少补全内容 %q:\n%s", want, out)
		}
	}
	if !strings.Contains(out, `nickname: "树" # 行内注释`) {
		t.Fatalf("行内注释被改坏:\n%s", out)
	}
	if before, after := countCommentLines(config), countCommentLines(out); after != before {
		t.Fatalf("注释行数变化 %d -> %d:\n%s", before, after, out)
	}
	if before, after := countBlankLines(config), countBlankLines(out); after != before {
		t.Fatalf("空行数变化 %d -> %d:\n%s", before, after, out)
	}

	var doc map[string]any
	if err := yaml.Unmarshal(first, &doc); err != nil {
		t.Fatalf("补全结果不是合法 YAML: %v\n%s", err, out)
	}
	bot := doc["bot"].(map[string]any)
	if bot["nickname"] != "树" || bot["qq"] != 123 {
		t.Fatalf("原有值被覆盖: %+v", bot)
	}
	logger := doc["logger"].(map[string]any)
	if logger["console_level"] != "debug" || logger["max_log_days"] != 30 {
		t.Fatalf("logger 补全错误（可能串层）: %+v", logger)
	}
	webui := doc["webui"].(map[string]any)
	if webui["allow_takeover"] != false {
		t.Fatalf("webui 补全错误: %+v", webui)
	}

	// 第二次必须幂等：文件内容一字不变。
	if err := mergeMissingConfig(configPath, templatePath); err != nil {
		t.Fatalf("第二次补全: %v", err)
	}
	second, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(second) != out {
		t.Fatalf("第二次补全不是幂等的:\n--- first ---\n%s\n--- second ---\n%s", out, string(second))
	}
	t.Logf("首次补全结果:\n%s", out)
}

// 模板里的锚点/别名无法安全复制，必须跳过并保持结果合法。
func TestMergeMissingConfigSkipsAnchorsAndAliases(t *testing.T) {
	dir := t.TempDir()
	templatePath := filepath.Join(dir, "template.yaml")
	configPath := filepath.Join(dir, "config.yaml")
	template := `base: &base
  x: 1
alias_ref: *base
plain: 2
`
	config := "existing: 1\n"
	if err := os.WriteFile(templatePath, []byte(template), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(configPath, []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := mergeMissingConfig(configPath, templatePath); err != nil {
		t.Fatalf("补全: %v", err)
	}
	raw, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("补全结果不是合法 YAML: %v\n%s", err, raw)
	}
	if _, ok := doc["base"]; ok {
		t.Fatalf("锚点键不应被合并:\n%s", raw)
	}
	if _, ok := doc["alias_ref"]; ok {
		t.Fatalf("别名键不应被合并:\n%s", raw)
	}
	if doc["plain"] != 2 || doc["existing"] != 1 {
		t.Fatalf("现有值或普通键补全错误: %+v", doc)
	}
}

func countCommentLines(raw string) int {
	n := 0
	for _, line := range strings.Split(raw, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			n++
		}
	}
	return n
}

func countBlankLines(raw string) int {
	n := 0
	for _, line := range strings.Split(raw, "\n") {
		if strings.TrimSpace(line) == "" {
			n++
		}
	}
	return n
}
