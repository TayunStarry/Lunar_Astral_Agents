package webui

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"YaraFlow/internal/psyche"
)

// handlePsycheTasks 任务列表 / 手动派一件。
//
//	GET  /api/psyche/tasks?status=queued&limit=20
//	POST /api/psyche/tasks  {"goal":"...","target":"...","group_id":"...","budget":0}
func (s *Server) handlePsycheTasks(w http.ResponseWriter, r *http.Request) {
	if s.psycheWatcher == nil {
		jsonResponse(w, map[string]any{"success": false, "message": "心灵模块未初始化"})
		return
	}
	switch r.Method {
	case http.MethodGet:
		status := strings.TrimSpace(r.URL.Query().Get("status"))
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		if limit <= 0 {
			limit = 20
		}
		list, err := s.psycheWatcher.Tasks(status, limit)
		if err != nil {
			jsonError(w, http.StatusInternalServerError, err.Error())
			return
		}
		jsonResponse(w, map[string]any{"success": true, "tasks": list, "total": len(list)})
	case http.MethodPost:
		var req struct {
			Goal        string   `json:"goal"`
			Target      string   `json:"target"`
			GroupID     string   `json:"group_id"`
			Budget      int      `json:"budget"`
			Deliverable string   `json:"deliverable"`
			Inputs      []string `json:"inputs"`
			DoneWhen    []string `json:"done_when"`
			Mode        string   `json:"mode"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			jsonError(w, http.StatusBadRequest, "请求体不是合法 JSON")
			return
		}
		if strings.TrimSpace(req.Goal) == "" && strings.TrimSpace(req.Target) == "" {
			jsonError(w, http.StatusBadRequest, "至少给一个 goal 或 target")
			return
		}
		origin := psyche.TaskOriginStimulus // 手动派的活不是她自主想出来的
		if strings.TrimSpace(req.GroupID) != "" {
			origin = psyche.TaskOriginChat
		}
		id, err := s.psycheWatcher.EnqueueTask(psyche.TaskSpec{
			Origin:      origin,
			SourceGroup: strings.TrimSpace(req.GroupID),
			Goal:        strings.TrimSpace(req.Goal),
			Target:      strings.TrimSpace(req.Target),
			Budget:      req.Budget,
			Brief: psyche.TaskBrief{
				Objective:   strings.TrimSpace(req.Goal),
				Deliverable: strings.TrimSpace(req.Deliverable),
				Inputs:      req.Inputs,
				DoneWhen:    req.DoneWhen,
				Mode:        strings.TrimSpace(req.Mode),
			},
		})
		if err != nil {
			jsonError(w, http.StatusBadRequest, err.Error())
			return
		}
		jsonResponse(w, map[string]any{"success": true, "id": id})
	default:
		jsonError(w, http.StatusMethodNotAllowed, "Method not allowed")
	}
}

// handlePsycheTaskItem 任务详情 / 续跑 / 放弃 / 删除。
//
//	GET    /api/psyche/tasks/{id}
//	POST   /api/psyche/tasks/{id}  {"action":"resume"|"abandon"}
//	DELETE /api/psyche/tasks/{id}  连同任务工作区一起删除
func (s *Server) handlePsycheTaskItem(w http.ResponseWriter, r *http.Request) {
	if s.psycheWatcher == nil {
		jsonResponse(w, map[string]any{"success": false, "message": "心灵模块未初始化"})
		return
	}
	idStr := strings.TrimPrefix(r.URL.Path, "/api/psyche/tasks/")
	id, err := strconv.ParseInt(strings.TrimSpace(idStr), 10, 64)
	if err != nil || id <= 0 {
		jsonError(w, http.StatusBadRequest, "任务编号不对")
		return
	}
	switch r.Method {
	case http.MethodGet:
		detail, err := s.psycheWatcher.TaskDetail(id)
		if err != nil {
			jsonError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if detail == nil {
			jsonError(w, http.StatusNotFound, "任务不存在")
			return
		}
		detail["success"] = true
		jsonResponse(w, detail)
	case http.MethodPost:
		var req struct {
			Action string `json:"action"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			jsonError(w, http.StatusBadRequest, "请求体不是合法 JSON")
			return
		}
		switch strings.TrimSpace(req.Action) {
		case "resume":
			err = s.psycheWatcher.ResumeTask(id)
		case "abandon":
			err = s.psycheWatcher.AbandonTask(id)
		default:
			jsonError(w, http.StatusBadRequest, "action 只能是 resume / abandon")
			return
		}
		if err != nil {
			jsonError(w, http.StatusBadRequest, err.Error())
			return
		}
		jsonResponse(w, map[string]any{"success": true, "message": fmt.Sprintf("任务 #%d %s 已处理", id, req.Action)})
	case http.MethodDelete:
		if err := s.psycheWatcher.DeleteTask(id); err != nil {
			jsonError(w, http.StatusBadRequest, err.Error())
			return
		}
		jsonResponse(w, map[string]any{"success": true, "message": fmt.Sprintf("任务 #%d 和工作区已删除", id)})
	default:
		jsonError(w, http.StatusMethodNotAllowed, "Method not allowed")
	}
}
