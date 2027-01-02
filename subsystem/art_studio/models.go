package main

// models.go：直接读取项目统一模型配置 local_data/config/models.yaml。
//
// 关键约束：程序内不内置任何模型 id、模型名称、端点或预设参数；模型清单与
// mapping（用途 → 模型）全部来自 models.yaml。每次请求 /api/models 都重新读取
// 文件，因此直接增删 models.yaml 中的 models / mapping 即可动态新增或移除模型
// 选项，不需要重启应用或重新编译。
//
// ArtStudio 按 YAML 模型的 kind 自动推导可用节点类型、能力与界面参数：
//   - image  -> 图像生成 / 编辑 / 超分（studio.capabilities.video=true 时为视频生成）
//   - video  -> 视频生成（Selenode 音视频扩散模型）
//   - music  -> 人声演唱
//   - tts    -> 语音合成（Qwen / QwenDesign / OmniVoice 由 engine 与 voice_design 推导）
//   - align  -> 歌词时间轴对齐
//   - vlm / llm -> 文本生成
//
// 个别模型需要覆盖默认能力（例如只走参考图指令编辑、不使用重绘强度）时，可在
// 该模型条目下添加可选 studio 块（capabilities / params / name）。这些字段只
// 属于同一份 models.yaml，不是第二套独立配置文件。

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"gopkg.in/yaml.v3"
)

// ModelScheme 描述一个模型支持方案：它是节点可选择的模型单元。
type ModelScheme struct {
	ID           string          `json:"id"`
	Name         string          `json:"name"`
	Kind         string          `json:"kind"`   // image / music / align / chat
	LoadID       string          `json:"loadId"` // 发送给 Lunar_Harness 的模型标识，留空回退 id
	Description  string          `json:"description"`
	Endpoint     string          `json:"endpoint"`        // Lunar_Harness 模型 HTTP 端点
	UpscaleURL   string          `json:"upscaleEndpoint"` // 可选：超分放大端点（仅声明 upscale 能力的方案需要）
	Capabilities map[string]bool `json:"capabilities"`
	Params       map[string]any  `json:"params"`
}

func (m ModelScheme) UpscaleEndpoint() string {
	return strings.TrimSpace(m.UpscaleURL)
}

func (m ModelScheme) RuntimeID() string {
	if strings.TrimSpace(m.LoadID) != "" {
		return strings.TrimSpace(m.LoadID)
	}
	return m.ID
}

func (m ModelScheme) Capability(name string) bool {
	if m.Capabilities == nil {
		return false
	}
	return m.Capabilities[name]
}

// CapabilityOr 读取方案能力，外部配置未声明时使用 fallback。
// 前端控件显隐与后端请求字段都由这份外部能力声明驱动，不在代码里按模型 id 特判。
func (m ModelScheme) CapabilityOr(name string, fallback bool) bool {
	if m.Capabilities == nil {
		return fallback
	}
	if v, ok := m.Capabilities[name]; ok {
		return v
	}
	return fallback
}

func (m ModelScheme) ParamString(key, fallback string) string {
	if m.Params == nil {
		return fallback
	}
	raw, ok := m.Params[key]
	if !ok || raw == nil {
		return fallback
	}
	switch v := raw.(type) {
	case string:
		if strings.TrimSpace(v) == "" {
			return fallback
		}
		return v
	default:
		return fmt.Sprintf("%v", v)
	}
}

func (m ModelScheme) ParamFloat(key string, fallback float64) float64 {
	if m.Params == nil {
		return fallback
	}
	raw, ok := m.Params[key]
	if !ok || raw == nil {
		return fallback
	}
	switch v := raw.(type) {
	case float64:
		return v
	case int:
		return float64(v)
	default:
		return fallback
	}
}

func (m ModelScheme) ParamInt(key string, fallback int) int {
	f := m.ParamFloat(key, float64(fallback))
	return int(f)
}

// ModelsFile 是模型配置解析后的完整结构。
type ModelsFile struct {
	Version  int               `json:"version"`
	Defaults map[string]string `json:"defaults"`
	Models   []ModelScheme     `json:"models"`
}

type ConfigState struct {
	Path     string `json:"path"`
	Exists   bool   `json:"exists"`
	Valid    bool   `json:"valid"`
	Error    string `json:"error,omitempty"`
	Revision string `json:"revision,omitempty"`
	Mtime    int64  `json:"mtime,omitempty"`
	Count    int    `json:"count"`
}

type ModelManager struct {
	path    string
	mu      sync.Mutex
	lastRev string
	cached  *ModelsFile
	warning string
	state   ConfigState
}

func NewModelManager(path string) *ModelManager {
	return &ModelManager{path: path}
}

func (m *ModelManager) Path() string { return m.path }

// models.yaml 的最小解析结构：只取 ArtStudio 需要的字段，其余字段由宿主解析。
type yamlModelFile struct {
	Models  []yamlModel `yaml:"models"`
	Mapping yaml.Node   `yaml:"mapping"`
}

type yamlModel struct {
	ID            string      `yaml:"id"`
	Kind          string      `yaml:"kind"`
	Engine        string      `yaml:"engine"`
	VoiceDesign   bool        `yaml:"voice_design"`
	Language      string      `yaml:"language"`
	Instruct      string      `yaml:"instruct"`
	Model         string      `yaml:"model"`
	Upscale       string      `yaml:"upscale"`
	VideoUpscaler string      `yaml:"video_upscaler"`
	Steps         int         `yaml:"steps"`
	Studio        *yamlStudio `yaml:"studio"`
}

type yamlStudio struct {
	Name         string                 `yaml:"name"`
	Capabilities map[string]bool        `yaml:"capabilities"`
	Params       map[string]interface{} `yaml:"params"`
}

type roleRef struct {
	Name   string
	Target string
}

// Load 每次都从磁盘读取外部配置；内容未变时复用已解析结构。
func (m *ModelManager) Load() (*ModelsFile, ConfigState) {
	m.mu.Lock()
	defer m.mu.Unlock()
	state := ConfigState{Path: m.path}
	info, err := os.Stat(m.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			state.Error = "模型配置文件不存在：" + m.path
		} else {
			state.Error = "读取模型配置失败：" + err.Error()
		}
		m.state = state
		m.cached = nil
		m.lastRev = ""
		return &ModelsFile{}, state
	}
	state.Exists = true
	state.Mtime = info.ModTime().UnixMilli()
	raw, err := os.ReadFile(m.path)
	if err != nil {
		state.Error = "读取模型配置失败：" + err.Error()
		m.state = state
		m.cached = nil
		m.lastRev = ""
		return &ModelsFile{}, state
	}
	sum := sha256.Sum256(raw)
	rev := hex.EncodeToString(sum[:8])
	state.Revision = rev
	if m.cached != nil && m.lastRev == rev {
		m.state = m.stateWithCount(*m.cached, state)
		return m.cached, m.state
	}
	var doc yamlModelFile
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		state.Error = "模型配置 YAML 解析失败：" + err.Error()
		m.state = state
		m.cached = nil
		m.lastRev = ""
		return &ModelsFile{}, state
	}

	file, problems := buildModelsFile(doc)
	if len(file.Models) == 0 {
		m.warning = ""
		if len(problems) > 0 {
			state.Error = "模型配置无可用模型：" + strings.Join(problems, "；")
		} else {
			state.Error = "模型配置没有可供艺术工坊使用的模型（需要 image / music / tts / align / vlm / llm 类型）"
		}
		m.state = state
		m.cached = nil
		m.lastRev = ""
		return &ModelsFile{}, state
	}
	m.warning = ""
	if len(problems) > 0 {
		m.warning = "部分模型配置被忽略：" + strings.Join(problems, "；")
		state.Error = m.warning
	}
	m.cached = file
	m.lastRev = rev
	state.Valid = true
	state.Count = len(file.Models)
	m.state = state
	return m.cached, m.state
}

func (m *ModelManager) stateWithCount(file ModelsFile, state ConfigState) ConfigState {
	state.Valid = true
	state.Count = len(file.Models)
	if m.warning != "" {
		state.Error = m.warning
	}
	return state
}

func (m *ModelManager) Describe() ConfigState {
	_, state := m.Load()
	return state
}

func (m *ModelManager) Find(id string) (ModelScheme, bool) {
	file, _ := m.Load()
	for _, item := range file.Models {
		if item.ID == id {
			return item, true
		}
	}
	return ModelScheme{}, false
}

func (m *ModelManager) All() (ModelsFile, ConfigState) {
	file, state := m.Load()
	return *file, state
}

// buildModelsFile 把 models.yaml 的 models / mapping 转成 ArtStudio 的模型方案。
// 映射顺序与宿主的 ActiveModels 一致：先给出 mapping 中可用的用途别名，再补上
// 未被任何 mapping 引用的物理模型；同一物理模型不会重复出现两次。
func buildModelsFile(doc yamlModelFile) (*ModelsFile, []string) {
	var problems []string
	physical := make([]yamlModel, 0, len(doc.Models))
	byID := make(map[string]yamlModel, len(doc.Models))
	for i, raw := range doc.Models {
		raw.ID = strings.TrimSpace(raw.ID)
		raw.Kind = strings.ToLower(strings.TrimSpace(raw.Kind))
		if raw.ID == "" {
			problems = append(problems, fmt.Sprintf("models 第 %d 项缺少 id", i+1))
			continue
		}
		if _, dup := byID[raw.ID]; dup {
			problems = append(problems, fmt.Sprintf("模型 id 重复：%s", raw.ID))
			continue
		}
		physical = append(physical, raw)
		byID[raw.ID] = raw
	}

	roles := parseYAMLMapping(&doc.Mapping, &problems)
	referenced := make(map[string]bool, len(roles))
	defaults := map[string]string{}
	seen := map[string]bool{}
	models := make([]ModelScheme, 0, len(physical)+len(roles))

	addScheme := func(id string, target yamlModel) {
		if seen[id] {
			return
		}
		scheme, ok := buildModelScheme(id, target)
		if !ok {
			return
		}
		seen[id] = true
		models = append(models, scheme)
		if defaults[scheme.Kind] == "" {
			defaults[scheme.Kind] = scheme.ID
		}
	}

	for _, role := range roles {
		referenced[role.Target] = true
		target, ok := byID[role.Target]
		if !ok {
			problems = append(problems, fmt.Sprintf("mapping.%s 指向不存在的模型：%s", role.Name, role.Target))
			continue
		}
		addScheme(role.Name, target)
	}
	for _, model := range physical {
		if referenced[model.ID] {
			continue
		}
		addScheme(model.ID, model)
	}
	return &ModelsFile{Version: 1, Defaults: defaults, Models: models}, problems
}

func parseYAMLMapping(node *yaml.Node, problems *[]string) []roleRef {
	if node == nil || node.Kind == 0 {
		return nil
	}
	if node.Kind != yaml.MappingNode {
		*problems = append(*problems, "mapping 必须是「用途: 模型 id」的映射")
		return nil
	}
	roles := make([]roleRef, 0, len(node.Content)/2)
	seen := map[string]bool{}
	for i := 0; i+1 < len(node.Content); i += 2 {
		name := strings.TrimSpace(node.Content[i].Value)
		value := node.Content[i+1]
		target := ""
		switch value.Kind {
		case yaml.ScalarNode:
			target = strings.TrimSpace(value.Value)
		case yaml.MappingNode:
			for j := 0; j+1 < len(value.Content); j += 2 {
				if strings.TrimSpace(value.Content[j].Value) == "model" {
					target = strings.TrimSpace(value.Content[j+1].Value)
					break
				}
			}
		}
		if name == "" {
			*problems = append(*problems, "mapping 存在空用途名")
			continue
		}
		if !seen[name] {
			seen[name] = true
		}
		if target == "" {
			*problems = append(*problems, fmt.Sprintf("mapping.%s 缺少模型 id", name))
			continue
		}
		roles = append(roles, roleRef{Name: name, Target: target})
	}
	return roles
}

func mapStudioKind(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "image":
		return "image"
	case "music":
		return "music"
	case "tts":
		return "tts"
	case "align":
		return "align"
	case "vlm", "llm":
		return "chat"
	default:
		return ""
	}
}

func buildModelScheme(id string, m yamlModel) (ModelScheme, bool) {
	kind := mapStudioKind(m.Kind)
	if kind == "" {
		return ModelScheme{}, false
	}
	// Selenode 将音视频扩散模型统一登记为 image（由 frames 参数进入视频分支），
	// ArtStudio 侧按 studio.capabilities.video 把它呈现为独立的视频生成方案。
	if kind == "image" && m.Studio != nil && m.Studio.Capabilities["video"] {
		kind = "video"
	}
	name := ""
	if m.Studio != nil {
		name = strings.TrimSpace(m.Studio.Name)
	}
	if name == "" {
		name = prettyModelName(m.ID)
	}
	if name == "" {
		name = id
	}
	caps := map[string]bool{}
	params := map[string]any{}
	endpoint := ""
	upscaleURL := ""

	switch kind {
	case "image":
		endpoint = "/agent/images/generations"
		upscaleURL = "/agent/images/upscales"
		caps = map[string]bool{
			"textToImage":    true,
			"imageToImage":   true,
			"imageEdit":      true,
			"strength":       true,
			"negativePrompt": true,
			"widthHeight":    true,
			"steps":          true,
			"seed":           true,
			"upscale":        strings.TrimSpace(m.Upscale) != "",
		}
		params["defaultWidth"] = 1024
		params["defaultHeight"] = 1024
		if m.Steps > 0 {
			params["defaultSteps"] = m.Steps
		}
		if factor := upscaleFactorFromPath(m.Upscale); factor > 0 {
			params["upscaleFactor"] = factor
		}
	case "video":
		endpoint = "/agent/videos/generations"
		caps = map[string]bool{
			"video":          true,
			"audio":          true,
			"firstFrame":     true,
			"lastFrame":      true,
			"negativePrompt": true,
			"widthHeight":    true,
			"steps":          true,
			"seed":           true,
			"refImages":      false,
			"refAudios":      false,
			"hires":          true,
		}
		params["defaultWidth"] = 1024
		params["defaultHeight"] = 576
		params["defaultFrames"] = 124
		params["defaultFps"] = 24
		if m.Steps > 0 {
			params["defaultSteps"] = m.Steps
		}
		if p := strings.TrimSpace(m.VideoUpscaler); p != "" {
			params["hiresModel"] = p
		}
	case "music":
		endpoint = "/agent/music/generations"
		caps = map[string]bool{"vocal": true}
		if m.Steps > 0 {
			params["defaultSteps"] = m.Steps
		}
	case "tts":
		endpoint = "/broadcaster/synthesize"
		engine := resolveTTSEngine(m)
		params["engine"] = engine
		caps = ttsCapabilities(engine)
		if strings.TrimSpace(m.Language) != "" {
			params["defaultLang"] = strings.TrimSpace(m.Language)
		}
		if strings.TrimSpace(m.Instruct) != "" {
			params["defaultInstruct"] = strings.TrimSpace(m.Instruct)
		}
	case "align":
		endpoint = "/agent/audio/alignments"
		caps = map[string]bool{"wavOnly": true}
	case "chat":
		endpoint = "/agent/chat/completions"
		caps = map[string]bool{"stream": true}
		params["defaultTemperature"] = 0.8
		params["defaultMaxTokens"] = 700
	}

	if m.Studio != nil {
		for key, value := range m.Studio.Capabilities {
			if canonical := canonicalCapabilityKey(key); canonical != "" {
				caps[canonical] = value
			}
		}
		for key, raw := range m.Studio.Params {
			canonical := canonicalParamKey(key)
			if canonical == "" || raw == nil {
				continue
			}
			switch v := raw.(type) {
			case int:
				params[canonical] = float64(v)
			case int64:
				params[canonical] = float64(v)
			case float64:
				params[canonical] = v
			case string:
				params[canonical] = v
			}
		}
	}
	if kind == "image" && !caps["upscale"] {
		upscaleURL = ""
	}
	return ModelScheme{
		ID:           id,
		Name:         name,
		Kind:         kind,
		LoadID:       id,
		Endpoint:     endpoint,
		UpscaleURL:   upscaleURL,
		Capabilities: caps,
		Params:       params,
	}, true
}

// resolveTTSEngine 从 models.yaml 的 engine / voice_design 推导宿主
// /broadcaster/synthesize 接受的 engine 协议值；支持 studio.params.engine 覆写。
// 这里只映射宿主协议枚举，不包含任何具体模型 id。
func resolveTTSEngine(m yamlModel) string {
	if m.Studio != nil {
		for key, raw := range m.Studio.Params {
			if normalizeKeyToken(key) != "engine" {
				continue
			}
			if s, ok := raw.(string); ok && strings.TrimSpace(s) != "" {
				return canonicalTTSEngine(s, m.VoiceDesign)
			}
		}
	}
	return canonicalTTSEngine(m.Engine, m.VoiceDesign)
}

func canonicalTTSEngine(raw string, voiceDesign bool) string {
	switch normalizeKeyToken(raw) {
	case "":
		if voiceDesign {
			return "QwenDesign"
		}
		return "Qwen"
	case "qwen", "qwen3", "qwen-tts":
		if voiceDesign {
			return "QwenDesign"
		}
		return "Qwen"
	case "qwndesign", "qwen-design", "qwen3-design":
		return "QwenDesign"
	case "omnivoice", "omni-voice":
		return "OmniVoice"
	default:
		return strings.TrimSpace(raw)
	}
}

// ttsCapabilities 依据宿主引擎能力矩阵声明界面可用参数与发送边界。
func ttsCapabilities(engine string) map[string]bool {
	switch engine {
	case "QwenDesign":
		return map[string]bool{
			"voiceClone": false, "refText": false, "lang": true, "instruct": true,
			"seed": false, "sampling": true, "postproc": false, "longText": true, "synthCache": true,
		}
	case "OmniVoice":
		return map[string]bool{
			"voiceClone": true, "refText": true, "lang": true, "instruct": true,
			"seed": true, "sampling": false, "postproc": true, "longText": true, "synthCache": true,
		}
	default: // Qwen 克隆引擎
		return map[string]bool{
			"voiceClone": true, "refText": false, "lang": true, "instruct": false,
			"seed": false, "sampling": true, "postproc": false, "longText": true, "synthCache": true,
		}
	}
}

func canonicalCapabilityKey(key string) string {
	norm := normalizeKeyToken(key)
	switch norm {
	case "texttoimage":
		return "textToImage"
	case "imagetoimage":
		return "imageToImage"
	case "imageedit":
		return "imageEdit"
	case "instructionedit":
		return "instructionEdit"
	case "negativeprompt":
		return "negativePrompt"
	case "widthheight":
		return "widthHeight"
	case "strength":
		return "strength"
	case "steps":
		return "steps"
	case "seed":
		return "seed"
	case "upscale":
		return "upscale"
	case "stream":
		return "stream"
	case "vocal":
		return "vocal"
	case "wavonly":
		return "wavOnly"
	case "voiceclone", "refaudioclone":
		return "voiceClone"
	case "reftext":
		return "refText"
	case "lang", "language":
		return "lang"
	case "instruct":
		return "instruct"
	case "sampling":
		return "sampling"
	case "postproc", "postproctoggle":
		return "postproc"
	case "longtext":
		return "longText"
	case "synthcache":
		return "synthCache"
	case "video":
		return "video"
	case "audio":
		return "audio"
	case "firstframe", "initimage", "imagetovideo":
		return "firstFrame"
	case "lastframe", "endimage":
		return "lastFrame"
	case "refimages":
		return "refImages"
	case "refaudios":
		return "refAudios"
	case "refvideos":
		return "refVideos"
	case "hires":
		return "hires"
	default:
		return ""
	}
}

func canonicalParamKey(key string) string {
	switch normalizeKeyToken(key) {
	case "defaultframes", "frames":
		return "defaultFrames"
	case "defaultfps", "fps":
		return "defaultFps"
	case "maxframes":
		return "maxFrames"
	case "defaulthireswidth":
		return "defaultHiresWidth"
	case "defaulthiresheight":
		return "defaultHiresHeight"
	case "hiresupscaler":
		return "hiresUpscaler"
	case "hiresmodel":
		return "hiresModel"
	case "hiresscale":
		return "hiresScale"
	case "hiressteps":
		return "hiresSteps"
	case "hiresdenoise", "hiresdenoisingstrength":
		return "hiresDenoise"
	case "defaultwidth":
		return "defaultWidth"
	case "defaultheight":
		return "defaultHeight"
	case "defaultsteps":
		return "defaultSteps"
	case "upscalefactor":
		return "upscaleFactor"
	case "defaultduration":
		return "defaultDuration"
	case "defaulttemperature":
		return "defaultTemperature"
	case "defaultmaxtokens":
		return "defaultMaxTokens"
	case "defaultcaption":
		return "defaultCaption"
	case "engine":
		return "engine"
	case "defaultlang":
		return "defaultLang"
	case "defaultinstruct":
		return "defaultInstruct"
	default:
		return ""
	}
}

func normalizeKeyToken(key string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(key)) {
		if r == '_' || r == '-' || r == ' ' {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

var upscaleFactorRe = regexp.MustCompile(`(?i)(^|[^0-9a-z])([0-9]{1,2})\s*x([^0-9a-z]|$)`)

// upscaleFactorFromPath 从 models.yaml 的 upscale 权重文件名推导倍率（如 4x-AnimeSharp.pth → 4）。
func upscaleFactorFromPath(raw string) int {
	p := strings.TrimSpace(strings.ReplaceAll(raw, "\\", "/"))
	if p == "" {
		return 0
	}
	if slash := strings.LastIndex(p, "/"); slash >= 0 {
		p = p[slash+1:]
	}
	match := upscaleFactorRe.FindStringSubmatch(p)
	if len(match) < 3 {
		return 0
	}
	n, err := strconv.Atoi(match[2])
	if err != nil || n < 1 || n > 16 {
		return 0
	}
	return n
}

// prettyModelName 把 models.yaml 的模型 id 转成可读显示名，不依赖任何模型 id 白名单。
func prettyModelName(id string) string {
	tokens := strings.FieldsFunc(strings.TrimSpace(id), func(r rune) bool {
		return r == '-' || r == '_' || r == ' '
	})
	var b strings.Builder
	for i, tok := range tokens {
		formatted := formatModelToken(tok)
		if i > 0 {
			prev := []rune(tokens[i-1])
			if len(prev) == 1 && isASCIILetter(prev[0]) && hasOnlyASCIILetters(tok) {
				b.WriteString("-")
			} else {
				b.WriteString(" ")
			}
		}
		b.WriteString(formatted)
	}
	return b.String()
}

func formatModelToken(tok string) string {
	if tok == "" {
		return ""
	}
	runes := []rune(tok)
	hasDigit := strings.IndexFunc(tok, unicode.IsDigit) >= 0
	hasLetter := strings.IndexFunc(tok, unicode.IsLetter) >= 0
	if !hasLetter {
		return tok
	}
	if unicode.IsDigit(runes[0]) {
		return strings.ToUpper(tok)
	}
	if hasDigit && len(runes) <= 4 {
		return strings.ToUpper(tok)
	}
	return strings.ToUpper(string(runes[0])) + strings.ToLower(string(runes[1:]))
}

func isASCIILetter(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
}

func hasOnlyASCIILetters(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if !isASCIILetter(r) {
			return false
		}
	}
	return true
}

// ==== HTTP：模型配置与装载控制 ====

func (a *App) handleModels(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "只支持 GET")
		return
	}
	file, state := a.Models.All()
	upstreamReady, _ := a.Upstream.QuickStatus(r.Context())
	live := a.Upstream.LiveModels(r.Context())
	needTTS := false
	for _, m := range file.Models {
		if m.Kind == "tts" {
			needTTS = true
			break
		}
	}
	var slot map[string]any
	if needTTS {
		slot = a.Upstream.BroadcasterSlot(r.Context())
	}
	items := make([]map[string]any, 0, len(file.Models))
	for _, m := range file.Models {
		liveState := matchLiveModel(m, live)
		if m.Kind == "tts" {
			liveState = matchLiveTTS(m, liveState, slot)
		}
		items = append(items, map[string]any{
			"id":              m.ID,
			"name":            m.Name,
			"kind":            m.Kind,
			"loadId":          m.RuntimeID(),
			"description":     m.Description,
			"endpoint":        m.Endpoint,
			"upscaleEndpoint": m.UpscaleEndpoint(),
			"capabilities":    m.Capabilities,
			"params":          m.Params,
			"live":            liveState,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       state.Error == "" || state.Valid,
		"error":    state.Error,
		"config":   state,
		"defaults": file.Defaults,
		"models":   items,
		"upstream": a.Upstream.SnapshotReady(upstreamReady),
	})
}

func (a *App) handleModelLoad(w http.ResponseWriter, r *http.Request) {
	a.handleModelAction(w, r, "/agent/models/load", "load")
}

func (a *App) handleModelUnload(w http.ResponseWriter, r *http.Request) {
	a.handleModelAction(w, r, "/agent/models/unload", "unload")
}

func (a *App) handleModelAction(w http.ResponseWriter, r *http.Request, endpoint, action string) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "只支持 POST")
		return
	}
	var body struct {
		ID string `json:"id"`
	}
	if err := decodeJSONBody(r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	scheme, ok := a.Models.Find(strings.TrimSpace(body.ID))
	if !ok {
		writeJSONError(w, http.StatusNotFound, fmt.Sprintf("模型方案不在模型配置中：%s", body.ID))
		return
	}
	ctx, cancel := contextWithTimeout(r, 95*time.Second)
	defer cancel()
	if err := a.Upstream.Ensure(ctx); err != nil {
		writeJSONError(w, http.StatusBadGateway, err.Error())
		return
	}
	if scheme.Kind == "tts" {
		a.handleTTSModelAction(w, r, scheme, action)
		return
	}
	payload := map[string]any{"model": scheme.RuntimeID()}
	respBody, status, err := a.Upstream.PostJSON(ctx, endpoint, payload)
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, err.Error())
		return
	}
	if status >= 400 {
		writeJSONError(w, status, extractAPIError(respBody, fmt.Sprintf("模型%s失败（HTTP %d）", action, status)))
		return
	}
	writeRawJSON(w, http.StatusOK, respBody)
}

func matchLiveModel(scheme ModelScheme, live *LiveModels) map[string]any {
	out := map[string]any{
		"available":    false,
		"loaded":       false,
		"slot":         "",
		"slotOccupied": "",
		"liveId":       "",
		"backend":      "",
	}
	if live == nil {
		return out
	}
	want := normalizeModelKey(scheme.RuntimeID())
	wantID := normalizeModelKey(scheme.ID)
	var matched map[string]any
	for _, item := range live.Data {
		candidates := []string{
			normalizeModelKey(stringField(item, "id")),
			normalizeModelKey(stringField(item, "model")),
		}
		for _, c := range candidates {
			if c == "" {
				continue
			}
			if c == want || c == wantID {
				matched = item
				break
			}
		}
		if matched != nil {
			break
		}
	}
	if matched == nil {
		return out
	}
	out["available"] = true
	out["liveId"] = stringField(matched, "id")
	out["slot"] = stringField(matched, "slot")
	out["backend"] = stringField(matched, "backend")
	targetSlot := stringField(matched, "slot")
	for _, slot := range live.Slots {
		if stringField(slot, "slot") != targetSlot {
			continue
		}
		loaded := boolField(slot, "loaded")
		slotModel := normalizeModelKey(stringField(slot, "model"))
		if loaded && slotModel != "" && (slotModel == want || slotModel == wantID) {
			out["loaded"] = true
		} else if loaded && slotModel != "" {
			out["slotOccupied"] = stringField(slot, "model")
		}
	}
	return out
}

// handleTTSModelAction 将 TTS 模型的装载/卸载映射为宿主 broadcaster 槽位激活/释放。
// TTS 引擎单载，槽位由宿主统一管理，不经过 /agent/models/load。
func (a *App) handleTTSModelAction(w http.ResponseWriter, r *http.Request, scheme ModelScheme, action string) {
	engine := scheme.ParamString("engine", "")
	if engine == "" {
		writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("语音模型方案「%s」未在 models.yaml 中声明 engine", scheme.Name))
		return
	}
	ctx, cancel := contextWithTimeout(r, 95*time.Second)
	defer cancel()
	if action == "unload" {
		slot := a.Upstream.BroadcasterSlot(ctx)
		state := stringField(slot, "state")
		current := stringField(slot, "engine")
		if slot == nil || state == "unloaded" || !strings.EqualFold(current, engine) {
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "model": scheme.ID, "unloaded": false, "engine": engine})
			return
		}
		respBody, status, err := a.Upstream.PostJSON(ctx, "/broadcaster/release", map[string]any{})
		if err != nil {
			writeJSONError(w, http.StatusBadGateway, err.Error())
			return
		}
		if status >= 400 {
			writeJSONError(w, status, extractAPIError(respBody, fmt.Sprintf("卸载语音模型失败（HTTP %d）", status)))
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "model": scheme.ID, "unloaded": true, "engine": engine})
		return
	}
	respBody, status, err := a.Upstream.PostJSON(ctx, "/broadcaster/activate", map[string]any{"engine": engine})
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, err.Error())
		return
	}
	if status >= 400 {
		writeJSONError(w, status, extractAPIError(respBody, fmt.Sprintf("装载语音模型失败（HTTP %d）", status)))
		return
	}
	writeRawJSON(w, http.StatusOK, respBody)
}

// matchLiveTTS 以宿主 broadcaster 槽位状态覆盖 TTS 方案的加载态：
// /agent/models 只证明模型在清单中（available），是否在位由单载槽位决定。
func matchLiveTTS(scheme ModelScheme, base map[string]any, slot map[string]any) map[string]any {
	out := base
	out["slot"] = "tts"
	if slot == nil {
		out["backend"] = "broadcaster"
		return out
	}
	state := strings.ToLower(stringField(slot, "state"))
	current := stringField(slot, "engine")
	engine := scheme.ParamString("engine", "")
	out["backend"] = "broadcaster"
	if state == "" || state == "unloaded" || current == "" {
		out["loaded"] = false
		out["slotOccupied"] = ""
		return out
	}
	if strings.EqualFold(current, engine) {
		out["loaded"] = true
		out["slotOccupied"] = ""
		if stringField(out, "liveId") == "" {
			out["liveId"] = scheme.RuntimeID()
		}
		return out
	}
	out["loaded"] = false
	out["slotOccupied"] = current
	return out
}

func normalizeModelKey(v string) string {
	v = strings.ToLower(strings.TrimSpace(v))
	var b strings.Builder
	for _, r := range v {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		default:
			b.WriteRune('-')
		}
	}
	return strings.Trim(b.String(), "-")
}
