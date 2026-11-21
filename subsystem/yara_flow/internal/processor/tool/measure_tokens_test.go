package tool

import (
	"encoding/json"
	"sort"
	"testing"

	"YaraFlow/internal/agentcore"
	"YaraFlow/internal/config"
)

// 常驻工具 schema 的字节预算（JSON 序列化后）。
//
// Planner 每轮都要把常驻工具的 schema 全量发给模型；中文描述很占 token，
// 之前 15 个常驻工具合计 13.3KB（≈4k tokens），占了整轮 prompt 的一半以上。
// 重工具改成 deferred 后降到 ~7KB。这里锁住上限，避免以后又悄悄涨回来。
const residentSchemaBudget = 10000

func TestResidentToolSchemaBudget(t *testing.T) {
	old := config.AppConfig
	t.Cleanup(func() {
		config.AppConfig = old
		SetBrowserAgentEnabled(old.BrowserAgent.Enabled)
	})
	config.AppConfig.Memory.Enabled = true
	config.AppConfig.WebSearch.Enabled = true
	config.AppConfig.Download.AllowFileDownload = true
	config.AppConfig.BrowserAgent.Enabled = true
	config.AppConfig.TongShadow.Enabled = true

	r := NewBuiltinToolRegistry()
	r.registerSearchMessages()

	type row struct {
		name  string
		bytes int
	}
	var rows []row
	total := 0
	for _, spec := range r.Specs() {
		d := spec.Definition
		if agentcore.VisibilityOf(d) != agentcore.VisibilityResident {
			continue
		}
		b, err := json.Marshal(agentcore.ToLLMTool(d))
		if err != nil {
			t.Fatalf("%s schema 序列化失败: %v", d.Name, err)
		}
		rows = append(rows, row{d.Name, len(b)})
		total += len(b)
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].bytes > rows[j].bytes })
	for _, x := range rows {
		t.Logf("%-24s %5d bytes", x.name, x.bytes)
	}
	t.Logf("常驻工具 %d 个，schema 合计 %d bytes（预算 %d）", len(rows), total, residentSchemaBudget)
	if total > residentSchemaBudget {
		t.Fatalf("常驻工具 schema 超预算：%d > %d。重工具请改成 deferred，别让每轮 prompt 替它付钱", total, residentSchemaBudget)
	}

	// 重工具必须按需发现，不能回到常驻面。
	for _, spec := range r.Specs() {
		switch spec.Definition.Name {
		case "work_task", "resume_work_task", "search_messages", "browser_operate", "fetch_url", "download_file":
			if agentcore.VisibilityOf(spec.Definition) == agentcore.VisibilityResident {
				t.Errorf("%s 是重工具，应为 deferred", spec.Definition.Name)
			}
		}
	}
}
