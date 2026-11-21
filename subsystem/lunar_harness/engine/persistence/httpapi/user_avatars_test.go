package httpapi

// user_avatars_test.go /avatar/users 的读写契约：空表、写入、单查与删除。
// 映射真实落盘到临时 local_data/config，验证端点与 engine/avatar 的接线。

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"LunarSubsystem/LunarHarness/engine/config"
)

func TestUserAvatarsEndpoints(t *testing.T) {
	oldLocalDir := config.LocalDir
	config.LocalDir = t.TempDir()
	t.Cleanup(func() { config.LocalDir = oldLocalDir })

	rec := httptest.NewRecorder()
	UserAvatarsHandler(rec, httptest.NewRequest("GET", "/avatar/users", nil))
	if rec.Code != 200 {
		t.Fatalf("空表读取状态码不正确: %d", rec.Code)
	}
	if data := decodeAvatarData(t, rec); data.Count != 0 {
		t.Fatalf("初始映射应为空，实际 %d 条", data.Count)
	}

	rec = httptest.NewRecorder()
	body := `{"name":"月华","url":"/file/read/multimedia/avatar-lunar.jpg"}`
	UserAvatarsHandler(rec, httptest.NewRequest("PUT", "/avatar/users", strings.NewReader(body)))
	if rec.Code != 200 {
		t.Fatalf("写入状态码不正确: %d，响应: %s", rec.Code, rec.Body.String())
	}
	if data := decodeAvatarData(t, rec); data.Avatars["月华"] != "/file/read/multimedia/avatar-lunar.jpg" {
		t.Fatalf("写入后映射不符: %+v", data.Avatars)
	}

	rec = httptest.NewRecorder()
	UserAvatarsHandler(rec, httptest.NewRequest("GET", "/avatar/users?name=%E6%9C%88%E5%8D%8E", nil))
	if data := decodeAvatarData(t, rec); data.Count != 1 || data.Avatars["月华"] == "" {
		t.Fatalf("按用户名单查不符: %+v", data)
	}

	rec = httptest.NewRecorder()
	UserAvatarsHandler(rec, httptest.NewRequest("DELETE", "/avatar/users?name=%E6%9C%88%E5%8D%8E", nil))
	if rec.Code != 200 {
		t.Fatalf("删除状态码不正确: %d", rec.Code)
	}
	if data := decodeAvatarData(t, rec); data.Count != 0 {
		t.Fatalf("删除后映射应为空: %+v", data.Avatars)
	}
}

// decodeAvatarData 解析统一响应外层并取出头像映射。
func decodeAvatarData(t *testing.T, rec *httptest.ResponseRecorder) userAvatarMapData {
	t.Helper()
	var payload struct {
		Success bool              `json:"success"`
		Data    userAvatarMapData `json:"data"`
		Error   string            `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("响应不是合法 JSON: %v，正文: %s", err, rec.Body.String())
	}
	if !payload.Success {
		t.Fatalf("响应失败: %s", payload.Error)
	}
	return payload.Data
}
