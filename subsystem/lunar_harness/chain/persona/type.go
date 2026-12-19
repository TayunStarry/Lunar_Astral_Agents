package persona

import (
	"encoding/json"
	"sync"
	"time"

	"LunarSubsystem/LunarHarness/agents/Dialogue"
	"LunarSubsystem/LunarHarness/chain/persona/tickloop"
	"LunarSubsystem/LunarHarness/engine/bilibili"
	"LunarSubsystem/LunarHarness/engine/lyricsync"
	"LunarSubsystem/LunarHarness/engine/mediaobject"
	"LunarSubsystem/LunarHarness/engine/resource"
)

// ==== 消息与内容 ====

// 消息内容类型码（与 OpenAI 兼容协议的内容项 type 一一对应）
const (
	ContentText       = mediaobject.EnvelopeText
	ContentImageURL   = mediaobject.EnvelopeImageURL
	ContentInputAudio = mediaobject.EnvelopeInputAudio
	ContentVideoURL   = mediaobject.EnvelopeVideoURL
	ContentAudioURL   = mediaobject.EnvelopeAudioURL
	// 入站多模态信封（发送侧声明类型，后端只校验）
	ContentImageStatic   = mediaobject.EnvelopeImageStatic
	ContentImageAnimated = mediaobject.EnvelopeImageAnimated
	ContentVideo         = mediaobject.EnvelopeVideo
	ContentAudio         = mediaobject.EnvelopeAudio
	ContentFile          = mediaobject.EnvelopeFile
	ContentWebpage       = mediaobject.EnvelopeWebpage
	// ContentAudioHandle 音频句柄内容项（接入阶段完成 ASR 后由服务端生成）
	ContentAudioHandle = "audio_handle"
	// ContentQuote 引用消息内容项（单条或多条消息引用）
	ContentQuote = "quote"
)

// 消息角色
const (
	RoleUser      = "user"
	RoleAssistant = "assistant"
	RoleSystem    = "system"
	RoleTool      = "tool"
)

// URLPayload 媒体载荷（图片 / 视频 / 音频共用），与写入侧共用同一份结构定义
type URLPayload = mediaobject.Object

// AudioPayload 内联音频载荷，与写入侧共用同一份结构定义
type AudioPayload = mediaobject.Object

// AudioHandlePayload 音频转写悬空句柄载荷
type AudioHandlePayload struct {
	// Handle 规范资源句柄（@A.nnn）
	Handle string `json:"handle"`
	// Text 转写文本（描述信息）
	Text string `json:"text,omitempty"`
	// Name 展示文件名
	Name string `json:"name,omitempty"`
}

// QuotedMessage 被引用消息的快照
type QuotedMessage struct {
	// ID 被引用消息的本地 ID（前端用于跳转定位）
	ID string `json:"id,omitempty"`
	// Role 被引用消息角色（user / assistant）
	Role string `json:"role,omitempty"`
	// Sender 发送者展示名
	Sender string `json:"sender,omitempty"`
	// Content 被引用消息正文
	Content string `json:"content,omitempty"`
	// Categories 被引用消息分类（用于语音/图片预览）
	Categories []string `json:"categories,omitempty"`
	// AudioHandle 若被引用消息包含音频，此处携带音频句柄
	AudioHandle string `json:"audio_handle,omitempty"`
	// Text 音频转写文本（句柄不可用时的兜底描述）
	Text string `json:"text,omitempty"`
}

// QuotePayload 引用消息载荷
type QuotePayload struct {
	// Messages 被引用的消息快照（支持多条同时引用）
	Messages []QuotedMessage `json:"messages"`
}

// ContentItem 多模态内容项
type ContentItem struct {
	Type string `json:"type"`
	Text string `json:"text,omitempty"`
	// ResourceHandle 清洗阶段为图片记下的资源句柄（不上线，仅用于远期记忆追溯；
	// json:"-" 同时保证发送侧无法伪造，是「服务端清洗产物」的唯一可信标记）
	ResourceHandle string              `json:"-"`
	ImageURL       *URLPayload         `json:"image_url,omitempty"`
	AudioHandle    *AudioHandlePayload `json:"audio_handle,omitempty"`
	Quote          *QuotePayload       `json:"quote,omitempty"`

	// 入站信封专用载荷：每类信封只允许出现对应的一项
	ImageStatic   *mediaobject.ImageStaticPayload   `json:"image_static,omitempty"`
	ImageAnimated *mediaobject.ImageAnimatedPayload `json:"image_animated,omitempty"`
	Video         *mediaobject.VideoPayload         `json:"video,omitempty"`
	Audio         *mediaobject.AudioPayload         `json:"audio,omitempty"`
	File          *mediaobject.FilePayload          `json:"file,omitempty"`
	Webpage       *mediaobject.WebpagePayload       `json:"webpage,omitempty"`
}

// MarshalJSON 序列化内容项：文本项必须始终带 text 键。
// 月枢引擎按 OpenAI 兼容格式严格解析，缺少 text 键会直接报错；
// 空文本项若因 omitempty 省略该键，整次请求都会失败。
func (c ContentItem) MarshalJSON() ([]byte, error) {
	type modelImageJSON struct {
		*mediaobject.Object
		Handle string `json:"handle,omitempty"`
	}
	type modelVideoJSON struct {
		*mediaobject.VideoPayload
		Handle string `json:"handle,omitempty"`
	}
	type contentItemJSON struct {
		Type          string                            `json:"type"`
		Text          *string                           `json:"text,omitempty"`
		ImageURL      *modelImageJSON                   `json:"image_url,omitempty"`
		AudioHandle   *AudioHandlePayload               `json:"audio_handle,omitempty"`
		Quote         *QuotePayload                     `json:"quote,omitempty"`
		ImageStatic   *mediaobject.ImageStaticPayload   `json:"image_static,omitempty"`
		ImageAnimated *mediaobject.ImageAnimatedPayload `json:"image_animated,omitempty"`
		Video         *modelVideoJSON                   `json:"video,omitempty"`
		Audio         *mediaobject.AudioPayload         `json:"audio,omitempty"`
		File          *mediaobject.FilePayload          `json:"file,omitempty"`
		Webpage       *mediaobject.WebpagePayload       `json:"webpage,omitempty"`
	}
	var imageURL *modelImageJSON
	if c.ImageURL != nil {
		imageURL = &modelImageJSON{Object: c.ImageURL, Handle: c.ResourceHandle}
	}
	var video *modelVideoJSON
	if c.Video != nil {
		video = &modelVideoJSON{VideoPayload: c.Video, Handle: c.ResourceHandle}
	}
	out := contentItemJSON{
		Type:          c.Type,
		ImageURL:      imageURL,
		AudioHandle:   c.AudioHandle,
		Quote:         c.Quote,
		ImageStatic:   c.ImageStatic,
		ImageAnimated: c.ImageAnimated,
		Video:         video,
		Audio:         c.Audio,
		File:          c.File,
		Webpage:       c.Webpage,
	}
	// 引擎的模型侧片段类型是 video；video_url 只是服务端内部清洗产物的类型名。
	if c.Type == ContentVideoURL {
		out.Type = "video"
	}
	if c.Type == ContentText {
		text := c.Text
		out.Text = &text
	}
	return json.Marshal(out)
}

// PostMessage 模型消息（content 为 string 或 []ContentItem）
type PostMessage struct {
	// ID 用户消息的稳定标识：入队时分配，近期记忆与前端即时显示共用同一 ID 去重
	ID         string         `json:"id,omitempty"`
	Role       string         `json:"role"`
	Content    any            `json:"content"`
	Source     string         `json:"source,omitempty"`
	ToolCallID string         `json:"tool_call_id,omitempty"`
	ToolCalls  []ToolCallItem `json:"tool_calls,omitempty"`
	// Persona 结构化路由提示：非空时优先于正文里的 @ 判定（系统代发与 B 站回复使用）
	Persona string `json:"persona,omitempty"`
	// Speaker 人格发言的归属（月华 / 琉璃），只用于记忆写入，不进提示词与持久化缓存
	Speaker string `json:"-"`
	// Audio 消息附带的语音地址（系统代发消息使用，先合成再入队）
	Audio string `json:"audio,omitempty"`
	// ReplyTarget B 站回帖坐标：非空时回合结束把终稿发回该评论区
	ReplyTarget *bilibili.ReplyTarget `json:"reply_target,omitempty"`
	// ReasoningContent 已生成段的思考正文：纯追加模型按原样回填，
	// 让下一轮提示词与引擎快照里的 token 序列保持一致。
	ReasoningContent string `json:"reasoning_content,omitempty"`
	// ContextOnly 只参与模型上下文、不进入持久化与记忆归档
	// （纯追加模式下运行时状态与对话者记忆索引也按轮写进历史）。
	ContextOnly bool `json:"-"`
	// Timestamp 原始发言时间（Unix 秒）：淘汰入档时写入记忆库，
	// 不用入档时刻冒充发言时刻；只作记忆归属，不进提示词。
	Timestamp int64 `json:"-"`
}

// ==== 工具调用 ====

// ToolCall 发给模型的函数工具定义
type ToolCall struct {
	Type     string         `json:"type"`
	Function ToolDefinition `json:"function"`
}

// ToolDefinition 函数定义
type ToolDefinition struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Parameters  any    `json:"parameters,omitempty"`
	Strict      bool   `json:"strict,omitempty"`
}

// ToolCallFunction 模型返回的调用函数
type ToolCallFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// ToolCallItem 模型返回的工具调用项
type ToolCallItem struct {
	ID       string           `json:"id"`
	Type     string           `json:"type"`
	Function ToolCallFunction `json:"function"`
}

// ToolResult 工具执行结果：文本 + 可选图片 data URI（定义归智能体侧，链内沿用同一类型）
type ToolResult = Dialogue.ToolResult

// ToolHandler 工具处理函数
type ToolHandler func(args map[string]any) ToolResult

// ==== 模型响应 ====

// AssistantMessage 助手回复消息
//
// 不带思考字段：思考只在引擎内部与 TUI 实况中存在，既不入上下文，
// 也不随消息结构序列化给任何前端。
type AssistantMessage struct {
	Role      string         `json:"role"`
	Content   string         `json:"content"`
	Reasoning string         `json:"-"`
	ToolCalls []ToolCallItem `json:"tool_calls,omitempty"`
}

// ModelChoice 单条完成选项
type ModelChoice struct {
	Index        int              `json:"index"`
	Message      AssistantMessage `json:"message"`
	FinishReason string           `json:"finish_reason"`
}

// ModelResponseBody 模型响应主体
type ModelResponseBody struct {
	Choices []ModelChoice   `json:"choices"`
	Error   json.RawMessage `json:"error,omitempty"`
}

// ModelResponse 模型调用结果
type ModelResponse struct {
	Body ModelResponseBody
}

// ChatCache 单次应答周期的工具调用聚合缓存
type ChatCache struct {
	ToolCalls          []ToolCallItem
	DescriptionContent string
}

// ==== 对话缓存（database/messages.json） ====

// CachedAttachment 缓存附件
type CachedAttachment struct {
	Type  string `json:"type"`
	Src   string `json:"src,omitempty"`
	Label string `json:"label"`
	// Handle 音频转写悬空句柄（无实体音频，仅保留描述）
	Handle string `json:"handle,omitempty"`
	// Text 音频转写文本
	Text string `json:"text,omitempty"`
}

// CachedMessage 缓存消息（与前端 messages.js 结构一致）
type CachedMessage struct {
	ID          string             `json:"id"`
	Role        string             `json:"role"`
	Categories  []string           `json:"categories"`
	Content     string             `json:"content"`
	Sender      string             `json:"sender,omitempty"`
	Attachments []CachedAttachment `json:"attachments,omitempty"`
	Quotes      []QuotedMessage    `json:"quotes,omitempty"`
	ImageSrc    string             `json:"imageSrc,omitempty"`
	ImageLabel  string             `json:"imageLabel,omitempty"`
	// Audio 助手语音的 /file/read/multimedia/... 地址（历史 base64 仍按原值播放）
	Audio         string  `json:"audio,omitempty"`
	MusicTitle    string  `json:"musicTitle,omitempty"`
	MusicSummary  string  `json:"musicSummary,omitempty"`
	MusicDuration float64 `json:"musicDuration,omitempty"`
	// MusicLyrics 带演唱时间轴的歌词行（历史记录里恢复音乐卡片时用于同步显示）
	MusicLyrics []lyricsync.Line `json:"musicLyrics,omitempty"`
	// MVURL MV 页面的打开地址（仅完整 MV 的音乐消息；前端可直接在 WebView/内嵌视图中渲染）
	MVURL string `json:"mvUrl,omitempty"`
	// MVHandle MV 页面的资源句柄（供聊天记录按句柄追溯同一份页面）
	MVHandle string `json:"mvHandle,omitempty"`
	// MVPath MV 页面相对 local_data 的路径（前端拼 base URL 用）
	MVPath    string `json:"mvPath,omitempty"`
	FileRef   string `json:"fileRef,omitempty"`
	FileLabel string `json:"fileLabel,omitempty"`
	// BiliURL 挂在正文上的视频卡片地址（B 站，带 ?t=<秒> 观看起点）
	BiliURL string `json:"biliUrl,omitempty"`
	// BiliTitle 视频卡片标题（片子名）
	BiliTitle string `json:"biliTitle,omitempty"`
	Timestamp int64  `json:"timestamp"`
}

// ==== 统一资源句柄系统类型别名 ====

type ResourceEntry = resource.Resource

// ==== 句柄 ====

// ResourceHandle 解析后的资源句柄
type ResourceHandle struct {
	Kind      string
	Seq       int
	Section   int
	LineStart int
	LineEnd   int
	Anchor    string
}

// ==== HTTP 请求/响应 ====

// MessageBatchRequest 消息批量写入请求（统一时序队列唯一写入口）
type MessageBatchRequest struct {
	Messages []PostMessage `json:"messages"`
}

// BatchResponse 批量操作响应
type BatchResponse struct {
	Success bool `json:"success"`
	Length  int  `json:"length"`
	// Handles 本批音频落盘后生成的句柄（按消息内音频顺序；无音频时为空）
	Handles []string `json:"handles,omitempty"`
	// Invalid 本批被丢弃的无效信封数量
	Invalid int `json:"invalid,omitempty"`
}

// ==== 推送数据 ====

// PushContextData 推送上下文数据
type PushContextData struct {
	// ID 与持久化记录共用的稳定消息 ID，前端据此与历史增量去重
	ID      string `json:"id,omitempty"`
	Type    string `json:"type"`
	Content string `json:"content"`
	Audio   string `json:"audio,omitempty"`
	Auto    bool   `json:"auto,omitempty"`
	// Title 音乐消息标题（仅 type=music）
	Title string `json:"title,omitempty"`
	// Summary 音乐消息描述（仅 type=music）
	Summary string `json:"summary,omitempty"`
	// Duration 音频时长（秒，仅 type=music）
	Duration float64 `json:"duration,omitempty"`
	// MVURL MV 页面打开地址（仅完整 MV 的音乐消息）
	MVURL string `json:"mvUrl,omitempty"`
	// MVHandle MV 页面资源句柄
	MVHandle string `json:"mvHandle,omitempty"`
	// MVPath MV 页面相对 local_data 的路径
	MVPath string `json:"mvPath,omitempty"`
	// Lyrics 带演唱时间轴的歌词行：前端播放时按时间高亮并滚动。
	// 纯音乐为空；历史消息与本轮推送使用同一结构。
	Lyrics []lyricsync.Line `json:"lyrics,omitempty"`
	// BiliURL 视频卡片打开地址（B 站，带 ?t=<秒> 观看起点）；两个前端优先用它建卡
	BiliURL string `json:"biliUrl,omitempty"`
	// BiliTitle 视频卡片标题（片子名）；缺省时前端退回 BV 号
	BiliTitle string `json:"biliTitle,omitempty"`
	// Sender 发言者显示名（省略时由前端按默认人格推断；琉璃回复标注为「琉璃」）
	Sender string `json:"sender,omitempty"`
}

// PushImageData 推送图片数据
type PushImageData struct {
	Type    string   `json:"type"`
	Sticker bool     `json:"sticker,omitempty"`
	Images  []string `json:"images"`
	// IDs 与 Images 按下标对齐的持久化消息 ID（无落库记录的图片为空串）
	IDs []string `json:"ids,omitempty"`
	// Sender 发言者显示名：表情包与图片必须跟随本轮人格，
	// 省略时前端会按默认人格当成月华，琉璃回合的表情包就会顶着月华的名字。
	Sender string `json:"sender,omitempty"`
}

// ==== Tick 调度 ====

// TickSnapshot 月华侧 Tick 判定快照（引擎运行时通过泛型参数 S 使用）。
type TickSnapshot struct {
	Now       time.Time
	IdleTicks int
	Unread    int
}

// routeState 批次路由持久化状态。
//
// 只记「上一轮被明确点名的人格」：同时 @ 两人或都没 @ 时不更新，
// 供下一轮无点名时优先沿用。
type routeState struct {
	Version       int    `json:"version"`
	LastAddressed string `json:"last_addressed"`
	UpdatedAt     int64  `json:"updated_at"`
}

// tickScheduler 月华调度器实例别名（泛型实参为月华快照）。
type tickScheduler = tickloop.Scheduler[TickSnapshot]

// TextChunk 正文切片
type TextChunk struct {
	Display string
	TTS     string
}

// ParsedContent 解析后的文本
//
// 不带思考字段：思考只在引擎内部与 TUI 实况中存在，解析阶段只负责把它从正文里剥掉。
type ParsedContent struct {
	CodeBlocks   []string
	ActionBlocks []string
	TextChunks   []TextChunk
	DisplayText  string
}

// ModelBuilder 模型构建器（角色共享的上下文与请求逻辑）
type ModelBuilder struct {
	// AgentID 本回合的智能体标识（dialogue / crystal）：引擎按它分配独立的 KV 上下文快照
	AgentID string
	RoleTag string
	// Persona 本回合回答的人格标识：共享历史装配时据此还原双方发言的角色。
	Persona         string
	EnableTools     bool
	DisableThinking bool
	Messages        []PostMessage
	RuntimeMessages []PostMessage
	SystemPrompt    string
	ContextLimit    int
	// ContextRuneBudget 消息正文的近似字符预算（0 取默认值）。
	// 触顶前先清工具回执，再提前轮转历史；单条超长用户消息单独压缩或存档。
	ContextRuneBudget int
	// ArchiveDiscarded 超出窗口的消息是否移入轮转队列（月华对话窗口使用）
	ArchiveDiscarded bool
	// AppendOnly 当前模型只能按纯追加复用上下文（混合 / 循环架构）：
	// 历史逐轮追加，不剥离思考、不回改已生成段。
	AppendOnly bool
	// summaryMu 保护轮转摘要；摘要由后台管线写入、回合装配读取。
	summaryMu sync.RWMutex
	// rotationSummary 近期窗口顶部的压缩摘要。
	// 只作为当前上下文的压缩参考，不进入持久化缓存，也不写入任何记忆库。
	rotationSummary string
}

// DialogueRole 对话者角色（唯一的对话者实例：人格只改系统提示词、工具与心情）
type DialogueRole struct {
	*ModelBuilder
	// Persona 本轮回答的人格标识（回合开始时按路由结果写入）
	Persona string
}

// ModelRunFunc 对话者单轮模型调用入口；测试可注入替身，生产默认走 ModelBuilder.run。
type ModelRunFunc func(builder *ModelBuilder, tools []ToolCall) (*ModelResponse, error)
