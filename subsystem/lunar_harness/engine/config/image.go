package config

var (
	// MaxWidth 最大宽度
	MaxWidth = 1920
	// MaxHeight 最大高度
	MaxHeight = 1080
	// JPEGQuality JPEG 压缩质量 (1-100)
	JPEGQuality = 90
	// Format 图片格式 (png, jpg, jpeg)
	Format = "jpg"
)

// DrawProgressHook 原生绘图采样进度回调（step/total），由控制台注入用于刷新进度条；
// 进度只更新界面状态，不写成日志行。
var DrawProgressHook func(step, total int)
