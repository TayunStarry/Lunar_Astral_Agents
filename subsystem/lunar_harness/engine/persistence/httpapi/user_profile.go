package httpapi

// user_profile.go 用户称呼端点。
//
// 称呼属于统一用户配置 local_data/config/user.yaml 的 profile 段；
// 前端改名时只改这一段，头像映射与悬浮窗参数不受影响。

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"LunarSubsystem/LunarHarness/engine/userconfig"
)

// UserProfileHandler 处理 /user/profile：
//
//	GET  读取当前称呼
//	PUT  写入称呼（json: {"name":"钛宇星光阁"}）
//	POST 与 PUT 等价
func UserProfileHandler(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeSuccess(w, userProfileData{Name: userconfig.ProfileName()})
	case http.MethodPut, http.MethodPost:
		writeUserProfile(w, r)
	default:
		writeError(w, http.StatusMethodNotAllowed, "用户称呼请求[ERROR] -> 仅支持 GET / PUT / POST")
	}
}

// writeUserProfile 写入用户称呼并回显。
func writeUserProfile(w http.ResponseWriter, r *http.Request) {
	var body userProfileRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("用户称呼请求[ERROR] -> 解析请求失败: %v", err))
		return
	}
	name := strings.TrimSpace(body.Name)
	if err := userconfig.SetProfileName(name); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("用户称呼请求[ERROR] -> 写入失败: %v", err))
		return
	}
	writeSuccess(w, userProfileData{Name: name})
}
