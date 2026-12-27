package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func TestModelScopePreflightAndUploadEngine(t *testing.T) {
	root := t.TempDir()
	unchanged := []byte("unchanged-bytes")
	changed := []byte("changed-engine-bytes")
	normal := []byte("license text")
	writeBytesTestFile(t, filepath.Join(root, "local_data", "engine", "unchanged.bin"), unchanged)
	writeBytesTestFile(t, filepath.Join(root, "local_data", "engine", "changed.bin"), changed)
	writeBytesTestFile(t, filepath.Join(root, "local_data", "engine", "sub", "license.txt"), normal)

	var mu sync.Mutex
	var batchOids []string
	uploaded := map[string][]byte{}
	var commitPayload struct {
		CommitMessage string                   `json:"commit_message"`
		Actions       []modelscopeCommitAction `json:"actions"`
	}

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer test-token" {
			t.Errorf("缺少或错误的 Authorization: %q", got)
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/openapi/v1/users/me":
			_, _ = w.Write([]byte(`{"success":true,"data":{"username":"tester"}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/models/owner/repo":
			_, _ = w.Write([]byte(`{"Code":200,"Data":{"Name":"repo"}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/models/owner/repo/repo/files":
			if r.URL.Query().Get("Recursive") != "true" || r.URL.Query().Get("Revision") != "master" {
				t.Errorf("文件清单查询参数不符: %s", r.URL.RawQuery)
			}
			resp := map[string]any{"Code": 200, "Data": map[string]any{"Files": []map[string]any{
				{"Path": "engine", "Type": "tree", "Size": 0, "Sha256": ""},
				{"Path": "engine/unchanged.bin", "Type": "blob", "Size": len(unchanged), "Sha256": sha256Hex(unchanged)},
				{"Path": "engine/changed.bin", "Type": "blob", "Size": 3, "Sha256": "old-sha"},
			}}}
			_ = json.NewEncoder(w).Encode(resp)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/repos/models/owner/repo/info/lfs/objects/batch":
			var req struct {
				Operation string `json:"operation"`
				Objects   []struct {
					Oid  string `json:"oid"`
					Size int64  `json:"size"`
				} `json:"objects"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Errorf("解析 LFS batch 请求失败: %v", err)
			}
			if req.Operation != "upload" || len(req.Objects) != 1 {
				t.Errorf("LFS batch 请求不符: %+v", req)
			}
			oid := ""
			if len(req.Objects) == 1 {
				oid = req.Objects[0].Oid
			}
			mu.Lock()
			batchOids = append(batchOids, oid)
			mu.Unlock()
			resp := map[string]any{"objects": []map[string]any{{
				"oid": oid, "size": req.Objects[0].Size,
				"actions": map[string]any{"upload": map[string]any{
					"href": srv.URL + "/upload/" + oid, "header": map[string]string{"X-LFS-Test": "1"},
				}},
			}}}
			_ = json.NewEncoder(w).Encode(resp)
		case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/upload/"):
			oid := strings.TrimPrefix(r.URL.Path, "/upload/")
			if r.Header.Get("X-LFS-Test") != "1" {
				t.Errorf("缺少 LFS 上传头: %v", r.Header)
			}
			body, _ := io.ReadAll(r.Body)
			if sha256Hex(body) != oid {
				t.Errorf("上传内容哈希不符: oid=%s body=%d", oid, len(body))
			}
			mu.Lock()
			uploaded[oid] = body
			mu.Unlock()
			_, _ = w.Write([]byte(`{}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/repos/models/owner/repo/commit/master":
			if err := json.NewDecoder(r.Body).Decode(&commitPayload); err != nil {
				t.Errorf("解析 commit 请求失败: %v", err)
			}
			_, _ = w.Write([]byte(`{"Code":200,"Success":true,"Data":{"ok":true}}`))
		default:
			t.Errorf("未预期的请求: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	client := newModelScopeClient("test-token")
	client.baseURL = srv.URL
	client.repo = "owner/repo"
	client.http = srv.Client()

	username, err := client.preflight(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if username != "tester" {
		t.Fatalf("登录账号解析不符: %q", username)
	}

	res, err := uploadEngineToModelScope(context.Background(), client, root, "local_data/engine", "v1.0.0", nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Total != 3 || res.Uploaded != 2 || res.Skipped != 1 {
		t.Fatalf("上传摘要不符: %+v", res)
	}
	if res.Bytes != int64(len(changed)+len(normal)) {
		t.Fatalf("上传字节不符: %d", res.Bytes)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(batchOids) != 1 || batchOids[0] != sha256Hex(changed) {
		t.Fatalf("LFS batch 对象不符: %v", batchOids)
	}
	if _, ok := uploaded[sha256Hex(changed)]; !ok {
		t.Fatalf("变更的 LFS 文件未上传: %v", uploaded)
	}
	if _, ok := uploaded[sha256Hex(unchanged)]; ok {
		t.Fatal("未变化文件不应上传")
	}
	if !strings.Contains(commitPayload.CommitMessage, "v1.0.0") {
		t.Fatalf("commit 信息不符: %q", commitPayload.CommitMessage)
	}
	if len(commitPayload.Actions) != 2 {
		t.Fatalf("commit 操作数量不符: %+v", commitPayload.Actions)
	}
	byPath := map[string]modelscopeCommitAction{}
	for _, a := range commitPayload.Actions {
		byPath[a.Path] = a
	}
	lfsAction, ok := byPath["engine/changed.bin"]
	if !ok || lfsAction.Action != "update" || lfsAction.Type != "lfs" || lfsAction.SHA256 != sha256Hex(changed) || lfsAction.Size != int64(len(changed)) {
		t.Fatalf("LFS commit 操作不符: %+v", lfsAction)
	}
	normalAction, ok := byPath["engine/sub/license.txt"]
	if !ok || normalAction.Action != "create" || normalAction.Type != "normal" || normalAction.Encoding != "base64" {
		t.Fatalf("普通文件 commit 操作不符: %+v", normalAction)
	}
	decoded, err := base64.StdEncoding.DecodeString(normalAction.Content)
	if err != nil || string(decoded) != string(normal) {
		t.Fatalf("普通文件 base64 内容不符: %q err=%v", string(decoded), err)
	}
}

func TestModelScopePreflightMissingToken(t *testing.T) {
	client := newModelScopeClient("")
	if _, err := client.preflight(context.Background()); err == nil || !strings.Contains(err.Error(), "未配置 ModelScope 访问令牌") {
		t.Fatalf("缺少令牌时应返回明确错误: %v", err)
	}
}

func TestModelScopeTokenPrecedence(t *testing.T) {
	t.Setenv("LUNAR_MODELSCOPE_TOKEN", "")
	t.Setenv("MODELSCOPE_API_TOKEN", "")
	cfg := &ManagerConfig{ModelScope: &ModelScopeConfig{Token: " config-token "}}
	if got := cfg.modelscopeToken(); got != "config-token" {
		t.Fatalf("配置令牌读取不符: %q", got)
	}
	t.Setenv("MODELSCOPE_API_TOKEN", "env-token")
	if got := cfg.modelscopeToken(); got != "env-token" {
		t.Fatalf("环境变量令牌应优先: %q", got)
	}
	t.Setenv("LUNAR_MODELSCOPE_TOKEN", "lunar-token")
	if got := cfg.modelscopeToken(); got != "lunar-token" {
		t.Fatalf("LUNAR_MODELSCOPE_TOKEN 应优先: %q", got)
	}
}

func TestCollectEngineFilesSkipsHiddenAndSorts(t *testing.T) {
	root := t.TempDir()
	engine := filepath.Join(root, "local_data", "engine")
	writeBytesTestFile(t, filepath.Join(engine, "b.dll"), []byte("b"))
	writeBytesTestFile(t, filepath.Join(engine, "a", "a.dll"), []byte("a"))
	writeBytesTestFile(t, filepath.Join(engine, ".hidden"), []byte("x"))
	writeBytesTestFile(t, filepath.Join(engine, "..data"), []byte("x"))
	if err := os.MkdirAll(filepath.Join(engine, "empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	files, err := collectEngineFiles(root, "local_data/engine")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 {
		t.Fatalf("引擎文件收集数量不符: %+v", files)
	}
	if files[0].repoPath != "engine/a/a.dll" || files[1].repoPath != "engine/b.dll" {
		t.Fatalf("引擎文件排序不符: %+v", files)
	}
}
