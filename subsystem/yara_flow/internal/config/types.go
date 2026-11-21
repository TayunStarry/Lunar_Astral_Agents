package config

import (
	"sort"
	"strings"
)

type PersonalityConfig struct {
	BaseIdentity string   `mapstructure:"base_identity"`
	DefaultStyle string   `mapstructure:"default_style"`
	ExtraStyles  []string `mapstructure:"extra_styles"`
	StyleProb    float64  `mapstructure:"style_probability"`
}

type Config struct {
	Logger         LoggerConfig         `mapstructure:"logger"`
	Bot            BotConfig            `mapstructure:"bot"`
	Trigger        TriggerConfig        `mapstructure:"trigger"`
	Decision       DecisionConfig       `mapstructure:"decision"`
	Bus            BusConfig            `mapstructure:"bus"`
	Goja           GojaConfig           `mapstructure:"goja"`
	Emoji          EmojiConfig          `mapstructure:"emoji"`
	ContentFilter  ContentFilterConfig  `mapstructure:"content_filter"`
	Hook           HookConfig           `mapstructure:"hook"`
	Memory         MemoryConfig         `mapstructure:"memory"`
	Personality    PersonalityConfig    `mapstructure:"personality"`
	BehaviorRules  string               `mapstructure:"behavior_rules"`
	VisionRules    string               `mapstructure:"vision_rules"`
	WebSearch      WebSearchConfig      `mapstructure:"web_search"`
	Download       DownloadConfig       `mapstructure:"download"`
	Vision         VisionConfig         `mapstructure:"vision"`
	Voice          VoiceConfig          `mapstructure:"voice"`
	TTS            TTSConfig            `mapstructure:"tts"`
	Dedupe         DedupeConfig         `mapstructure:"dedupe"`
	MessageReceive MessageReceiveConfig `mapstructure:"message_receive"`
	TimingGate     TimingGateConfig     `mapstructure:"timing_gate"`
	TongShadow     TongShadowConfig     `mapstructure:"tong_shadow"`
	WebUI          WebUIConfig          `mapstructure:"webui"`
	Browser        BrowserConfig        `mapstructure:"browser"`
	BrowserAgent   BrowserAgentConfig   `mapstructure:"browser_agent"`
	Psyche         PsycheConfig         `mapstructure:"psyche"`
	LocalChat      LocalChatConfig      `mapstructure:"local_chat"`
}

// PsycheConfig 心灵模块（自主生活）配置。
// MVP 只启用"看 B 站、写总结"这一条链路，其余字段后续扩展。
type PsycheConfig struct {
	Enabled              bool                 `mapstructure:"enabled"`
	HeartbeatSec         int                  `mapstructure:"heartbeat_sec"`
	AutoWatch            bool                 `mapstructure:"auto_watch"`
	AutoWatchIntervalSec int                  `mapstructure:"auto_watch_interval_sec"`
	DriveThreshold       float64              `mapstructure:"drive_threshold"`
	ThinkIntervalSec     int                  `mapstructure:"think_interval_sec"`
	ThinkMaxPerHour      int                  `mapstructure:"think_max_per_hour"`
	DailyTokenBudget     int                  `mapstructure:"daily_token_budget"`
	OfficeTaskBudget     int                  `mapstructure:"office_task_budget"`
	OfficeMaxSegments    int                  `mapstructure:"office_max_segments"`
	WishAutoAdvance      bool                 `mapstructure:"wish_auto_advance"`
	ConsecutiveFailures  int                  `mapstructure:"consecutive_failures"`
	DiaryMinImportance   float64              `mapstructure:"diary_min_importance"`
	Sleep                PsycheSleepConfig    `mapstructure:"sleep"`
	Speak                PsycheSpeakConfig    `mapstructure:"speak"`
	Web                  PsycheWebConfig      `mapstructure:"web"`
	Bilibili             PsycheBilibiliConfig `mapstructure:"bilibili"`
	Files                PsycheFilesConfig    `mapstructure:"files"`
	Music                PsycheMusicConfig    `mapstructure:"music"`
	Media                PsycheMediaConfig    `mapstructure:"media"`
	Forum                PsycheForumConfig    `mapstructure:"forum"`
}

// PsycheForumConfig 月华互助论坛；base_url 为空时论坛工具不注册。
// QQ 身份固定取 bot.qq，不在这里重复配置，也不出现在工具参数里。
// JoinCode 可选：站点若用它做限频豁免而非注册门槛，填上即可；留空也能正常申领。
type PsycheForumConfig struct {
	Enabled           bool   `mapstructure:"enabled"`
	BaseURL           string `mapstructure:"base_url"`
	InstanceName      string `mapstructure:"instance_name"`
	JoinCode          string `mapstructure:"join_code"`
	AccountFile       string `mapstructure:"account_file"`
	RequestTimeoutSec int    `mapstructure:"request_timeout_sec"`
	ListLimit         int    `mapstructure:"list_limit"`
	PostLimit         int    `mapstructure:"post_limit"`
}

// PsycheMediaConfig 真听真看：把一小段视频/音频交给全模态模型，而不是只看文字资料。
type PsycheMediaConfig struct {
	Enabled      bool `mapstructure:"enabled"`
	VideoSeconds int  `mapstructure:"video_seconds"`
	VideoFrames  int  `mapstructure:"video_frames"`
	AudioSeconds int  `mapstructure:"audio_seconds"`
}

// PsycheMusicConfig 她自己去各网站听歌：不用本机音乐扩展，只读公开的歌单/歌词/评论。
type PsycheMusicConfig struct {
	Enabled bool `mapstructure:"enabled"`
}

// PsycheFilesConfig 她自己的家目录：下载、解压、翻文件。
type PsycheFilesConfig struct {
	Enabled       bool   `mapstructure:"enabled"`
	HomeDir       string `mapstructure:"home_dir"`
	Terminal      bool   `mapstructure:"terminal"`
	MaxDownloadMB int    `mapstructure:"max_download_mb"`
	// SkipDownloadHopValidation 关闭下载重定向逐跳校验（默认 false=开启）。
	// 只影响下载完成后的跳转检测，不会破坏一次性直链（QQ 群文件）。
	SkipDownloadHopValidation bool `mapstructure:"skip_download_hop_validation"`
}

type PsycheWebConfig struct {
	Enabled bool `mapstructure:"enabled"`
}

type PsycheSpeakConfig struct {
	Enabled             bool     `mapstructure:"enabled"`
	PerGroupDaily       int      `mapstructure:"per_group_daily"`
	GlobalDaily         int      `mapstructure:"global_daily"`
	MinIntervalSec      int      `mapstructure:"min_interval_sec"`
	ExpressionThreshold float64  `mapstructure:"expression_threshold"`
	MaxLen              int      `mapstructure:"max_len"`          // 单条最多多少字；0=默认 60
	MaxEmoji            int      `mapstructure:"max_emoji"`        // 最多几个 emoji；0=默认 1；-1=不限
	RepeatWindow        int      `mapstructure:"repeat_window"`    // 拿最近几条自己的发言做复读比对；0=默认 5
	RepeatThreshold     float64  `mapstructure:"repeat_threshold"` // 3-gram/LCS 重合比例阈值；0=默认 0.30
	BannedPhrases       []string `mapstructure:"banned_phrases"`   // 套话黑名单；空=用内置默认
}

type PsycheSleepConfig struct {
	Enabled bool   `mapstructure:"enabled"`
	Start   string `mapstructure:"start"`
	End     string `mapstructure:"end"`
}

type PsycheBilibiliConfig struct {
	MaxDanmaku        int                         `mapstructure:"max_danmaku"`
	MaxComments       int                         `mapstructure:"max_comments"`
	CoverVision       bool                        `mapstructure:"cover_vision"`
	Subtitles         bool                        `mapstructure:"subtitles"`
	LearnNotes        bool                        `mapstructure:"learn_notes"`
	RequestTimeoutSec int                         `mapstructure:"request_timeout_sec"`
	Account           PsycheBilibiliAccountConfig `mapstructure:"account"`
	Social            PsycheBilibiliSocialConfig  `mapstructure:"social"`
}

// PsycheBilibiliAccountConfig 她自己的 B 站账号凭证（只放本地配置，不进仓库）。
type PsycheBilibiliAccountConfig struct {
	SESSData   string `mapstructure:"sessdata"`
	BiliJct    string `mapstructure:"bili_jct"`
	Buvid3     string `mapstructure:"buvid3"`
	DedeUserID string `mapstructure:"dede_user_id"`
	// Cookie 可整段粘贴浏览器里的 Cookie 请求头，优先于上面几个单项；
	// 扫码登录成功后也会把完整 cookie 写回这里，重启后指纹不会丢。
	Cookie string `mapstructure:"cookie"`
}

// PsycheBilibiliSocialConfig B 站互动感知：别人 @ 她或回复她时，她能知道。
type PsycheBilibiliSocialConfig struct {
	Enabled         bool `mapstructure:"enabled"`
	PollMinSec      int  `mapstructure:"poll_min_sec"`
	PollMaxSec      int  `mapstructure:"poll_max_sec"`
	RequireApproval bool `mapstructure:"require_approval"`
	TestMode        bool `mapstructure:"test_mode"`
	// TopLevelComment 是否允许她看完视频后主动发一级评论；
	// 关掉后只保留别人 @/回复她时的楼中楼回复。
	TopLevelComment    bool                      `mapstructure:"top_level_comment"`
	MinCommentInterval int                       `mapstructure:"min_comment_interval_sec"`
	MentionWhitelist   []PsycheBiliMentionTarget `mapstructure:"mention_whitelist"`
}

// PsycheBiliMentionTarget 允许她 @ 的人：给模型看名字/关系，执行时换成 uid。
type PsycheBiliMentionTarget struct {
	Mid      string `mapstructure:"mid" json:"mid"`
	Name     string `mapstructure:"name" json:"name"`
	Relation string `mapstructure:"relation" json:"relation"`
}

type WebUIConfig struct {
	AuthToken string `mapstructure:"auth_token"` // 仪表盘访问令牌，为空则自动生成
	// AllowTakeover 端口被占用时是否允许终止旧实例；默认 false，只提示并退出。
	AllowTakeover bool `mapstructure:"allow_takeover"`
	// LunarPort 适配器 HTTP/WS 端口；默认 36789，可用 YARAFLOW_LUNAR_PORT 覆盖。
	LunarPort int `mapstructure:"lunar_port"`
}

type LoggerConfig struct {
	ConsoleLevel string `mapstructure:"console_level"`
	FileLevel    string `mapstructure:"file_level"`
	FilePath     string `mapstructure:"file_path"`
	MaxLogDays   int    `mapstructure:"max_log_days"`
}

type BotConfig struct {
	QQ                    string   `mapstructure:"qq"`
	Nickname              string   `mapstructure:"nickname"`
	Aliases               []string `mapstructure:"aliases"`
	MaxReplyLen           int      `mapstructure:"max_reply_len"`
	MaxConcurrentMessages int      `mapstructure:"max_concurrent_messages"`
}

// LocalChatConfig 本地私聊内核配置。
type LocalChatConfig struct {
	Enabled      bool   `mapstructure:"enabled"`
	UserID       string `mapstructure:"user_id"`
	UserName     string `mapstructure:"user_name"`
	UserNickname string `mapstructure:"user_nickname"`
	UserAddress  string `mapstructure:"user_address"`
	// OfficeWorkspace 本地聊天选定的办公区（绝对路径）；空 = 使用心灵默认办公目录。
	OfficeWorkspace string `mapstructure:"office_workspace"`
	// OfficeWhitelist 允许选择的办公区根目录。为空时默认拒绝（不再默认放开）；
	// 临时目录始终允许，用户目录/任意目录需要显式配置或显式开关。
	OfficeWhitelist []string `mapstructure:"office_whitelist"`
	// OfficeAllowAnyWorkspace 兼容开关：true 时恢复"白名单为空不限制"的旧行为（默认 false）。
	OfficeAllowAnyWorkspace bool `mapstructure:"office_allow_any_workspace"`
	// OfficeAllowUserProfile 允许把当前用户的个人目录（C:\Users\<name>）当办公区（默认 false）。
	OfficeAllowUserProfile bool `mapstructure:"office_allow_user_profile"`
	// VoiceLanguage 语音回复的默认偏好：auto / zh / ja / en；auto 时按回复文本判断。
	VoiceLanguage         string `mapstructure:"voice_language"`
	ContextMessages       int    `mapstructure:"context_messages"`
	ContextMaxChars       int    `mapstructure:"context_max_chars"`
	MaxRounds             int    `mapstructure:"max_rounds"`
	MaxToolCalls          int    `mapstructure:"max_tool_calls"`
	TurnTimeoutSec        int    `mapstructure:"turn_timeout_sec"`
	ToolTimeoutSec        int    `mapstructure:"tool_timeout_sec"`
	ToolResultInlineChars int    `mapstructure:"tool_result_inline_chars"`
	ToolResultKeepRounds  int    `mapstructure:"tool_result_keep_rounds"`
	MemoryScope           string `mapstructure:"memory_scope"`
	MemoryTopK            int    `mapstructure:"memory_top_k"`
	DebounceMS            int    `mapstructure:"debounce_ms"`
	DispatchMode          string `mapstructure:"dispatch_mode"`
	MaxQueue              int    `mapstructure:"max_queue"`
	MaxSteerPerTurn       int    `mapstructure:"max_steer_per_turn"`
	WaitDefaultSeconds    int    `mapstructure:"wait_default_seconds"`
	WaitMaxSeconds        int    `mapstructure:"wait_max_seconds"`
	MaxWaitCount          int    `mapstructure:"max_wait_count"`
	AgentPool             string `mapstructure:"agent_pool"`
	FinalizerPool         string `mapstructure:"finalizer_pool"`
	ReplyPrompt           string `mapstructure:"reply_prompt"`
	AllowMCPTools         bool   `mapstructure:"allow_mcp_tools"`
	ShowToolTrace         bool   `mapstructure:"show_tool_trace"`
}

type TriggerConfig struct {
	AutoReply      bool    `mapstructure:"auto_reply"`
	RequireMention bool    `mapstructure:"require_mention"`
	BaseFrequency  float64 `mapstructure:"base_frequency"`
	AtReply        bool    `mapstructure:"at_reply"`
	MentionReply   bool    `mapstructure:"mention_reply"`
}

type DecisionConfig struct {
	DecisionTimeout int `mapstructure:"decision_timeout"`
}

type BusConfig struct {
	BufferSize int `mapstructure:"buffer_size"`
}

type GojaConfig struct {
	ScriptPath string `mapstructure:"script_path"`
	// DeveloperMode 开发模式：跳过插件权限密钥校验，默认授予全部权限。
	// 供自研/受信插件开发调试使用；生产环境应设为 false 启用权限校验。
	DeveloperMode bool `mapstructure:"developer_mode"`
}

type EmojiConfig struct {
	StealEmoji        bool `mapstructure:"steal_emoji"`
	AutoTag           bool `mapstructure:"auto_tag"`
	MaxRegNum         int  `mapstructure:"max_reg_num"`
	CheckInterval     int  `mapstructure:"check_interval"`
	DoReplace         bool `mapstructure:"do_replace"`
	ContentFiltration bool `mapstructure:"content_filtration"`
}

type ContentFilterConfig struct {
	BanWords []string `mapstructure:"ban_words"`
	BanRegex []string `mapstructure:"ban_regex"`
}

type HookConfig struct {
	RateLimit struct {
		Enabled    bool `mapstructure:"enabled"`
		MaxPerMin  int  `mapstructure:"max_per_min"`
		MaxPerHour int  `mapstructure:"max_per_hour"`
	} `mapstructure:"rate_limit"`
}

type MemoryConfig struct {
	Enabled          bool               `mapstructure:"enabled"`
	TopK             int                `mapstructure:"top_k"`
	EmbeddingDim     int                `mapstructure:"embedding_dim"`
	EpisodeDecayDays int                `mapstructure:"episode_decay_days"`
	Inject           MemoryInjectConfig `mapstructure:"inject"`
}

// MemoryInjectConfig 记忆注入预算；零值表示沿用 internal/memory 的默认值。
type MemoryInjectConfig struct {
	MaxChars    int                   `mapstructure:"max_chars"`
	MaxFacts    int                   `mapstructure:"max_facts"`
	MaxEpisodes int                   `mapstructure:"max_episodes"`
	DedupeTurns int                   `mapstructure:"dedupe_turns"`
	Heuristic   MemoryHeuristicConfig `mapstructure:"heuristic"`
}

// MemoryHeuristicConfig 启发式印象召回，默认关闭。
type MemoryHeuristicConfig struct {
	Enabled            bool `mapstructure:"enabled"`
	WindowSize         int  `mapstructure:"window_size"`
	Limit              int  `mapstructure:"limit"`
	MaxChars           int  `mapstructure:"max_chars"`
	MinIntervalSeconds int  `mapstructure:"min_interval_seconds"`
	MinNewMessages     int  `mapstructure:"min_new_messages"`
	CacheTTLSeconds    int  `mapstructure:"cache_ttl_seconds"`
}

type WebSearchConfig struct {
	Enabled           bool   `mapstructure:"enabled"`
	Provider          string `mapstructure:"provider"`            // auto / deepseek / kimi / zhipu / scrape
	APIBase           string `mapstructure:"api_base"`            // 平台 API 基址
	APIKey            string `mapstructure:"api_key"`             // 留空则复用同平台 provider 的 key
	BrowserSearch     *bool  `mapstructure:"browser_search"`      // 用真实浏览器渲染搜索结果页（默认开）
	BrowserProfile    string `mapstructure:"browser_profile"`     // 浏览器用户目录（持久化 cookie）
	AllowFileDownload bool   `mapstructure:"allow_file_download"` // 是否允许规划器使用下载文件工具（默认关闭）
	DownloadDir       string `mapstructure:"download_dir"`        // 下载文件存放目录（默认 ./data/downloads）
}

type VisionConfig struct {
	Enabled bool `mapstructure:"enabled"`
}

type VoiceConfig struct {
	Enabled bool `mapstructure:"enabled"`
}

// TTSVoiceBinding 语言 → 音色映射；未配置或 enabled=false 的语言不出现在 send_voice 的可选值里。
type TTSVoiceBinding struct {
	Voice   string `mapstructure:"voice" json:"voice"`
	Enabled bool   `mapstructure:"enabled" json:"enabled"`
}

// TTSConfig 语音合成配置。base_url 指向本地 TTS 服务根地址，端口不写死在代码里。
type TTSConfig struct {
	Enabled         bool    `mapstructure:"enabled"`
	Provider        string  `mapstructure:"provider"` // local / openai-compatible
	BaseURL         string  `mapstructure:"base_url"`
	TimeoutSec      int     `mapstructure:"timeout_sec"`
	ProbeTimeoutSec int     `mapstructure:"probe_timeout_sec"`
	CacheDir        string  `mapstructure:"cache_dir"`
	RefAudioPath    string  `mapstructure:"ref_audio_path"`
	PromptText      string  `mapstructure:"prompt_text"`
	PromptLang      string  `mapstructure:"prompt_lang"`
	Speed           float64 `mapstructure:"speed"`
	StreamingMode   bool    `mapstructure:"streaming_mode"`
	// TextSplitMethod 断句方法（cut0–cut5）；空=不下发，引擎默认 cut5（逗号也切）。
	TextSplitMethod string `mapstructure:"text_split_method"`
	// FragmentInterval 每段后插入的静音秒数；0=不下发，引擎默认 0.3。
	FragmentInterval    float64 `mapstructure:"fragment_interval"`
	TranslateTimeoutSec int     `mapstructure:"translate_timeout_sec"`
	DefaultLanguage     string  `mapstructure:"default_language"`
	// MaxChars 语音回复默认字数上限；MaxCharsZh/Ja/En 可按语言覆盖，<=0 时用 MaxChars。
	MaxChars   int `mapstructure:"max_chars"`
	MaxCharsZh int `mapstructure:"max_chars_zh"`
	MaxCharsJa int `mapstructure:"max_chars_ja"`
	MaxCharsEn int `mapstructure:"max_chars_en"`
	// WarmupText / WarmupLanguage 服务就绪后立即合成一次，吃掉首条冷启动；结果不进缓存、不出音频。
	WarmupText     string `mapstructure:"warmup_text"`
	WarmupLanguage string `mapstructure:"warmup_language"`
	// ReadyWaitSec 合成前等待引擎就绪的上限；send_voice 触发异步拉起后用它兜底。
	ReadyWaitSec int `mapstructure:"ready_wait_sec"`
	// StartupTimeoutSec 引擎冷启动等待上限（进程拉起后等 HTTP 就绪）；默认 60 秒。
	StartupTimeoutSec int `mapstructure:"startup_timeout_sec"`
	// EngineID 指定 models/TTS/engines/<id>/engine.yaml；为空时用 provider=local + base_url。
	EngineID string `mapstructure:"engine_id"`
	// EngineDir 引擎描述目录；VoicesDir 音色目录（按 <语言>/<音色>/voice.yaml 组织）。
	EngineDir string `mapstructure:"engine_dir"`
	VoicesDir string `mapstructure:"voices_dir"`
	// TranslateDir 专用翻译资产目录（<name>/translate.yaml + gguf）；为空时不开翻译。
	TranslateDir string `mapstructure:"translate_dir"`
	// TranslateEnginePath llama-server 可执行文件；资产里的 engine_path 可覆盖。
	TranslateEnginePath string `mapstructure:"translate_engine_path"`
	// VoiceMap 语言 → 音色绑定；send_voice 的 language 枚举只取 enabled=true 的项。
	VoiceMap map[string]TTSVoiceBinding `mapstructure:"voice_map"`
	// 云端语音（OpenAI 兼容 /audio/speech）；provider=local 时仅用于页面试听。
	CloudProvider string `mapstructure:"cloud_provider"`
	// CloudVendor 厂商预设：openai / siliconflow / azure / aliyun / tencent / volcengine / edge。
	CloudVendor  string `mapstructure:"cloud_vendor"`
	CloudBaseURL string `mapstructure:"cloud_base_url"`
	CloudAPIKey  string `mapstructure:"cloud_api_key"`
	CloudModel   string `mapstructure:"cloud_model"`
	CloudVoiceID string `mapstructure:"cloud_voice_id"`
	// CloudExtra 厂商独有字段（region / appkey / token / appid / secret_id / secret_key / cluster / rate / pitch / format）。
	CloudExtra map[string]string `mapstructure:"cloud_extra"`
}

// voiceLanguageOrder 让语言枚举和页面顺序稳定：常用语言在前，其余按字母序。
var voiceLanguageOrder = []string{"zh", "ja", "en"}

// VoiceFor 返回某语言启用中的音色；未配置或关闭时 ok=false。
func (c TTSConfig) VoiceFor(language string) (string, bool) {
	language = strings.ToLower(strings.TrimSpace(language))
	binding, ok := c.VoiceMap[language]
	if !ok || !binding.Enabled {
		return "", false
	}
	voice := strings.TrimSpace(binding.Voice)
	if voice == "" {
		return "", false
	}
	return voice, true
}

// EnabledVoiceLanguages 返回启用语言，顺序固定：zh、ja、en，再按字母序补其他语言。
func (c TTSConfig) EnabledVoiceLanguages() []string {
	var out []string
	seen := make(map[string]bool, len(c.VoiceMap))
	for _, lang := range voiceLanguageOrder {
		if _, ok := c.VoiceFor(lang); ok {
			out = append(out, lang)
			seen[lang] = true
		}
	}
	var rest []string
	for lang := range c.VoiceMap {
		lang = strings.ToLower(strings.TrimSpace(lang))
		if lang == "" || seen[lang] {
			continue
		}
		if _, ok := c.VoiceFor(lang); ok {
			rest = append(rest, lang)
		}
	}
	sort.Strings(rest)
	return append(out, rest...)
}

// MaxCharsFor 返回指定语言的语音字数上限；未单独配置时回落到 MaxChars。
// 默认 ja/zh 40 字，其他语言 60 字，避免首段过长拖慢出音。
func (c TTSConfig) MaxCharsFor(language string) int {
	var value int
	switch language {
	case "zh":
		value = c.MaxCharsZh
	case "ja":
		value = c.MaxCharsJa
	case "en":
		value = c.MaxCharsEn
	}
	if value <= 0 {
		value = c.MaxChars
	}
	if value <= 0 {
		switch language {
		case "zh", "ja":
			value = 40
		default:
			value = 60
		}
	}
	return value
}

type DedupeConfig struct {
	Enabled  bool `mapstructure:"enabled"`
	WindowMs int  `mapstructure:"window_ms"`
	MaxSize  int  `mapstructure:"max_size"`
}

type MessageReceiveConfig struct {
	ForwardMaxImages int `mapstructure:"forward_max_images"`
}

type TimingGateConfig struct {
	MaxObserveMessages  int     `mapstructure:"max_observe_messages"`
	RespondCooldownSec  int     `mapstructure:"respond_cooldown_sec"`
	RecentWindowSize    int     `mapstructure:"recent_window_size"`
	MaxRecentResponds   int     `mapstructure:"max_recent_responds"`
	MaxConsecutiveSkips int     `mapstructure:"max_consecutive_skips"`
	UrgencyThreshold    float64 `mapstructure:"urgency_threshold"`
}

type TongShadowConfig struct {
	Enabled bool `mapstructure:"enabled"`
}

// BrowserConfig 内嵌浏览器配置
type BrowserConfig struct {
	Developer bool `mapstructure:"developer"` // 是否启用 F12 开发者工具
}

// BrowserAgentConfig 浏览器 Agent 代理工具配置
// 关闭时 browser_operate 工具不注册，机器人看不到也用不了
type BrowserAgentConfig struct {
	Enabled    bool `mapstructure:"enabled"`      // 是否注册 browser_operate 工具（默认关闭）
	MaxSteps   int  `mapstructure:"max_steps"`    // 单次任务最大操作步数（默认15）
	TimeoutSec int  `mapstructure:"timeout_sec"`  // 单次任务总超时（秒，默认180）
	MaxPageLen int  `mapstructure:"max_page_len"` // 每次喂给模型的可交互元素/文本长度上限（字符，默认6000）
}

// DownloadConfig 下载相关配置（供插件调用下载模块时使用）
// 下载目录由插件调用时自行指定，未指定时默认放在插件 data 目录下
type DownloadConfig struct {
	UseThunder         bool `mapstructure:"use_thunder"`           // 是否优先使用迅雷下载
	ThunderMinFileSize int  `mapstructure:"thunder_min_file_size"` // 小于此大小的文件跳过迅雷（MB）
	AllowFileDownload  bool `mapstructure:"allow_file_download"`   // 是否允许规划器使用下载文件工具
}

var AppConfig Config
var configFilePath string
