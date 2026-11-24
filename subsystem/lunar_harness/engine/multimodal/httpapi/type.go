package httpapi

// AvatarDefaults 头像绘制的默认提示词（前端输入框预填内容）。
type AvatarDefaults struct {
	Positive string `json:"positive"` // 默认正面提示词
	Negative string `json:"negative"` // 默认负面提示词
}
