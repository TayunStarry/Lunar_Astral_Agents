package server

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"
)

// TestRemovedLegacyClientsAreNotMounted 旧资源库 / 艺术创作前端已由独立应用 Lunar_ArtStudio 替代，
// 主控端不得再挂载 /library/ 与 /art/ 静态入口。
func TestRemovedLegacyClientsAreNotMounted(t *testing.T) {
	host := http.FS(fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("host")}})
	mux := http.NewServeMux()
	registerStatic(mux, StaticRoots{Host: host})

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusFound && rec.Code != http.StatusOK {
		t.Fatalf("主控端根路径应正常跳转或提供首页: %d", rec.Code)
	}
	for _, path := range []string{"/library/", "/art/", "/licenses/LICENSE"} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("已移除的静态入口 %s 不应再被挂载，状态码=%d", path, rec.Code)
		}
	}
}
