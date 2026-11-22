package LifeSpeaker

// type.go 生活发言智能体的入参与结果。

import "time"

// Request 构造一句生活发言的输入。
type Request struct {
	// Now 当前时间
	Now time.Time
	// Mood 当前心情
	Mood string
	// Records 刚刚做过的事
	Records []string
}

// 投递方式。
const (
	// ChannelFrontend 推送到前端，并写入近期记忆。
	ChannelFrontend = "frontend"
	// ChannelBridge 交给通讯桥接智能体发给随机白名单群友或群聊。
	ChannelBridge = "bridge"
)

// Result 生活发言结果。
type Result struct {
	// Text 月华要说的一句话
	Text string
	// Channel 投递方式：frontend / bridge
	Channel string
}
