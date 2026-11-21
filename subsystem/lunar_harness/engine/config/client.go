package config

// ==== 月华客户端显示配置 ====
//
// 控制月华客户端（桌面端 / 移动端）角色的渲染方式：精灵图引擎（atlas，默认）、
// 基岩版模型引擎（bedrock）、Live2D 引擎层（live2d）或 GIF 动图引擎（gif）。
// 该配置由前端经 /config/read/general 读取，默认使用精灵图引擎。

var (
	// CharacterRenderer 客户端角色渲染器枚举（atlas / bedrock / live2d / gif）
	CharacterRenderer = "atlas"
	// Live2DModel Live2D 模型基址（空则用引擎层默认 /file/read/models/live2d/）
	Live2DModel = ""
)
