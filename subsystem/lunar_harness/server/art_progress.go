package server

// art_progress.go 艺术创作后台任务进度查询（GET /art/api/tasks）。
//
// 生成侧（图像扩散、整曲生成、歌词对齐）在统一推理运行时内把阶段与百分比写入
// engine/taskprogress；本端点把快照按 key / prefix 过滤后回传给艺术创作前端，
// 节点卡片据此显示真实阶段、百分比与完成/失败状态，而不是盲等静态计时。

import (
	"encoding/json"
	"net/http"
	"strings"

	"LunarSubsystem/LunarHarness/engine/taskprogress"
)

type artTaskEntry struct {
	Key      string `json:"key"`
	Label    string `json:"label"`
	Stage    string `json:"stage"`
	Percent  int    `json:"percent"`
	Started  int64  `json:"started"`
	Updated  int64  `json:"updated"`
	Finished bool   `json:"finished"`
	Error    string `json:"error"`
}

// ArtTasksHandler 返回当前后台任务进度快照。
// 查询参数：key（精确匹配，可重复）、prefix（按前缀过滤）；均省略时返回全部。
func ArtTasksHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w)
		return
	}
	query := r.URL.Query()
	keys := make(map[string]struct{})
	for _, key := range query["key"] {
		if trimmed := strings.TrimSpace(key); trimmed != "" {
			keys[trimmed] = struct{}{}
		}
	}
	prefixes := make([]string, 0, len(query["prefix"]))
	for _, prefix := range query["prefix"] {
		if trimmed := strings.TrimSpace(prefix); trimmed != "" {
			prefixes = append(prefixes, trimmed)
		}
	}

	entries := taskprogress.List()
	out := make([]artTaskEntry, 0, len(entries))
	for _, entry := range entries {
		if len(keys) > 0 {
			if _, ok := keys[entry.Key]; !ok {
				continue
			}
		} else if len(prefixes) > 0 {
			matched := false
			for _, prefix := range prefixes {
				if strings.HasPrefix(entry.Key, prefix) {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
		}
		out = append(out, artTaskEntry{
			Key:      entry.Key,
			Label:    entry.Label,
			Stage:    entry.Stage,
			Percent:  entry.Percent,
			Started:  entry.Started.UnixMilli(),
			Updated:  entry.Updated.UnixMilli(),
			Finished: entry.Finished,
			Error:    entry.Error,
		})
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"tasks": out})
}
