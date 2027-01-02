package main

// personas.go：艺术工坊统一人设库代理。
//
// 人设数据只有一份：宿主 Lunar_Harness 的 engine/persona 统一人设库
// （内置人设 + 通用基础人设 + 用户自定义人设，含设定类 / 外观类 / 合照 / Q版等格式渲染结果）。
// 艺术工坊不解析、不缓存第二份副本，GET /api/personas 直接代理宿主 GET /personas；
// 宿主不可用时返回 502 与明确错误，让前端提示用户先启动 Lunar_Harness。

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

type PersonaProfile struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	FullName    string   `json:"fullName,omitempty"`
	Aliases     []string `json:"aliases,omitempty"`
	Summary     string   `json:"summary,omitempty"`
	Appearance  string   `json:"appearance,omitempty"`
	Outfit      string   `json:"outfit,omitempty"`
	OutfitChibi string   `json:"outfitChibi,omitempty"`
	Gender      string   `json:"gender,omitempty"`
	// Source：builtin（内置）/ generic（通用基础）/ custom（自定义）
	Source string `json:"source"`
	Preset bool   `json:"preset"`

	// 统一人设库按格式渲染好的外观结果（由宿主计算，前端直接取用）。
	Look             string            `json:"look,omitempty"`
	LookChibi        string            `json:"lookChibi,omitempty"`
	Group            string            `json:"group,omitempty"`
	GroupChibi       string            `json:"groupChibi,omitempty"`
	FamilyAppearance string            `json:"familyAppearance,omitempty"`
	Formats          map[string]string `json:"formats,omitempty"`

	// 演出设定字段（宿主统一人设库提供）。
	Role                   string   `json:"role,omitempty"`
	Tagline                string   `json:"tagline,omitempty"`
	PerformancePersonality string   `json:"performancePersonality,omitempty"`
	Perspective            string   `json:"perspective,omitempty"`
	SpeechStyle            string   `json:"speechStyle,omitempty"`
	Catchphrases           []string `json:"catchphrases,omitempty"`
	Dynamics               string   `json:"dynamics,omitempty"`
	TTSInstruct            string   `json:"ttsInstruct,omitempty"`
	AppearanceBrief        string   `json:"appearanceBrief,omitempty"`
	DefaultAction          string   `json:"defaultAction,omitempty"`
}

type PersonaListResponse struct {
	OK           bool             `json:"ok"`
	Source       string           `json:"source"`
	CustomSource string           `json:"customSource"`
	CustomError  string           `json:"customError,omitempty"`
	Personas     []PersonaProfile `json:"personas"`
	PresetCount  int              `json:"presetCount"`
	BuiltinCount int              `json:"builtinCount"`
	GenericCount int              `json:"genericCount"`
	CustomCount  int              `json:"customCount"`
	Error        string           `json:"error,omitempty"`
}

// loadPersonas 代理宿主统一人设库 GET /personas。
func (a *App) loadPersonas(ctx context.Context) (PersonaListResponse, error) {
	if a.Upstream == nil {
		return PersonaListResponse{}, fmt.Errorf("Lunar_Harness 未连接，无法读取统一人设库")
	}
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	raw, status, err := a.Upstream.GetJSON(cctx, "/personas")
	if err != nil {
		return PersonaListResponse{}, fmt.Errorf("读取统一人设库失败：%w", err)
	}
	if status != http.StatusOK {
		msg := extractAPIError(raw, fmt.Sprintf("Lunar_Harness 返回 HTTP %d", status))
		return PersonaListResponse{}, fmt.Errorf("读取统一人设库失败：%s", msg)
	}
	var resp PersonaListResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		return PersonaListResponse{}, fmt.Errorf("统一人设库响应无法解析：%w", err)
	}
	if !resp.OK {
		msg := strings.TrimSpace(resp.Error)
		if msg == "" {
			msg = "宿主返回失败"
		}
		return PersonaListResponse{}, fmt.Errorf("读取统一人设库失败：%s", msg)
	}
	if resp.Personas == nil {
		resp.Personas = []PersonaProfile{}
	}
	if resp.BuiltinCount == 0 && resp.GenericCount == 0 && resp.PresetCount == 0 {
		for _, p := range resp.Personas {
			switch p.Source {
			case "custom":
				resp.CustomCount++
			case "generic":
				resp.GenericCount++
				resp.PresetCount++
			default:
				resp.BuiltinCount++
				resp.PresetCount++
			}
		}
	}
	return resp, nil
}

// handlePersonas GET /api/personas：返回宿主统一人设库全量数据（不筛选、不缓存副本）。
func (a *App) handlePersonas(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "只支持 GET")
		return
	}
	resp, err := a.loadPersonas(r.Context())
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, resp)
}
