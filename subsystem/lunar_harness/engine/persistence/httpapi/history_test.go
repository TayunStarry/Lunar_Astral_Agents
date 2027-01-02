package httpapi

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/database"
)

// TestChatHistoryHandler 校验 since 过滤、before 向上翻页、limit 截取与 latest 返回值。
func TestChatHistoryHandler(t *testing.T) {
	oldDir := config.LocalDir
	root := t.TempDir()
	config.LocalDir = root
	t.Cleanup(func() { config.LocalDir = oldDir })

	dbDir := filepath.Dir(database.PathFor(root, "messages.json"))
	if err := os.MkdirAll(dbDir, 0o755); err != nil {
		t.Fatalf("创建 database 目录失败: %v", err)
	}
	records := `[
		{"id":"m1","role":"user","content":"一","timestamp":100},
		{"id":"m2","role":"assistant","content":"二","timestamp":200},
		{"id":"m3","role":"user","content":"三","timestamp":300},
		{"id":"m4","role":"assistant","content":"四","timestamp":400},
		{"id":"m5","role":"user","content":"五","timestamp":400}
	]`
	if err := os.WriteFile(filepath.Join(dbDir, "messages.json"), []byte(records), 0o644); err != nil {
		t.Fatalf("写入聊天记录失败: %v", err)
	}

	cases := []struct {
		name    string
		query   string
		wantIDs []string
	}{
		{name: "全量", query: "", wantIDs: []string{"m1", "m2", "m3", "m4", "m5"}},
		{name: "增量含同毫秒", query: "?since=300", wantIDs: []string{"m3", "m4", "m5"}},
		{name: "limit从尾部截取", query: "?limit=2", wantIDs: []string{"m4", "m5"}},
		{name: "增量为空", query: "?since=999", wantIDs: []string{}},
		{name: "向前翻页排除同毫秒", query: "?before=400", wantIDs: []string{"m1", "m2", "m3"}},
		{name: "向前翻页取最近一页", query: "?before=400&limit=2", wantIDs: []string{"m2", "m3"}},
		{name: "翻到最早为空", query: "?before=100", wantIDs: []string{}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			ChatHistoryHandler(rec, httptest.NewRequest("GET", "/chat/history"+tc.query, nil))
			if rec.Code != 200 {
				t.Fatalf("状态码 = %d，响应 %s", rec.Code, rec.Body.String())
			}
			var response chatHistoryResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
				t.Fatalf("解析响应失败: %v", err)
			}
			if response.Latest != 400 {
				t.Fatalf("latest = %d，期望 400", response.Latest)
			}
			if len(response.Messages) != len(tc.wantIDs) {
				t.Fatalf("消息数 = %d，期望 %d", len(response.Messages), len(tc.wantIDs))
			}
			for index, raw := range response.Messages {
				var meta struct {
					ID string `json:"id"`
				}
				if err := json.Unmarshal(raw, &meta); err != nil {
					t.Fatalf("解析消息失败: %v", err)
				}
				if meta.ID != tc.wantIDs[index] {
					t.Fatalf("第 %d 条 = %s，期望 %s", index, meta.ID, tc.wantIDs[index])
				}
			}
		})
	}
}

// TestChatHistoryHandlerMissingFile 首次启动还没有 messages.json 时返回空列表而不是错误。
func TestChatHistoryHandlerMissingFile(t *testing.T) {
	oldDir := config.LocalDir
	config.LocalDir = t.TempDir()
	t.Cleanup(func() { config.LocalDir = oldDir })

	rec := httptest.NewRecorder()
	ChatHistoryHandler(rec, httptest.NewRequest("GET", "/chat/history", nil))
	if rec.Code != 200 {
		t.Fatalf("状态码 = %d，响应 %s", rec.Code, rec.Body.String())
	}
	var response chatHistoryResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}
	if len(response.Messages) != 0 || response.Latest != 0 {
		t.Fatalf("空库应返回空列表，实得 %d 条 / latest=%d", len(response.Messages), response.Latest)
	}
}
