package psyche

import (
	"strings"
	"testing"
)

func TestLoadSkillHintMatchesTriggers(t *testing.T) {
	box := NewSandbox(t.TempDir(), 10, true)
	files := map[string]string{
		"office/skills/go-cli/SKILL.md": `---
name: go-cli
triggers: go, 命令行, cli
---
先看 go.mod，再用 outline_file 找 main；改完用 go test ./... 验证。`,
		"office/skills/node-script/SKILL.md": `---
name: node-script
triggers: node, js, 脚本
---
用 node --test 跑测试；语法用 node --check；先读再改。`,
	}
	for rel, content := range files {
		if _, _, err := box.WriteText(rel, content, false); err != nil {
			t.Fatal(err)
		}
	}
	r := &WorkRunner{box: box}
	got := r.loadSkillHint("写一个 go 命令行小工具")
	if !strings.Contains(got, "go-cli") || strings.Contains(got, "node-script") {
		t.Fatalf("应只命中 go-cli:\n%s", got)
	}
	if !strings.Contains(got, "go test") {
		t.Fatalf("应带上经验正文:\n%s", got)
	}
	if got := r.loadSkillHint("整理一下群聊记录"); got != "" {
		t.Fatalf("没有触发词时不该塞经验，got %q", got)
	}
}

func TestParseSkillDocFrontmatter(t *testing.T) {
	doc := parseSkillDoc("---\nname: x\ntriggers: [a, b, \"c\"]\n---\n正文")
	if doc.Name != "x" || len(doc.Triggers) != 3 || doc.Body != "正文" {
		t.Fatalf("frontmatter 解析不对: %+v", doc)
	}
}
