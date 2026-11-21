package webui

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"YaraFlow/internal/knowledge"
	"YaraFlow/internal/plugin"
	"YaraFlow/internal/plugin/ltp9"

	"github.com/pelletier/go-toml/v2"
	"gopkg.in/yaml.v3"
)

// handleKnowledge 处理 /api/knowledge
func (s *Server) handleKnowledge(w http.ResponseWriter, r *http.Request) {
	if knowledge.DefaultManager == nil {
		jsonError(w, 500, "知识库管理器未初始化")
		return
	}

	switch r.Method {
	case "GET":
		s.listKnowledge(w, r)
	case "POST":
		s.addKnowledge(w, r)
	default:
		jsonError(w, 405, "Method not allowed")
	}
}

// handleKnowledgeAction 处理 /api/knowledge/{id} 和 /api/knowledge/search 等
func (s *Server) handleKnowledgeAction(w http.ResponseWriter, r *http.Request) {
	if knowledge.DefaultManager == nil {
		jsonError(w, 500, "知识库管理器未初始化")
		return
	}

	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/knowledge/"), "/")
	if len(parts) == 0 {
		s.handleKnowledge(w, r)
		return
	}

	first := parts[0]
	switch first {
	case "search":
		s.searchKnowledge(w, r)
	case "import":
		s.importFileKnowledge(w, r)
	default:
		// 解析为 ID
		id, err := strconv.ParseInt(first, 10, 64)
		if err != nil {
			jsonError(w, 400, "无效的知识条目 ID")
			return
		}
		switch r.Method {
		case "GET":
			s.getKnowledge(w, r, id)
		case "PUT":
			s.updateKnowledge(w, r, id)
		case "DELETE":
			s.deleteKnowledge(w, r, id)
		default:
			jsonError(w, 405, "Method not allowed")
		}
	}
}

func (s *Server) listKnowledge(w http.ResponseWriter, r *http.Request) {
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 {
		limit = 50
	}

	entries, total, err := knowledge.DefaultManager.ListEntries(offset, limit)
	if err != nil {
		jsonError(w, 500, fmt.Sprintf("查询知识库失败: %v", err))
		return
	}

	list := make([]map[string]any, 0, len(entries))
	for _, entry := range entries {
		list = append(list, entryToMap(entry))
	}

	jsonResponse(w, map[string]any{
		"success": true,
		"entries": list,
		"total":   total,
		"offset":  offset,
		"limit":   limit,
	})
}

func (s *Server) addKnowledge(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Content string   `json:"content"`
		Tags    []string `json:"tags"`
	}
	if err := readJSON(r, &req); err != nil {
		jsonError(w, 400, fmt.Sprintf("JSON 解析失败: %v", err))
		return
	}
	if req.Content == "" {
		jsonError(w, 400, "内容不能为空")
		return
	}

	entry, err := knowledge.DefaultManager.AddEntry(req.Content, req.Tags)
	if err != nil {
		jsonError(w, 500, fmt.Sprintf("添加知识条目失败: %v", err))
		return
	}

	jsonResponse(w, map[string]any{
		"success": true,
		"entry":   entryToMap(entry),
		"message": "知识条目已添加",
	})
}

func (s *Server) getKnowledge(w http.ResponseWriter, _ *http.Request, id int64) {
	entry, err := knowledge.DefaultManager.GetEntry(id)
	if err != nil {
		jsonError(w, 404, fmt.Sprintf("条目 #%d 不存在", id))
		return
	}
	jsonResponse(w, map[string]any{
		"success": true,
		"entry":   entryToMap(entry),
	})
}

func (s *Server) updateKnowledge(w http.ResponseWriter, r *http.Request, id int64) {
	var req struct {
		Content string   `json:"content"`
		Tags    []string `json:"tags"`
	}
	if err := readJSON(r, &req); err != nil {
		jsonError(w, 400, fmt.Sprintf("JSON 解析失败: %v", err))
		return
	}

	entry, err := knowledge.DefaultManager.UpdateEntry(id, req.Content, req.Tags)
	if err != nil {
		jsonError(w, 500, fmt.Sprintf("更新知识条目失败: %v", err))
		return
	}

	jsonResponse(w, map[string]any{
		"success": true,
		"entry":   entryToMap(entry),
		"message": "知识条目已更新",
	})
}

func (s *Server) deleteKnowledge(w http.ResponseWriter, _ *http.Request, id int64) {
	if err := knowledge.DefaultManager.DeleteEntry(id); err != nil {
		jsonError(w, 500, fmt.Sprintf("删除知识条目失败: %v", err))
		return
	}
	jsonResponse(w, map[string]any{
		"success": true,
		"message": fmt.Sprintf("知识条目 #%d 已删除", id),
	})
}

func (s *Server) searchKnowledge(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query().Get("q")
	if q == "" {
		jsonError(w, 400, "搜索关键词不能为空")
		return
	}

	mode := r.URL.Query().Get("mode") // "keyword" 或 "semantic"
	entries, err := knowledge.DefaultManager.SearchByKeyword(q, 20)
	if mode == "semantic" {
		entries, err = knowledge.DefaultManager.SearchSemantic(q, 20)
	}
	if err != nil {
		jsonError(w, 500, fmt.Sprintf("搜索失败: %v", err))
		return
	}

	list := make([]map[string]any, 0, len(entries))
	for _, entry := range entries {
		list = append(list, entryToMap(entry))
	}

	jsonResponse(w, map[string]any{
		"success": true,
		"query":   q,
		"results": list,
		"count":   len(list),
	})
}

func (s *Server) importFileKnowledge(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		jsonError(w, 405, "Method not allowed")
		return
	}

	// 限制 10MB
	r.ParseMultipartForm(10 << 20)
	file, header, err := r.FormFile("file")
	if err != nil {
		jsonError(w, 400, fmt.Sprintf("读取上传文件失败: %v", err))
		return
	}
	defer file.Close()

	// 读取文件内容
	buf := make([]byte, header.Size)
	if _, err := file.Read(buf); err != nil {
		jsonError(w, 500, fmt.Sprintf("读取文件内容失败: %v", err))
		return
	}

	content := string(buf)
	if content == "" {
		jsonError(w, 400, "文件内容为空")
		return
	}

	// 按行分割导入
	lines := strings.Split(content, "\n")
	imported := 0
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		_, err := knowledge.DefaultManager.AddEntry(line, []string{"imported"})
		if err != nil {
			continue
		}
		imported++
	}

	jsonResponse(w, map[string]any{
		"success":  true,
		"filename": header.Filename,
		"imported": imported,
		"message":  fmt.Sprintf("从 %s 导入 %d 条知识", header.Filename, imported),
	})
}

func entryToMap(e *knowledge.Entry) map[string]any {
	if e == nil {
		return nil
	}
	result := map[string]any{
		"id":         e.ID,
		"content":    e.Content,
		"tags":       e.Tags,
		"source":     e.Source,
		"created_at": e.CreatedAt,
		"updated_at": e.UpdatedAt,
	}
	if e.Tags == nil {
		result["tags"] = []string{}
	}
	return result
}

// ── 插件配置辅助 ──

func getPluginConfigContent(pluginID string) map[string]any {
	pluginDir := resolvePluginDir(pluginID)
	if pluginDir == "" {
		return nil
	}
	// 插件运行时配置文件统一为 YAML（config.yaml）
	configPath := filepath.Join(pluginDir, "config.yaml")
	data, err := os.ReadFile(configPath)
	if err != nil {
		// 配置文件尚不存在（首次运行，由插件自动生成）
		return map[string]any{"note": "无配置文件", "path": configPath}
	}
	result := map[string]any{
		"raw":       string(data),
		"path":      configPath,
		"plugin_id": pluginID,
		"format":    "yaml",
	}
	if parsed := parseConfig(data, "yaml"); parsed != nil {
		result["parsed"] = parsed
	}
	return result
}

// parseConfig 统一解析 YAML/TOML/JSON 配置为 map[string]any
func parseConfig(data []byte, format string) map[string]any {
	var result map[string]any
	switch format {
	case "yaml", "yml":
		if err := yaml.Unmarshal(data, &result); err == nil {
			return result
		}
	case "toml":
		if err := toml.Unmarshal(data, &result); err == nil {
			return result
		}
	case "json":
		if err := json.Unmarshal(data, &result); err == nil {
			return result
		}
	}
	return nil
}

func savePluginConfig(pluginID string, config map[string]any) error {
	pluginDir := resolvePluginDir(pluginID)
	if pluginDir == "" {
		return fmt.Errorf("插件 %s 未找到", pluginID)
	}

	// 插件运行时配置文件统一为 YAML（config.yaml）
	configPath := filepath.Join(pluginDir, "config.yaml")
	const format = "yaml"

	// 备份
	if existing, err := os.ReadFile(configPath); err == nil {
		backupPath := configPath + ".backup"
		os.WriteFile(backupPath, existing, 0644)
	}

	// 优先使用可视化编辑器传来的 parsed 对象，序列化为原始格式
	if parsedRaw, ok := config["parsed"]; ok {
		serialized, err := serializeConfig(parsedRaw, format)
		if err == nil {
			return os.WriteFile(configPath, serialized, 0644)
		}
		// 序列化失败，回退到 raw 字符串
	}

	rawContent, ok := config["raw"].(string)
	if !ok {
		return fmt.Errorf("配置内容格式错误")
	}

	return os.WriteFile(configPath, []byte(rawContent), 0644)
}

// serializeConfig 将 map[string]any 序列化为指定格式
func serializeConfig(data any, format string) ([]byte, error) {
	switch format {
	case "yaml", "yml":
		return yaml.Marshal(data)
	case "toml":
		return toml.Marshal(data)
	case "json":
		return json.MarshalIndent(data, "", "  ")
	default:
		return yaml.Marshal(data)
	}
}

// resolvePluginDir 解析插件目录（支持已加载和禁用插件）
func resolvePluginDir(pluginID string) string {
	if plugin.DefaultPluginManager == nil {
		return ""
	}
	return plugin.DefaultPluginManager.GetPluginDir(pluginID)
}

func buildPluginSchema(pluginID string) map[string]any {
	// 插件基础信息
	info := map[string]any{"name": pluginID}
	if plugin.DefaultPluginManager != nil {
		if meta := plugin.DefaultPluginManager.GetPluginManifest(pluginID); meta != nil {
			if meta.Name != "" {
				info["name"] = meta.Name
			}
			if meta.Version != "" {
				info["version"] = meta.Version
			}
			if meta.Description != "" {
				info["description"] = meta.Description
			}
		}
	}

	// 总开关节（始终保留）
	settingFields := []map[string]any{
		{
			"name":        "enabled",
			"type":        "boolean",
			"description": "是否启用此插件",
			"default":     true,
			"required":    false,
		},
	}

	sections := map[string]any{
		"_plugin_settings": map[string]any{
			"name":        "_plugin_settings",
			"label":       "插件设置",
			"description": "插件的基础开关设置",
			"order":       0,
			"fields":      settingFields,
		},
	}
	sectionOrder := []string{"_plugin_settings"}

	// 插件自声明的配置 schema（engine.config.registerSchema）。
	// 中文名/说明由插件作者负责，宿主只做通用读取、不做任何翻译；
	// 未声明的配置项回退按值推断并显示原 key。
	declared := map[string]ltp9.ConfigSectionDef{}
	declaredOrder := make([]string, 0)
	if plugin.DefaultPluginManager != nil {
		for _, s := range plugin.DefaultPluginManager.GetPluginConfigSchema(pluginID) {
			declared[s.Name] = s
			declaredOrder = append(declaredOrder, s.Name)
		}
	}
	for _, name := range declaredOrder {
		s := declared[name]
		// plugin 节字段并入总开关节（避免重复一个 plugin 大节）
		if name == "plugin" {
			continue
		}
		fields := make([]map[string]any, 0, len(s.Fields))
		for _, f := range s.Fields {
			fields = append(fields, schemaFieldDef(f))
		}
		sections[name] = map[string]any{
			"name":        name,
			"label":       firstNonEmpty(s.Label, name),
			"description": s.Description,
			"order":       len(sectionOrder),
			"fields":      fields,
		}
		sectionOrder = append(sectionOrder, name)
	}

	// config.yaml 解析结果：补上 schema 未覆盖的节/字段（类型按值推断，label 显示原 key）
	content := getPluginConfigContent(pluginID)
	parsed, ok := content["parsed"].(map[string]any)
	if ok {
		keys := make([]string, 0, len(parsed))
		for k := range parsed {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			v := parsed[k]
			// plugin 节内字段并入总开关节（跳过 enabled 去重；有声明用声明的中文名）
			if k == "plugin" {
				if pm, ok := v.(map[string]any); ok {
					for fk, fv := range pm {
						if fk == "enabled" {
							continue
						}
						settingFields = append(settingFields, mergedFieldDef(fk, fv, declaredField(declared, "plugin", fk)))
					}
				}
				sections["_plugin_settings"].(map[string]any)["fields"] = settingFields
				continue
			}
			// schema 已声明的节以声明为准，跳过
			if _, has := declared[k]; has {
				continue
			}
			// 嵌套对象 → 独立节；否则归入通用配置节
			if obj, ok := v.(map[string]any); ok {
				fkeys := make([]string, 0, len(obj))
				for fk := range obj {
					fkeys = append(fkeys, fk)
				}
				sort.Strings(fkeys)
				fields := make([]map[string]any, 0, len(fkeys))
				for _, fk := range fkeys {
					fields = append(fields, yamlFieldDef(fk, obj[fk]))
				}
				sections[k] = map[string]any{
					"name":        k,
					"label":       k,
					"description": "",
					"order":       len(sectionOrder),
					"fields":      fields,
				}
				sectionOrder = append(sectionOrder, k)
				continue
			}
			settingFields = append(settingFields, yamlFieldDef(k, v))
			sections["_plugin_settings"].(map[string]any)["fields"] = settingFields
		}
	}

	return map[string]any{
		"plugin_id":     pluginID,
		"plugin_info":   info,
		"section_order": sectionOrder,
		"sections":      sections,
	}
}

// declaredField 在插件声明的 schema 中按 节名/字段名 查字段定义；未找到返回 nil。
func declaredField(sections map[string]ltp9.ConfigSectionDef, sectionName, fieldName string) *ltp9.ConfigFieldDef {
	s, ok := sections[sectionName]
	if !ok {
		return nil
	}
	for i := range s.Fields {
		if s.Fields[i].Name == fieldName {
			return &s.Fields[i]
		}
	}
	return nil
}

// firstNonEmpty 返回第一个非空字符串，全空则返回空串。
func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// schemaFieldDef 由插件声明的字段定义生成前端字段（label/type/description 以声明为准）。
func schemaFieldDef(f ltp9.ConfigFieldDef) map[string]any {
	field := map[string]any{
		"name":  f.Name,
		"label": firstNonEmpty(f.Label, f.Name),
		"type":  firstNonEmpty(f.Type, inferYAMLType(f.Default)),
	}
	if f.Description != "" {
		field["description"] = f.Description
	}
	if f.Default != nil {
		field["default"] = f.Default
	}
	if f.Required {
		field["required"] = true
	}
	if f.Placeholder != "" {
		field["placeholder"] = f.Placeholder
	}
	if len(f.EnumValues) > 0 {
		field["enumValues"] = f.EnumValues
	}
	if len(f.Options) > 0 {
		field["options"] = f.Options
	}
	if f.OptionsFrom != "" {
		field["optionsFrom"] = f.OptionsFrom
	}
	if len(f.OptionsFromLabel) > 0 {
		field["optionsFromLabel"] = f.OptionsFromLabel
	}
	// template 只透传插件声明，绝不从当前配置值推断（避免把已有数据当成新增条目的模板）
	if f.Template != nil {
		field["template"] = f.Template
	}
	return field
}

// mergedFieldDef 合并 当前值 + 插件声明 生成字段定义：有声明用声明的中文名/类型/说明，值始终取当前配置。
func mergedFieldDef(name string, val any, declared *ltp9.ConfigFieldDef) map[string]any {
	if declared == nil {
		return yamlFieldDef(name, val)
	}
	field := map[string]any{
		"name":  declared.Name,
		"label": firstNonEmpty(declared.Label, declared.Name),
		"type":  firstNonEmpty(declared.Type, inferYAMLType(val)),
	}
	if declared.Description != "" {
		field["description"] = declared.Description
	}
	if val != nil {
		field["default"] = val
	}
	if declared.Required {
		field["required"] = true
	}
	if declared.Placeholder != "" {
		field["placeholder"] = declared.Placeholder
	}
	if len(declared.EnumValues) > 0 {
		field["enumValues"] = declared.EnumValues
	}
	if len(declared.Options) > 0 {
		field["options"] = declared.Options
	}
	if declared.OptionsFrom != "" {
		field["optionsFrom"] = declared.OptionsFrom
	}
	if len(declared.OptionsFromLabel) > 0 {
		field["optionsFromLabel"] = declared.OptionsFromLabel
	}
	if declared.Template != nil {
		field["template"] = declared.Template
	}
	return field
}

// inferYAMLType 按值类型推断 YAML 字段类型（宿主兜底用，不参与翻译）。
func inferYAMLType(v any) string {
	switch v.(type) {
	case bool:
		return "boolean"
	case int64, int:
		return "integer"
	case float64:
		return "number"
	case []any:
		return "array"
	case map[string]any:
		return "object"
	default:
		return "string"
	}
}

// yamlFieldDef 按 YAML 值类型生成通用字段定义（schema 未声明时的兜底，label 显示原 key）。
func yamlFieldDef(name string, v any) map[string]any {
	field := map[string]any{"name": name, "label": name, "type": inferYAMLType(v)}
	switch t := v.(type) {
	case bool:
		field["default"] = t
	case int64:
		field["default"] = t
	case int:
		field["default"] = t
	case float64:
		field["default"] = t
	case []any:
		field["default"] = t
	case map[string]any:
		field["default"] = t
	default:
		if s, ok := v.(string); ok {
			field["default"] = s
		}
	}
	return field
}

// buildFieldOptionsFromConfig 根据插件配置动态生成 select 选项。
// 读取 pluginID 对应配置中 [section][field] 对象字段的键作为选项值，
// 选项标签附上 labelFields 指定的子字段值（如名称/接口地址），方便用户挑选时对照。
// labelFields 为空时默认取 name、base_url。
func buildFieldOptionsFromConfig(pluginID, section, field string, labelFields []string) []map[string]any {
	content := getPluginConfigContent(pluginID)
	parsed, ok := content["parsed"].(map[string]any)
	if !ok {
		return nil
	}
	secVal, ok := parsed[section].(map[string]any)
	if !ok {
		return nil
	}
	src, ok := secVal[field].(map[string]any)
	if !ok || len(src) == 0 {
		return nil
	}
	if len(labelFields) == 0 {
		labelFields = []string{"name", "base_url"}
	}

	keys := make([]string, 0, len(src))
	for k := range src {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	opts := make([]map[string]any, 0, len(keys))
	for _, k := range keys {
		label := k
		if v, ok := src[k].(map[string]any); ok {
			var extras []string
			for _, lf := range labelFields {
				if s, ok := v[lf].(string); ok && s != "" {
					extras = append(extras, s)
				}
			}
			if len(extras) > 0 {
				label = k + " · " + strings.Join(extras, " · ")
			}
		}
		opts = append(opts, map[string]any{"label": label, "value": k})
	}
	return opts
}
