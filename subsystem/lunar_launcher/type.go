package main

// Config 配置文件结构（local_data/config/launcher.yaml 是唯一配置源）；
// 等待区间字段缺省（0 或未填写）时使用 variable.go 中的默认值。
type Config struct {
	// Schema 配置结构版本
	Schema int `yaml:"schema"`
	// MinDelaySeconds 随机等待下限（秒）
	MinDelaySeconds int `yaml:"min_delay_seconds"`
	// MaxDelaySeconds 随机等待上限（秒）
	MaxDelaySeconds int `yaml:"max_delay_seconds"`
	// Items 按顺序启动的 exe / bat / cmd / ps1 路径
	//（相对路径以仓库根目录，即 local_data 的上一级为基准）
	Items []string `yaml:"items"`
}
