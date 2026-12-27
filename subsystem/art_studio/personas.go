package main

// personas.go：艺术工坊统一人设库。
//
// 数据来源与宿主 Painter 完全同源，分为两类：
//  1. 预设外观人设：项目内置角色外观提示词库
//     subsystem/assets_embed/assets/prompts/painterCharacters.md（月华 / 琉璃 / 瞳瞳）。
//  2. 自定义人设：宿主角色库 character.db 的 painter_characters 表
//     （由 Painter 的 create_character 工具写入，经宿主 /knowledge/ 原生 SQL 接口读取）。
//
// 这里只做解析、合并与 HTTP 暴露，不保存第二份副本。

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	personaPresetRelPath  = "subsystem/assets_embed/assets/prompts/painterCharacters.md"
	personaCustomSourceID = "local_data/database/character.db#painter_characters"
	personaCustomPrefix   = "custom:"
)

type PersonaProfile struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	FullName    string `json:"fullName,omitempty"`
	Summary     string `json:"summary"`
	Appearance  string `json:"appearance"`
	Outfit      string `json:"outfit"`
	OutfitChibi string `json:"outfitChibi,omitempty"`
	Gender      string `json:"gender,omitempty"`
	Source      string `json:"source"` // preset | custom
	Preset      bool   `json:"preset"`
}

type personaPresetMeta struct {
	id       string
	name     string
	fullName string
	summary  string
}

// 默认预设外观人设：按用户可见名称排序为 月华、琉璃、瞳瞳。
// 外貌原文来自 painterCharacters.md，这里只登记 ID 与展示元信息。
var personaPresetMetaList = []personaPresetMeta{
	{id: "yuehua", name: "月华", summary: "黑长直 · 深红瞳 · 黑色哥特"},
	{id: "liuli", name: "琉璃", summary: "银白卷发 · 蓝紫瞳 · 星空白裙"},
	{id: "tongtong", name: "瞳瞳", fullName: "语瞳（瞳瞳）", summary: "粉卷发 · 蓝紫瞳 · 樱花洛丽塔"},
}

func personaPromptPath(root string) string {
	return filepath.Join(root, "subsystem", "assets_embed", "assets", "prompts", "painterCharacters.md")
}

// loadPresetPersonas 从统一提示词库解析默认三个预设外观人设；文件每次读取，修改后可即时生效。
func (a *App) loadPresetPersonas() ([]PersonaProfile, string, error) {
	abs := personaPromptPath(a.Root)
	raw, err := os.ReadFile(abs)
	if err != nil {
		return nil, "", fmt.Errorf("读取人设库失败（%s）：%w", abs, err)
	}
	profiles, err := parsePersonaMarkdown(string(raw))
	if err != nil {
		return nil, "", err
	}
	return profiles, personaPresetRelPath, nil
}

// loadCustomPersonas 通过宿主 /knowledge/ 原生 SQL 接口读取角色库 character.db 的 painter_characters 表。
// 复用宿主 Painter 的自定义角色库，不在 Art Studio 建立第二份存储。
func (a *App) loadCustomPersonas(ctx context.Context) ([]PersonaProfile, error) {
	if a.Upstream == nil {
		return nil, fmt.Errorf("Lunar_Harness 未连接，无法读取自定义角色库")
	}
	cctx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()
	raw, status, err := a.Upstream.PostJSON(cctx, "/knowledge/", map[string]any{
		"sql":    "SELECT key, value FROM painter_characters ORDER BY rowid",
		"params": []any{},
		"db":     "character",
	})
	if err != nil {
		return nil, fmt.Errorf("读取自定义角色库失败：%w", err)
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("读取自定义角色库失败：Lunar_Harness 返回 HTTP %d", status)
	}
	var resp struct {
		Success bool   `json:"success"`
		Error   string `json:"error"`
		Results []struct {
			Success bool             `json:"success"`
			Error   string           `json:"error"`
			Rows    []map[string]any `json:"rows"`
		} `json:"results"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, fmt.Errorf("自定义角色库响应无法解析：%w", err)
	}
	if !resp.Success {
		msg := strings.TrimSpace(resp.Error)
		if msg == "" {
			msg = "宿主返回失败"
		}
		return nil, fmt.Errorf("读取自定义角色库失败：%s", msg)
	}
	out := make([]PersonaProfile, 0)
	for _, result := range resp.Results {
		if !result.Success {
			if strings.TrimSpace(result.Error) != "" {
				return nil, fmt.Errorf("读取自定义角色库失败：%s", strings.TrimSpace(result.Error))
			}
			continue
		}
		for _, row := range result.Rows {
			key := strings.TrimSpace(fmt.Sprint(row["key"]))
			if row["key"] == nil {
				key = ""
			}
			value, _ := row["value"].(string)
			profile, ok := parseCustomPersonaRow(key, value)
			if !ok {
				continue
			}
			out = append(out, profile)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func parseCustomPersonaRow(key, raw string) (PersonaProfile, bool) {
	var rec struct {
		Name        string `json:"name"`
		Gender      string `json:"gender"`
		Appearance  string `json:"appearance"`
		OutfitFull  string `json:"outfitFull"`
		OutfitChibi string `json:"outfitChibi"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(raw)), &rec); err != nil {
		return PersonaProfile{}, false
	}
	name := strings.TrimSpace(rec.Name)
	if name == "" {
		name = strings.TrimSpace(key)
	}
	appearance := strings.TrimSpace(rec.Appearance)
	if name == "" || appearance == "" {
		return PersonaProfile{}, false
	}
	outfit := strings.TrimSpace(rec.OutfitFull)
	if outfit == "" {
		outfit = strings.TrimSpace(rec.OutfitChibi)
	}
	gender := strings.TrimSpace(rec.Gender)
	if gender == "" {
		gender = "女"
	}
	summary := "自定义角色 · " + gender + " · " + excerptRunes(appearance, 18)
	return PersonaProfile{
		ID:          personaCustomPrefix + name,
		Name:        name,
		Summary:     summary,
		Appearance:  appearance,
		Outfit:      outfit,
		OutfitChibi: strings.TrimSpace(rec.OutfitChibi),
		Gender:      gender,
		Source:      "custom",
		Preset:      false,
	}, true
}

func excerptRunes(text string, limit int) string {
	rs := []rune(strings.TrimSpace(text))
	if limit <= 0 || len(rs) <= limit {
		return string(rs)
	}
	return string(rs[:limit]) + "…"
}

// loadAllPersonas 合并预设外观人设与宿主自定义人设。
// 合并规则与宿主 Painter 的 mergeProfiles 一致：同名自定义角色覆盖预设。
// 自定义角色读取失败不影响预设人设返回，错误通过第二个返回值带回给前端提示。
func (a *App) loadAllPersonas(ctx context.Context) ([]PersonaProfile, string, error) {
	presets, source, err := a.loadPresetPersonas()
	if err != nil {
		return nil, "", err
	}
	customs, customErr := a.loadCustomPersonas(ctx)
	if len(customs) > 0 {
		customNames := make(map[string]bool, len(customs))
		for _, p := range customs {
			customNames[p.Name] = true
		}
		merged := make([]PersonaProfile, 0, len(presets)+len(customs))
		for _, p := range presets {
			if !customNames[p.Name] {
				merged = append(merged, p)
			}
		}
		presets = append(merged, customs...)
	}
	return presets, source, customErr
}

func parsePersonaMarkdown(text string) ([]PersonaProfile, error) {
	// sections[角色名][小节名] = 正文；标题路径与 Painter 的 prompts.go 解析规则一致。
	sections := map[string]map[string]string{}
	var curChar, curSection string
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	var body []string
	commit := func() {
		if curChar == "" || curSection == "" {
			return
		}
		if sections[curChar] == nil {
			sections[curChar] = map[string]string{}
		}
		value := strings.TrimSpace(strings.Join(body, "\n"))
		if value != "" {
			sections[curChar][curSection] = value
		}
		body = nil
	}
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "## ") && !strings.HasPrefix(trimmed, "### ") {
			commit()
			curChar = strings.TrimSpace(strings.TrimPrefix(trimmed, "## "))
			curSection = ""
			continue
		}
		if strings.HasPrefix(trimmed, "### ") {
			commit()
			curSection = strings.TrimSpace(strings.TrimPrefix(trimmed, "### "))
			continue
		}
		if curChar != "" && curSection != "" {
			body = append(body, line)
		}
	}
	commit()

	// 统一提示词库里的角色标题为正式名「语瞳」，对外展示为「瞳瞳」。
	byTitle := map[string]PersonaProfile{}
	for char, secs := range sections {
		appearance := strings.TrimSpace(secs["基础外观"])
		if appearance == "" {
			continue
		}
		outfit := strings.TrimSpace(secs["默认服装-全尺寸"])
		outfitChibi := strings.TrimSpace(secs["默认服装-Q版"])
		byTitle[char] = PersonaProfile{
			ID:          char,
			Name:        char,
			Summary:     "预设外观",
			Appearance:  appearance,
			Outfit:      outfit,
			OutfitChibi: outfitChibi,
			Gender:      "女",
			Source:      "preset",
			Preset:      true,
		}
	}
	titleByPreset := map[string]string{"yuehua": "月华", "liuli": "琉璃", "tongtong": "语瞳"}
	out := make([]PersonaProfile, 0, len(personaPresetMetaList))
	for _, meta := range personaPresetMetaList {
		title := titleByPreset[meta.id]
		p, ok := byTitle[title]
		if !ok {
			return nil, fmt.Errorf("统一人设库缺少预设人设「%s」", title)
		}
		p.ID = meta.id
		p.Name = meta.name
		p.FullName = meta.fullName
		p.Summary = meta.summary
		out = append(out, p)
	}
	return out, nil
}

// handlePersonas GET /api/personas：返回统一人设库（预设外观人设 + 宿主自定义角色）。
func (a *App) handlePersonas(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "只支持 GET")
		return
	}
	personas, source, customErr := a.loadAllPersonas(r.Context())
	if source == "" {
		// 预设库本身读取失败（loadAllPersonas 会返回 source 为空）
		if len(personas) == 0 && customErr != nil {
			writeJSONError(w, http.StatusInternalServerError, customErr.Error())
			return
		}
	}
	if personas == nil {
		personas = []PersonaProfile{}
	}
	presetCount, customCount := 0, 0
	for _, p := range personas {
		if p.Source == "custom" {
			customCount++
		} else {
			presetCount++
		}
	}
	payload := map[string]any{
		"ok":           true,
		"source":       source,
		"personas":     personas,
		"presetCount":  presetCount,
		"customCount":  customCount,
		"customSource": personaCustomSourceID,
	}
	if customErr != nil {
		payload["customError"] = customErr.Error()
	}
	writeJSON(w, http.StatusOK, payload)
}
