package psyche

import (
	"fmt"
	"strings"
	"testing"
)

func writeCodeFixtures(t *testing.T, box *Sandbox) {
	t.Helper()
	files := map[string]string{
		"life/notes/lib.go": `package notes

const Version = "1.0"

type Person struct {
	Name string
}

func Add(a, b int) int {
	return a + b
}
`,
		"life/notes/main.go": `package notes

func main() {
	_ = Person{Name: "x"}
	_ = Add(1, 2)
}
`,
		"life/notes/app.js": `export function greet(name) {
  return "hi " + name
}
const answer = greet("x")
`,
		"life/downloads/big.go": `package downloads
func Big() {}
`,
		"office/tmp/skip.go": `package tmp
func Skipped() {}
`,
	}
	for rel, content := range files {
		if _, _, err := box.WriteText(rel, content, false); err != nil {
			t.Fatalf("写入 %s 失败: %v", rel, err)
		}
	}
}

func TestOutlineGoSymbols(t *testing.T) {
	box := NewSandbox(t.TempDir(), 10, true)
	writeCodeFixtures(t, box)
	r := &WorkRunner{}
	out, ok := r.execOutlineFile(box, "life/notes/lib.go")
	if !ok {
		t.Fatalf("outline 失败: %s", out)
	}
	for _, want := range []string{"func", "Add", "Person", "Version"} {
		if !strings.Contains(out, want) {
			t.Fatalf("大纲缺少 %q:\n%s", want, out)
		}
	}
}

func TestFindSymbolAndReferences(t *testing.T) {
	box := NewSandbox(t.TempDir(), 10, true)
	writeCodeFixtures(t, box)
	r := &WorkRunner{}

	out, ok := r.execFindSymbol(box, "Add", "")
	if !ok || !strings.Contains(out, "life/notes/lib.go") || !strings.Contains(out, "Add") {
		t.Fatalf("find_symbol 没找到 Add:\n%s", out)
	}
	if strings.Contains(out, "life/downloads/big.go") || strings.Contains(out, "office/tmp/skip.go") {
		t.Fatalf("索引不该包含下载/临时目录:\n%s", out)
	}

	refs, ok := r.execFindReferences(box, "Add", "", 20)
	if !ok {
		t.Fatalf("find_references 失败: %s", refs)
	}
	if !strings.Contains(refs, "life/notes/lib.go") || !strings.Contains(refs, "[定义]") {
		t.Fatalf("引用里应标出定义:\n%s", refs)
	}
	if !strings.Contains(refs, "life/notes/main.go") || !strings.Contains(refs, "Add(1, 2)") {
		t.Fatalf("引用里应包含调用点:\n%s", refs)
	}
}

func TestOutlineJS(t *testing.T) {
	box := NewSandbox(t.TempDir(), 10, true)
	writeCodeFixtures(t, box)
	r := &WorkRunner{}

	js, ok := r.execFindSymbol(box, "greet", "")
	if !ok || !strings.Contains(js, "life/notes/app.js") {
		t.Fatalf("JS 函数没识别:\n%s", js)
	}
	if _, ok := r.execFindSymbol(box, "answer", ""); !ok {
		t.Fatal("JS const 没识别")
	}
}

func TestRepoMapRanksReferencedFileFirst(t *testing.T) {
	box := NewSandbox(t.TempDir(), 10, true)
	writeCodeFixtures(t, box)
	r := &WorkRunner{}
	out, ok := r.execOutlineFile(box, "")
	if !ok {
		t.Fatalf("工作区地图失败: %s", out)
	}
	// lib.go 被 main.go 引用（Add），引用图排序后应排在没人引用的文件前面。
	libPos := strings.Index(out, "life/notes/lib.go")
	scriptPos := strings.Index(out, "life/notes/app.js")
	if libPos < 0 || scriptPos < 0 {
		t.Fatalf("地图缺少文件:\n%s", out)
	}
	if libPos > scriptPos {
		t.Fatalf("被引用的 lib.go 应排在前面:\n%s", out)
	}
}

func TestRepoMapRespectsBudget(t *testing.T) {
	box := NewSandbox(t.TempDir(), 10, true)
	for i := 0; i < 80; i++ {
		rel := fmt.Sprintf("life/notes/mod%02d.js", i)
		content := fmt.Sprintf("function feature_%02d_long_name() {\n  return %d\n}\n", i, i)
		if _, _, err := box.WriteText(rel, content, false); err != nil {
			t.Fatalf("写入 %s 失败: %v", rel, err)
		}
	}
	r := &WorkRunner{}
	out, ok := r.execOutlineFile(box, "")
	if !ok {
		t.Fatalf("工作区地图失败: %s", out)
	}
	if n := len([]rune(out)); n > repoMapBudgetRunes+200 {
		t.Fatalf("地图应受预算限制，实际 %d 行", n)
	}
	if !strings.Contains(out, "还有") {
		t.Fatalf("截断时要告诉模型还有文件:\n%s", out)
	}
}

func TestPlanningMapHintUsesIndex(t *testing.T) {
	box := NewSandbox(t.TempDir(), 10, true)
	writeCodeFixtures(t, box)
	r := &WorkRunner{}
	out := r.planningMapHint(box)
	if !strings.Contains(out, "life/notes/lib.go") {
		t.Fatalf("规划地图应包含真实文件: %s", out)
	}
	if n := len([]rune(out)); n > planningMapRunes+200 {
		t.Fatalf("规划地图应受预算限制，实际 %d 字", n)
	}
	empty := NewSandbox(t.TempDir(), 10, true)
	if got := r.planningMapHint(empty); got != "" {
		t.Fatalf("空工作区不该有地图: %s", got)
	}
}

func TestOutlineWorkspaceMap(t *testing.T) {
	box := NewSandbox(t.TempDir(), 10, true)
	writeCodeFixtures(t, box)
	r := &WorkRunner{}
	out, ok := r.execOutlineFile(box, "")
	if !ok {
		t.Fatalf("工作区地图失败: %s", out)
	}
	for _, want := range []string{"life/notes/lib.go", "life/notes/app.js"} {
		if !strings.Contains(out, want) {
			t.Fatalf("工作区地图缺少 %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "life/downloads/big.go") || strings.Contains(out, "office/tmp/skip.go") {
		t.Fatalf("地图不该包含下载/临时目录:\n%s", out)
	}
}

func TestVerifyArtifactRejectsBrokenCode(t *testing.T) {
	if _, err := lookPath("node.exe", "node"); err != nil {
		t.Skip("机器上没有 Node，跳过语法检查测试")
	}
	box := NewSandbox(t.TempDir(), 10, true)
	if _, _, err := box.WriteText("life/notes/bad.js", "function broken( {\n", false); err != nil {
		t.Fatal(err)
	}
	if err := verifyArtifact(box, "life/notes/bad.js"); err == nil {
		t.Fatal("语法错误的 JS 不该通过验收")
	}
	if _, _, err := box.WriteText("life/notes/ok.js", "function ok() { return 1 }\n", false); err != nil {
		t.Fatal(err)
	}
	if err := verifyArtifact(box, "life/notes/ok.js"); err != nil {
		t.Fatalf("语法正确的 JS 应通过验收: %v", err)
	}
}

func TestReadTextLinesRange(t *testing.T) {
	box := NewSandbox(t.TempDir(), 10, true)
	writeCodeFixtures(t, box)
	out, err := box.ReadTextLinesRange("life/notes/lib.go", 4000, 9, 11)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "func Add") || strings.Contains(out, "package notes") {
		t.Fatalf("只该返回第 9-11 行:\n%s", out)
	}
	if !strings.Contains(out, "9 |") {
		t.Fatalf("应带行号:\n%s", out)
	}
}
