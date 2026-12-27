package resource

// description_test.go 统一描述层验收：唯一写入入口、截断、来源记录、失败屏蔽与 TTL 口径。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestSetDescriptionNormalizesAndProtects 空文本拒绝、超长统一截断、来源记录、失败状态屏蔽旧描述。
func TestSetDescriptionNormalizesAndProtects(t *testing.T) {
	setupArchiveTest(t)
	res, err := AdmitURL(URLAdmitInput{URL: "https://example.com/desc", KindHint: KindURL})
	if err != nil {
		t.Fatalf("登记链接失败: %v", err)
	}
	if err := SetDescription(res.ID, "   ", DescriptionSourceVisionImage); err == nil {
		t.Fatal("空描述应被拒绝写入")
	}
	if got, ok := Lookup(res.Handle); !ok || DescriptionOf(got) != "" {
		t.Fatalf("空描述不得入库，got=%+v ok=%v", got, ok)
	}
	long := strings.Repeat("字", DescriptionMaxRunes+50)
	if err := SetDescription(res.ID, long, DescriptionSourceVisionImage); err != nil {
		t.Fatalf("写入长描述失败: %v", err)
	}
	got, ok := Lookup(res.Handle)
	if !ok {
		t.Fatal("资源应仍存在")
	}
	if runes := []rune(DescriptionOf(got)); len(runes) != DescriptionMaxRunes {
		t.Fatalf("超长描述应统一截断到 %d 字，实际 %d", DescriptionMaxRunes, len(runes))
	}
	if got.ParseSource != DescriptionSourceVisionImage || got.Summary != DescriptionOf(got) {
		t.Fatalf("来源或统一摘要视图异常: source=%q summary=%q", got.ParseSource, got.Summary)
	}
	// 失败状态只屏蔽旧描述，不删除文本；再次成功写入应恢复可用并更新来源
	if err := MarkDescriptionFailed(res.ID); err != nil {
		t.Fatalf("标记失败状态失败: %v", err)
	}
	failed, _ := Lookup(res.Handle)
	if DescriptionOf(failed) != "" || failed.Summary != "" {
		t.Fatalf("失败状态不得对外暴露描述: desc=%q summary=%q", DescriptionOf(failed), failed.Summary)
	}
	if err := SetDescription(res.ID, "恢复后的描述", DescriptionSourceWeb); err != nil {
		t.Fatalf("恢复写入失败: %v", err)
	}
	recovered, _ := Lookup(res.Handle)
	if DescriptionOf(recovered) != "恢复后的描述" || recovered.ParseSource != DescriptionSourceWeb {
		t.Fatalf("恢复后描述或来源异常: desc=%q source=%q", DescriptionOf(recovered), recovered.ParseSource)
	}
}

// TestSetDescriptionTTLAndSummaryView 过期描述不再对外可见，重新写入后恢复并续期。
func TestSetDescriptionTTLAndSummaryView(t *testing.T) {
	setupArchiveTest(t)
	res, err := AdmitURL(URLAdmitInput{URL: "https://example.com/ttl", KindHint: KindURL})
	if err != nil {
		t.Fatalf("登记链接失败: %v", err)
	}
	if err := SetDescription(res.ID, "网页正文", DescriptionSourceWeb); err != nil {
		t.Fatalf("写入描述失败: %v", err)
	}
	old := time.Now().Add(-8 * 24 * time.Hour).Unix()
	if _, err := archiveDB.db.Exec(`UPDATE url_master SET parsed_at = ? WHERE id = ?`, old, res.ID); err != nil {
		t.Fatalf("回填 parsed_at 失败: %v", err)
	}
	expired, _ := Lookup(res.Handle)
	if DescriptionOf(expired) != "" || expired.Summary != "" {
		t.Fatalf("过期描述不得对外暴露: desc=%q summary=%q", DescriptionOf(expired), expired.Summary)
	}
	if err := SetDescription(res.ID, "重新读取的正文", DescriptionSourceWeb); err != nil {
		t.Fatalf("重新写入失败: %v", err)
	}
	fresh, _ := Lookup(res.Handle)
	if DescriptionOf(fresh) != "重新读取的正文" || fresh.Summary != "重新读取的正文" {
		t.Fatalf("重新写入后描述应可用: desc=%q summary=%q", DescriptionOf(fresh), fresh.Summary)
	}
	if fresh.ParsedAt <= old {
		t.Fatalf("重新写入应更新 parsed_at，got %d", fresh.ParsedAt)
	}
}

// TestSetDescriptionRequiresExistingID 不存在的资源 ID 必须报错，不再静默成功。
func TestSetDescriptionRequiresExistingID(t *testing.T) {
	setupArchiveTest(t)
	if err := SetDescription(999999, "不存在", DescriptionSourceManual); err == nil {
		t.Fatal("不存在的资源 ID 应返回错误")
	}
	if err := MarkDescriptionFailed(999999); err == nil {
		t.Fatal("不存在的资源 ID 标记失败应返回错误")
	}
}

// TestParsedDescriptionByHashCarriesSource 跨副本复用同时带出原描述来源。
func TestParsedDescriptionByHashCarriesSource(t *testing.T) {
	tmp := setupArchiveTest(t)
	create := func(name string, tail byte) Resource {
		data := []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a, tail}
		rel := "multimedia/" + name
		writeTestBlob(t, tmp, rel, data)
		admitted, err := Admit(AdmitInput{SourceKind: SourceKindPath, Source: rel, Name: name, KindHint: KindImage})
		if err != nil {
			t.Fatalf("登记图片 %s 失败: %v", name, err)
		}
		res, ok := Lookup(admitted.Handle)
		if !ok {
			t.Fatalf("查找图片 %s 失败", name)
		}
		return res
	}
	first := create("first.png", 1)
	second := create("second.png", 2)
	// 构造同内容哈希的两个副本（不同 URL、不同句柄），验证跨哈希读取来源
	if _, err := archiveDB.db.Exec(`UPDATE url_master SET content_hash = 'sharedhash' WHERE id IN (?, ?)`, first.ID, second.ID); err != nil {
		t.Fatalf("回填哈希失败: %v", err)
	}
	if err := SetDescription(first.ID, "一张测试图", DescriptionSourceVisionAnimated); err != nil {
		t.Fatalf("写入描述失败: %v", err)
	}
	text, source := ParsedDescriptionByHash(KindImage, "sharedhash")
	if text != "一张测试图" || source != DescriptionSourceVisionAnimated {
		t.Fatalf("跨哈希复用应带出文本与来源，got text=%q source=%q", text, source)
	}
}

// TestSetResourceContentHashOnlyFillsEmpty 远程源记录回填内容指纹只填首次，不改写已有指纹。
func TestSetResourceContentHashOnlyFillsEmpty(t *testing.T) {
	setupArchiveTest(t)
	res, err := AdmitURL(URLAdmitInput{URL: "https://example.com/media.mp4", KindHint: KindVideo})
	if err != nil {
		t.Fatalf("登记视频失败: %v", err)
	}
	if err := SetResourceContentHash(res.ID, "hash-a"); err != nil {
		t.Fatalf("回填指纹失败: %v", err)
	}
	got, _ := Lookup(res.Handle)
	if got.ContentHash != "hash-a" {
		t.Fatalf("首次回填应写入，got %q", got.ContentHash)
	}
	if err := SetResourceContentHash(res.ID, "hash-b"); err != nil {
		t.Fatalf("重复回填不应报错: %v", err)
	}
	got, _ = Lookup(res.Handle)
	if got.ContentHash != "hash-a" {
		t.Fatalf("已有指纹不应被覆盖，got %q", got.ContentHash)
	}
	if err := SetResourceContentHash(999999, "hash-c"); err == nil {
		t.Fatal("不存在的资源回填指纹应报错")
	}
}

// writeTestBlob 在隔离 LocalDir 写入实体文件。
func writeTestBlob(t *testing.T, root, rel string, data []byte) {
	t.Helper()
	abs := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		t.Fatalf("创建测试目录失败: %v", err)
	}
	if err := os.WriteFile(abs, data, 0o644); err != nil {
		t.Fatalf("写入测试实体失败(%s): %v", rel, err)
	}
}
