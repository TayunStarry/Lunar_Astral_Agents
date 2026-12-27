package httpapi

// memory.go 记忆库内容管理端点：集合与条目增删改查。

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"LunarSubsystem/LunarHarness/engine/memory"
)

// MemoryHandler 记忆库端点分发器。
func MemoryHandler(w http.ResponseWriter, r *http.Request) {
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/memory/"), "/")
	switch path {
	case "messages":
		if r.Method != http.MethodGet {
			writeError(w, http.StatusMethodNotAllowed, "记忆库请求[ERROR] -> 仅支持 GET")
			return
		}
		handleMemoryQueryMessages(w, r)
	case "collections":
		handleMemoryCollections(w, r)
	case "entries":
		handleMemoryEntries(w, r)
	case "condense":
		handleMemoryCondense(w, r)
	default:
		writeError(w, http.StatusNotFound, fmt.Sprintf("记忆库请求[ERROR] -> 未知的记忆库端点: %s", path))
	}
}

// ensureMemoryReady 惰性初始化记忆库；失败时写入 503 并返回 false。
func ensureMemoryReady(w http.ResponseWriter) bool {
	if memory.Ready() {
		return true
	}
	if err := memory.EnsureReady(); err != nil {
		writeError(w, http.StatusServiceUnavailable, "记忆库请求[ERROR] -> 记忆库未初始化: "+err.Error())
		return false
	}
	return true
}

// handleMemoryCollections 集合列表 / 新建 / 删除。
func handleMemoryCollections(w http.ResponseWriter, r *http.Request) {
	if !ensureMemoryReady(w) {
		return
	}
	switch r.Method {
	case http.MethodGet:
		collections, err := memory.Current().ListCollections()
		if err != nil {
			writeError(w, http.StatusInternalServerError, "记忆库请求[ERROR] -> 读取集合失败: "+err.Error())
			return
		}
		items := make([]memoryCollectionData, 0, len(collections))
		for _, collection := range collections {
			items = append(items, memoryCollectionData{
				Name:      collection.Name,
				Count:     collection.Count,
				CreatedAt: collection.CreatedAt,
			})
		}
		writeSuccess(w, memoryCollectionsData{Collections: items, Total: len(items)})
	case http.MethodPost:
		var req memoryCollectionRequest
		if err := decodeJSONBody(w, r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "记忆库请求[ERROR] -> "+err.Error())
			return
		}
		name := strings.TrimSpace(req.Name)
		if name == "" {
			writeError(w, http.StatusBadRequest, "记忆库请求[ERROR] -> 集合名称不能为空")
			return
		}
		if err := memory.Current().CreateCollection(name); err != nil {
			writeError(w, http.StatusBadRequest, "记忆库请求[ERROR] -> "+err.Error())
			return
		}
		writeSuccess(w, memoryCollectionData{Name: name})
	case http.MethodDelete:
		name := strings.TrimSpace(r.URL.Query().Get("name"))
		if name == "" {
			writeError(w, http.StatusBadRequest, "记忆库请求[ERROR] -> 缺少集合名称")
			return
		}
		if err := memory.Current().DeleteCollection(name); err != nil {
			writeError(w, http.StatusBadRequest, "记忆库请求[ERROR] -> "+err.Error())
			return
		}
		writeSuccess(w, memoryCollectionData{Name: name})
	default:
		writeError(w, http.StatusMethodNotAllowed, "记忆库请求[ERROR] -> 不支持的请求方法")
	}
}

// handleMemoryEntries 条目列表 / 新增 / 改写 / 删除。
func handleMemoryEntries(w http.ResponseWriter, r *http.Request) {
	if !ensureMemoryReady(w) {
		return
	}
	switch r.Method {
	case http.MethodGet:
		collection := strings.TrimSpace(r.URL.Query().Get("collection"))
		if collection == "" {
			writeError(w, http.StatusBadRequest, "记忆库请求[ERROR] -> 缺少集合名称")
			return
		}
		records, err := memory.Current().CollectionRecords(collection)
		if err != nil {
			writeError(w, http.StatusNotFound, "记忆库请求[ERROR] -> "+err.Error())
			return
		}
		items := make([]memoryEntryData, 0, len(records))
		for _, record := range records {
			entryType := "text"
			if strings.TrimSpace(record.URL) != "" {
				entryType = "image"
			}
			items = append(items, memoryEntryData{
				ID:        record.ID,
				Type:      entryType,
				Content:   record.Content,
				URL:       record.URL,
				Timestamp: record.Timestamp,
			})
		}
		writeSuccess(w, memoryEntriesData{Collection: collection, Entries: items, Total: len(items)})
	case http.MethodPost:
		var req memoryEntryRequest
		if err := decodeJSONBody(w, r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "记忆库请求[ERROR] -> "+err.Error())
			return
		}
		if err := validateMemoryEntryRequest(req); err != nil {
			writeError(w, http.StatusBadRequest, "记忆库请求[ERROR] -> "+err.Error())
			return
		}
		id, err := memory.AddManagedRecord(r.Context(), req.Collection, req.Content, req.URL)
		if err != nil {
			writeError(w, http.StatusBadRequest, "记忆库请求[ERROR] -> "+err.Error())
			return
		}
		writeSuccess(w, memoryEntryData{ID: id, Type: entryTypeOf(req.URL), Content: req.Content, URL: req.URL})
	case http.MethodPut:
		var req memoryEntryRequest
		if err := decodeJSONBody(w, r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "记忆库请求[ERROR] -> "+err.Error())
			return
		}
		if strings.TrimSpace(req.ID) == "" {
			writeError(w, http.StatusBadRequest, "记忆库请求[ERROR] -> 缺少条目 ID")
			return
		}
		if err := validateMemoryEntryRequest(req); err != nil {
			writeError(w, http.StatusBadRequest, "记忆库请求[ERROR] -> "+err.Error())
			return
		}
		if err := memory.UpdateManagedRecord(r.Context(), req.Collection, req.ID, req.Content, req.URL); err != nil {
			writeError(w, http.StatusBadRequest, "记忆库请求[ERROR] -> "+err.Error())
			return
		}
		writeSuccess(w, memoryEntryData{ID: req.ID, Type: entryTypeOf(req.URL), Content: req.Content, URL: req.URL})
	case http.MethodDelete:
		collection := strings.TrimSpace(r.URL.Query().Get("collection"))
		id := strings.TrimSpace(r.URL.Query().Get("id"))
		if collection == "" || id == "" {
			writeError(w, http.StatusBadRequest, "记忆库请求[ERROR] -> 缺少集合名称或条目 ID")
			return
		}
		if err := memory.DeleteManagedRecord(collection, id); err != nil {
			writeError(w, http.StatusBadRequest, "记忆库请求[ERROR] -> "+err.Error())
			return
		}
		writeSuccess(w, map[string]string{"id": id, "collection": collection})
	default:
		writeError(w, http.StatusMethodNotAllowed, "记忆库请求[ERROR] -> 不支持的请求方法")
	}
}

// validateMemoryEntryRequest 校验条目请求：集合必填；文本条目正文非空，
// 图片条目的正文可选；正文存在时不得超过 512 字符。
func validateMemoryEntryRequest(req memoryEntryRequest) error {
	if strings.TrimSpace(req.Collection) == "" {
		return fmt.Errorf("缺少集合名称")
	}
	text := strings.TrimSpace(req.Content)
	imageURL := strings.TrimSpace(req.URL)
	if text == "" && imageURL == "" {
		return fmt.Errorf("条目内容不能为空")
	}
	if count := len([]rune(text)); count > memory.MaxManagedContentRunes {
		return fmt.Errorf("条目内容超过 %d 字符（当前 %d 字符）", memory.MaxManagedContentRunes, count)
	}
	return nil
}

// entryTypeOf 依据图片地址判定条目类型。
func entryTypeOf(imageURL string) string {
	if strings.TrimSpace(imageURL) != "" {
		return "image"
	}
	return "text"
}

// decodeJSONBody 限制请求体大小并解析 JSON。
func decodeJSONBody(w http.ResponseWriter, r *http.Request, target any) error {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := json.NewDecoder(r.Body).Decode(target); err != nil {
		return fmt.Errorf("请求体解析失败: %v", err)
	}
	return nil
}
