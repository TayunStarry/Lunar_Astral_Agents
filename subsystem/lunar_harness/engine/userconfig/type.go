package userconfig

// type.go 统一用户配置的类型定义。
//
// 用户信息、用户名到头像映射、桌面悬浮窗参数合并为同一份 config/user.yaml，
// 三段各自带版本 / 更新时间，读写与注释补齐统一走本包。

// Document 统一用户配置的落盘结构。
type Document struct {
	// Profile 用户信息（实例名）
	Profile Profile `json:"profile"`
	// Avatars 用户名到头像地址映射
	Avatars AvatarSet `json:"avatars"`
	// Desktoppet 桌面悬浮窗参数
	Desktoppet Desktoppet `json:"desktoppet"`
}

// Profile 用户信息。
type Profile struct {
	// Name 实例名；悬浮窗发送消息时作为用户称呼
	Name string `json:"name"`
	// UpdatedAt 最后更新时间（Unix 秒）
	UpdatedAt int64 `json:"updated_at"`
	// Version 结构版本
	Version int `json:"version"`
}

// AvatarSet 用户名到头像地址映射。
type AvatarSet struct {
	// UpdatedAt 最后更新时间（Unix 秒）
	UpdatedAt int64 `json:"updated_at"`
	// Version 结构版本
	Version int `json:"version"`
	// Entries 发言人名称 → 头像地址（/file/read/avatars/…）
	Entries map[string]string `json:"entries"`
}

// Desktoppet 桌面悬浮窗参数。
type Desktoppet struct {
	// Size 人物边长（像素）
	Size int `json:"size"`
}
