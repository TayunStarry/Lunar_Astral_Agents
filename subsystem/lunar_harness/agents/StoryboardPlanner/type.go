package StoryboardPlanner

// type.go 分镜拆解的类型定义。

// Shot 模型给出的单个分镜。
type Shot struct {
	// Index 全局序号（归一化时填写，不要求模型返回）
	Index     int    `json:"-"`
	Act       string `json:"act"`
	Scene     string `json:"scene"`
	Narration string `json:"narration"`
	// Original 本镜对应的故事原文片段（逐字摘录），配音朗读用它而不是分镜叙事
	Original string `json:"original"`
	// Continuity 本镜与上一镜的画面衔接
	Continuity string `json:"continuity"`
	Prompt     string `json:"prompt"`
	Ratio      string `json:"ratio"`
	// Style 用户画风约束，仅作为绘图交接参数，不写入提示词
	Style string `json:"-"`
}

// CastMember 全片人物设定：在写分镜之前先确定，后续每一镜都以它为准。
type CastMember struct {
	// Name 角色名（分镜与画面描述里使用的名字）
	Name string `json:"name"`
	// Role 身份与在故事中的作用
	Role string `json:"role"`
	// Look 固定外观：性别、年龄感、发型发色、瞳色、服装、体态、标志物与主色。
	// 月华与琉璃留空，由绘制模块套用内置形象。
	Look string `json:"look"`
}

// Result 一次分镜规划的结构化结果。
type Result struct {
	// Title 作品标题
	Title string
	// Style 用户显式提交的画风约束
	Style string
	// Cast 全片人物设定
	Cast []CastMember
	// Shots 分镜列表
	Shots []Shot
}

// Request 分镜规划输入。
type Request struct {
	// Story 故事正文
	Story string
	// Style 画风约束
	Style string
	// Ratio 统一画幅
	Ratio string
	// Research 资料准备阶段累积的参考资料
	Research string
	// OnThought 接收叙事推演的可读文本增量
	OnThought func(string)
	// OnShot 每解析出一镜时回调（供调用方推送逐镜事件）
	OnShot func(title string, shot Shot)
	// OnRestart 人工强制重启后、重新推理前调用（清空上一轮已推送的分镜）
	OnRestart func()
}

// plannedLine 模型输出的单行结构（人设行、标题行与分镜行共用）。
type plannedLine struct {
	// Cast 全片人物设定行：只有人设行会带这个字段
	Cast       []CastMember `json:"cast"`
	Title      string       `json:"title"`
	Act        string       `json:"act"`
	Scene      string       `json:"scene"`
	Narration  string       `json:"narration"`
	Original   string       `json:"original"`
	Continuity string       `json:"continuity"`
	Prompt     string       `json:"prompt"`
	Ratio      string       `json:"ratio"`
}
