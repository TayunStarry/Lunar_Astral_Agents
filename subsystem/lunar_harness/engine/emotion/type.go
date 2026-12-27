package emotion

// type.go 情绪系统的类型定义。
//
// 情绪系统把「心情」「对他人态度」收敛到同一个领域状态里，
// 并统一写入单一持久化文件；这里只放类型，不放业务逻辑。

// MoodState 心情状态：当前多维心情与权重。
type MoodState struct {
	Vector    []float32          `json:"vector"`
	Weights   map[string]float64 `json:"weights"`
	Reason    string             `json:"reason,omitempty"`
	UpdatedAt int64              `json:"updated_at"`
}

// MoodSnapshot 供对话运行时消息读取的只读快照。
type MoodSnapshot struct {
	Label    string
	Weights  map[string]float64
	Vector   []float32
	Reason   string
	Strength float64
}

// UserAffection 月华对单个用户的态度积分与情感认知。
type UserAffection struct {
	// Points 态度积分，范围 [-50, 50]，新对话者默认 20
	Points int `json:"points"`
	// Samples 已执行的态度评估次数
	Samples int `json:"samples"`
	// WindowRounds 本次评估使用的新增轮数
	WindowRounds int `json:"window_rounds,omitempty"`
	// LastKey 最近一轮交互标识，用于去重
	LastKey string `json:"last_key,omitempty"`
	// UpdatedAt 最后更新时间（Unix 秒）
	UpdatedAt int64 `json:"updated_at"`
}

// AttitudeState 态度状态：两极锚点与按用户保存的情感认知。
type AttitudeState struct {
	Anchors   map[string][]float32     `json:"anchors"`
	Users     map[string]UserAffection `json:"users"`
	UpdatedAt int64                    `json:"updated_at"`
}

// State 情绪系统的完整持久化状态（单一文件）。
type State struct {
	Version int    `json:"version"`
	Model   string `json:"model"`
	Dim     int    `json:"dim"`
	// BaseVectors 全库共享的基础情绪锚点：同一嵌入模型下各人格共用一份。
	BaseVectors map[string][]float32 `json:"base_vectors,omitempty"`
	// Moods 按人格保存的心情（key 为 agentinfo.PersonaLunar / PersonaCrystal）。
	Moods     map[string]*MoodState `json:"moods"`
	Attitude  AttitudeState         `json:"attitude"`
	MoodDay   string                `json:"mood_day,omitempty"`
	UpdatedAt int64                 `json:"updated_at"`
}

// Round 一轮「用户发言 + 人格回应」的成对交互。
type Round struct {
	Key       string
	UserName  string
	UserText  string
	ReplyText string
	// Persona 作出回应的人格标识（心情按它归属，态度评估不分人格）
	Persona string
}
