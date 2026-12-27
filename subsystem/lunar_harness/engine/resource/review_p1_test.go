package resource

// review_p1_test.go P1 句柄整改回归：原地用户实体保护、内容变化派生元数据失效重建、登记错误透传。

import (
	"os"
	"path/filepath"
	"testing"
)

// TestAdmitInPlaceDuplicateKeepsUserFile 库内既有路径作为入库来源时内容重复也不得删除用户文件
func TestAdmitInPlaceDuplicateKeepsUserFile(t *testing.T) {
	tmp := setupArchiveTest(t)
	first, err := Admit(AdmitInput{SourceKind: SourceKindBytes, Data: []byte("同一份正文"), Name: "first.md"})
	if err != nil {
		t.Fatalf("首次入库失败: %v", err)
	}
	rel := "documents/user-dup.md"
	abs := filepath.Join(tmp, filepath.FromSlash(rel))
	if err := os.WriteFile(abs, []byte("同一份正文"), 0o644); err != nil {
		t.Fatalf("写入用户文件失败: %v", err)
	}
	second, err := Admit(AdmitInput{SourceKind: SourceKindPath, Source: rel, Name: "user-dup.md"})
	if err != nil {
		t.Fatalf("原地实体入库失败: %v", err)
	}
	if !fileExists(abs) {
		t.Fatalf("原地用户文件被判重删除: %s", rel)
	}
	if second.Handle == "" || second.Handle == first.Handle {
		t.Fatalf("保留的用户文件应持有独立句柄: first=%s second=%s", first.Handle, second.Handle)
	}
	if second.BlobPath != rel {
		t.Errorf("返回路径应指向保留的用户文件: %s", second.BlobPath)
	}
}

// TestRefreshResourceContentRebuildsDerivedMetadata 文件指纹变化时清理旧解析文本并重建段落/尺寸等派生元数据
func TestRefreshResourceContentRebuildsDerivedMetadata(t *testing.T) {
	tmp := setupArchiveTest(t)
	res, err := Admit(AdmitInput{SourceKind: SourceKindBytes, Data: []byte("# 一\n正文\n"), Name: "doc.md"})
	if err != nil {
		t.Fatalf("入库文档失败: %v", err)
	}
	if err := SetDescription(res.ID, "旧摘要", DescriptionSourceManual); err != nil {
		t.Fatalf("写入摘要失败: %v", err)
	}
	before, found := archiveDB.GetResourceByID(res.ID)
	if !found || before.ParsedAt == 0 {
		t.Fatalf("写入摘要后应有解析时间: %+v", before)
	}
	if before.SectionCount != 1 {
		t.Fatalf("初始段落数应为 1，实际 %d", before.SectionCount)
	}

	abs := filepath.Join(tmp, filepath.FromSlash(res.BlobPath))
	body := []byte("# A\n\n# B\n")
	if err := os.WriteFile(abs, body, 0o644); err != nil {
		t.Fatalf("改写文档失败: %v", err)
	}
	hash, size, err := fileSHA16(abs)
	if err != nil {
		t.Fatalf("计算新哈希失败: %v", err)
	}
	if err := archiveDB.RefreshResourceContent(res.ID, "doc.md", ".md", "text/markdown", hash, size); err != nil {
		t.Fatalf("刷新内容失败: %v", err)
	}
	after, found := archiveDB.GetResourceByID(res.ID)
	if !found {
		t.Fatal("资源应仍存在")
	}
	if after.ParseText != "" || after.ParseState != ParseNone {
		t.Fatalf("指纹变化应清空旧理解: text=%q state=%q", after.ParseText, after.ParseState)
	}
	if after.ParsedAt != 0 {
		t.Errorf("指纹变化后解析时间应归零，实际 %d", after.ParsedAt)
	}
	if after.SectionCount != 2 {
		t.Errorf("应按新内容重建 2 个段落，实际 %d", after.SectionCount)
	}
	sections, err := archiveDB.ListSections(res.ID)
	if err != nil {
		t.Fatalf("读取段落失败: %v", err)
	}
	if len(sections) != 2 || sections[0].Title != "A" || sections[1].Title != "B" {
		t.Errorf("段落内容未重建: %+v", sections)
	}
}

// TestRegisterAbsPathPropagatesError 登记失败必须透传错误（不再吞成 nil 让调用方误以为成功）
func TestRegisterAbsPathPropagatesError(t *testing.T) {
	tmp := setupArchiveTest(t)
	missing := filepath.Join(tmp, "documents", "missing.md")
	if rel, handle, err := RegisterAbsPath(missing); err == nil || handle != "" || rel != "documents/missing.md" {
		t.Fatalf("缺失实体应返回错误: rel=%q handle=%q err=%v", rel, handle, err)
	}
	if err := os.WriteFile(filepath.Join(tmp, "documents", "bad.md"), []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := RegisterPath("documents/bad.md"); err != nil {
		t.Fatalf("正常登记不应失败: %v", err)
	}
}

// TestNormalizeURLAnyOriginFileRead LAN / 反代 / 访客端 origin 的本地读取地址统一归一为相对路由
func TestNormalizeURLAnyOriginFileRead(t *testing.T) {
	want := "/file/read/multimedia/a.png"
	for _, raw := range []string{
		"http://127.0.0.1:8080/file/read/multimedia/a.png",
		"https://192.168.1.20:8443/file/read/multimedia/a.png",
		"https://visitor.example.com/file/read/multimedia/a.png?x=1#frag",
	} {
		if got := NormalizeURL(raw); got != want {
			t.Errorf("NormalizeURL(%q) = %q，期望 %q", raw, got, want)
		}
	}
}

// TestSectionsEmptyAndLineRange 空文本不产生空段落；标题节包含标题行本身
func TestSectionsEmptyAndLineRange(t *testing.T) {
	if drafts := ParseMarkdownSections(""); len(drafts) != 0 {
		t.Fatalf("空文本应返回空段落: %+v", drafts)
	}
	drafts := ParseMarkdownSections("# A\nbody\n\n# B\ntail")
	if len(drafts) != 2 {
		t.Fatalf("应解析 2 个标题段落，实际 %d", len(drafts))
	}
	if drafts[0].LineStart != 1 || drafts[0].LineEnd != 3 || drafts[0].Title != "A" {
		t.Errorf("首段行范围应含标题行 1..3: %+v", drafts[0])
	}
	if drafts[1].LineStart != 4 || drafts[1].LineEnd != 5 || drafts[1].Path != "B" {
		t.Errorf("次段行范围/层级路径不符: %+v", drafts[1])
	}
	nested := ParseMarkdownSections("# A\n## B\nbody")
	if len(nested) != 2 || nested[1].Path != "A / B" {
		t.Errorf("多级标题层级路径应为 A / B: %+v", nested)
	}
}
