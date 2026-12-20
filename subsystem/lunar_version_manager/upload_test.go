package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestListAllReleasesLoadsAttachmentIDsSizesAndDeleteUsesAttachmentEndpoint(t *testing.T) {
	deletedPath := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/repos/o/r/releases":
			fmt.Fprint(w, `[{
				"id": 7,
				"tag_name": "v1",
				"assets": [
					{"name":"v1.zip","browser_download_url":"https://gitee.com/o/r/archive/refs/tags/v1.zip"},
					{"name":"pkg-7z.001","browser_download_url":"https://gitee.com/o/r/releases/download/v1/pkg-7z.001"}
				]
			}]`)
		case r.Method == http.MethodGet && r.URL.Path == "/repos/o/r/releases/7/attach_files":
			fmt.Fprint(w, `[{
				"id": 423,
				"name": "pkg-7z.001",
				"size": 123456,
				"browser_download_url": "https://gitee.com/o/r/releases/download/v1/pkg-7z.001"
			}]`)
		case r.Method == http.MethodDelete && r.URL.Path == "/repos/o/r/releases/7/attach_files/423":
			deletedPath = r.URL.Path
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	oldBase := giteeAPIBase
	giteeAPIBase = srv.URL + "/repos/"
	defer func() { giteeAPIBase = oldBase }()

	cfg := testConfig()
	cfg.Repo.Token = "test-token"
	ctx := context.Background()

	all, err := listAllReleases(ctx, cfg)
	if err != nil {
		t.Fatalf("listAllReleases: %v", err)
	}
	if len(all) != 1 || len(all[0].Assets) != 1 {
		t.Fatalf("应只保留真实附件，不应把源码归档当附件: %+v", all)
	}
	asset := all[0].Assets[0]
	if asset.ID != 423 || asset.Size != 123456 || asset.BrowserDownloadURL == "" {
		t.Fatalf("附件元数据应来自 attach_files 接口: %+v", asset)
	}
	if err := deleteAssetIfExists(ctx, cfg, 7, "pkg-7z.001"); err != nil {
		t.Fatalf("deleteAssetIfExists: %v", err)
	}
	if deletedPath == "" {
		t.Fatal("删除旧附件应调用真实附件 ID 对应的 DELETE 接口")
	}
}
