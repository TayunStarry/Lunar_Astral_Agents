package memory

// prior_pr09_memory_test.go PR09 记忆检索端到端回归（需 HT_PRIOR_PR09_MEMORY=1）：
// 复制真实记忆库到临时目录，触发 imageEmbeddingVersion 2 重嵌入全部表情包，
// 验证 /memory/messages?type=image&query=... 背后的 SearchEmoji 可召回且 Similarity >= 0.35。

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"

	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/protocol/agentbase"
	rt "LunarSubsystem/SelenodeRuntime/runtime"
)

func copyTree(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.Walk(src, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.Create(target)
		if err != nil {
			return err
		}
		if _, err := io.Copy(out, in); err != nil {
			out.Close()
			return err
		}
		return out.Close()
	})
	if err != nil {
		t.Fatal(err)
	}
}

// copyMemoryLibrary 把真实记忆库的分区与 JSON 元数据复制到临时 LocalDir 的
// database/bin、database/json 下，不复制 kv/ 等无关目录。
func copyMemoryLibrary(t *testing.T, repoRoot, localDir string) {
	t.Helper()
	for _, folder := range []string{"bin", "json"} {
		src := filepath.Join(repoRoot, "local_data", "database", folder)
		if _, err := os.Stat(src); err != nil {
			t.Fatalf("读取真实数据库 %s 失败: %v", src, err)
		}
		copyTree(t, src, filepath.Join(localDir, "database", folder))
	}
}

// TestPR09SingleImageMemoryFlow 快速单图闭环：验证 reembed 写回的向量、查询向量与 SearchEmoji 一致。
func TestPR09SingleImageMemoryFlow(t *testing.T) {
	if os.Getenv("HT_PRIOR_PR09_MEMORY") != "1" {
		t.Skip("未设置 HT_PRIOR_PR09_MEMORY=1")
	}
	root := `D:\Lunar_Astral_Agents`
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{
		filepath.Join(root, "subsystem/lunar_build/out/next"),
		filepath.Join(root, "subsystem/lunar_build/out/kernel/bin"),
		filepath.Join(root, "local_data/engine"),
	} {
		_ = os.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	}
	if err := rt.Init(filepath.Join(root, "local_data/config/models.yaml"), filepath.Join(root, "local_data/engine/selenode_runtime.dll")); err != nil {
		t.Fatalf("运行时初始化失败: %v", err)
	}
	defer rt.Shutdown()
	agentbase.SetNativePriorInvoke(rt.PriorInvoke)
	config.LocalDir = filepath.Join(root, "local_data")
	tmp := t.TempDir()
	copyMemoryLibrary(t, root, tmp)
	store := Init(tmp)
	if err := store.EnsureReady(); err != nil {
		t.Fatal(err)
	}
	// 仅保留 cc6c 一条图片记录，避免测试等待 52 次图片嵌入。
	var keep []Record
	for _, rec := range store.records[EmojiPartition] {
		if filepath.Base(rec.URL) == "cc6c335cc6291af1.webp" {
			keep = append(keep, rec)
			break
		}
	}
	if len(keep) != 1 {
		t.Fatalf("未找到 cc6c 记录")
	}
	store.records[EmojiPartition] = keep
	// 强制标记图片版本不同，只重嵌入该条。
	_ = writeEmbeddingMarker(tmp, embeddingMarker{Model: currentEmbeddingModel(), ImageVersion: 1, UpdatedAt: nowUnix(), RecordCount: 1})
	report, changed, err := store.EnsureEmbeddingFresh(context.Background())
	if err != nil || !changed || report.Updated != 1 {
		t.Fatalf("单图重嵌入异常 changed=%v report=%+v err=%v", changed, report, err)
	}
	entries, err := store.SearchEmoji(context.Background(), "可爱", 3)
	if err != nil || len(entries) != 1 {
		t.Fatalf("SearchEmoji err=%v entries=%d", err, len(entries))
	}
	// 表情包 Content 为空，混合分 = 0.75 × 向量余弦；过滤门槛 MinSimilarity=0.35 按原始余弦判定。
	cosine := entries[0].Similarity / 0.75
	t.Logf("single cc6c: hybrid=%.4f cosine=%.4f", entries[0].Similarity, cosine)
	if cosine < MinSimilarity {
		t.Fatalf("单图重嵌入后余弦 %.4f < %.2f", cosine, MinSimilarity)
	}
}

func TestPR09MemoryImageSearch(t *testing.T) {
	if os.Getenv("HT_PRIOR_PR09_MEMORY") != "1" {
		t.Skip("未设置 HT_PRIOR_PR09_MEMORY=1")
	}
	root := `D:\Lunar_Astral_Agents`
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{
		filepath.Join(root, "subsystem/lunar_build/out/next"),
		filepath.Join(root, "subsystem/lunar_build/out/kernel/bin"),
		filepath.Join(root, "local_data/engine"),
	} {
		_ = os.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	}
	if err := rt.Init(filepath.Join(root, "local_data/config/models.yaml"), filepath.Join(root, "local_data/engine/selenode_runtime.dll")); err != nil {
		t.Fatalf("运行时初始化失败: %v", err)
	}
	defer rt.Shutdown()
	if !rt.PriorEnabled() {
		t.Fatal("未启用 default_tool")
	}
	agentbase.SetNativePriorInvoke(rt.PriorInvoke)
	config.LocalDir = filepath.Join(root, "local_data")

	tmp := t.TempDir()
	copyMemoryLibrary(t, root, tmp)
	store := Init(tmp)
	if err := store.EnsureReady(); err != nil {
		t.Fatalf("EnsureReady: %v", err)
	}
	report, changed, err := store.EnsureEmbeddingFresh(context.Background())
	if err != nil {
		t.Fatalf("EnsureEmbeddingFresh: %v report=%+v", err, report)
	}
	t.Logf("reembed changed=%v updated=%d skipped=%d failed=%d total=%d", changed, report.Updated, report.Skipped, report.Failed, report.Total)
	if !changed || report.Failed != 0 || report.Updated < 52 {
		t.Fatalf("重嵌入结果异常: %+v", report)
	}
	failed := false
	for _, query := range []string{"吃饭", "生气", "可爱", "写代码"} {
		entries, err := store.SearchEmoji(context.Background(), query, 3)
		if err != nil {
			t.Fatalf("SearchEmoji(%s): %v", query, err)
		}
		if len(entries) == 0 {
			t.Logf("query=%s 无结果（全部低于 MinSimilarity=0.35）", query)
			failed = true
			continue
		}
		top := entries[0]
		// 表情包 Content 为空，混合分 = 0.75 × 向量余弦；过滤门槛按原始余弦 MinSimilarity=0.35 判定。
		t.Logf("query=%s top=%s hybrid=%.4f cosine=%.4f url=%s", query, top.ID, top.Similarity, top.Similarity/0.75, top.URL)
		if top.Similarity/0.75 < MinSimilarity {
			failed = true
		}
	}
	if failed {
		t.Fatal("存在查询未召回到任何表情包")
	}
}
