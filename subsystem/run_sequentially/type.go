package main

// Config 配置文件结构；等待区间字段缺省（0 或未填写）时使用 variable.go 中的默认值
type Config struct {
	// MinDelaySeconds 随机等待下限（秒）
	MinDelaySeconds int `json:"min_delay_seconds"`
	// MaxDelaySeconds 随机等待上限（秒）
	MaxDelaySeconds int `json:"max_delay_seconds"`
	// Items 按顺序启动的 exe / bat / cmd / ps1 路径（相对路径以配置文件所在目录为基准）
	Items []string `json:"items"`
}
