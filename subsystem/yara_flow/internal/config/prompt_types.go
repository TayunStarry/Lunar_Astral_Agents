package config

type PersonalityRenderData struct {
	Header      string // "你的名字是XX，别人也管你叫YY。"；人设正文已经写了名字时留空，避免重复
	Persona     string // 用户配置的人设正文（base_identity）
	Constraints string // 通用底线（安全与身份保护），正面表述
	AliasHint   string // "别人也管你叫XX、YY"，由 RenderBaseIdentity 根据别名列表自动生成
}

type DecisionSystemData struct {
	Nickname           string
	Alias              string
	SceneDescription   string
	GroupChatAttention string
}

type ToolDefData struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  []ToolParamData `json:"parameters"`
	Visibility  string          `json:"visibility"`
	ToolType    string          `json:"tool_type"`
	TimeoutSec  int             `json:"timeout_sec,omitempty"`
	Async       bool            `json:"async,omitempty"` // 异步工具：调用后立即返回，耗时工作在后台执行，完成后再通知 Planner
	Group       string          `json:"group,omitempty"` // 展示分组（如 computeruse）；也用于补域标签，不决定归属
	Guide       string          `json:"guide,omitempty"` // 该工具/组的配套使用教程，deferred 被发现注入时拼进当轮消息
}

type ToolParamData struct {
	Name        string   `json:"name"`
	Type        string   `json:"type"`
	Description string   `json:"description"`
	Required    bool     `json:"required"`
	Enum        []string `json:"enum,omitempty"` // 可选值；给"二选一"类参数用，模型就不用猜
}
