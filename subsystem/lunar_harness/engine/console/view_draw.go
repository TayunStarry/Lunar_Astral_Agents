package console

// 绘图采样进度只驱动「运行实况 · 创作进度」里的进度条；
// 绘图不再在「系统日志」保留专属分页，也不再从日志尾部解析进度。

// drawProgress 绘图引擎采样进度（来自原生 DrawProgressHook）
type drawProgress struct {
	// Found 是否解析到进度信息
	Found bool
	// Step/Total 当前步 / 总步数（Total 未知时为 0）
	Step, Total int
	// Percent 采样百分比
	Percent int
	// Speed 采样速度文本（保留字段，供进度条扩展）
	Speed string
}

// clampPercent 百分比收敛到 0-100
func clampPercent(v int) int {
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}
