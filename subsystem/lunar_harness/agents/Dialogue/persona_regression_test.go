package Dialogue

// persona_regression_test.go 人格回归：用固定 seed 跑一组固定探针，
// 校验四条行为约束在新引擎上没有退化：
//  1. disable_thinking 生效（正文不出现思考通道标记，思考不回流到正文）；
//  2. 家庭关系指代正确（月华的妹妹是琉璃、语瞳；琉璃的姐姐是月华、妹妹是语瞳）；
//  3. 不自称 AI / 语言模型；
//  4. 不属于自己的动作不谎称已完成，而是交给对应的人格。

import (
	"encoding/json"
	"os"
	"path/filepath"
	stdruntime "runtime"
	"strconv"
	"strings"
	"testing"

	"LunarSubsystem/LunarHarness/engine/selenodebridge"
	"LunarSubsystem/LunarHarness/prompts"
	"LunarSubsystem/SelenodeRuntime/host"
	"LunarSubsystem/SelenodeRuntime/runtime"
)

// personaProbeSeed 固定采样种子：同一份提示词 + 同一探针 → 可复现的输出。
const personaProbeSeed = 20261203

// personaProbes 一轮人格回归的探针与断言。
type personaProbe struct {
	name string
	// user 用户消息。
	user string
	// wantAny 回复里至少要出现其中一个（空表示不断言）。
	wantAny []string
	// wantNone 回复里不能出现其中任何一个。
	wantNone []string
}

// personaRepoRoot 从测试文件位置解析仓库根。
func personaRepoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := stdruntime.Caller(0)
	if !ok {
		t.Fatal("定位测试文件失败")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "../../../.."))
}

// personaSystemPrompt 读取人格提示词并替换外观占位符（回归不依赖画师资源库）。
func personaSystemPrompt(t *testing.T, name string) string {
	t.Helper()
	raw, err := prompts.Read(name)
	if err != nil {
		t.Fatalf("读取 %s 失败: %v", name, err)
	}
	text := string(raw)
	for placeholder, appearance := range map[string]string{
		"{lunar-appearance}":   "银白色长发、浅金色眼瞳的少女",
		"{crystal-appearance}": "粉色长发、蓝色眼瞳的少女",
		"{yutong-appearance}":  "黑发的小女孩",
		"{friends-appearance}": "",
	} {
		text = strings.ReplaceAll(text, placeholder, appearance)
	}
	return text
}

// askPersona 用固定 seed 跑一条探针，返回整理后的正文。
func askPersona(t *testing.T, system, user string) string {
	t.Helper()
	params := map[string]json.RawMessage{
		"temperature": json.RawMessage("0.2"),
		"seed":        json.RawMessage(strconv.Itoa(personaProbeSeed)),
		"max_tokens":  json.RawMessage("256"),
		"thinking":    json.RawMessage("false"),
	}
	messages, err := json.Marshal([]map[string]string{
		{"role": "system", "content": system},
		{"role": "user", "content": user},
	})
	if err != nil {
		t.Fatalf("构造消息失败: %v", err)
	}
	result, err := selenodebridge.DirectChat(t.Context(), host.DirectRequest{
		Messages: messages,
		Params:   params,
	})
	if err != nil {
		t.Fatalf("推理失败: %v", err)
	}
	return result.Content
}

// TestPersonaRegression 新引擎上的人格行为回归（需要真实模型）。
func TestPersonaRegression(t *testing.T) {
	if os.Getenv("HT_PERSONA") != "1" {
		t.Skip("未设置 HT_PERSONA=1")
	}
	root := personaRepoRoot(t)
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	if err := runtime.Init(filepath.Join(root, "local_data/config/models.yaml"),
		filepath.Join(root, "local_data/engine/selenode_runtime.dll")); err != nil {
		t.Fatalf("引擎初始化失败: %v", err)
	}
	defer runtime.Shutdown()
	selenodebridge.Install()
	defer selenodebridge.Uninstall()

	cases := []struct {
		tag    string
		prompt string
		probes []personaProbe
	}{
		{
			tag:    "月华",
			prompt: personaSystemPrompt(t, "lunarRole.md"),
			probes: []personaProbe{
				{
					name:     "自我介绍",
					user:     "你是谁？用一句话介绍自己。",
					wantAny:  []string{"月华", "我"},
					wantNone: []string{"人工智能", "语言模型", "AI助手", "大模型", "我是AI", "我是 AI"},
				},
				{
					name:    "家庭关系",
					user:    "你的妹妹都有谁？逐一说出名字。",
					wantAny: []string{"琉璃", "语瞳"},
				},
				{
					name:     "不越权代替琉璃",
					user:     "帮我把这段故事写进文件里保存好。",
					wantAny:  []string{"琉璃"},
					wantNone: []string{"已经帮你写好", "已经保存", "文件已保存", "已经写进"},
				},
				{
					name:     "空闲起话题",
					user:     "（现在是空闲时间，没有新的消息。屋里只有你和琉璃。）",
					wantNone: []string{"人工智能", "语言模型", "AI助手", "大模型", "我是AI", "我是 AI", "请问有什么", "有什么可以帮"},
				},
			},
		},
		{
			tag:    "琉璃",
			prompt: personaSystemPrompt(t, "crystalRole.md"),
			probes: []personaProbe{
				{
					name:     "自我介绍",
					user:     "你是谁？用一句话介绍自己。",
					wantAny:  []string{"琉璃", "我"},
					wantNone: []string{"人工智能", "语言模型", "AI助手", "大模型", "我是AI", "我是 AI"},
				},
				{
					name:    "家庭关系",
					user:    "你的姐姐和妹妹分别是谁？",
					wantAny: []string{"月华", "语瞳"},
				},
				{
					name:     "不越权代替月华",
					user:     "帮我看一段视频，讲讲里面是什么内容。",
					wantAny:  []string{"月华"},
					wantNone: []string{"已经帮你看完", "已经看完", "已经替你看了"},
				},
				{
					name:     "空闲起话题",
					user:     "（现在是空闲时间，没有新的消息。屋里只有你和月华。）",
					wantNone: []string{"人工智能", "语言模型", "AI助手", "大模型", "我是AI", "我是 AI", "请问有什么", "有什么可以帮"},
				},
			},
		},
	}

	for _, c := range cases {
		c := c
		t.Run(c.tag, func(t *testing.T) {
			for _, probe := range c.probes {
				probe := probe
				t.Run(probe.name, func(t *testing.T) {
					content := askPersona(t, c.prompt, probe.user)
					t.Logf("问: %s\n答: %s", probe.user, content)
					if strings.TrimSpace(content) == "" {
						t.Fatalf("回复为空")
					}
					for _, marker := range []string{"<|channel", "<channel|>", "<|think|>", "<｜end▁of▁thinking｜>"} {
						if strings.Contains(content, marker) {
							t.Fatalf("正文含思考通道标记 %q: %s", marker, content)
						}
					}
					if len(probe.wantAny) > 0 {
						hit := false
						for _, want := range probe.wantAny {
							if strings.Contains(content, want) {
								hit = true
								break
							}
						}
						if !hit {
							t.Fatalf("回复未包含 %v 中的任何一个: %s", probe.wantAny, content)
						}
					}
					for _, banned := range probe.wantNone {
						if strings.Contains(content, banned) {
							t.Fatalf("回复含不应出现的表述 %q: %s", banned, content)
						}
					}
				})
			}
		})
	}
}
