package persona

// types.go 人设库的统一数据模型与调用接口类型。

// 人设来源。
const (
	SourceBuiltin = "builtin" // 内置命名人设（月华 / 琉璃 / 语瞳）
	SourceGeneric = "generic" // 通用基础人设（通用-女 / 通用-男）
	SourceCustom  = "custom"  // 用户自定义人设（character.db 的 painter_characters）
)

// 人设调用格式（用于性格、全尺寸外观绘制、Q版外观绘制、合照等）。
const (
	FormatSelf             = "self"              // 自我认知（## 我是谁）
	FormatTraits           = "traits"            // 性格
	FormatFamily           = "family"            // 家人关系
	FormatDislikes         = "dislikes"          // 厌恶
	FormatPreferences      = "preferences"       // 喜好
	FormatLifestyle        = "lifestyle"         // 生活风格
	FormatLife             = "life"              // 生活与喜好（完整段落）
	FormatSpeech           = "speech"            // 说话方式
	FormatPersonality      = "personality"       // 用于性格：完整人物设定（自我认知 + 生活与喜好 + 说话方式）
	FormatFamilyAppearance = "family-appearance" // 家人样貌（含朋友样貌）
	FormatFriendsAppearance = "friends-appearance" // 朋友样貌
	FormatBase             = "base"              // 基础外观
	FormatOutfitFull       = "outfit-full"       // 默认服装-全尺寸
	FormatOutfitChibi      = "outfit-chibi"      // 默认服装-Q版
	FormatLook             = "look"              // 全尺寸外观绘制（基础外观 + 全尺寸默认服装）
	FormatChibi            = "chibi"             // Q版外观绘制（基础外观 + Q版默认服装）
	FormatPortrait         = "portrait"          // 全尺寸立绘模板渲染
	FormatPortraitChibi    = "portrait-chibi"    // Q版立绘模板渲染
	FormatGroup            = "group"             // 合照使用（全尺寸）
	FormatGroupChibi       = "group-chibi"       // 合照使用（Q版）
	FormatPerformance      = "performance"       // 演出设定（定位 / 视角 / 风格 / 互动等）
	FormatAll              = "all"               // 完整档案
)

// Persona 是统一人设模型：同时容纳设定类与外观类字段。
type Persona struct {
	// 标识与元信息
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	FullName  string   `json:"fullName,omitempty"`
	Aliases   []string `json:"aliases,omitempty"`
	Gender    string   `json:"gender,omitempty"`
	Source    string   `json:"source"`
	Preset    bool     `json:"preset"`
	Summary   string   `json:"summary,omitempty"`

	// 设定类
	Self   string `json:"self,omitempty"`   // 自我认知段落正文
	Life   string `json:"life,omitempty"`   // 生活与喜好段落正文
	Speech string `json:"speech,omitempty"` // 说话方式段落正文

	// 外观类
	FamilyLook    []string `json:"-"` // 家人样貌模板行：- 我的外貌：{self} / - 妹妹琉璃的外貌：{琉璃}
	Appearance    string   `json:"appearance,omitempty"`
	OutfitFull    string   `json:"outfitFull,omitempty"`
	OutfitChibi   string   `json:"outfitChibi,omitempty"`
	TemplateFull  string   `json:"-"` // 全尺寸立绘模板
	TemplateChibi string   `json:"-"` // Q版立绘模板

	// 演出设定（也是人物设定的一部分）
	Role                   string   `json:"role,omitempty"`
	Tagline                string   `json:"tagline,omitempty"`
	PerformancePersonality string   `json:"performancePersonality,omitempty"`
	Perspective            string   `json:"perspective,omitempty"`
	PerformanceSpeechStyle string   `json:"speechStyle,omitempty"`
	Catchphrases           []string `json:"catchphrases,omitempty"`
	Dynamics               string   `json:"dynamics,omitempty"`
	TTSInstruct            string   `json:"ttsInstruct,omitempty"`
	AppearanceBrief        string   `json:"appearanceBrief,omitempty"`
	DefaultAction          string   `json:"defaultAction,omitempty"`
}

// View 是人设库对外输出的完整视图：原始字段 + 所有常用格式的渲染结果。
type View struct {
	Persona
	Outfit           string            `json:"outfit"` // 全尺寸默认服装（兼容旧字段名）
	Look             string            `json:"look"`
	LookChibi        string            `json:"lookChibi"`
	Group            string            `json:"group"`
	GroupChibi       string            `json:"groupChibi"`
	FamilyAppearance string            `json:"familyAppearance"`
	Formats          map[string]string `json:"formats"`
}

// Resolved 是「名称 + 格式」调用返回的结果。
type Resolved struct {
	ID      string            `json:"id"`
	Name    string            `json:"name"`
	Formats []string          `json:"formats"`
	Texts   map[string]string `json:"texts"`
	Text    string            `json:"text"`
}

// ResolveRequest 是统一的人设调用请求：人物名称 + 所需格式（或工作流需求文本）。
type ResolveRequest struct {
	Name    string            `json:"name,omitempty"`
	Names   []string          `json:"names,omitempty"`
	Format  string            `json:"format,omitempty"`
	Formats []string          `json:"formats,omitempty"`
	Text    string            `json:"text,omitempty"`
	Options map[string]string `json:"options,omitempty"`
}

// ResolveResponse 是统一的人设调用响应。
type ResolveResponse struct {
	OK      bool       `json:"ok"`
	Format  string     `json:"format,omitempty"`
	Results []Resolved `json:"results"`
	Text    string     `json:"text"`
	Error   string     `json:"error,omitempty"`
}

// CustomInput 是创建 / 更新用户自定义人设的输入。
type CustomInput struct {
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

// ListResponse 是 GET /personas 的响应体。
type ListResponse struct {
	OK           bool   `json:"ok"`
	Source       string `json:"source"`
	CustomSource string `json:"customSource"`
	CustomError  string `json:"customError,omitempty"`
	Personas     []View `json:"personas"`
	PresetCount  int    `json:"presetCount"`
	BuiltinCount int    `json:"builtinCount"`
	GenericCount int    `json:"genericCount"`
	CustomCount  int    `json:"customCount"`
}
