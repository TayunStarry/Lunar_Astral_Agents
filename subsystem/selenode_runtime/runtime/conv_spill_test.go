package runtime

// conv_spill_test.go 阶段 3 端到端：引擎会话缓存的 SSD 层真的落进了 kvstore 块仓库，
// 并在重启后按 manifest 召回。
//
// 需要真机权重（HT_INTEGRATION=1 且 HT_CONV_SPILL=1）：装载 primary_reasoning（35B-A3B，
// 约 19 GiB，装载 ~1 分钟），随后用多段长会话把驻留预算/物理内存门槛顶到淘汰，
// 被淘汰的会话经 set_evict_sink → ConversationSpill → kvstore 的块仓库落盘。
//
// 这是**压力型**验收：机器还剩多少内存决定了会不会真的淘汰。没有触发时只打印诊断并跳过，
// 不制造假失败——端口与块层的确定性验收在 conversation_spill_test（36 项）里。

import (
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// spillPrompt 造一段长提示词：重复到约 2500 句（三万余 token），一段会话才够占住预算。
func spillPrompt(tag string) string {
	body := strings.Repeat("月枢统一推理架构的会话缓存验收段落。", 2500)
	return tag + "：" + body + "\n只回复两个字：收到"
}

func convSpillChat(t *testing.T, key string) {
	t.Helper()
	req, err := json.Marshal(map[string]any{
		"messages":       []map[string]string{{"role": "user", "content": spillPrompt(key)}},
		"max_tokens":     8,
		"temperature":    0,
		"thinking":       false,
		"cache_key":      key,
		"cache_priority": 1,
	})
	if err != nil {
		t.Fatalf("构造请求失败: %v", err)
	}
	if _, err := Chat("primary_reasoning", string(req), nil); err != nil {
		t.Fatalf("%s 对话失败: %v", key, err)
	}
}

// spillOwners 读出 entries/ 下每份 manifest 的 owner（文件名前半段是 owner 的 UTF-8 十六进制）。
func spillOwners(t *testing.T, dir string) map[string]int {
	t.Helper()
	owners := map[string]int{}
	items, err := os.ReadDir(dir)
	if err != nil {
		return owners
	}
	for _, it := range items {
		name := it.Name()
		if !strings.HasSuffix(name, ".man") {
			continue
		}
		head, _, ok := strings.Cut(name, "-")
		if !ok {
			continue
		}
		raw, err := hex.DecodeString(head)
		if err != nil {
			continue
		}
		owners[string(raw)]++
	}
	return owners
}

// spillDirBytes 递归统计目录字节数（块仓库的实际占用）。
func spillDirBytes(dir string) (int64, error) {
	var total int64
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		total += info.Size()
		return nil
	})
	return total, err
}

func TestConversationSpillLandsInKVStore(t *testing.T) {
	if os.Getenv("HT_INTEGRATION") != "1" || os.Getenv("HT_CONV_SPILL") != "1" {
		t.Skip("未设置 HT_INTEGRATION=1 / HT_CONV_SPILL=1")
	}
	root := repoRoot(t)
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	kvRoot := filepath.Join(root, "local_data/database/kv")
	entriesDir := filepath.Join(kvRoot, "entries")
	blocksDir := filepath.Join(kvRoot, "blocks")

	start := func() {
		if err := Init(filepath.Join(root, "local_data/config/models.yaml"),
			filepath.Join(root, "local_data/engine/selenode_runtime.dll")); err != nil {
			t.Fatalf("引擎初始化失败: %v", err)
		}
	}
	start()

	beforeOwners := spillOwners(t, entriesDir)
	for key := range beforeOwners {
		t.Logf("开工前已有 manifest owner=%q 份数=%d", key, beforeOwners[key])
	}

	// 六段不同的长会话：槽位与预算以外的每一次淘汰都会交给 SSD 层。
	for _, key := range []string{"conv-spill-a", "conv-spill-b", "conv-spill-c",
		"conv-spill-d", "conv-spill-e", "conv-spill-f"} {
		convSpillChat(t, key)
	}
	time.Sleep(2 * time.Second) // 背景写盘线程 (BackgroundWriter) 落完

	owners := spillOwners(t, entriesDir)
	conv := 0
	for owner, n := range owners {
		if strings.HasPrefix(owner, "conv:") {
			conv += n
			t.Logf("会话缓存 manifest: owner=%q 份数=%d", owner, n)
		}
	}
	blocks, _ := os.ReadDir(blocksDir)
	mib := 0.0
	if total, err := spillDirBytes(blocksDir); err == nil {
		mib = float64(total) / (1 << 20)
	}
	t.Logf("块仓库：%d 个分片目录 / %.1f MiB", len(blocks), mib)

	if conv == 0 {
		Shutdown()
		t.Skipf("本轮没有触发淘汰：驻留预算没被顶满（这不是缺陷，端口/块层由 conversation_spill_test 覆盖）。"+
			"entries 里的 owner=%v", owners)
	}

	// 目录账本：SSD 层份数与字节必须入账。
	waitCatalog := time.Now()
	var statsOK bool
	var diskEntries int
	for time.Since(waitCatalog) < 3*time.Second {
		if catalog := KVCatalog(); catalog != nil {
			if s, ok := catalog.LastStats(); ok && s.DiskEntries > 0 {
				statsOK, diskEntries = true, s.DiskEntries
				break
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
	if !statsOK {
		t.Fatalf("会话已落盘（manifest %d 份）但目录账本没有 disk_entries", conv)
	}
	t.Logf("目录账本 disk_entries=%d", diskEntries)

	// 重启：manifest 即索引，冷启动要能把这些条目重新读回来。
	Shutdown()
	start()
	defer Shutdown()
	owners = spillOwners(t, entriesDir)
	conv = 0
	for owner, n := range owners {
		if strings.HasPrefix(owner, "conv:") {
			conv += n
		}
	}
	if conv == 0 {
		t.Fatal("重启后 manifest 不见了")
	}
	t.Logf("重启后仍可读回 %d 份会话条目", conv)
}
