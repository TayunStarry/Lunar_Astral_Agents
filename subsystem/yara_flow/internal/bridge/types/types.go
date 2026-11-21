package types

import "encoding/json"

type Config struct {
	QQAdapter QQAdapter `json:"qq_adapter"`
}

type QQAdapter struct {
	LogLevel       string   `json:"log_level"` // "debug" | "info" | "warn" | "error"，默认 info
	NapcatWsServer string   `json:"napcat_ws_server"`
	NapcatWsToken  string   `json:"napcat_ws_token"`
	LunarCoreUrl   string   `json:"lunar_core_url"`
	LunarWsServer  string   `json:"lunar_ws_server"`
	PollInterval   int      `json:"poll_interval"`
	BanQQBot       bool     `json:"ban_qq_bot"`
	BlockedUserIDs []string `json:"blocked_user_ids"` // 全局黑名单用户，这些用户的消息直接忽略

	// 群聊名单
	GroupListType string   `json:"group_list_type"` // "whitelist" | "blacklist"，默认 whitelist
	GroupList     []string `json:"group_list"`      // 群聊名单

	// 私聊名单
	PrivateListType string   `json:"private_list_type"` // "whitelist" | "blacklist"，默认 whitelist
	PrivateList     []string `json:"private_list"`      // 私聊名单
}

type NapcatMessage struct {
	SelfID      int64            `json:"self_id"`
	UserID      int64            `json:"user_id"`
	MessageID   int64            `json:"message_id"`
	Sender      Sender           `json:"sender"`
	GroupID     int64            `json:"group_id"`
	Message     []MessageSegment `json:"message"`
	PostType    string           `json:"post_type"`
	MessageType string           `json:"message_type"`
	Time        int64            `json:"time"`
	// Napcat 私有的原始数据，富媒体（如红包 walletElement）只有在 raw.elements 里才能拿到
	Raw json.RawMessage `json:"raw"`
}

type Sender struct {
	UserID   int64  `json:"user_id"`
	Nickname string `json:"nickname"`
	Role     string `json:"role"`
}

type MessageSegment struct {
	Type string          `json:"type"`
	Data json.RawMessage `json:"data"`
}

type TextData struct {
	Text string `json:"text"`
}

type ReplyData struct {
	ID string `json:"id"`
}

type ImageData struct {
	Summary  string `json:"summary"`
	File     string `json:"file"`
	SubType  int    `json:"sub_type"`
	Type     string `json:"type"`
	URL      string `json:"url"`
	FileSize string `json:"file_size"`
}

type AtData struct {
	QQ string `json:"qq"`
}

type ForwardData struct {
	ID string `json:"id"`
}

type FileData struct {
	File     string `json:"file"`
	FileID   string `json:"file_id"`
	FileSize string `json:"file_size"`
	URL      string `json:"url"`
	// Name 文件显示名。NapCat 接收到的文件段通常把文件名放在 file，
	// 发送/转发等场景才带 name，故两者都保留用于兜底。
	Name string `json:"name"`
}

// DisplayName 返回文件段用于展示的文件名：优先 name，缺失时回退 file。
// 避免个别场景（如 get_msg 回复引用、非标准推送）取到空文件名，
// 导致下游无法按扩展名判断类型（图片会被误当成"其他文件"）。
func (f FileData) DisplayName() string {
	if f.Name != "" {
		return f.Name
	}
	return f.File
}

type FaceData struct {
	ID string `json:"id"`
}

type RecordData struct {
	File string `json:"file"`
	URL  string `json:"url"`
}

type LunarMessage struct {
	Type    string `json:"type"`
	GroupID string `json:"group_id,omitempty"`
	// UserID / MessageType 私聊下行标记；群聊帧不带。
	UserID      string          `json:"user_id,omitempty"`
	MessageType string          `json:"message_type,omitempty"`
	Data        json.RawMessage `json:"data"`
}

type LunarContextData struct {
	Type    string `json:"type"`
	Content string `json:"content"`
	GroupID string `json:"group_id,omitempty"`
	// UserID / MessageType 私聊下行标记：GroupID 为空时按 user_id 发给好友。
	UserID      string `json:"user_id,omitempty"`
	MessageType string `json:"message_type,omitempty"`
	// AtUsers 可选：非空时把这条消息渲染为多个真@ + 内容的真@（下行，支持多@）。
	AtUsers []string `json:"at_users,omitempty"`
	// AtAll 可选：为真时优先渲染"@全体成员"段（Napcat qq=all），与 AtUsers 可共存。
	AtAll bool `json:"at_all,omitempty"`
	// QuoteMessageID 可选：非空时把这条消息发成对目标消息的"引用回复"段。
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

// LunarHybridData Lunar Core 发送的图文混合消息。
// 文字与图片合并为一条消息发送，保证在同一个聊天框显示。
type LunarHybridData struct {
	Type        string   `json:"type"`
	Content     string   `json:"content"`
	Images      []string `json:"images"`
	GroupID     string   `json:"group_id,omitempty"`
	UserID      string   `json:"user_id,omitempty"`
	MessageType string   `json:"message_type,omitempty"`
}

// LunarFileData Lunar Core 发送的文件消息
type LunarFileData struct {
	Type        string `json:"type"`
	FilePath    string `json:"file_path"` // 文件绝对路径
	FileName    string `json:"file_name"` // 文件名
	GroupID     string `json:"group_id,omitempty"`
	UserID      string `json:"user_id,omitempty"`
	MessageType string `json:"message_type,omitempty"`
}

// LunarVoiceData Lunar Core 发送的语音条消息；只给本地音频路径，SILK 编码由 NapCat 完成。
// MessageID 由平台生成，适配器发送完成后用它回传 voice_result。
type LunarVoiceData struct {
	Type        string `json:"type"`
	FilePath    string `json:"file_path"`
	GroupID     string `json:"group_id,omitempty"`
	UserID      string `json:"user_id,omitempty"`
	MessageType string `json:"message_type,omitempty"`
	MessageID   string `json:"message_id,omitempty"`
}

// LunarVoiceResultData 适配器回传给平台的语音发送结果。
type LunarVoiceResultData struct {
	Type      string `json:"type"`
	MessageID string `json:"message_id"`
	GroupID   string `json:"group_id"`
	OK        bool   `json:"ok"`
	Wording   string `json:"wording"`
}

// LunarGroupBanData Lunar Core 发来的群禁言命令
type LunarGroupBanData struct {
	Type     string `json:"type"`
	GroupID  string `json:"group_id"`
	UserID   string `json:"user_id"`
	Duration int    `json:"duration"`
}

// LunarDeleteMsgData Lunar Core 发来的撤回消息命令
type LunarDeleteMsgData struct {
	Type      string `json:"type"`
	GroupID   string `json:"group_id"`
	MessageID string `json:"message_id"`
}

// LunarKickData Lunar Core 发来的踢出用户命令
type LunarKickData struct {
	Type             string `json:"type"`
	GroupID          string `json:"group_id"`
	UserID           string `json:"user_id"`
	RejectAddRequest bool   `json:"reject_add_request"`
}

// LunarWholeBanData Lunar Core 发来的群全体禁言命令
type LunarWholeBanData struct {
	Type    string `json:"type"`
	GroupID string `json:"group_id"`
	Enable  bool   `json:"enable"`
}

// LunarPokeData Lunar Core 发来的戳一戳命令
type LunarPokeData struct {
	Type    string `json:"type"`
	GroupID string `json:"group_id"`
	UserID  string `json:"user_id"`
}

// LunarSetNameData Lunar Core 发来的改群名命令
type LunarSetNameData struct {
	Type    string `json:"type"`
	GroupID string `json:"group_id"`
	Name    string `json:"name"`
}

// LunarGetMemberListData Lunar Core 发来的获取成员列表命令
type LunarGetMemberListData struct {
	Type    string `json:"type"`
	GroupID string `json:"group_id"`
	NoCache bool   `json:"no_cache"`
}

// LunarGetGroupFileURLData Lunar Core 发来的"换群文件直链"命令
// FileName 用于直连失败时按文件名回查群文件列表（拿到可解码的编码 file_id）。
type LunarGetGroupFileURLData struct {
	Type     string `json:"type"`
	GroupID  string `json:"group_id"`
	FileID   string `json:"file_id"`
	FileName string `json:"file_name,omitempty"`
}

// VideoData Napcat 视频消息段
type VideoData struct {
	File     string `json:"file"`
	URL      string `json:"url"`
	FileSize string `json:"file_size"`
}

// JSONData Napcat JSON 卡片消息段
type JSONData struct {
	App  string `json:"app"`
	Data string `json:"data"`
}

type OpenAIMessage struct {
	Role       string      `json:"role"`
	Content    any `json:"content"`
	SenderID   int64       `json:"sender_id,omitempty"`
	SenderName string      `json:"sender_name,omitempty"`
	Platform   string      `json:"platform,omitempty"`
	GroupID    string      `json:"group_id,omitempty"`
	GroupName  string      `json:"group_name,omitempty"`
	// MessageType 聊天类型：group / private。核心据此区分私聊与群聊。
	MessageType string `json:"message_type,omitempty"`
	Timestamp   int64  `json:"timestamp,omitempty"`
	MessageID   int64  `json:"message_id,omitempty"` // NapCat/QQ 平台的消息ID
	// 文件消息元数据：供 YaraFlow 在下载前用 file_id 向 NapCat 换新鲜直链
	FileID   string `json:"file_id,omitempty"`
	FileURL  string `json:"file_url,omitempty"`
	FileName string `json:"file_name,omitempty"`
}

type BatchMessageRequest struct {
	Messages []OpenAIMessage `json:"messages"`
}

type NapcatWSResponse struct {
	Status  string          `json:"status"`
	Retcode int             `json:"retcode"`
	Data    json.RawMessage `json:"data"`
	Message string          `json:"message"`
	Wording string          `json:"wording"`
	Echo    string          `json:"echo"`
	Stream  string          `json:"stream"`
}

type ForwardMessageResponse struct {
	Messages []NapcatMessage `json:"messages"`
}
