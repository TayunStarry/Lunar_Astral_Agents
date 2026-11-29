package prompts

import (
	"strings"
	"testing"
)

// prompts_test.go 验证基础人设只有一份：各链通过 {base-persona} 引用
// lunarRole.md 的「我是谁」段落，且不携带对话场景独有的占位符。

func TestBasePersonaInjectedIntoChains(t *testing.T) {
	consumers := []string{
		"lifeRole.md",
		"storyboardPlanner.md",
		"diaryWrite.md",
	}
	for _, name := range consumers {
		data, err := Read(name)
		if err != nil {
			t.Fatalf("读取 %s 失败: %v", name, err)
		}
		text := string(data)
		if strings.Contains(text, BasePersonaPlaceholder) {
			t.Fatalf("%s 仍残留 %s 占位符", name, BasePersonaPlaceholder)
		}
		if !strings.Contains(text, "俏皮自信") {
			t.Fatalf("%s 未注入基础人设", name)
		}
	}
}

func TestBasePersonaSingleSource(t *testing.T) {
	persona := BasePersona()
	for _, fragment := range []string{"名字：月华", "俏皮自信", "家人"} {
		if !strings.Contains(persona, fragment) {
			t.Fatalf("基础人设缺少 %q: %s", fragment, persona)
		}
	}
	if strings.Contains(persona, "当前位置") {
		t.Fatalf("基础人设不应包含对话场景的当前位置: %s", persona)
	}
}

// TestPersonaSharedInjected 两个人格共用同一份行为约定：{persona-shared} 注入后
// 每节只出现一次，骨架顺序固定，且共享段落里不再出现具体人格的名字。
func TestPersonaSharedInjected(t *testing.T) {
	shared := PersonaShared()
	if strings.TrimSpace(shared) == "" {
		t.Fatal("personaShared.md 为空")
	}
	for _, fragment := range []string{"## 被怎样对待", "## 身份底线", "## 工具通则", "## 回复风格", "## 输出前自检"} {
		if !strings.Contains(shared, fragment) {
			t.Fatalf("共享人格段落缺少 %s", fragment)
		}
	}
	for _, name := range []string{"月华", "琉璃"} {
		if strings.Contains(shared, name) {
			t.Fatalf("共享人格段落不应出现人格名 %s", name)
		}
	}

	order := []string{"## 我是谁", "## 家人样貌", "## 被怎样对待", "## 说话方式（最高优先级）", "## 任务分流", "## 能力边界", "## 资源句柄"}
	for _, name := range []string{"lunarRole.md", "crystalRole.md"} {
		text := mustReadPrompt(t, name)
		for _, placeholder := range []string{BasePersonaPlaceholder, SharedResourcesPlaceholder, PersonaSharedPlaceholder} {
			if strings.Contains(text, placeholder) {
				t.Fatalf("%s 渲染后仍残留占位符 %s", name, placeholder)
			}
		}
		for _, heading := range order[:len(order)-1] {
			if strings.Count(text, heading) != 1 {
				t.Fatalf("%s 的 %s 应恰好出现一次，实际 %d 次", name, heading, strings.Count(text, heading))
			}
		}
		last := -1
		for _, heading := range order {
			idx := strings.Index(text, "\n"+heading)
			if idx < 0 {
				t.Fatalf("%s 缺少 %s", name, heading)
			}
			if idx < last {
				t.Fatalf("%s 的段落顺序不符合骨架：%s", name, heading)
			}
			last = idx
		}
	}
}

// TestSharedResourcesInjected 资源句柄说明只有一份：人格提示词统一引用 sharedResources。
//
// 展开后 `### 记忆与资料` 必须落在 `## 任务分流` 之后（属于任务分支），
// `## 资源句柄` 则是它之后的独立顶级节；共享文件里不掺运行时信息。
func TestSharedResourcesInjected(t *testing.T) {
	for _, name := range []string{"lunarRole.md", "crystalRole.md"} {
		data, err := Read(name)
		if err != nil {
			t.Fatalf("读取 %s 失败: %v", name, err)
		}
		text := string(data)
		if strings.Contains(text, SharedResourcesPlaceholder) {
			t.Fatalf("%s 仍残留 %s 占位符", name, SharedResourcesPlaceholder)
		}
		if strings.Contains(text, "### 记忆检索") {
			t.Fatalf("%s 仍单独列出记忆检索小节", name)
		}
		taskIdx := strings.Index(text, "## 任务分流")
		memoryIdx := strings.Index(text, "### 记忆与资料：`fetch_resources`")
		handleIdx := strings.Index(text, "## 资源句柄")
		if taskIdx < 0 || memoryIdx < taskIdx {
			t.Fatalf("%s 的「### 记忆与资料」不在「## 任务分流」之后", name)
		}
		if handleIdx < memoryIdx {
			t.Fatalf("%s 的「## 资源句柄」不在「### 记忆与资料」之后", name)
		}
		if !strings.Contains(text[memoryIdx:handleIdx], "### 记忆与资料") ||
			strings.Contains(text[memoryIdx:handleIdx], "\n## ") {
			t.Fatalf("%s 的「### 记忆与资料」与「## 资源句柄」之间混入了其它顶级节", name)
		}
	}
	shared := SharedResources()
	for _, fragment := range []string{"只查长期记忆时用 `memory`", "文件返回原文", "按路径查询时", "月华专属"} {
		if !strings.Contains(shared, fragment) {
			t.Fatalf("共享片段缺少 %q", fragment)
		}
	}
	if strings.Contains(shared, "当前位置") || strings.Contains(shared, "现在的时间") {
		t.Fatalf("运行时信息不应写进共享提示词文件: %s", shared)
	}
}

// TestViewerPromptsStructure 观影链提示词统一用 # 标题与 ## 分节，并保留工具与占位符约定。
//
// 只钉结构与关键标记，不钉具体措辞。
func TestViewerPromptsStructure(t *testing.T) {
	all := []string{
		"viewerRemark.md",
		"viewerCriticInbox.md",
		"viewerCriticMemory.md",
		"viewerShareDynamic.md",
		"viewerShareComment.md",
		"viewerScreeningImpress.md",
		"viewerScreeningQuick.md",
		"viewerScreeningDirect.md",
		"viewerScreeningKeywords.md",
		"viewerCensorReview.md",
	}
	for _, name := range all {
		text := mustReadPrompt(t, name)
		if !strings.HasPrefix(text, "# ") || !strings.Contains(text, "## ") {
			t.Fatalf("%s 应使用 # 标题与 ## 分节", name)
		}
	}

	tools := map[string]string{
		"viewerRemark.md":           "submit_remark",
		"viewerScreeningImpress.md": "submit_impression",
		"viewerCensorReview.md":     "submit_review",
	}
	for name, tool := range tools {
		if !strings.Contains(mustReadPrompt(t, name), tool) {
			t.Fatalf("%s 缺少工具约定 %s", name, tool)
		}
	}

	inbox := mustReadPrompt(t, "viewerCriticInbox.md")
	if strings.Count(inbox, "{scene}") != 1 {
		t.Fatalf("viewerCriticInbox.md 必须恰好包含一个 {scene}，实际 %d", strings.Count(inbox, "{scene}"))
	}

	keywords := mustReadPrompt(t, "viewerScreeningKeywords.md")
	for _, placeholder := range []string{"{defaultsLine}{moodLine}", "{memory}"} {
		if !strings.Contains(keywords, placeholder) {
			t.Fatalf("viewerScreeningKeywords.md 缺少占位符 %s", placeholder)
		}
	}
}

// TestMusicianPromptStructure 音乐创作提示词必须区分 mv / song / instrumental 三种形态。
func TestMusicianPromptStructure(t *testing.T) {
	text := mustReadPrompt(t, "musicianRole.md")
	if !strings.HasPrefix(text, "# ") || !strings.Contains(text, "## ") {
		t.Fatal("musicianRole.md 应使用 # 标题与 ## 分节")
	}
	for _, field := range []string{"`mode`", "`caption`", "`lyrics`", "`shots`", "`line`"} {
		if !strings.Contains(text, field) {
			t.Fatalf("musicianRole.md 缺少字段 %s", field)
		}
	}
	for _, mode := range []string{"`mv`", "`song`", "`instrumental`"} {
		if !strings.Contains(text, mode) {
			t.Fatalf("musicianRole.md 缺少形态 %s", mode)
		}
	}
	if !strings.Contains(text, "必须传空数组") {
		t.Fatal("musicianRole.md 应说明非 MV 形态不产出分镜")
	}
}

// mustReadPrompt 读取提示词，失败即终止测试。
func mustReadPrompt(t *testing.T, name string) string {
	t.Helper()
	data, err := Read(name)
	if err != nil {
		t.Fatalf("读取 %s 失败: %v", name, err)
	}
	return string(data)
}
