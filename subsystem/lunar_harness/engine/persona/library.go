package persona

// library.go 统一人设库：加载内置 / 通用基础人设（内嵌 personas.md）与用户自定义人设
// （character.db 的 painter_characters 表），并对外提供「人物名称 + 格式」的统一调用接口。

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"regexp"
	"sort"
	"strings"
	"sync"

	assets_embed "LunarSubsystem/AssetsEmbed"
	"LunarSubsystem/LunarHarness/engine/knowledge"
	"LunarSubsystem/LunarHarness/engine/logger"
)

const (
	module              = "Persona"
	embeddedAsset       = "personas.md"
	embeddedSource      = "assets_embed:prompts/personas.md"
	CustomTable         = "painter_characters"
	CustomSourceID      = "local_data/database/db/character.db#painter_characters"
	CustomIDPrefix      = "custom:"
	drawingSection      = "绘图公用"
	defaultOutfit       = "穿着简洁得体的日常服装"
	drawingExpressions  = "默认表情"
	drawingPostures     = "默认姿势"
	drawingBackgrounds  = "合照背景"
	drawingNegative     = "默认负面提示词"
	drawingGroup        = "合照模板"
	drawingGenericFull  = "通用立绘-全尺寸"
	drawingGenericChibi = "通用立绘-Q版"
)

// Library 人设库。presets 为内嵌的只读人设（内置 + 通用基础），loadCustom 读取用户自定义人设。
type Library struct {
	presets    []Persona
	drawing    map[string]string
	loadCustom func() ([][]string, error)
}

var (
	defaultOnce sync.Once
	defaultLib  *Library
)

// Default 返回进程级默认人设库（内嵌数据只解析一次，自定义人设每次调用实时读取）。
func Default() *Library {
	defaultOnce.Do(func() {
		raw, err := assets_embed.ReadPrompt(embeddedAsset)
		if err != nil {
			logger.Error(module, "读取内嵌人设库 %s 失败: %v", embeddedAsset, err)
			defaultLib = &Library{drawing: map[string]string{}}
			return
		}
		lib, err := Parse(string(raw))
		if err != nil {
			logger.Error(module, "解析内嵌人设库 %s 失败: %v", embeddedAsset, err)
			defaultLib = &Library{drawing: map[string]string{}}
			return
		}
		defaultLib = lib
	})
	return defaultLib
}

// Parse 解析 personas.md 文本构建人设库（内置人设 + 通用基础 + 绘图公用预设）。
func Parse(raw string) (*Library, error) {
	groups := parseMarkdownGroups(raw)
	lib := &Library{
		drawing:    map[string]string{},
		loadCustom: loadCustomEntries,
	}
	if secs, ok := groups[drawingSection]; ok {
		for key, body := range secs {
			if body = strings.TrimSpace(body); body != "" {
				lib.drawing[key] = body
			}
		}
	}
	// 保持人物在文件中的出现顺序（月华、琉璃、语瞳、通用-女、通用-男）。
	for _, name := range parseMarkdownOrder(raw) {
		secs, ok := groups[name]
		if !ok || name == drawingSection {
			continue
		}
		p, ok := buildPersona(name, secs)
		if !ok {
			continue
		}
		lib.presets = append(lib.presets, p)
	}
	if len(lib.presets) == 0 {
		return nil, fmt.Errorf("人设库为空：%s 未解析到任何人设", embeddedAsset)
	}
	return lib, nil
}

func loadCustomEntries() ([][]string, error) {
	return knowledge.LoadEntries(CustomTable)
}

// parseMarkdownGroups 按 ## 分组、### 分节解析正文。
func parseMarkdownGroups(text string) map[string]map[string]string {
	groups := map[string]map[string]string{}
	var curGroup, curSec string
	var body []string
	commit := func() {
		if curGroup == "" || curSec == "" {
			return
		}
		if groups[curGroup] == nil {
			groups[curGroup] = map[string]string{}
		}
		value := strings.TrimSpace(strings.Join(body, "\n"))
		if value != "" {
			groups[curGroup][curSec] = value
		}
		body = nil
	}
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "## ") && !strings.HasPrefix(trimmed, "### ") {
			commit()
			curGroup = strings.TrimSpace(strings.TrimPrefix(trimmed, "## "))
			curSec = ""
			continue
		}
		if strings.HasPrefix(trimmed, "### ") {
			commit()
			curSec = strings.TrimSpace(strings.TrimPrefix(trimmed, "### "))
			continue
		}
		if curGroup != "" && curSec != "" {
			body = append(body, line)
		}
	}
	commit()
	return groups
}

func parseMarkdownOrder(text string) []string {
	order := make([]string, 0)
	seen := map[string]bool{}
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "## ") && !strings.HasPrefix(trimmed, "### ") {
			name := strings.TrimSpace(strings.TrimPrefix(trimmed, "## "))
			if name != "" && !seen[name] {
				seen[name] = true
				order = append(order, name)
			}
		}
	}
	return order
}

func buildPersona(name string, secs map[string]string) (Persona, bool) {
	appearance := strings.TrimSpace(secs["基础外观"])
	if appearance == "" {
		return Persona{}, false
	}
	meta := parseKeyValueLines(secs["标识"])
	p := Persona{
		ID:            firstNonEmpty(meta["id"], name),
		Name:          name,
		FullName:      firstNonEmpty(meta["全名"], name),
		Gender:        firstNonEmpty(meta["性别"], "女"),
		Summary:       strings.TrimSpace(meta["摘要"]),
		Source:        firstNonEmpty(meta["类别"], SourceBuiltin),
		Aliases:       splitAliases(meta["别名"]),
		Self:          strings.TrimSpace(secs["自我认知"]),
		Life:          strings.TrimSpace(secs["生活与喜好"]),
		Speech:        strings.TrimSpace(secs["说话方式"]),
		Appearance:    appearance,
		OutfitFull:    strings.TrimSpace(secs["默认服装-全尺寸"]),
		OutfitChibi:   strings.TrimSpace(secs["默认服装-Q版"]),
		TemplateFull:  strings.TrimSpace(secs["立绘-全尺寸"]),
		TemplateChibi: strings.TrimSpace(secs["立绘-Q版"]),
	}
	if p.Source != SourceGeneric {
		p.Source = SourceBuiltin
	}
	p.Preset = true
	if p.Summary == "" {
		p.Summary = defaultSummary(p.Source, p.Gender, appearance)
	}
	if p.Gender == "" {
		p.Gender = "女"
	}
	if fam := secs["家人样貌"]; fam != "" {
		for _, line := range strings.Split(fam, "\n") {
			if line = strings.TrimSpace(line); line != "" {
				p.FamilyLook = append(p.FamilyLook, line)
			}
		}
	}
	applyPerformance(&p, parseKeyValueLines(secs["演出设定"]))
	return p, true
}

func applyPerformance(p *Persona, meta map[string]string) {
	if len(meta) == 0 {
		return
	}
	get := func(keys ...string) string {
		for _, key := range keys {
			if v := strings.TrimSpace(meta[key]); v != "" {
				return v
			}
		}
		return ""
	}
	p.Role = get("定位", "role")
	p.Tagline = get("标语", "tagline")
	p.PerformancePersonality = get("人设", "personality")
	p.Perspective = get("视角", "perspective")
	p.PerformanceSpeechStyle = get("风格", "speechstyle", "说话风格")
	p.Dynamics = get("互动", "dynamics")
	p.TTSInstruct = get("语音提示", "tts", "ttsinstruct")
	p.AppearanceBrief = get("外观摘要", "appearance")
	p.DefaultAction = get("默认动作", "defaultaction")
	if raw := get("口头禅", "catchphrases"); raw != "" {
		fields := strings.FieldsFunc(raw, func(r rune) bool { return r == '|' || r == '｜' })
		for _, field := range fields {
			if field = strings.TrimSpace(field); field != "" {
				p.Catchphrases = append(p.Catchphrases, field)
			}
		}
	}
}

func parseKeyValueLines(body string) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(line)
		line = strings.TrimSpace(strings.TrimPrefix(line, "-"))
		if line == "" {
			continue
		}
		line = strings.ReplaceAll(line, "：", ":")
		idx := strings.Index(line, ":")
		if idx <= 0 {
			continue
		}
		key := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(line[:idx])), "\ufeff")
		value := strings.TrimSpace(line[idx+1:])
		if key != "" && value != "" {
			out[key] = value
		}
	}
	return out
}

func splitAliases(raw string) []string {
	fields := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == '，' || r == '、' || r == '|' || r == '｜'
	})
	out := make([]string, 0, len(fields))
	seen := map[string]bool{}
	for _, field := range fields {
		field = strings.TrimSpace(field)
		if field == "" {
			continue
		}
		low := strings.ToLower(field)
		if seen[low] {
			continue
		}
		seen[low] = true
		out = append(out, field)
	}
	return out
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if v := strings.TrimSpace(value); v != "" {
			return v
		}
	}
	return ""
}

func defaultSummary(source, gender, appearance string) string {
	if source == SourceGeneric {
		if strings.TrimSpace(gender) == "" {
			gender = "女"
		}
		return "通用基础 · " + gender
	}
	return "人设 · " + excerptRunes(appearance, 18)
}

func excerptRunes(text string, limit int) string {
	rs := []rune(strings.TrimSpace(text))
	if limit <= 0 || len(rs) <= limit {
		return string(rs)
	}
	return string(rs[:limit]) + "…"
}

// ---- 自定义人设 ----

type customRecord struct {
	Name        string   `json:"name"`
	Gender      string   `json:"gender,omitempty"`
	Appearance  string   `json:"appearance"`
	OutfitFull  string   `json:"outfitFull,omitempty"`
	OutfitChibi string   `json:"outfitChibi,omitempty"`
	Aliases     []string `json:"aliases,omitempty"`
	Summary     string   `json:"summary,omitempty"`
	Self        string   `json:"self,omitempty"`
	Life        string   `json:"life,omitempty"`
	Speech      string   `json:"speech,omitempty"`
}

func parseCustomEntries(entries [][]string) []Persona {
	out := make([]Persona, 0, len(entries))
	for _, pair := range entries {
		if len(pair) < 2 {
			continue
		}
		key := strings.TrimSpace(pair[0])
		raw := strings.TrimSpace(pair[1])
		if raw == "" {
			continue
		}
		var rec customRecord
		if json.Unmarshal([]byte(raw), &rec) != nil {
			continue
		}
		p, ok := customPersonaFromRecord(rec, key)
		if !ok {
			continue
		}
		out = append(out, p)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func customPersonaFromRecord(rec customRecord, fallbackName string) (Persona, bool) {
	name := strings.TrimSpace(rec.Name)
	if name == "" {
		name = strings.TrimSpace(fallbackName)
	}
	appearance := strings.TrimSpace(rec.Appearance)
	if name == "" || appearance == "" {
		return Persona{}, false
	}
	gender := strings.TrimSpace(rec.Gender)
	if gender == "" {
		gender = "女"
	}
	outfitFull := strings.TrimSpace(rec.OutfitFull)
	outfitChibi := strings.TrimSpace(rec.OutfitChibi)
	if outfitFull == "" && outfitChibi != "" {
		outfitFull = outfitChibi
	}
	summary := strings.TrimSpace(rec.Summary)
	if summary == "" {
		summary = "自定义角色 · " + gender + " · " + excerptRunes(appearance, 18)
	}
	aliases := make([]string, 0, len(rec.Aliases)+1)
	aliases = append(aliases, name)
	aliases = append(aliases, rec.Aliases...)
	return Persona{
		ID:          CustomIDPrefix + name,
		Name:        name,
		FullName:    name,
		Aliases:     uniqueStrings(aliases),
		Gender:      gender,
		Source:      SourceCustom,
		Preset:      false,
		Summary:     summary,
		Self:        strings.TrimSpace(rec.Self),
		Life:        strings.TrimSpace(rec.Life),
		Speech:      strings.TrimSpace(rec.Speech),
		Appearance:  appearance,
		OutfitFull:  outfitFull,
		OutfitChibi: outfitChibi,
	}, true
}

func uniqueStrings(in []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, item := range in {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		key := strings.ToLower(item)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, item)
	}
	return out
}

// ---- 查询接口 ----

// All 返回统一的全部人设（内置 + 通用基础 + 自定义；同名自定义覆盖预设）。
func (l *Library) All() []Persona {
	all, _, _ := l.AllWithStatus()
	return all
}

// AllWithStatus 返回全部人设及自定义人设读取错误信息。
func (l *Library) AllWithStatus() ([]Persona, string, error) {
	if l == nil {
		return nil, CustomSourceID, fmt.Errorf("人设库未初始化")
	}
	out := append([]Persona(nil), l.presets...)
	if l.loadCustom == nil {
		return out, CustomSourceID, nil
	}
	entries, err := l.loadCustom()
	if err != nil {
		return out, CustomSourceID, err
	}
	for _, custom := range parseCustomEntries(entries) {
		replaced := false
		for i := range out {
			if personaMatchesKey(out[i], custom.Name) || strings.EqualFold(out[i].Name, custom.Name) {
				out[i] = custom
				replaced = true
				break
			}
		}
		if !replaced {
			out = append(out, custom)
		}
	}
	return out, CustomSourceID, nil
}

// Catalog 返回全部可用人设的单行目录（内置 + 通用基础 + 自定义），供智能体提示词列出可引用名字。
func (l *Library) Catalog() string {
	all := l.All()
	parts := make([]string, 0, len(all))
	for _, p := range all {
		item := p.Name
		switch p.Source {
		case SourceGeneric:
			item += "（通用基础）"
		case SourceCustom:
			item += "（自定义）"
		}
		if summary := strings.TrimSpace(p.Summary); summary != "" {
			item += "：" + summary
		}
		parts = append(parts, item)
	}
	return strings.Join(parts, "；")
}

// Find 按 ID / 名称 / 全名 / 别名查找人设（大小写不敏感）。
func (l *Library) Find(name string) (Persona, bool) {
	all := l.All()
	return findPersona(all, name)
}

func findPersona(all []Persona, name string) (Persona, bool) {
	key := strings.TrimSpace(name)
	if key == "" {
		return Persona{}, false
	}
	for _, p := range all {
		if personaMatchesKey(p, key) {
			return p, true
		}
	}
	return Persona{}, false
}

func personaMatchesKey(p Persona, key string) bool {
	key = strings.ToLower(strings.TrimSpace(key))
	if key == "" {
		return false
	}
	candidates := []string{p.ID, p.Name, p.FullName}
	candidates = append(candidates, p.Aliases...)
	for _, c := range candidates {
		if strings.ToLower(strings.TrimSpace(c)) == key {
			return true
		}
	}
	return false
}

// MatchText 从工作流文本（画面描述 / 歌词 / 分镜文本）中找出被提到的角色，按出现顺序返回。
func (l *Library) MatchText(text string) []Persona {
	hay := strings.ToLower(strings.TrimSpace(text))
	if hay == "" {
		return nil
	}
	all := l.All()
	type hit struct {
		p   Persona
		pos int
	}
	hits := make([]hit, 0)
	for _, p := range all {
		best := -1
		for _, alias := range personaMatchAliases(p) {
			aliasLow := strings.ToLower(strings.TrimSpace(alias))
			if len([]rune(aliasLow)) < 2 {
				continue
			}
			if idx := strings.Index(hay, aliasLow); idx >= 0 && (best < 0 || idx < best) {
				best = idx
			}
		}
		if best >= 0 {
			hits = append(hits, hit{p: p, pos: best})
		}
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].pos < hits[j].pos })
	out := make([]Persona, 0, len(hits))
	for _, h := range hits {
		out = append(out, h.p)
	}
	return out
}

func personaMatchAliases(p Persona) []string {
	aliases := []string{p.Name, p.FullName, p.ID}
	aliases = append(aliases, p.Aliases...)
	return uniqueStrings(aliases)
}

// ---- 格式解析 ----

var formatAliases = map[string]string{
	FormatSelf:              FormatSelf,
	"identity":              FormatSelf,
	"自我认知":                  FormatSelf,
	"我是谁":                   FormatSelf,
	"设定":                    FormatSelf,
	"人物设定":                  FormatSelf,
	FormatTraits:            FormatTraits,
	"性格":                    FormatTraits,
	FormatFamily:            FormatFamily,
	"家人":                    FormatFamily,
	"家人关系":                  FormatFamily,
	FormatDislikes:          FormatDislikes,
	"厌恶":                    FormatDislikes,
	FormatPreferences:       FormatPreferences,
	"preference":            FormatPreferences,
	"喜好":                    FormatPreferences,
	FormatLifestyle:         FormatLifestyle,
	"生活方式":                  FormatLifestyle,
	"生活风格":                  FormatLifestyle,
	FormatLife:              FormatLife,
	"生活":                    FormatLife,
	"生活与喜好":                 FormatLife,
	FormatSpeech:            FormatSpeech,
	"说话方式":                  FormatSpeech,
	"说话风格":                  FormatSpeech,
	FormatPersonality:       FormatPersonality,
	"role":                  FormatPersonality,
	"prompt":                FormatPersonality,
	"用于性格":                  FormatPersonality,
	"性格设定":                  FormatPersonality,
	"人格设定":                  FormatPersonality,
	"完整设定":                  FormatPersonality,
	"人设":                    FormatPersonality,
	FormatFamilyAppearance:  FormatFamilyAppearance,
	"家人外观":                  FormatFamilyAppearance,
	"家人样貌":                  FormatFamilyAppearance,
	FormatFriendsAppearance: FormatFriendsAppearance,
	"朋友外观":                  FormatFriendsAppearance,
	"朋友样貌":                  FormatFriendsAppearance,
	FormatBase:              FormatBase,
	"基础外观":                  FormatBase,
	"外观基础":                  FormatBase,
	FormatOutfitFull:        FormatOutfitFull,
	"outfit":                FormatOutfitFull,
	"服装":                    FormatOutfitFull,
	"默认服装":                  FormatOutfitFull,
	"默认服装-全尺寸":              FormatOutfitFull,
	"全尺寸服装":                 FormatOutfitFull,
	FormatOutfitChibi:       FormatOutfitChibi,
	"默认服装-q版":               FormatOutfitChibi,
	"q版服装":                  FormatOutfitChibi,
	FormatLook:              FormatLook,
	"appearance":            FormatLook,
	"外观":                    FormatLook,
	"全尺寸":                   FormatLook,
	"全尺寸外观":                 FormatLook,
	"全尺寸外观绘制":               FormatLook,
	"用于全尺寸外观绘制":             FormatLook,
	"应用于全尺寸外观绘制":            FormatLook,
	FormatChibi:             FormatChibi,
	"look-chibi":            FormatChibi,
	"q版":                    FormatChibi,
	"q版外观":                  FormatChibi,
	"q版外观绘制":                FormatChibi,
	"用于q版外观绘制":              FormatChibi,
	"应用于q版外观绘制":             FormatChibi,
	FormatPortrait:          FormatPortrait,
	"portrait-full":         FormatPortrait,
	"立绘":                    FormatPortrait,
	"立绘-全尺寸":                FormatPortrait,
	"全尺寸立绘":                 FormatPortrait,
	"立绘模板":                  FormatPortrait,
	FormatPortraitChibi:     FormatPortraitChibi,
	"立绘-q版":                 FormatPortraitChibi,
	"q版立绘":                  FormatPortraitChibi,
	FormatGroup:             FormatGroup,
	"group-photo":           FormatGroup,
	"合照":                    FormatGroup,
	"合影":                    FormatGroup,
	"用于合照":                  FormatGroup,
	"应用于合照":                 FormatGroup,
	FormatGroupChibi:        FormatGroupChibi,
	"q版合照":                  FormatGroupChibi,
	"合照q版":                  FormatGroupChibi,
	FormatPerformance:       FormatPerformance,
	"演出":                    FormatPerformance,
	"演出设定":                  FormatPerformance,
	"演出人设":                  FormatPerformance,
	FormatAll:               FormatAll,
	"全部":                    FormatAll,
	"完整档案":                  FormatAll,
}

// NormalizeFormat 把人设格式（中文 / 英文 / 别名）规范化为标准格式键。
func NormalizeFormat(raw string) (string, bool) {
	key := strings.ToLower(strings.TrimSpace(raw))
	key = strings.ReplaceAll(key, "_", "-")
	key = strings.ReplaceAll(key, " ", "")
	if key == "" {
		return "", false
	}
	if canonical, ok := formatAliases[key]; ok && canonical != "" {
		return canonical, true
	}
	// 兼容带前缀的调用说法，如「用于性格」「应用于Q版外观绘制」「格式：合照」。
	for _, prefix := range []string{"应用于", "用于", "作为", "格式：", "格式:", "format:", "format：", "for"} {
		if strings.HasPrefix(key, prefix) {
			rest := strings.TrimSpace(strings.TrimPrefix(key, prefix))
			if canonical, ok := formatAliases[rest]; ok && canonical != "" {
				return canonical, true
			}
		}
	}
	return "", false
}

// InferFormat 根据工作流文本推断所需外观格式（Q版 / 合照 / 全尺寸）。
func InferFormat(text string) string {
	s := strings.ToLower(text)
	chibi := containsAny(s, "q版", "chibi", "二头身", "迷你", "贴纸", "表情包")
	group := containsAny(s, "合照", "合影", "群像", "同框", "多人", "group photo", "group-photo", "together")
	switch {
	case chibi && group:
		return FormatGroupChibi
	case chibi:
		return FormatChibi
	case group:
		return FormatGroup
	default:
		return FormatLook
	}
}

func containsAny(text string, needles ...string) bool {
	for _, needle := range needles {
		if strings.Contains(text, needle) {
			return true
		}
	}
	return false
}

// ---- 渲染 ----

func ensureSentence(text string) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	text = strings.TrimRight(text, "。；;，, ")
	return text + "。"
}

func trimSentence(text string) string {
	return strings.TrimRight(strings.TrimSpace(text), "。；;，, ")
}

func outfitFor(p Persona, chibi bool) string {
	outfit := p.OutfitFull
	if chibi {
		outfit = p.OutfitChibi
		if strings.TrimSpace(outfit) == "" {
			outfit = p.OutfitFull
		}
	}
	if strings.TrimSpace(outfit) == "" {
		return defaultOutfit
	}
	return strings.TrimSpace(outfit)
}

func lookText(p Persona, chibi bool) string {
	base := trimSentence(p.Appearance)
	if base == "" {
		base = "一个特征清晰的角色"
	}
	return ensureSentence(base) + ensureSentence(outfitFor(p, chibi))
}

func extractBulletLine(body, label string) string {
	for _, line := range strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		trimmed = strings.TrimSpace(strings.TrimPrefix(trimmed, "-"))
		prefix := label + "："
		if strings.HasPrefix(trimmed, prefix) {
			return strings.TrimSpace(strings.TrimPrefix(trimmed, prefix))
		}
		if strings.HasPrefix(trimmed, label+":") {
			return strings.TrimSpace(strings.TrimPrefix(trimmed, label+":"))
		}
	}
	return ""
}

func selfBody(p Persona) string {
	body := strings.TrimSpace(p.Self)
	if body != "" {
		return body
	}
	gender := strings.TrimSpace(p.Gender)
	if gender == "" {
		gender = "女"
	}
	return fmt.Sprintf("- 名字：%s\n- 性别：%s", p.Name, gender)
}

func (l *Library) render(p Persona, format string, opts map[string]string, all []Persona) string {
	switch format {
	case FormatSelf:
		return "## 我是谁\n\n" + selfBody(p)
	case FormatTraits:
		if v := extractBulletLine(p.Self, "性格"); v != "" {
			return v
		}
		return selfBody(p)
	case FormatFamily:
		if v := extractBulletLine(p.Self, "家人"); v != "" {
			return v
		}
		return selfBody(p)
	case FormatDislikes:
		if v := extractBulletLine(p.Self, "厌恶"); v != "" {
			return v
		}
		return selfBody(p)
	case FormatPreferences:
		if v := extractBulletLine(p.Life, "喜好"); v != "" {
			return v
		}
		return strings.TrimSpace(p.Life)
	case FormatLifestyle:
		if v := extractBulletLine(p.Life, "生活风格"); v != "" {
			return v
		}
		return strings.TrimSpace(p.Life)
	case FormatLife:
		if strings.TrimSpace(p.Life) == "" {
			return ""
		}
		return "## 生活与喜好\n\n" + strings.TrimSpace(p.Life)
	case FormatSpeech:
		if strings.TrimSpace(p.Speech) == "" {
			return ""
		}
		return "## 说话方式（最高优先级）\n\n" + strings.TrimSpace(p.Speech)
	case FormatPersonality:
		blocks := []string{"## 我是谁\n\n" + selfBody(p)}
		if v := (l.render(p, FormatLife, nil, all)); v != "" {
			blocks = append(blocks, v)
		}
		if v := (l.render(p, FormatSpeech, nil, all)); v != "" {
			blocks = append(blocks, v)
		}
		return strings.Join(blocks, "\n\n")
	case FormatFamilyAppearance:
		return l.familyAppearance(p, all)
	case FormatFriendsAppearance:
		return l.friendsAppearance(all, p.Name)
	case FormatBase:
		return strings.TrimSpace(p.Appearance)
	case FormatOutfitFull:
		return outfitFor(p, false)
	case FormatOutfitChibi:
		return outfitFor(p, true)
	case FormatLook:
		return lookText(p, false)
	case FormatChibi:
		return lookText(p, true)
	case FormatPortrait:
		return l.renderPortrait(p, false, opts)
	case FormatPortraitChibi:
		return l.renderPortrait(p, true, opts)
	case FormatGroup:
		return p.Name + "，" + lookText(p, false)
	case FormatGroupChibi:
		return p.Name + "，" + lookText(p, true)
	case FormatPerformance:
		return performanceText(p, l, all)
	case FormatAll:
		return l.fullProfile(p, all)
	default:
		return ""
	}
}

func (l *Library) familyAppearance(p Persona, all []Persona) string {
	lines := p.FamilyLook
	if len(lines) == 0 {
		lines = []string{"- 我的外貌：{self}"}
	}
	rendered := make([]string, 0, len(lines))
	for _, line := range lines {
		value := strings.ReplaceAll(line, "{self}", lookText(p, false))
		for _, other := range all {
			if other.Name == p.Name || other.ID == p.ID {
				continue
			}
			value = strings.ReplaceAll(value, "{"+other.Name+"}", lookText(other, false))
			if other.FullName != "" {
				value = strings.ReplaceAll(value, "{"+other.FullName+"}", lookText(other, false))
			}
		}
		rendered = append(rendered, value)
	}
	out := "## 家人样貌\n\n" + strings.Join(rendered, "\n")
	if friends := l.friendsAppearance(all, p.Name); friends != "" {
		out += "\n\n" + friends
	}
	return out
}

func (l *Library) friendsAppearance(all []Persona, exclude string) string {
	lines := make([]string, 0)
	for _, p := range all {
		if p.Source != SourceCustom {
			continue
		}
		if strings.EqualFold(p.Name, exclude) {
			continue
		}
		lines = append(lines, "- "+p.Name+"："+lookText(p, false))
	}
	if len(lines) == 0 {
		return ""
	}
	return "## 朋友样貌\n\n" + strings.Join(lines, "\n")
}

var (
	regexpCommaComma   = regexp.MustCompile(`，\s*，`)
	regexpCommaPeriod  = regexp.MustCompile(`，\s*。`)
	regexpPeriodPeriod = regexp.MustCompile(`。\s*。`)
	regexpSpaceRun     = regexp.MustCompile(`[ \t]+`)
)

func tidyPrompt(text string) string {
	for i := 0; i < 4; i++ {
		text = regexpCommaComma.ReplaceAllString(text, "，")
	}
	text = regexpCommaPeriod.ReplaceAllString(text, "。")
	text = regexpPeriodPeriod.ReplaceAllString(text, "。")
	text = regexpSpaceRun.ReplaceAllString(text, " ")
	return strings.TrimSpace(text)
}

func genderWord(gender string) string {
	if strings.TrimSpace(gender) == "男" {
		return "男孩"
	}
	return "女孩"
}

func (l *Library) portraitTemplate(p Persona, chibi bool) string {
	if chibi {
		if strings.TrimSpace(p.TemplateChibi) != "" {
			return p.TemplateChibi
		}
		return l.drawing[drawingGenericChibi]
	}
	if strings.TrimSpace(p.TemplateFull) != "" {
		return p.TemplateFull
	}
	return l.drawing[drawingGenericFull]
}

func (l *Library) renderPortrait(p Persona, chibi bool, opts map[string]string) string {
	template := l.portraitTemplate(p, chibi)
	if strings.TrimSpace(template) == "" {
		return lookText(p, chibi)
	}
	get := func(key string) string {
		if opts == nil {
			return ""
		}
		return strings.TrimSpace(opts[key])
	}
	outfit := get("outfit")
	if outfit == "" {
		outfit = outfitFor(p, chibi)
	}
	base := get("appearance")
	if base == "" {
		base = strings.TrimSpace(p.Appearance)
	}
	repl := strings.NewReplacer(
		"{base}", base,
		"{gender}", genderWord(p.Gender),
		"{expression}", get("expression"),
		"{outfit}", outfit,
		"{posture}", get("posture"),
		"{environment}", get("environment"),
	)
	return tidyPrompt(repl.Replace(template))
}

func performanceText(p Persona, l *Library, all []Persona) string {
	lines := make([]string, 0)
	add := func(label, value string) {
		if value = strings.TrimSpace(value); value != "" {
			lines = append(lines, "- "+label+"："+value)
		}
	}
	add("定位", p.Role)
	add("标语", p.Tagline)
	add("人设", p.PerformancePersonality)
	add("视角", p.Perspective)
	add("风格", p.PerformanceSpeechStyle)
	if len(p.Catchphrases) > 0 {
		add("口头禅", strings.Join(p.Catchphrases, " / "))
	}
	add("互动", p.Dynamics)
	add("语音提示", p.TTSInstruct)
	add("外观摘要", p.AppearanceBrief)
	add("默认动作", p.DefaultAction)
	if len(lines) == 0 {
		return l.render(p, FormatSelf, nil, all)
	}
	return strings.Join(lines, "\n")
}

func (l *Library) fullProfile(p Persona, all []Persona) string {
	blocks := []string{"# " + p.Name}
	for _, format := range []string{FormatSelf, FormatFamilyAppearance, FormatLife, FormatSpeech, FormatBase, FormatOutfitFull, FormatOutfitChibi, FormatPerformance} {
		if text := l.render(p, format, nil, all); strings.TrimSpace(text) != "" {
			if format == FormatBase || format == FormatOutfitFull || format == FormatOutfitChibi {
				blocks = append(blocks, "- "+formatLabel(format)+"："+strings.TrimSpace(text))
				continue
			}
			blocks = append(blocks, text)
		}
	}
	return strings.Join(blocks, "\n\n")
}

func formatLabel(format string) string {
	switch format {
	case FormatBase:
		return "基础外观"
	case FormatOutfitFull:
		return "默认服装-全尺寸"
	case FormatOutfitChibi:
		return "默认服装-Q版"
	}
	return format
}

// ---- 统一调用接口 ----

// Resolve 按「人物名称 + 所需格式」获取人设内容；formats 为空时默认返回完整人物设定（personality）。
func (l *Library) Resolve(name string, formats ...string) (Resolved, error) {
	all := l.All()
	p, ok := findPersona(all, name)
	if !ok {
		return Resolved{}, fmt.Errorf("人设库中未找到「%s」（可用：%s）", name, strings.Join(personaNames(all), "、"))
	}
	return l.resolvePersona(p, formats, nil, all)
}

func (l *Library) resolvePersona(p Persona, formats []string, opts map[string]string, all []Persona) (Resolved, error) {
	if len(formats) == 0 {
		formats = []string{FormatPersonality}
	}
	canonical := make([]string, 0, len(formats))
	seen := map[string]bool{}
	for _, raw := range formats {
		format, ok := NormalizeFormat(raw)
		if !ok {
			return Resolved{}, fmt.Errorf("不支持的人设格式「%s」", raw)
		}
		if seen[format] {
			continue
		}
		seen[format] = true
		canonical = append(canonical, format)
	}
	texts := make(map[string]string, len(canonical))
	parts := make([]string, 0, len(canonical))
	for _, format := range canonical {
		text := l.render(p, format, opts, all)
		texts[format] = text
		if strings.TrimSpace(text) != "" {
			parts = append(parts, text)
		}
	}
	return Resolved{
		ID:      p.ID,
		Name:    p.Name,
		Formats: canonical,
		Texts:   texts,
		Text:    strings.Join(parts, "\n\n"),
	}, nil
}

// ResolveRequest 处理工作流式调用：显式名称优先；只给需求文本时，从文本匹配角色并按文本推断格式。
func (l *Library) ResolveRequest(req ResolveRequest) (ResolveResponse, error) {
	all := l.All()
	names := make([]string, 0)
	seen := map[string]bool{}
	addName := func(name string) {
		name = strings.TrimSpace(name)
		if name == "" || seen[strings.ToLower(name)] {
			return
		}
		seen[strings.ToLower(name)] = true
		names = append(names, name)
	}
	addName(req.Name)
	for _, name := range req.Names {
		addName(name)
	}
	formatList := make([]string, 0)
	for _, raw := range append([]string{req.Format}, req.Formats...) {
		if raw = strings.TrimSpace(raw); raw != "" {
			formatList = append(formatList, raw)
		}
	}
	onlyAuto := len(formatList) == 0 || (len(formatList) == 1 && strings.EqualFold(formatList[0], "auto"))
	if onlyAuto {
		if strings.TrimSpace(req.Text) != "" {
			formatList = []string{InferFormat(req.Text)}
		} else if len(names) == 0 {
			formatList = []string{FormatLook}
		} else {
			formatList = []string{FormatPersonality}
		}
	}
	resp := ResolveResponse{OK: true}
	if len(names) > 0 {
		for _, name := range names {
			p, ok := findPersona(all, name)
			if !ok {
				return ResolveResponse{}, fmt.Errorf("人设库中未找到「%s」（可用：%s）", name, strings.Join(personaNames(all), "、"))
			}
			resolved, err := l.resolvePersona(p, formatList, req.Options, all)
			if err != nil {
				return ResolveResponse{}, err
			}
			resp.Results = append(resp.Results, resolved)
		}
	} else {
		if strings.TrimSpace(req.Text) == "" {
			return ResolveResponse{}, fmt.Errorf("缺少人物名称或人设需求文本")
		}
		for _, p := range l.MatchText(req.Text) {
			resolved, err := l.resolvePersona(p, formatList, req.Options, all)
			if err != nil {
				return ResolveResponse{}, err
			}
			resp.Results = append(resp.Results, resolved)
		}
	}
	if len(resp.Results) > 0 {
		parts := make([]string, 0, len(resp.Results))
		for _, item := range resp.Results {
			if strings.TrimSpace(item.Text) != "" {
				parts = append(parts, item.Text)
			}
		}
		resp.Text = strings.Join(parts, "\n\n")
	}
	if len(formatList) == 1 {
		if format, ok := NormalizeFormat(formatList[0]); ok {
			resp.Format = format
		}
	}
	return resp, nil
}

func personaNames(all []Persona) []string {
	out := make([]string, 0, len(all))
	for _, p := range all {
		out = append(out, p.Name)
	}
	return out
}

// View 构建人设的完整对外视图。
func (l *Library) View(p Persona) View {
	return l.viewWithAll(p, l.All())
}

func (l *Library) viewWithAll(p Persona, all []Persona) View {
	formats := map[string]string{}
	for _, format := range []string{
		FormatSelf, FormatTraits, FormatFamily, FormatDislikes, FormatPreferences, FormatLifestyle,
		FormatLife, FormatSpeech, FormatPersonality, FormatFamilyAppearance, FormatFriendsAppearance,
		FormatBase, FormatOutfitFull, FormatOutfitChibi, FormatLook, FormatChibi,
		FormatPortrait, FormatPortraitChibi, FormatGroup, FormatGroupChibi, FormatPerformance,
	} {
		if text := l.render(p, format, nil, all); strings.TrimSpace(text) != "" {
			formats[format] = text
		}
	}
	return View{
		Persona:          p,
		Outfit:           p.OutfitFull,
		Look:             formats[FormatLook],
		LookChibi:        formats[FormatChibi],
		Group:            formats[FormatGroup],
		GroupChibi:       formats[FormatGroupChibi],
		FamilyAppearance: formats[FormatFamilyAppearance],
		Formats:          formats,
	}
}

// Views 返回全部人设的完整视图。
func (l *Library) Views(all []Persona) []View {
	out := make([]View, 0, len(all))
	for _, p := range all {
		out = append(out, l.viewWithAll(p, all))
	}
	return out
}

// ---- 提示词占位符 ----

var personaPlaceholderRe = regexp.MustCompile(`\{persona[:：]([^}:：{}]+)(?:[:：]([^}{]+))?\}`)

// ExpandPrompt 展开提示词中的 {persona:人物名:格式} 与 {persona:人物名} 占位符。
func ExpandPrompt(text string) string {
	if !strings.Contains(text, "{persona") {
		return text
	}
	lib := Default()
	return personaPlaceholderRe.ReplaceAllStringFunc(text, func(match string) string {
		sub := personaPlaceholderRe.FindStringSubmatch(match)
		if len(sub) < 2 {
			return ""
		}
		name := strings.TrimSpace(sub[1])
		format := FormatPersonality
		if len(sub) >= 3 && strings.TrimSpace(sub[2]) != "" {
			format = strings.TrimSpace(sub[2])
		}
		resolved, err := lib.Resolve(name, format)
		if err != nil {
			logger.Warn(module, "展开人设占位符 %s 失败: %v", match, err)
			return ""
		}
		return resolved.Text
	})
}

// BasePersona 返回基础人设正文（月华的「自我认知」段落，不带标题），供 {base-persona} 使用。
func BasePersona() string {
	all := Default().All()
	p, ok := findPersona(all, "月华")
	if !ok {
		return ""
	}
	return strings.TrimSpace(p.Self)
}

// ---- 绘图公用预设 ----

func (l *Library) presetLines(key string) []string {
	raw := strings.TrimSpace(l.drawing[key])
	if raw == "" {
		return nil
	}
	out := make([]string, 0)
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "*") {
			continue
		}
		line = strings.TrimSpace(line[1:])
		if line != "" {
			out = append(out, line)
		}
	}
	return out
}

func pickRandom(items []string) string {
	if len(items) == 0 {
		return ""
	}
	return items[rand.Intn(len(items))]
}

// DefaultNegative 返回默认负面提示词。
func (l *Library) DefaultNegative() string { return strings.TrimSpace(l.drawing[drawingNegative]) }

// GroupTemplate 返回合照模板。
func (l *Library) GroupTemplate() string { return strings.TrimSpace(l.drawing[drawingGroup]) }

// GenericPortraitTemplate 返回通用立绘模板。
func (l *Library) GenericPortraitTemplate(chibi bool) string {
	if chibi {
		return strings.TrimSpace(l.drawing[drawingGenericChibi])
	}
	return strings.TrimSpace(l.drawing[drawingGenericFull])
}

// RandomExpression 随机取一条默认表情。
func (l *Library) RandomExpression() string { return pickRandom(l.presetLines(drawingExpressions)) }

// RandomPosture 随机取一条默认姿势。
func (l *Library) RandomPosture() string { return pickRandom(l.presetLines(drawingPostures)) }

// RandomGroupEnvironment 随机取一条合照背景。
func (l *Library) RandomGroupEnvironment() string {
	return pickRandom(l.presetLines(drawingBackgrounds))
}

// SaveCustom 创建或更新用户自定义人设（写入 character.db 的 painter_characters 表）。
func (l *Library) SaveCustom(input CustomInput) error {
	name := strings.TrimSpace(input.Name)
	appearance := strings.TrimSpace(input.Appearance)
	if name == "" {
		return fmt.Errorf("角色名称不能为空")
	}
	if appearance == "" {
		return fmt.Errorf("角色外观不能为空")
	}
	if existing, ok := findPersonaPresetOnly(l, name); ok {
		return fmt.Errorf("「%s」是%s人设，不能覆盖", name, sourceLabel(existing.Source))
	}
	gender := strings.TrimSpace(input.Gender)
	if gender != "男" {
		gender = "女"
	}
	rec := customRecord{
		Name:        name,
		Gender:      gender,
		Appearance:  appearance,
		OutfitFull:  strings.TrimSpace(input.OutfitFull),
		OutfitChibi: strings.TrimSpace(input.OutfitChibi),
		Aliases:     input.Aliases,
		Summary:     strings.TrimSpace(input.Summary),
		Self:        strings.TrimSpace(input.Self),
		Life:        strings.TrimSpace(input.Life),
		Speech:      strings.TrimSpace(input.Speech),
	}
	entries := map[string]string{}
	if l.loadCustom != nil {
		if current, err := l.loadCustom(); err == nil {
			for _, pair := range current {
				if len(pair) < 2 || strings.TrimSpace(pair[0]) == "" {
					continue
				}
				entries[strings.TrimSpace(pair[0])] = pair[1]
			}
		}
	}
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	entries[name] = string(raw)
	keys := make([]string, 0, len(entries))
	for key := range entries {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	out := make([][]string, 0, len(keys))
	for _, key := range keys {
		out = append(out, []string{key, entries[key]})
	}
	return knowledge.ReplaceEntries(CustomTable, out)
}

func findPersonaPresetOnly(l *Library, name string) (Persona, bool) {
	for _, p := range l.presets {
		if personaMatchesKey(p, name) || strings.EqualFold(p.Name, name) {
			return p, true
		}
	}
	return Persona{}, false
}

func sourceLabel(source string) string {
	switch source {
	case SourceBuiltin:
		return "内置"
	case SourceGeneric:
		return "通用基础"
	case SourceCustom:
		return "自定义"
	}
	return ""
}
