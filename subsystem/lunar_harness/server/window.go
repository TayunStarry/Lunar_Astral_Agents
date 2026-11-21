package server

import (
	"encoding/json"
	"net/http"
)

// WindowOpenHandler 打开指定前端桌面窗口（POST /window/open）。
// 同 ID 窗口已存在时由窗口层改为置前；前端群聊的资源库 / 记忆库 / 数据库 / 琉璃应用入口走这里，
// 保证打开的是可操作的桌面窗口而不是普通浏览器标签页。
func WindowOpenHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}

	var req WindowOpenRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, WindowOpenResponse{Success: false, Message: "请求体解析失败"})
		return
	}
	if req.ID == "" {
		writeJSON(w, http.StatusBadRequest, WindowOpenResponse{Success: false, Message: "缺少 id 字段"})
		return
	}
	if OpenDesktopWindowFunc == nil {
		writeJSON(w, http.StatusOK, WindowOpenResponse{Success: false, Message: "窗口唤起能力未接入"})
		return
	}

	if err := OpenDesktopWindowFunc(req.ID); err != nil {
		writeJSON(w, http.StatusOK, WindowOpenResponse{Success: false, Message: err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, WindowOpenResponse{Success: true, Message: "窗口已打开"})
}

// WindowCloseHandler 关闭指定前端桌面窗口（POST /window/close）。
// 与 /window/open 共用请求体（只含 id）；用于人物显示位置切换时收起桌面悬浮窗。
func WindowCloseHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}

	var req WindowOpenRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, WindowOpenResponse{Success: false, Message: "请求体解析失败"})
		return
	}
	if req.ID == "" {
		writeJSON(w, http.StatusBadRequest, WindowOpenResponse{Success: false, Message: "缺少 id 字段"})
		return
	}
	if CloseDesktopWindowFunc == nil {
		writeJSON(w, http.StatusOK, WindowOpenResponse{Success: false, Message: "窗口关闭能力未接入"})
		return
	}

	if err := CloseDesktopWindowFunc(req.ID); err != nil {
		writeJSON(w, http.StatusOK, WindowOpenResponse{Success: false, Message: err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, WindowOpenResponse{Success: true, Message: "窗口已关闭"})
}
