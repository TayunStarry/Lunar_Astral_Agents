package platform

import (
	"encoding/json"
)

type ImageType int

const (
	ImageTypeNormal ImageType = iota
	ImageTypeEmoji
	ImageTypeSticker
)

func (it ImageType) String() string {
	switch it {
	case ImageTypeNormal:
		return "normal"
	case ImageTypeEmoji:
		return "emoji"
	case ImageTypeSticker:
		return "sticker"
	default:
		return "unknown"
	}
}

type ImageInfo struct {
	URL       string    // 图片URL或base64数据
	Type      ImageType // 图片类型
	Width     int       // 宽度（可选）
	Height    int       // 高度（可选）
	Size      int       // 大小（字节，可选）
	IsSticker bool      // 是否为表情包
}

type Message struct {
	ID                string      // 消息唯一标识（YaraFlow内部ID）
	PlatformMessageID string      // 平台消息ID（QQ消息ID，用于撤回等平台操作）
	SenderID          string      // 发送者唯一标识
	SenderName        string      // 发送者的显示昵称
	Platform          string      // 平台标识，如"qq"
	GroupID           string      // 可选字段，群组唯一标识，私聊时为空
	ToUserID          string      // 私聊收件人（QQ 号）；GroupID 为空时用它决定发给谁
	GroupName         string      // 群组名称，由适配器提供
	Content           string      // 消息文本内容
	RawContent        string      // 未经处理的原始完整消息内容
	IsAtMe            bool        // 标识消息是否@了机器人自身
	IsAtAll           bool        // 标识消息是否@了全体成员
	IsPureEmoji       bool        // 标识消息是否为纯表情内容
	HasImage          bool        // 标识消息是否包含图片资源
	HasSticker        bool        // 标识消息是否包含表情包
	HasEmoji          bool        // 标识消息是否包含表情符号
	HasVoice          bool        // 标识消息是否包含语音资源
	VoiceURL          string      // 语音文件URL
	Images            []ImageInfo // 存储图片信息列表
	AtUsers           []string    // 存储被@用户的ID列表
	Timestamp         int64       // 消息发送时间戳，精确到毫秒
	ReplyMessageID    string      // 被回复的消息ID
	ReplySenderID     string      // 被回复消息的发送者ID
	QuoteTargetID     string      // 出站引用回复：目标消息的平台ID（发为QQ引用段）
	IsForward         bool        // 标识消息是否为转发消息
	ForwardImageCount int         // 转发消息中包含的图片数量
	BatchMentioned    bool        // 批内前面的消息命中必回复条件时标记，用于触发检查
	BatchQuestion     bool        // 批处理中前面的消息带问号时标记，用于触发率计算
	UnreadCount       int         // 本次批处理中未读消息数量，用于规划器上下文添加分隔线
	IsSystemEvent     bool        // 系统内部合成事件（如异步下载失败通知），不持久化到数据库
	FromBot           bool        // 这条消息来自机器人自己（用于让心灵记住“我刚说过什么”）
	DirectReply       bool        // 系统事件直接交给回复器（跳过 Planner），用于办公任务结果这类已知要说的内容
	SkipVision        bool        // 跳过发图统一识图闸口（卡片图等已知内容，不需要 VLM 再识别一次）
	RecordText        string      // 只记入聊天历史、不发给群里的文本（卡片模式下用文字记录机器人发过什么）
	// 文件消息元数据：适配器从 NapCat file 段透传，供心灵下载前换新鲜直链。
	HasFileShare  bool
	FileShareID   string
	FileShareURL  string
	FileShareName string
}

type Event struct {
	Type    string  // 事件类型
	Message Message // 关联消息
	Data    []byte  // 原始数据
}

type OpenAIMessage struct {
	Role       string      `json:"role"`
	Content    any `json:"content"`
	SenderID   int64       `json:"sender_id,omitempty"`
	SenderName string      `json:"sender_name,omitempty"`
	Platform   string      `json:"platform,omitempty"`
	GroupID    string      `json:"group_id,omitempty"`
	GroupName  string      `json:"group_name,omitempty"`
	// MessageType 聊天类型：group / private。空值按 group 处理（老适配器）。
	MessageType string `json:"message_type,omitempty"`
	Timestamp   int64  `json:"timestamp,omitempty"`
	MessageID   int64  `json:"message_id,omitempty"` // NapCat/QQ 平台的消息ID
	// 文件消息元数据（适配器从 NapCat file 段提取，用于按 file_id 换取新鲜直链）
	FileID   string `json:"file_id,omitempty"`
	FileURL  string `json:"file_url,omitempty"`
	FileName string `json:"file_name,omitempty"`
}

type BatchMessageRequest struct {
	Messages []OpenAIMessage `json:"messages"`
}

type LunarMessage struct {
	Type    string `json:"type"`
	GroupID string `json:"group_id,omitempty"`
	// UserID / MessageType 只在私聊下行时出现；群聊帧保持原样。
	UserID      string          `json:"user_id,omitempty"`
	MessageType string          `json:"message_type,omitempty"`
	Data        json.RawMessage `json:"data"`
}

type LunarContextData struct {
	Type    string `json:"type,omitempty"`
	Content string `json:"content"`
	GroupID string `json:"group_id,omitempty"`
	// UserID / MessageType 私聊下行标记：GroupID 为空时按 user_id 发给好友。
	UserID      string `json:"user_id,omitempty"`
	MessageType string `json:"message_type,omitempty"`
	// AtUsers 可选：非空时适配器把这批被@用户渲染为多个真@（下行，支持多@）。
	AtUsers []string `json:"at_users,omitempty"`
	// AtAll 可选：为真时适配器优先渲染"@全体成员"段（Napcat qq=all），与 AtUsers 可共存。
	AtAll bool `json:"at_all,omitempty"`
	// QuoteMessageID 可选：非空时适配器把这条消息发成对目标消息的"引用回复"段。
	QuoteMessageID string `json:"quote_message_id,omitempty"`
}

type LunarImageData struct {
	Type        string   `json:"type"`
	Images      []string `json:"images"`
	GroupID     string   `json:"group_id,omitempty"`
	UserID      string   `json:"user_id,omitempty"`
	MessageType string   `json:"message_type,omitempty"`
	SubType     int      `json:"sub_type"`
}

// LunarHybridData 通过 WebSocket 发送给适配器的图文混合消息。
// 文字与图片合并为一条消息发送，保证在同一个聊天框显示。
type LunarHybridData struct {
	Type        string   `json:"type"`
	Content     string   `json:"content"`
	Images      []string `json:"images"`
	GroupID     string   `json:"group_id,omitempty"`
	UserID      string   `json:"user_id,omitempty"`
	MessageType string   `json:"message_type,omitempty"`
}

// LunarFileData 通过 WebSocket 发送给适配器的文件消息
type LunarFileData struct {
	Type        string `json:"type"`
	FilePath    string `json:"file_path"` // 文件绝对路径
	FileName    string `json:"file_name"` // 文件名
	GroupID     string `json:"group_id,omitempty"`
	UserID      string `json:"user_id,omitempty"`
	MessageType string `json:"message_type,omitempty"`
}

// LunarVoiceData 通过 WebSocket 发送给适配器的语音条消息。
// 只给本地音频文件路径，SILK 编码由 NapCat 侧完成。
// MessageID 用于适配器回传 voice_result 时对应本次请求。
type LunarVoiceData struct {
	Type        string `json:"type"`
	FilePath    string `json:"file_path"`
	GroupID     string `json:"group_id,omitempty"`
	UserID      string `json:"user_id,omitempty"`
	MessageType string `json:"message_type,omitempty"`
	MessageID   string `json:"message_id"`
}

// LunarVoiceResultData 适配器回传的语音发送结果。
// OK=false 时 Wording 为 NapCat 的具体失败原因，平台据此降级为文字。
type LunarVoiceResultData struct {
	Type      string `json:"type"`
	MessageID string `json:"message_id"`
	GroupID   string `json:"group_id"`
	OK        bool   `json:"ok"`
	Wording   string `json:"wording"`
}

// LunarGroupBanData 通过 WebSocket 发送给适配器的群禁言命令
type LunarGroupBanData struct {
	Type     string `json:"type"`
	GroupID  string `json:"group_id"`
	UserID   string `json:"user_id"`
	Duration int    `json:"duration"`
}

// LunarDeleteMsgData 通过 WebSocket 发送给适配器的撤回消息命令
type LunarDeleteMsgData struct {
	Type      string `json:"type"`
	GroupID   string `json:"group_id"`
	MessageID string `json:"message_id"`
}

// LunarKickData 通过 WebSocket 发送给适配器的踢出用户命令
type LunarKickData struct {
	Type             string `json:"type"`
	GroupID          string `json:"group_id"`
	UserID           string `json:"user_id"`
	RejectAddRequest bool   `json:"reject_add_request"`
}

// LunarWholeBanData 通过 WebSocket 发送给适配器的群全体禁言命令
type LunarWholeBanData struct {
	Type    string `json:"type"`
	GroupID string `json:"group_id"`
	Enable  bool   `json:"enable"`
}

// LunarPokeData 通过 WebSocket 发送给适配器的戳一戳命令
type LunarPokeData struct {
	Type    string `json:"type"`
	GroupID string `json:"group_id"`
	UserID  string `json:"user_id"`
}

// LunarSetNameData 通过 WebSocket 发送给适配器的改群名命令
type LunarSetNameData struct {
	Type    string `json:"type"`
	GroupID string `json:"group_id"`
	Name    string `json:"name"`
}

// LunarGetMemberListData 通过 WebSocket 发送给适配器的获取成员列表命令
type LunarGetMemberListData struct {
	Type    string `json:"type"`
	GroupID string `json:"group_id"`
	NoCache bool   `json:"no_cache"`
}

// LunarGetGroupFileURLData 请求适配器用 NapCat 换一个新鲜的群文件直链。
// FileName 是兜底：消息段的 file_id 是原始 file_uuid，NapCat 换链只认群文件列表里的
// 编码 token；直连失败时适配器按文件名回查列表重新拿 token。
type LunarGetGroupFileURLData struct {
	Type     string `json:"type"`
	GroupID  string `json:"group_id"`
	FileID   string `json:"file_id"`
	FileName string `json:"file_name,omitempty"`
}

// LunarGroupFileURLData 适配器回传的群文件直链。
type LunarGroupFileURLData struct {
	GroupID string `json:"group_id"`
	FileID  string `json:"file_id"`
	URL     string `json:"url,omitempty"`
	Error   string `json:"error,omitempty"`
}

type ProcessedMessage struct {
	OriginalMessage Message
	Content         string
	IsAtMe          bool
	IsMentioned     bool
	HasImage        bool
	Images          []string
	HasVoice        bool
	VoiceURL        string
	IsPureEmoji     bool
	HasSticker      bool
	MentionedUsers  []string
	Timestamp       int64
	ReplyToMessage  string
	ReplyMessageID  string
	ReplySenderID   string
	// UserTone 用户消息的情绪/语气标签，用于让回复模型"察言观色"
	// 典型值: "开心" "愤怒" "伤心" "焦虑" "中性" "好奇" "冷淡"
	UserTone string
	// HasFileShare 标识消息是否为群友分享文件（[文件] 前缀）
	// 与下载请求区分：分享文件不需要机器人去下载，插件可从 FileShareURL 取链接
	HasFileShare bool
	// FileShareName 分享文件的文件名（不含 URL）
	FileShareName string
	// FileShareURL 分享文件的下载链接，供插件等下游使用
	FileShareURL string
	// FileShareID NapCat 的文件 ID。分享链接会过期，下载前用它重新换新鲜直链。
	FileShareID string
	// FileShareType 分享文件的类型，根据扩展名判断
	// 取值: "图片" "视频" "音频" "文档" "压缩包" "其他"
	FileShareType string
}
