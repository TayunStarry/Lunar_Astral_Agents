package httpapi

// user_avatars.go 用户名到头像地址映射端点。
//
// 映射属于配置，由 engine/avatar 读写统一用户配置 local_data/config/user.yaml
// 的 avatars 段；这里只做 HTTP 形式转换，不缓存状态，保证手机与电脑读到同一份定义。

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"LunarSubsystem/LunarHarness/engine/avatar"
)

// UserAvatarsHandler 处理 /avatar/users：
//
//	GET    读取全部映射（可选 ?name= 单查）
//	PUT    写入或覆盖单条映射（json: {"name":"月华","url":"/file/read/..."}，url 为空表示删除）
//	POST   与 PUT 等价
//	DELETE 删除单条映射（?name= 或 json body）
func UserAvatarsHandler(w http.ResponseWriter, r *http.Request) {
	if err := avatar.EnsureReady(); err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("头像映射请求[ERROR] -> 初始化配置目录失败: %v", err))
		return
	}
	switch r.Method {
	case http.MethodGet:
		readUserAvatars(w, r)
	case http.MethodPut, http.MethodPost:
		writeUserAvatars(w, r)
	case http.MethodDelete:
		deleteUserAvatar(w, r)
	default:
		writeError(w, http.StatusMethodNotAllowed, "头像映射请求[ERROR] -> 仅支持 GET / PUT / POST / DELETE")
	}
}

// readUserAvatars 读取映射；带 name 时只返回该用户名（未定义返回空表）。
func readUserAvatars(w http.ResponseWriter, r *http.Request) {
	avatars, err := avatar.List()
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("头像映射请求[ERROR] -> 读取失败: %v", err))
		return
	}
	if name := strings.TrimSpace(r.URL.Query().Get("name")); name != "" {
		filtered := make(map[string]string, 1)
		if url, ok := avatars[name]; ok {
			filtered[name] = url
		}
		avatars = filtered
	}
	writeSuccess(w, userAvatarMapData{Avatars: avatars, Count: len(avatars)})
}

// writeUserAvatars 写入或覆盖单条映射，返回写入后的完整映射。
func writeUserAvatars(w http.ResponseWriter, r *http.Request) {
	body, err := decodeAvatarRequest(w, r)
	if err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("头像映射请求[ERROR] -> 解析请求失败: %v", err))
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" {
		writeError(w, http.StatusBadRequest, "头像映射请求[ERROR] -> 用户名不能为空")
		return
	}
	if err := avatar.Set(name, body.URL); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("头像映射请求[ERROR] -> 写入失败: %v", err))
		return
	}
	respondAvatarMap(w)
}

// deleteUserAvatar 删除单条映射，返回删除后的完整映射。
func deleteUserAvatar(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	if name == "" {
		if body, err := decodeAvatarRequest(w, r); err == nil {
			name = strings.TrimSpace(body.Name)
		}
	}
	if name == "" {
		writeError(w, http.StatusBadRequest, "头像映射请求[ERROR] -> 用户名不能为空")
		return
	}
	if err := avatar.Remove(name); err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("头像映射请求[ERROR] -> 删除失败: %v", err))
		return
	}
	respondAvatarMap(w)
}

// decodeAvatarRequest 解析请求体（限制 1MB，避免异常大包）。
func decodeAvatarRequest(w http.ResponseWriter, r *http.Request) (userAvatarRequest, error) {
	var body userAvatarRequest
	err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body)
	return body, err
}

// respondAvatarMap 输出当前完整映射。
func respondAvatarMap(w http.ResponseWriter) {
	avatars, err := avatar.List()
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("头像映射请求[ERROR] -> 读取失败: %v", err))
		return
	}
	writeSuccess(w, userAvatarMapData{Avatars: avatars, Count: len(avatars)})
}
