package debugsnap

// snapshot_test.go 钉住调试快照的契约：
// 告警全局始终写归档、zip 结构完整、30 分钟窗口内重复/相似告警合并、
// 窗口边界区分归档、新归档冷却限流、智能体上下文汇总有效。

import (
	"archive/zip"
	"encoding/json"
	"io"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/logbuf"
	"LunarSubsystem/LunarHarness/protocol/agentdump"
)

// withTempSnapshotEnv 准备隔离环境：临时 LocalDir、清空限流状态与时钟。
func withTempSnapshotEnv(t *testing.T) string {
	t.Helper()
	root := t.TempDir()

	previousLocal := config.LocalDir
	previousCooldown := snapshotCooldown
	previousNow := nowFunc

	config.LocalDir = root
	snapshotCooldown = defaultCooldown
	lastSnapshotAt.Store(0)
	snapshotBusy.Store(false)
	nowFunc = time.Now

	t.Cleanup(func() {
		config.LocalDir = previousLocal
		snapshotCooldown = previousCooldown
		nowFunc = previousNow
		lastSnapshotAt.Store(0)
		snapshotBusy.Store(false)
	})
	return root
}

// withFakeSources 用假取数实现替换真实数据源（避免依赖日志管线与模型环境）。
func withFakeSources(t *testing.T, fake snapshotSources) {
	t.Helper()
	previous := sources
	sources = fake
	t.Cleanup(func() { sources = previous })
}

// fakeSources 返回一组可计数的假数据源。
func fakeSources(calls *atomic.Int32) snapshotSources {
	return snapshotSources{
		rawLogs: func() string {
			calls.Add(1)
			return "{\"level\":\"WARN\",\"text\":\"synthetic warning\"}\n"
		},
		reasoning: func() (string, error) {
			return "{\"meta\":{\"turn_count\":1},\"turns\":[]}\n", nil
		},
		agents: func() (string, error) {
			return "{\"count\":0,\"agents\":[]}\n", nil
		},
	}
}

// snapshotArchives 列出快照根目录下的全部 zip 归档。
func snapshotArchives(t *testing.T, root string) []string {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(root, "logs", "debug", "*.zip"))
	if err != nil {
		t.Fatalf("扫描快照归档失败: %v", err)
	}
	return matches
}

// readArchive 读取 zip 内全部条目并解析 meta.json。
func readArchive(t *testing.T, path string) (Meta, map[string]string) {
	t.Helper()
	zr, err := zip.OpenReader(path)
	if err != nil {
		t.Fatalf("打开归档失败: %v", err)
	}
	defer zr.Close()
	bodies := make(map[string]string, len(zr.File))
	for _, entry := range zr.File {
		rc, openErr := entry.Open()
		if openErr != nil {
			t.Fatalf("打开条目 %s 失败: %v", entry.Name, openErr)
		}
		body, readErr := io.ReadAll(rc)
		_ = rc.Close()
		if readErr != nil {
			t.Fatalf("读取条目 %s 失败: %v", entry.Name, readErr)
		}
		bodies[entry.Name] = string(body)
	}
	var meta Meta
	raw, ok := bodies[metaFile]
	if !ok {
		t.Fatalf("归档缺少 %s", metaFile)
	}
	if err := json.Unmarshal([]byte(raw), &meta); err != nil {
		t.Fatalf("解析 meta.json 失败: %v", err)
	}
	return meta, bodies
}

func TestHandleAlertWritesArchiveWithoutDeveloperMode(t *testing.T) {
	root := withTempSnapshotEnv(t)
	var calls atomic.Int32
	withFakeSources(t, fakeSources(&calls))

	// 不开启任何"开发者模式"开关，告警快照必须全局生效。
	HandleAlert("WARN", "TestModule", "Sub", "磁盘占用过高")
	snapshotWG.Wait()

	if calls.Load() != 1 {
		t.Fatalf("应执行 1 次取数，实际 %d 次", calls.Load())
	}
	archives := snapshotArchives(t, root)
	if len(archives) != 1 {
		t.Fatalf("应生成 1 个快照归档，实际 %d 个: %v", len(archives), archives)
	}

	meta, bodies := readArchive(t, archives[0])
	for _, name := range []string{rawLogsFile, reasoningFile, agentsFile, metaFile} {
		if _, ok := bodies[name]; !ok {
			t.Fatalf("归档缺少 %s", name)
		}
	}
	if meta.Kind != snapshotKind {
		t.Fatalf("meta.kind 不符: %q", meta.Kind)
	}
	if meta.Level != "WARN" || meta.Module != "TestModule" || meta.Sub != "Sub" {
		t.Fatalf("meta 触发信息不符: %+v", meta)
	}
	if meta.Message != "磁盘占用过高" {
		t.Fatalf("meta.message 不符: %q", meta.Message)
	}
	if meta.Count != 1 || len(meta.Occurrences) != 1 {
		t.Fatalf("首次归档计数应为 1: %+v", meta.Occurrences)
	}
	if meta.Version == "" {
		t.Fatal("meta.version 不应为空")
	}
	if len(meta.Files) != 4 {
		t.Fatalf("meta.files 应列出 4 个文件，实际: %v", meta.Files)
	}
	if _, err := time.Parse(time.RFC3339, meta.TriggeredAt); err != nil {
		t.Fatalf("meta.triggered_at 不是 RFC3339: %q", meta.TriggeredAt)
	}
	if meta.WindowStart == "" || meta.WindowEnd == "" {
		t.Fatalf("meta 应记录 30 分钟窗口边界: %+v", meta)
	}
	if !strings.Contains(bodies[rawLogsFile], "synthetic warning") {
		t.Fatalf("raw-logs.log 内容不符: %s", bodies[rawLogsFile])
	}
}

func TestHandleAlertSkipsInfoLevel(t *testing.T) {
	root := withTempSnapshotEnv(t)
	var calls atomic.Int32
	withFakeSources(t, fakeSources(&calls))

	HandleAlert("INFO", "TestModule", "", "级别不足")
	snapshotWG.Wait()
	if calls.Load() != 0 {
		t.Fatalf("INFO 级别不应取数，实际 %d 次", calls.Load())
	}
	if archives := snapshotArchives(t, root); len(archives) != 0 {
		t.Fatalf("不应生成快照归档: %v", archives)
	}
}

// 同一 30 分钟窗口内重复/相似告警（仅数字不同）合并为同一 zip 归档。
func TestSimilarAlertsMergeIntoOneArchiveInWindow(t *testing.T) {
	root := withTempSnapshotEnv(t)
	var calls atomic.Int32
	withFakeSources(t, fakeSources(&calls))

	base := time.Date(2026, 12, 28, 11, 5, 0, 0, time.Local)
	nowFunc = func() time.Time { return base }

	HandleAlert("WARN", "TestModule", "", "重试失败 第1次")
	snapshotWG.Wait()

	nowFunc = func() time.Time { return base.Add(7 * time.Minute) }
	HandleAlert("ERROR", "TestModule", "", "重试失败 第2次")
	snapshotWG.Wait()

	nowFunc = func() time.Time { return base.Add(12 * time.Minute) }
	HandleAlert("WARN", "TestModule", "", "重试失败 第2次")
	snapshotWG.Wait()

	if calls.Load() != 1 {
		t.Fatalf("合并后应只取数 1 次，实际 %d 次", calls.Load())
	}
	archives := snapshotArchives(t, root)
	if len(archives) != 1 {
		t.Fatalf("30 分钟窗口内相似告警应合并为 1 个归档，实际 %d 个: %v", len(archives), archives)
	}
	meta, _ := readArchive(t, archives[0])
	if meta.Count != 3 || len(meta.Occurrences) != 3 {
		t.Fatalf("合并计数应为 3，实际 count=%d occurrences=%d", meta.Count, len(meta.Occurrences))
	}
	if meta.Occurrences[1].Level != "ERROR" || meta.Occurrences[1].Message != "重试失败 第2次" {
		t.Fatalf("合并记录不符: %+v", meta.Occurrences[1])
	}
	if meta.LastTriggeredAt == meta.TriggeredAt {
		t.Fatal("last_triggered_at 应更新为最后一次告警时刻")
	}
}

// 跨越 30 分钟窗口边界的相似告警属于不同归档。
func TestSimilarAlertsAcrossWindowBoundaryCreateNewArchive(t *testing.T) {
	root := withTempSnapshotEnv(t)
	var calls atomic.Int32
	withFakeSources(t, fakeSources(&calls))

	first := time.Date(2026, 12, 28, 11, 29, 0, 0, time.Local)
	nowFunc = func() time.Time { return first }
	HandleAlert("WARN", "TestModule", "", "网络超时 500ms")
	snapshotWG.Wait()

	nowFunc = func() time.Time { return first.Add(2 * time.Minute) } // 11:31，下一个 30 分钟窗口
	HandleAlert("WARN", "TestModule", "", "网络超时 500ms")
	snapshotWG.Wait()

	if calls.Load() != 2 {
		t.Fatalf("跨窗口应重新取数 2 次，实际 %d 次", calls.Load())
	}
	archives := snapshotArchives(t, root)
	if len(archives) != 2 {
		t.Fatalf("跨 30 分钟窗口应生成 2 个归档，实际 %d 个: %v", len(archives), archives)
	}
}

// 冷却期内不同签名的新归档被限流，冷却结束后可再次生成。
func TestNewArchiveRespectsCooldown(t *testing.T) {
	root := withTempSnapshotEnv(t)
	var calls atomic.Int32
	withFakeSources(t, fakeSources(&calls))
	snapshotCooldown = time.Hour

	base := time.Date(2026, 12, 28, 11, 5, 0, 0, time.Local)
	nowFunc = func() time.Time { return base }

	HandleAlert("WARN", "TestModule", "", "第一条")
	HandleAlert("ERROR", "TestModule", "", "冷却期内第二条")
	snapshotWG.Wait()

	if calls.Load() != 1 {
		t.Fatalf("冷却期内应只取数 1 次，实际 %d 次", calls.Load())
	}
	if archives := snapshotArchives(t, root); len(archives) != 1 {
		t.Fatalf("冷却期内应只有 1 个归档，实际: %v", archives)
	}

	// 冷却期结束：新签名应能再生成归档。
	nowFunc = func() time.Time { return base.Add(2 * time.Hour) }
	HandleAlert("WARN", "TestModule", "", "冷却期结束后")
	snapshotWG.Wait()

	if calls.Load() != 2 {
		t.Fatalf("冷却结束后应累计取数 2 次，实际 %d 次", calls.Load())
	}
	if archives := snapshotArchives(t, root); len(archives) != 2 {
		t.Fatalf("冷却结束后应有 2 个归档，实际: %v", archives)
	}
}

func TestAlertSignatureNormalizesDigits(t *testing.T) {
	a := alertSignature("Mod", "Sub", "重试 第 1 次 失败")
	b := alertSignature("Mod", "Sub", "重试  第 23 次   失败")
	if a != b {
		t.Fatalf("数字归一化后签名应一致: %s != %s", a, b)
	}
	c := alertSignature("Mod", "Sub", "网络断开")
	if a == c {
		t.Fatal("不同正文的签名不应一致")
	}
}

func TestCollectAgentsContextIncludesRegisteredProviders(t *testing.T) {
	const id = "debugsnap_test_provider"
	agentdump.Register(agentdump.Provider{
		ID:    id,
		Label: "快照测试目标",
		Group: "测试",
		Export: func(includeImages bool) (any, error) {
			return map[string]any{"message_count": 1, "include_images": includeImages}, nil
		},
	})

	content, err := collectAgentsContext()
	if err != nil {
		t.Fatalf("汇总智能体上下文失败: %v", err)
	}
	var payload AgentsContext
	if err := json.Unmarshal([]byte(content), &payload); err != nil {
		t.Fatalf("汇总内容不是合法 JSON: %v\n%s", err, content)
	}
	found := false
	for _, entry := range payload.Agents {
		if entry.ID != id {
			continue
		}
		found = true
		if entry.Error != "" {
			t.Fatalf("测试 provider 不应导出失败: %s", entry.Error)
		}
		var inner struct {
			MessageCount int `json:"message_count"`
		}
		if err := json.Unmarshal(entry.Content, &inner); err != nil {
			t.Fatalf("条目内容不是合法 JSON: %v", err)
		}
		if inner.MessageCount != 1 {
			t.Fatalf("条目内容不符: %+v", inner)
		}
	}
	if !found {
		t.Fatalf("汇总结果缺少已注册的 %s: %s", id, content)
	}
}

func TestCollectRawLogsUsesRawBuffer(t *testing.T) {
	prevLogDir := logbuf.LogDir()
	logbuf.SetLogDir(t.TempDir())
	t.Cleanup(func() { logbuf.SetLogDir(prevLogDir) })
	logbuf.ClearLogs(logbuf.SourceRaw)
	t.Cleanup(func() { logbuf.ClearLogs(logbuf.SourceRaw) })
	logbuf.PushTaskLog("[WARN] 快照原始日志测试")

	content := collectRawLogs()
	if !strings.Contains(content, "快照原始日志测试") {
		t.Fatalf("原始日志导出缺少测试行: %q", content)
	}
	if !strings.HasSuffix(content, "\n") {
		t.Fatalf("原始日志应按 JSON Lines 逐行换行: %q", content)
	}
}