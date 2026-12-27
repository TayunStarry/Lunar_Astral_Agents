package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func sha256Text(s string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(s)))
}

func TestCatalogHashStateAndUpgrade(t *testing.T) {
	root := t.TempDir()
	target := "local_data/models/demo.bin"
	abs := filepath.Join(root, filepath.FromSlash(target))
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		t.Fatal(err)
	}
	content := []byte("new-cloud-content")
	if err := os.WriteFile(abs, content, 0o644); err != nil {
		t.Fatal(err)
	}
	cloudSum := sha256Text(string(content))
	f := ModelFile{Role: "model", URL: "https://example.invalid/demo.bin", Target: target, Size: int64(len(content)), SHA256: cloudSum}
	a := &App{root: root, catalog: &ModelCatalog{Models: []ModelEntry{{ID: "demo", Name: "Demo", Files: []ModelFile{f}}}}}

	// 哈希未缓存：先校验中，后台完成后本轮不阻塞。
	rf := a.resolveCatalogFile(f)
	if !rf.dto.Verifying || rf.dto.Ready {
		t.Fatalf("首次未缓存文件应处于校验中: %+v", rf.dto)
	}
	info, _ := os.Stat(abs)
	sum, err := localFileHashSync(root, target, abs, info)
	if err != nil || sum != cloudSum {
		t.Fatalf("本地哈希计算错误: %s %v", sum, err)
	}
	rf = a.resolveCatalogFile(f)
	if !rf.dto.Ready || rf.dto.Outdated || rf.dto.Downloadable {
		t.Fatalf("哈希一致应为已就绪: %+v", rf.dto)
	}

	// 同大小但内容不同：本地哈希与云端不同 -> 可升级，且仍可下载。
	old := []byte("old-cloud-content")
	if len(old) != len(content) {
		t.Fatal("测试数据长度需一致")
	}
	if err := os.WriteFile(abs, old, 0o644); err != nil {
		t.Fatal(err)
	}
	info, _ = os.Stat(abs)
	if _, err := localFileHashSync(root, target, abs, info); err != nil {
		t.Fatal(err)
	}
	rf = a.resolveCatalogFile(f)
	if !rf.dto.Outdated || rf.dto.Ready || !rf.dto.Downloadable {
		t.Fatalf("本地哈希与云端不同应标记可升级且允许下载: %+v", rf.dto)
	}
	rm := &resolvedModel{dto: ModelDTO{ID: "demo", Name: "Demo"}, files: []resolvedFile{rf}}
	rm.finalize()
	if rm.dto.Installed || !rm.dto.Updatable || !rm.dto.Downloadable || len(rm.downloadableFiles) != 1 {
		t.Fatalf("模型状态应为可升级且可下载: %+v files=%d", rm.dto, len(rm.downloadableFiles))
	}
}

func TestDownloadModelNotBlockedByStaleCatalog(t *testing.T) {
	body := "remote-file-changed-and-longer-than-catalog"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", fmt.Sprintf("%d", len(body)))
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()

	root := t.TempDir()
	target := "local_data/models/engine.dll"
	abs := filepath.Join(root, filepath.FromSlash(target))
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		t.Fatal(err)
	}
	// 本地是旧版本且同大小，云端已更新为不同内容/更大文件；链接表仍是旧值。
	if err := os.WriteFile(abs, []byte("stale-local-file-value"), 0o644); err != nil {
		t.Fatal(err)
	}
	entry := &ModelEntry{ID: "demo", Name: "Demo", Files: []ModelFile{{
		Role: "engine", URL: srv.URL + "/engine.dll", Target: target,
		Size: 10, SHA256: sha256Text("stale-catalog-content"),
	}}}
	cfg := &ManagerConfig{DownloadRetries: 1}
	if err := downloadModelEntry(context.Background(), cfg, root, entry, nil); err != nil {
		t.Fatalf("远端有更新时不应因链接表大小/哈希过期阻断下载: %v", err)
	}
	got, err := os.ReadFile(abs)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != body {
		t.Fatalf("下载内容不正确: %q", string(got))
	}
	info, _ := os.Stat(abs)
	if sum, ok := lookupLocalFileHash(root, target, info); !ok || sum != sha256Text(body) {
		t.Fatalf("下载完成后应记录最新本地哈希: ok=%v sum=%s", ok, sum)
	}
}

func TestDownloadVerifiedCloudMismatchFails(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("tampered"))
	}))
	defer srv.Close()
	root := t.TempDir()
	entry := &ModelEntry{ID: "demo", Files: []ModelFile{{
		Role: "model", URL: srv.URL + "/m.bin", Target: "local_data/models/m.bin",
		Size: 8, SHA256: sha256Text("expected"), CloudVerified: true,
	}}}
	if err := downloadModelEntry(context.Background(), &ManagerConfig{DownloadRetries: 1}, root, entry, nil); err == nil {
		t.Fatal("云端哈希已确认却校验失败时应报错（防止损坏文件落盘）")
	}
	if _, err := os.Stat(filepath.Join(root, "local_data/models/m.bin")); !os.IsNotExist(err) {
		t.Fatalf("校验失败不应落盘目标文件: %v", err)
	}
}
