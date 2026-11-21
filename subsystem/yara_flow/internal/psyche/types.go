package psyche

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// ErrBusy 表示已经有一个观看任务在跑。
var ErrBusy = errors.New("心灵正在忙，已经有一个活动在进行")

// ErrDisabled 表示心灵模块未启用。
var ErrDisabled = errors.New("心灵模块未启用")

// ErrAlreadyWatched 表示这个视频在自主观看的去重窗口内已经看过。
var ErrAlreadyWatched = errors.New("这个视频最近已经看过了")

// ErrAlreadyListened 表示这首歌在自主听歌的去重窗口内已经听过。
var ErrAlreadyListened = errors.New("这首歌最近已经听过了")

// ErrThinkBusy 表示上一次思考还没结束。
var ErrThinkBusy = errors.New("心灵正在想事情，稍等")

// ErrDiaryBusy 表示上一次写日记还没结束。
var ErrDiaryBusy = errors.New("心灵正在写日记，稍等")

// ErrSelfBusy 表示上一次更新自我卡还没结束。
var ErrSelfBusy = errors.New("心灵正在更新自我，稍等")

// ErrSpeakBusy 表示上一次主动发言还没结束。
var ErrSpeakBusy = errors.New("心灵正在想怎么说，稍等")

// ErrThinkCooling 表示待推进的事还在失败冷却，手动触发不应该白跑一次模型。
type ErrThinkCooling struct {
	Left time.Duration
}

func (e *ErrThinkCooling) Error() string {
	return fmt.Sprintf("写文件还在失败冷却里，剩 %s；先等冷却结束，或直接续跑任务，不用再点一次", e.Left.Round(time.Minute))
}

// State 心灵运行时状态。MVP 只有"活动"相关字段。
type State struct {
	Enabled bool `json:"enabled"`

	ActivityKind      string `json:"activity_kind"`       // 空 / bilibili
	ActivityTitle     string `json:"activity_title"`      // 当前活动标题（视频标题等）
	ActivityStartedAt int64  `json:"activity_started_at"` // Unix 秒
	ActivityUntil     int64  `json:"activity_until"`      // Unix 秒，0 表示不限
	ActivityNote      string `json:"activity_note"`       // 当前活动的一句感受

	RecentKind    string `json:"recent_kind"`
	RecentTitle   string `json:"recent_title"`
	RecentSummary string `json:"recent_summary"`
	RecentNote    string `json:"recent_note"`
	RecentTarget  string `json:"recent_target"` // 刚看完的 BV 号；不落库，思考前临时补
	RecentAt      int64  `json:"recent_at"`     // Unix 秒

	// 驱力（0~1，随时间累积/满足回落）
	Energy     float64 `json:"energy"`
	Boredom    float64 `json:"boredom"`
	Curiosity  float64 `json:"curiosity"`
	Social     float64 `json:"social"`
	Expression float64 `json:"expression"`

	LastTick        int64 `json:"last_tick"`
	LastThinkAt     int64 `json:"last_think_at"`
	Sleeping        bool  `json:"sleeping"`
	AutoWatch       bool  `json:"auto_watch"`
	NextAutoWatchAt int64 `json:"next_autowatch_at"`

	LastError string `json:"last_error"`
	UpdatedAt int64  `json:"updated_at"`
}

// IsActive 是否正在做某件事。
func (s State) IsActive() bool { return s.ActivityKind != "" }

// IsRecentFresh 最近活动是否还在"刚刚"的窗口内（默认 2 小时）。
func (s State) IsRecentFresh(now time.Time) bool {
	if s.RecentAt <= 0 {
		return false
	}
	return now.Sub(time.Unix(s.RecentAt, 0)) <= 2*time.Hour
}

// Act 一次活动的审计记录（MVP 主要是观看记录）。
type Act struct {
	ID         int64  `json:"id"`
	TS         int64  `json:"ts"`
	Activity   string `json:"activity"`
	Target     string `json:"target"`
	Title      string `json:"title"`
	Result     string `json:"result"`
	Note       string `json:"note"`
	OK         bool   `json:"ok"`
	Tokens     int    `json:"tokens"`
	DurationMS int64  `json:"duration_ms"`
	Error      string `json:"error"`
}

// VideoInfo B 站视频基础信息。
type VideoInfo struct {
	BVID      string `json:"bvid"`
	AID       int64  `json:"aid"`
	CID       int64  `json:"cid"`
	Title     string `json:"title"`
	Desc      string `json:"desc"`
	Duration  int    `json:"duration"` // 秒
	CoverURL  string `json:"cover_url"`
	OwnerName string `json:"owner_name"`
	OwnerMID  int64  `json:"owner_mid"`
	View      int64  `json:"view"`
	Danmaku   int64  `json:"danmaku"`
	Reply     int64  `json:"reply"`
	TName     string `json:"tname"`
	URL       string `json:"url"`
}

// Comment 一条热评。
type Comment struct {
	Author string `json:"author"`
	Text   string `json:"text"`
	Like   int64  `json:"like"`
}

// Summary LLM 产出的观感。看视频时同一次调用里也可以顺手决定要不要评论、要不要留笔记。
type Summary struct {
	Summary   string   `json:"summary"`
	Feeling   string   `json:"feeling"`
	Tags      []string `json:"tags"`
	KeyPoints []string `json:"key_points"`
	Comment   string   `json:"comment,omitempty"`
	At        []string `json:"at,omitempty"`
	// NoteTitle/Note 只在"值得学习"的视频里出现；Note 是 Markdown，会写到 life/notes 下。
	NoteTitle string `json:"note_title,omitempty"`
	Note      string `json:"note,omitempty"`
}

// SubtitleLine 一条官方字幕（带时间轴，单位秒）。
type SubtitleLine struct {
	From float64 `json:"from"`
	To   float64 `json:"to"`
	Text string  `json:"content"`
}

// SubtitleTrack 一条可用的官方字幕轨道。
type SubtitleTrack struct {
	LAN     string         `json:"lan"`
	LANDoc  string         `json:"lan_doc"`
	Lines   []SubtitleLine `json:"lines"`
	Fetched int64          `json:"fetched"`
}

// DanmakuItem 一条带时间轴的弹幕；用来找"观众在哪一段炸了"。
type DanmakuItem struct {
	TimeSec float64 `json:"time"`
	Text    string  `json:"text"`
}

// ThinkAction 她在思考后自己决定要做的事。由模型选择，heartbeat 只负责执行。
type ThinkAction struct {
	Type        string   `json:"type"`                  // none | bilibili | web_search | web_read | task | music | rest
	Mode        string   `json:"mode,omitempty"`        // bilibili: specified | random | recommended | search
	Target      string   `json:"target,omitempty"`      // BV/URL/文件路径
	Query       string   `json:"query,omitempty"`       // bilibili search 或 web_search 的关键词；task 时是想弄明白什么
	Deliverable string   `json:"deliverable,omitempty"` // task: 交付到哪个文件（notes/xxx.md）
	Inputs      []string `json:"inputs,omitempty"`      // task: 只读这些已有文件
	DoneWhen    []string `json:"done_when,omitempty"`   // task: 1-3 条完成标准
	Why         string   `json:"why,omitempty"`         // task: 为什么现在做
	Reason      string   `json:"reason,omitempty"`
}

// ThinkCaps 当前允许她自主选择的能力（由配置热更新）。
type ThinkCaps struct {
	Bilibili bool
	Web      bool
	Files    bool
	Music    bool
	Forum    bool
}

// ChatInterest 从本次聊天里挑出来、她真的感兴趣的东西。
type ChatInterest struct {
	Kind    string `json:"kind"` // topic | bilibili_link | web_link
	Content string `json:"content"`
	Why     string `json:"why,omitempty"`
}

// LifeDetail 一次生活活动的可记忆细节（所有活动共用，不局限于 B 站）。
// 聊天里被问"那个视频讲了什么/你查到了什么"时，直接从这里取内容，而不是只靠一句感受。
type LifeDetail struct {
	ID        int64    `json:"id"`
	TS        int64    `json:"ts"`
	Activity  string   `json:"activity"`
	Title     string   `json:"title"`
	URL       string   `json:"url"`
	Summary   string   `json:"summary"`
	KeyPoints []string `json:"key_points"`
	Feeling   string   `json:"feeling"`
	// NotePath 这次活动顺手写出的笔记（相对家目录），没有就为空。
	NotePath string `json:"note_path,omitempty"`
	OK       bool   `json:"ok"`
}

// Wish 她自己的长期愿望（不是任务清单）：自己从念头里长出来，也会被用户塞一条。
type Wish struct {
	ID     int64  `json:"id"`
	Title  string `json:"title"`
	Detail string `json:"detail,omitempty"`
	Source string `json:"source"` // self | user | group | private
	Status string `json:"status"` // active | paused | blocked | done | dropped
	// Progress 是办公结果回写的"做到哪"，只读展示，不让模型自己填。
	Progress string `json:"progress,omitempty"`
	// Direction 是她给下一轮指的方向；下一轮开跑时用掉并清空。
	Direction      string `json:"direction,omitempty"`
	DoneCondition  string `json:"done_condition,omitempty"`
	LinkedActivity string `json:"linked_activity,omitempty"`
	// 轮次状态：愿望由推进器按轮次执行，不再靠任务表的准入/续跑判断。
	RoundsStarted int    `json:"rounds_started"`
	MaxRounds     int    `json:"max_rounds"`
	BlockedReason string `json:"blocked_reason,omitempty"`
	BlockerRounds int    `json:"blocker_rounds,omitempty"`
	LastRoundAt   int64  `json:"last_round_at,omitempty"`
	CreatedAt     int64  `json:"created_at"`
	UpdatedAt     int64  `json:"updated_at"`
}

// WishOp 一次思考里她对愿望的操作。
// 她只决定"立什么、往哪个方向做、停/继续/放弃"，不写进度——进度由办公结果回写。
type WishOp struct {
	Action    string `json:"action"` // create | direction | pause | resume | done | drop
	ID        int64  `json:"id,omitempty"`
	Title     string `json:"title,omitempty"`
	Detail    string `json:"detail,omitempty"`
	Direction string `json:"direction,omitempty"`
}

// UnmarshalJSON 接受 id 为数字或字符串：模型经常把 #12 写成 "12"，
// 只按 int64 解析会把整份思考判成格式错误。
func (w *WishOp) UnmarshalJSON(data []byte) error {
	type alias WishOp
	aux := struct {
		ID json.RawMessage `json:"id"`
		*alias
	}{alias: (*alias)(w)}
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	id, err := parseFlexibleID(aux.ID)
	if err != nil {
		return err
	}
	w.ID = id
	return nil
}

// parseFlexibleID 把模型给的 id 统一成 int64；空值按 0 处理。
func parseFlexibleID(raw json.RawMessage) (int64, error) {
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" {
		return 0, nil
	}
	var n int64
	if err := json.Unmarshal(raw, &n); err == nil {
		return n, nil
	}
	var str string
	if err := json.Unmarshal(raw, &str); err == nil {
		str = strings.TrimSpace(str)
		if str == "" {
			return 0, nil
		}
		v, err := strconv.ParseInt(str, 10, 64)
		if err != nil {
			return 0, fmt.Errorf("id 不是数字: %q", str)
		}
		return v, nil
	}
	return 0, fmt.Errorf("id 不是数字: %s", s)
}

// Thought 一条轻量念头（1C：模板生成，零 LLM）。
type Thought struct {
	ID         int64   `json:"id"`
	TS         int64   `json:"ts"`
	Kind       string  `json:"kind"`
	Content    string  `json:"content"`
	Importance float64 `json:"importance"`
	Source     string  `json:"source"`
}

// SelfCard 会变的那部分自己（口味 / 在做的事 / 在意的事 / 200 字自述）。
type SelfCard struct {
	Tastes    []string `json:"tastes"`
	Doing     []string `json:"doing"`
	Caring    []string `json:"caring"`
	Narrative string   `json:"narrative"`
	UpdatedAt int64    `json:"updated_at"`
}

// Diary 一篇第一人称日记。
type Diary struct {
	ID           int64  `json:"id"`
	Day          string `json:"day"`
	Content      string `json:"content"`
	MoodSummary  string `json:"mood_summary"`
	ThoughtCount int    `json:"thought_count"`
	CreatedAt    int64  `json:"created_at"`
}

// DiaryResult 一次写日记的产物（含模型返回的反思）。
type DiaryResult struct {
	Diary       Diary    `json:"diary"`
	Reflections []string `json:"reflections"`
	Tokens      int      `json:"tokens"`
}

// PendingOp 一个不可逆操作的待确认记录。
type PendingOp struct {
	ID         int64  `json:"id"`
	TS         int64  `json:"ts"`
	Op         string `json:"op"`      // send_file | bilibili_comment | permanent_delete ...
	Detail     string `json:"detail"`  // 给人看的一句话
	Payload    string `json:"payload"` // 执行时需要的 JSON（如发文件的目标群和路径）
	Status     string `json:"status"`  // pending | approved | rejected | expired
	ResolvedAt int64  `json:"resolved_at"`
}

// Stimulus 群聊里冒出来的、值得以后看一眼的东西（MVP 只处理 B 站链接）。
type Stimulus struct {
	ID         int64   `json:"id"`
	Kind       string  `json:"kind"`
	RefID      string  `json:"ref_id"`
	URL        string  `json:"url"`
	Context    string  `json:"context"`
	GroupID    string  `json:"group_id"`
	PersonID   string  `json:"person_id"`
	SenderName string  `json:"sender_name"`
	Interest   float64 `json:"interest"`
	Status     string  `json:"status"`
	Source     string  `json:"source"`
	CreatedAt  int64   `json:"created_at"`
	OpenedAt   int64   `json:"opened_at"`
}

// WebResult 一次网页阅读的结果。
type WebResult struct {
	Title      string   `json:"title"`
	URL        string   `json:"url"`
	Summary    string   `json:"summary"`
	Feeling    string   `json:"feeling"`
	Tags       []string `json:"tags"`
	KeyPoints  []string `json:"key_points"`
	Tokens     int      `json:"tokens"`
	DurationMS int64    `json:"duration_ms"`
	FinishedAt int64    `json:"finished_at"`
}

// SearchResult 一次自主搜索的结果。
type SearchResult struct {
	Query      string   `json:"query"`
	Summary    string   `json:"summary"`
	Feeling    string   `json:"feeling"`
	Tags       []string `json:"tags"`
	KeyPoints  []string `json:"key_points"`
	Tokens     int      `json:"tokens"`
	DurationMS int64    `json:"duration_ms"`
	FinishedAt int64    `json:"finished_at"`
}

// RecentMessage 跨群最近消息：办公循环写东西/决定发到哪个群时参考。
type RecentMessage struct {
	GroupID    string
	GroupName  string
	SenderName string
	Content    string
	Timestamp  int64 // 毫秒
	Outgoing   bool
}

// RecentMessagesProvider 由宿主注入：不按群隔离，按时间取最近消息。
type RecentMessagesProvider func(limit int, sinceMs int64, keyword string) ([]RecentMessage, error)

// Song 一首歌的基本信息（网易云音乐）。
type Song struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Artist   string `json:"artist"`
	Album    string `json:"album,omitempty"`
	Duration int    `json:"duration,omitempty"` // 毫秒
	URL      string `json:"url"`
}

// MusicResult 一次听歌的完整结果：在哪听、听了什么、看到了什么评论、自己什么感受。
type MusicResult struct {
	Song         Song       `json:"song"`
	Sites        []string   `json:"sites"`
	Lyrics       []string   `json:"lyrics,omitempty"`
	Comments     []Comment  `json:"comments,omitempty"`
	BiliVideo    *VideoInfo `json:"bili_video,omitempty"`
	BiliComments []Comment  `json:"bili_comments,omitempty"`
	Summary      Summary    `json:"summary"`
	Tokens       int        `json:"tokens"`
	DurationMS   int64      `json:"duration_ms"`
	FinishedAt   int64      `json:"finished_at"`
}

// WatchResult 一次观看的完整结果，供 API / 前端返回。
type WatchResult struct {
	Video     VideoInfo `json:"video"`
	Summary   Summary   `json:"summary"`
	CoverDesc string    `json:"cover_desc,omitempty"`
	// SubtitleLines 这次读到多少行官方字幕（0 表示没有字幕轨，只能靠画面/弹幕/评论）。
	SubtitleLines int `json:"subtitle_lines,omitempty"`
	// NotePath 如果这次顺手写了一份学习笔记，这里是相对家目录的路径。
	NotePath   string `json:"note_path,omitempty"`
	Tokens     int    `json:"tokens"`
	DurationMS int64  `json:"duration_ms"`
	FinishedAt int64  `json:"finished_at"`
}

// BiliAccountInfo 她自己的 B 站账号登录状态。
type BiliAccountInfo struct {
	IsLogin bool   `json:"is_login"`
	Mid     int64  `json:"mid"`
	Name    string `json:"name"`
}

// BiliEvent 一条 B 站互动：别人 @ 她，或在评论区回复她。
type BiliEvent struct {
	ID           int64  `json:"id"`        // 本地自增 ID，思考时用 #id 指代
	Kind         string `json:"kind"`      // at | reply
	SourceID     int64  `json:"source_id"` // B 站消息中心里的通知 ID，用于去重
	Rpid         int64  `json:"rpid"`      // 触发这次互动的评论/回复 ID
	RootRpid     int64  `json:"root_rpid"` // 所在楼层
	AID          int64  `json:"aid"`
	BVID         string `json:"bvid"`
	VideoTitle   string `json:"video_title"`
	ActorMid     int64  `json:"actor_mid"`
	ActorName    string `json:"actor_name"`
	Content      string `json:"content"`       // 对方说了什么
	MyComment    string `json:"my_comment"`    // 我的原评论（回复类事件）
	ThreadText   string `json:"thread_text"`   // 整条评论线程（按时间正序，带"我"标记）
	Watched      bool   `json:"watched"`       // 这个视频她看过没有（不落库）
	WatchSummary string `json:"watch_summary"` // 看过的话，上次留下的摘要/感受（不落库）
	EventTime    int64  `json:"event_time"`
	Status       string `json:"status"` // new | seen | handled | ignored
	CreatedAt    int64  `json:"created_at"`
}

// BiliOutbox 她发出去的 B 站评论/回复；测试期可据此一键清理。
type BiliOutbox struct {
	ID         int64  `json:"id"`
	EventID    int64  `json:"event_id"`
	Kind       string `json:"kind"` // reply | comment
	AID        int64  `json:"aid"`
	BVID       string `json:"bvid"`
	VideoTitle string `json:"video_title"`
	RootRpid   int64  `json:"root_rpid"`
	ParentRpid int64  `json:"parent_rpid"`
	Rpid       int64  `json:"rpid"`
	Content    string `json:"content"`
	Status     string `json:"status"` // pending | sent | failed | deleted
	Test       bool   `json:"test"`
	Error      string `json:"error"`
	CreatedAt  int64  `json:"created_at"`
}
