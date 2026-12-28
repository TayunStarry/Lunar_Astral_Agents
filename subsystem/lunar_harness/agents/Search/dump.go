package Search

// dump.go 联网检索的数据导出：最近一次搜索快照。

import (
	"sync"
	"time"

	"LunarSubsystem/LunarHarness/executors/WebCrawler"
	"LunarSubsystem/LunarHarness/protocol/agentdump"
)

type lastSearchRecord struct {
	Query     string    `json:"query"`
	Engine    string    `json:"engine"`
	Pages     int       `json:"pages"`
	Report    string    `json:"report"`
	StartedAt time.Time `json:"started_at"`
	At        time.Time `json:"at"`
}

var (
	recordMu   sync.RWMutex
	lastSearch *lastSearchRecord
)

// recordLastSearch 记录最近一次联网检索的查询、引擎与报告。
func recordLastSearch(query, engine, report string, pages int, started time.Time) {
	record := &lastSearchRecord{
		Query:     query,
		Engine:    engine,
		Pages:     pages,
		Report:    report,
		StartedAt: started,
		At:        time.Now(),
	}
	recordMu.Lock()
	lastSearch = record
	recordMu.Unlock()
}

// exportContext 联网检索的上下文快照。
func exportContext(includeImages bool) (any, error) {
	recordMu.RLock()
	var record any
	if lastSearch != nil {
		copied := *lastSearch
		record = copied
	}
	recordMu.RUnlock()
	return map[string]any{
		"kind":          "web-search-context",
		"generated_at":  time.Now().Format(time.RFC3339),
		"message_count": 0,
		"note":          "联网检索按次执行，不保留跨需求上下文；页面近期访问记录由统一句柄库 url_master 维护",
		"config":        WebCrawler.LoadConfig(),
		"last_search":   record,
		"pipeline": map[string]string{
			"plan":      "deterministic-rule",
			"crawl":     "browser-fallback-chain (bing→baidu→sogou)",
			"summarize": "default_reasoning with dynamic context budget",
		},
	}, nil
}

func init() {
	agentdump.Register(agentdump.Provider{
		ID:          "web_search",
		Label:       "网络搜索",
		Group:       "Go 智能体",
		Description: "联网检索链路的查询规划、浏览器抓取配置与最近一次搜索快照",
		Export:      exportContext,
	})
}
