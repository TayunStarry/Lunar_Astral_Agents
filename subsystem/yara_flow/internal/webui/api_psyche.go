package webui

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"YaraFlow/internal/config"
	"YaraFlow/internal/psyche"

	"github.com/skip2/go-qrcode"
)

// handlePsycheState 返回心灵当前状态 + 最近活动。
func (s *Server) handlePsycheState(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		jsonError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	if s.psycheWatcher == nil {
		jsonResponse(w, map[string]any{"success": false, "message": "心灵模块未初始化"})
		return
	}
	data := s.psycheWatcher.StatusJSON()
	data["success"] = true
	jsonResponse(w, data)
}

// handlePsycheIntents 返回自主行为的收件箱和最近结果卡（只读）。
func (s *Server) handlePsycheIntents(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		jsonError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	if s.psycheWatcher == nil {
		jsonResponse(w, map[string]any{"success": false, "message": "心灵模块未初始化"})
		return
	}
	jsonResponse(w, map[string]any{
		"success": true,
		"queue":   s.psycheWatcher.IntentSnapshot(),
		"results": s.psycheWatcher.IntentResults(),
	})
}

// handlePsycheWatch 触发一次观看。
// body: {"bvid":"BV..."} 或 {"url":"https://..."} 或 {"random":true}
func (s *Server) handlePsycheWatch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		jsonError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	if s.psycheWatcher == nil {
		jsonResponse(w, map[string]any{"success": false, "message": "心灵模块未初始化"})
		return
	}

	var req struct {
		BVID   string `json:"bvid"`
		URL    string `json:"url"`
		Random bool   `json:"random"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, http.StatusBadRequest, "请求体不是合法 JSON")
		return
	}

	input := req.BVID
	if input == "" {
		input = req.URL
	}

	// 真听/真看会比纯文字多一次媒体拉取和一次全模态推理，给足 4 分钟。
	ctx, cancel := context.WithTimeout(r.Context(), 240*time.Second)
	defer cancel()

	result, err := s.psycheWatcher.Watch(ctx, input, req.Random)
	if err != nil {
		switch {
		case errors.Is(err, psyche.ErrBusy):
			jsonError(w, http.StatusConflict, err.Error())
		case errors.Is(err, psyche.ErrDisabled):
			jsonError(w, http.StatusBadRequest, err.Error())
		default:
			jsonError(w, http.StatusInternalServerError, err.Error())
		}
		return
	}
	jsonResponse(w, map[string]any{"success": true, "result": result})
}

// handlePsycheListen 手动让她听一首歌（可以重复听同一首）。
func (s *Server) handlePsycheListen(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		jsonError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	if s.psycheWatcher == nil {
		jsonResponse(w, map[string]any{"success": false, "message": "心灵模块未初始化"})
		return
	}

	var req struct {
		Query  string `json:"query"`
		Random bool   `json:"random"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, http.StatusBadRequest, "请求体不是合法 JSON")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 240*time.Second)
	defer cancel()

	result, err := s.psycheWatcher.ListenMusic(ctx, req.Query, req.Random)
	if err != nil {
		switch {
		case errors.Is(err, psyche.ErrBusy):
			jsonError(w, http.StatusConflict, err.Error())
		case errors.Is(err, psyche.ErrDisabled):
			jsonError(w, http.StatusBadRequest, err.Error())
		default:
			jsonError(w, http.StatusInternalServerError, err.Error())
		}
		return
	}
	jsonResponse(w, map[string]any{"success": true, "result": result})
}

// handlePsycheActs 返回观看历史。
func (s *Server) handlePsycheActs(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		jsonError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	if s.psycheWatcher == nil {
		jsonResponse(w, map[string]any{"success": false, "message": "心灵模块未初始化"})
		return
	}
	limit := 20
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			limit = n
		}
	}
	beforeID := int64(0)
	if v := r.URL.Query().Get("before"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil {
			beforeID = n
		}
	}
	acts, hasMore, err := s.psycheWatcher.ActsPage(limit, beforeID)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, err.Error())
		return
	}
	jsonResponse(w, map[string]any{"success": true, "acts": acts, "has_more": hasMore})
}

// handlePsycheEnabled 运行时启停。
// body: {"enabled":true|false}
func (s *Server) handlePsycheEnabled(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut && r.Method != http.MethodPost {
		jsonError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	if s.psycheWatcher == nil {
		jsonResponse(w, map[string]any{"success": false, "message": "心灵模块未初始化"})
		return
	}
	var req struct {
		Enabled bool `json:"enabled"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, http.StatusBadRequest, "请求体不是合法 JSON")
		return
	}
	if err := s.psycheWatcher.SetEnabled(req.Enabled); err != nil {
		jsonError(w, http.StatusInternalServerError, err.Error())
		return
	}
	// 停用后立刻从工具表移除生活工具；启用后重新注册，模型下一轮才看得到。
	if s.psycheEnableHook != nil {
		s.psycheEnableHook(req.Enabled)
	}
	jsonResponse(w, map[string]any{"success": true, "enabled": req.Enabled})
}

// handlePsycheThoughts 返回最近的念头流。
func (s *Server) handlePsycheThoughts(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		jsonError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	if s.psycheWatcher == nil {
		jsonResponse(w, map[string]any{"success": false, "message": "心灵模块未初始化"})
		return
	}
	limit := 20
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			limit = n
		}
	}
	before, _ := strconv.ParseInt(strings.TrimSpace(r.URL.Query().Get("before")), 10, 64)
	list, hasMore, err := s.psycheWatcher.ThoughtsPage(limit, before)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, err.Error())
		return
	}
	jsonResponse(w, map[string]any{"success": true, "thoughts": list, "has_more": hasMore})
}

// handlePsycheThink 让她现在想一次（手动触发，跳过节流）。
func (s *Server) handlePsycheThink(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		jsonError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	if s.psycheWatcher == nil {
		jsonResponse(w, map[string]any{"success": false, "message": "心灵模块未初始化"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 120*time.Second)
	defer cancel()

	// 手动入口只放宽思考间隔；预算、任务去重、冷却、done_when 仍按自主任务校验。
	res, err := s.psycheWatcher.ThinkNow(ctx, psyche.ThinkTrigger{Manual: true, RelaxThrottle: true})
	if err != nil {
		switch {
		case errors.Is(err, psyche.ErrThinkBusy):
			jsonError(w, http.StatusConflict, err.Error())
		case errors.Is(err, psyche.ErrDisabled):
			jsonError(w, http.StatusBadRequest, err.Error())
		default:
			var cooling *psyche.ErrThinkCooling
			if errors.As(err, &cooling) {
				jsonError(w, http.StatusConflict, err.Error())
				return
			}
			jsonError(w, http.StatusInternalServerError, err.Error())
		}
		return
	}
	jsonResponse(w, map[string]any{"success": true, "result": res})
}

// handlePsycheDiaries 返回最近的日记。
func (s *Server) handlePsycheDiaries(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		jsonError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	if s.psycheWatcher == nil {
		jsonResponse(w, map[string]any{"success": false, "message": "心灵模块未初始化"})
		return
	}
	limit := 10
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			limit = n
		}
	}
	list, err := s.psycheWatcher.Diaries(limit)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, err.Error())
		return
	}
	jsonResponse(w, map[string]any{"success": true, "diaries": list})
}

// handlePsycheDiary 手动让她写今天的日记（即便还没攒够念头）。
func (s *Server) handlePsycheDiary(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		jsonError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	if s.psycheWatcher == nil {
		jsonResponse(w, map[string]any{"success": false, "message": "心灵模块未初始化"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 120*time.Second)
	defer cancel()

	res, err := s.psycheWatcher.WriteDiaryNow(ctx, true)
	if err != nil {
		switch {
		case errors.Is(err, psyche.ErrDiaryBusy):
			jsonError(w, http.StatusConflict, err.Error())
		case errors.Is(err, psyche.ErrDisabled):
			jsonError(w, http.StatusBadRequest, err.Error())
		default:
			jsonError(w, http.StatusInternalServerError, err.Error())
		}
		return
	}
	jsonResponse(w, map[string]any{"success": true, "result": res})
}

// handlePsycheSelf 读取/更新自我卡。
func (s *Server) handlePsycheSelf(w http.ResponseWriter, r *http.Request) {
	if s.psycheWatcher == nil {
		jsonResponse(w, map[string]any{"success": false, "message": "心灵模块未初始化"})
		return
	}
	switch r.Method {
	case http.MethodGet:
		card, err := s.psycheWatcher.SelfCard()
		if err != nil {
			jsonError(w, http.StatusInternalServerError, err.Error())
			return
		}
		jsonResponse(w, map[string]any{"success": true, "self": card})
	case http.MethodPost:
		ctx, cancel := context.WithTimeout(r.Context(), 120*time.Second)
		defer cancel()
		card, err := s.psycheWatcher.RefreshSelf(ctx)
		if err != nil {
			switch {
			case errors.Is(err, psyche.ErrSelfBusy):
				jsonError(w, http.StatusConflict, err.Error())
			case errors.Is(err, psyche.ErrDisabled):
				jsonError(w, http.StatusBadRequest, err.Error())
			default:
				jsonError(w, http.StatusInternalServerError, err.Error())
			}
			return
		}
		jsonResponse(w, map[string]any{"success": true, "self": card})
	default:
		jsonError(w, http.StatusMethodNotAllowed, "Method not allowed")
	}
}

// handlePsycheSpeak 让她主动说一句。body 可选 {"group_id":"..."}，不传则自己挑最近活跃的群。
func (s *Server) handlePsycheSpeak(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		jsonError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	if s.psycheWatcher == nil {
		jsonResponse(w, map[string]any{"success": false, "message": "心灵模块未初始化"})
		return
	}
	var req struct {
		GroupID string `json:"group_id"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)

	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()

	res, err := s.psycheWatcher.SpeakNow(ctx, req.GroupID, true)
	if err != nil {
		switch {
		case errors.Is(err, psyche.ErrSpeakBusy):
			jsonError(w, http.StatusConflict, err.Error())
		case errors.Is(err, psyche.ErrDisabled):
			jsonError(w, http.StatusBadRequest, err.Error())
		default:
			jsonError(w, http.StatusInternalServerError, err.Error())
		}
		return
	}
	if res == nil {
		jsonResponse(w, map[string]any{"success": false, "message": "最近没有活跃的群，暂时没地方说话"})
		return
	}
	jsonResponse(w, map[string]any{"success": true, "result": res})
}

// handlePsycheWeb 让她打开一个网页读一读。
func (s *Server) handlePsycheWeb(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		jsonError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	if s.psycheWatcher == nil {
		jsonResponse(w, map[string]any{"success": false, "message": "心灵模块未初始化"})
		return
	}
	var req struct {
		URL   string `json:"url"`
		Query string `json:"query"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, http.StatusBadRequest, "请求体不是合法 JSON")
		return
	}
	if req.URL == "" && req.Query == "" {
		jsonError(w, http.StatusBadRequest, "需要提供 url 或 query")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 120*time.Second)
	defer cancel()

	var (
		res any
		err error
	)
	if req.Query != "" && req.URL == "" {
		res, err = s.psycheWatcher.SearchWeb(ctx, req.Query)
	} else {
		res, err = s.psycheWatcher.ReadWeb(ctx, req.URL)
	}
	if err != nil {
		switch {
		case errors.Is(err, psyche.ErrBusy):
			jsonError(w, http.StatusConflict, err.Error())
		case errors.Is(err, psyche.ErrDisabled):
			jsonError(w, http.StatusBadRequest, err.Error())
		default:
			jsonError(w, http.StatusInternalServerError, err.Error())
		}
		return
	}
	jsonResponse(w, map[string]any{"success": true, "result": res})
}

// handlePsycheStimuli 返回待看队列。
func (s *Server) handlePsycheStimuli(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		jsonError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	if s.psycheWatcher == nil {
		jsonResponse(w, map[string]any{"success": false, "message": "心灵模块未初始化"})
		return
	}
	status := r.URL.Query().Get("status")
	if status == "" {
		status = "pending"
	}
	limit := 20
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			limit = n
		}
	}
	list, err := s.psycheWatcher.Stimuli(status, limit)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, err.Error())
		return
	}
	jsonResponse(w, map[string]any{"success": true, "stimuli": list})
}

// handlePsycheWishes 读取/操作她的愿望池。
// GET  返回列表（status 为空则全部）
// POST {"action":"add|pause|done|drop","title":"...","id":1}
func (s *Server) handlePsycheWishes(w http.ResponseWriter, r *http.Request) {
	if s.psycheWatcher == nil {
		jsonResponse(w, map[string]any{"success": false, "message": "心灵模块未初始化"})
		return
	}
	switch r.Method {
	case http.MethodGet:
		status := strings.TrimSpace(r.URL.Query().Get("status"))
		list, err := s.psycheWatcher.Wishes(status, 50)
		if err != nil {
			jsonError(w, http.StatusInternalServerError, err.Error())
			return
		}
		jsonResponse(w, map[string]any{"success": true, "items": list})

	case http.MethodPost:
		var req struct {
			Action string `json:"action"`
			Title  string `json:"title"`
			ID     int64  `json:"id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			jsonError(w, http.StatusBadRequest, "请求体不是合法 JSON")
			return
		}
		msg, err := s.psycheWatcher.ManageWish(req.Action, req.Title, req.ID)
		if err != nil {
			jsonResponse(w, map[string]any{"success": false, "message": err.Error()})
			return
		}
		jsonResponse(w, map[string]any{"success": true, "message": msg})
	default:
		jsonError(w, http.StatusMethodNotAllowed, "Method not allowed")
	}
}

// handlePsycheStimulusAction 让一条待看被观看或忽略。
// POST /api/psyche/stimuli/{id}  body: {"action":"open"|"ignore"}
func (s *Server) handlePsycheStimulusAction(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		jsonError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	if s.psycheWatcher == nil {
		jsonResponse(w, map[string]any{"success": false, "message": "心灵模块未初始化"})
		return
	}
	idStr := strings.TrimPrefix(r.URL.Path, "/api/psyche/stimuli/")
	id, err := strconv.ParseInt(strings.Trim(idStr, "/"), 10, 64)
	if err != nil || id <= 0 {
		jsonError(w, http.StatusBadRequest, "待看 id 不合法")
		return
	}
	var req struct {
		Action string `json:"action"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, http.StatusBadRequest, "请求体不是合法 JSON")
		return
	}

	switch req.Action {
	case "ignore":
		if err := s.psycheWatcher.IgnoreStimulus(id); err != nil {
			jsonError(w, http.StatusInternalServerError, err.Error())
			return
		}
		jsonResponse(w, map[string]any{"success": true})
	case "open":
		ctx, cancel := context.WithTimeout(r.Context(), 120*time.Second)
		defer cancel()
		res, err := s.psycheWatcher.OpenStimulus(ctx, id)
		if err != nil {
			if errors.Is(err, psyche.ErrBusy) {
				jsonError(w, http.StatusConflict, err.Error())
				return
			}
			jsonError(w, http.StatusInternalServerError, err.Error())
			return
		}
		jsonResponse(w, map[string]any{"success": true, "result": res})
	default:
		jsonError(w, http.StatusBadRequest, "action 只支持 open 或 ignore")
	}
}

// handlePsychePending 读取/处理待确认操作。
// GET  ?status=pending
// POST /api/psyche/pending/{id}  body: {"action":"approve"|"reject"}
func (s *Server) handlePsychePending(w http.ResponseWriter, r *http.Request) {
	if s.psycheWatcher == nil {
		jsonResponse(w, map[string]any{"success": false, "message": "心灵模块未初始化"})
		return
	}

	switch r.Method {
	case http.MethodGet:
		status := strings.TrimSpace(r.URL.Query().Get("status"))
		if status == "" {
			status = "pending"
		}
		list, err := s.psycheWatcher.PendingOps(status, 50)
		if err != nil {
			jsonError(w, http.StatusInternalServerError, err.Error())
			return
		}
		jsonResponse(w, map[string]any{"success": true, "items": list})

	case http.MethodPost:
		idStr := strings.TrimPrefix(r.URL.Path, "/api/psyche/pending/")
		id, err := strconv.ParseInt(strings.Trim(idStr, "/"), 10, 64)
		if err != nil || id <= 0 {
			jsonError(w, http.StatusBadRequest, "待办 id 不合法")
			return
		}
		var req struct {
			Action string `json:"action"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			jsonError(w, http.StatusBadRequest, "请求体不是合法 JSON")
			return
		}
		switch req.Action {
		case "approve":
			err = s.psycheWatcher.ApprovePendingOp(id, true)
		case "reject":
			err = s.psycheWatcher.ApprovePendingOp(id, false)
		default:
			jsonError(w, http.StatusBadRequest, "action 只支持 approve 或 reject")
			return
		}
		if err != nil {
			jsonResponse(w, map[string]any{"success": false, "message": err.Error()})
			return
		}
		jsonResponse(w, map[string]any{"success": true})

	default:
		jsonError(w, http.StatusMethodNotAllowed, "Method not allowed")
	}
}

// handlePsycheBiliEvents 返回别人在 B 站 @ 她 / 回复她的记录。
func (s *Server) handlePsycheBiliEvents(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		jsonError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	if s.psycheWatcher == nil {
		jsonResponse(w, map[string]any{"success": false, "message": "心灵模块未初始化"})
		return
	}
	status := strings.TrimSpace(r.URL.Query().Get("status"))
	list, err := s.psycheWatcher.BiliEvents(status, 50)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, err.Error())
		return
	}
	jsonResponse(w, map[string]any{"success": true, "items": list})
}

// handlePsycheBiliAccount 查一次她的 B 站账号登录状态。
func (s *Server) handlePsycheBiliAccount(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		jsonError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	if s.psycheWatcher == nil {
		jsonResponse(w, map[string]any{"success": false, "message": "心灵模块未初始化"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	info := s.psycheWatcher.VerifyBiliAccount(ctx)
	jsonResponse(w, map[string]any{"success": true, "account": info})
}

// handlePsycheBiliQRStart 生成 B 站扫码登录二维码。
func (s *Server) handlePsycheBiliQRStart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		jsonError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	if s.psycheWatcher == nil {
		jsonResponse(w, map[string]any{"success": false, "message": "心灵模块未初始化"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	qr, err := s.psycheWatcher.BiliQRLoginStart(ctx)
	if err != nil {
		jsonResponse(w, map[string]any{"success": false, "message": err.Error()})
		return
	}
	png, err := qrcode.Encode(qr.URL, qrcode.Medium, 260)
	if err != nil {
		jsonResponse(w, map[string]any{"success": false, "message": "生成二维码图片失败"})
		return
	}
	jsonResponse(w, map[string]any{
		"success": true,
		"key":     qr.Key,
		"image":   "data:image/png;base64," + base64.StdEncoding.EncodeToString(png),
	})
}

// handlePsycheBiliQRPoll 轮询扫码状态；成功后写回 config.yaml。
func (s *Server) handlePsycheBiliQRPoll(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		jsonError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	if s.psycheWatcher == nil {
		jsonResponse(w, map[string]any{"success": false, "message": "心灵模块未初始化"})
		return
	}
	key := strings.TrimSpace(r.URL.Query().Get("key"))
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	status, acc, err := s.psycheWatcher.BiliQRLoginPoll(ctx, key)
	if err != nil {
		jsonResponse(w, map[string]any{"success": false, "status": status, "message": err.Error()})
		return
	}
	resp := map[string]any{"success": true, "status": status}
	if status != "success" {
		jsonResponse(w, resp)
		return
	}
	if err := saveBiliAccountToYAML(acc); err != nil {
		resp["message"] = "登录成功，但写回配置失败：" + err.Error()
	} else {
		resp["message"] = "登录成功，账号已保存"
	}
	if info := s.psycheWatcher.VerifyBiliAccount(ctx); info != nil {
		resp["account"] = info
	}
	jsonResponse(w, resp)
}

// handlePsycheBiliOutbox 返回她发出去的 B 站评论和回复。
func (s *Server) handlePsycheBiliOutbox(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		jsonError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	if s.psycheWatcher == nil {
		jsonResponse(w, map[string]any{"success": false, "message": "心灵模块未初始化"})
		return
	}
	status := strings.TrimSpace(r.URL.Query().Get("status"))
	list, err := s.psycheWatcher.BiliOutbox(status, 50)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, err.Error())
		return
	}
	jsonResponse(w, map[string]any{"success": true, "items": list})
}

// handlePsycheBiliOutboxItem 删除一条本地发送记录（不撤回 B 站上的评论）。
// DELETE /api/psyche/bili/outbox/{id}
func (s *Server) handlePsycheBiliOutboxItem(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		jsonError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	if s.psycheWatcher == nil {
		jsonResponse(w, map[string]any{"success": false, "message": "心灵模块未初始化"})
		return
	}
	raw := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/psyche/bili/outbox/"), "/")
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		jsonError(w, http.StatusBadRequest, "记录 id 不合法")
		return
	}
	if err := s.psycheWatcher.DeleteBiliOutbox(id); err != nil {
		jsonError(w, http.StatusInternalServerError, err.Error())
		return
	}
	jsonResponse(w, map[string]any{"success": true})
}

// handlePsycheBiliCleanup 删除测试期发出去的评论/回复。
func (s *Server) handlePsycheBiliCleanup(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		jsonError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	if s.psycheWatcher == nil {
		jsonResponse(w, map[string]any{"success": false, "message": "心灵模块未初始化"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	n, err := s.psycheWatcher.CleanupBiliTestComments(ctx)
	if err != nil {
		jsonResponse(w, map[string]any{"success": false, "message": err.Error()})
		return
	}
	jsonResponse(w, map[string]any{"success": true, "deleted": n})
}

// handlePsycheBiliWhitelist 读写"可以 @ 的人"名单，并同步写回 config.yaml。
func (s *Server) handlePsycheBiliWhitelist(w http.ResponseWriter, r *http.Request) {
	if s.psycheWatcher == nil {
		jsonResponse(w, map[string]any{"success": false, "message": "心灵模块未初始化"})
		return
	}
	switch r.Method {
	case http.MethodGet:
		jsonResponse(w, map[string]any{
			"success": true,
			"items":   s.psycheWatcher.BiliMentionWhitelist(),
		})
	case http.MethodPost:
		var req struct {
			Items []config.PsycheBiliMentionTarget `json:"items"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			jsonError(w, http.StatusBadRequest, "请求体不是合法 JSON")
			return
		}
		if len(req.Items) > 20 {
			jsonError(w, http.StatusBadRequest, "白名单最多 20 个人")
			return
		}
		items := make([]config.PsycheBiliMentionTarget, 0, len(req.Items))
		for _, it := range req.Items {
			it.Mid = strings.TrimSpace(it.Mid)
			it.Name = cleanConfigText(it.Name, 20)
			it.Relation = cleanConfigText(it.Relation, 20)
			if it.Mid == "" && it.Name == "" {
				continue
			}
			items = append(items, it)
		}
		if err := saveBiliWhitelistToYAML(items); err != nil {
			jsonResponse(w, map[string]any{"success": false, "message": "写入 config.yaml 失败：" + err.Error()})
			return
		}
		s.psycheWatcher.SetBiliMentionWhitelist(items)
		jsonResponse(w, map[string]any{"success": true, "items": items, "message": "白名单已保存，配置会自动热加载"})
	default:
		jsonError(w, http.StatusMethodNotAllowed, "Method not allowed")
	}
}

func cleanConfigText(s string, max int) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
	r := []rune(s)
	if len(r) > max {
		s = string(r[:max])
	}
	return s
}
