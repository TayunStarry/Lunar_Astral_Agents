package config

import "flag"

// Astral Deck 内嵌终端观测台参数。必须在 RegisterFlags 中注册，
// 因为 config 包的 init 会先于 main 解析命令行。
var (
	AstralNoColor          bool
	AstralASCII            bool
	AstralNoMouse          bool
	AstralReducedMotion    bool
	AstralReadOnly         bool
	AstralExportDir        string
	AstralLogDir           string
	AstralLogSegmentMB     int64
	AstralLogRetentionDays int
	AstralLogMaxMB         int64
)

func registerAstralFlags() {
	flag.BoolVar(&AstralNoColor, "astral-no-color", false, "Astral Deck：关闭颜色，仅用字形与反显表达状态")
	flag.BoolVar(&AstralASCII, "astral-ascii", false, "Astral Deck：使用 ASCII 边框与状态字形")
	flag.BoolVar(&AstralNoMouse, "astral-no-mouse", false, "Astral Deck：关闭鼠标捕获")
	flag.BoolVar(&AstralReducedMotion, "astral-reduced-motion", false, "Astral Deck：降低刷新频率（1 秒），减少动态重绘")
	flag.BoolVar(&AstralReadOnly, "astral-readonly", false, "Astral Deck：只读模式，禁用模型/KV/配置等写操作")
	flag.StringVar(&AstralExportDir, "astral-export-dir", "", "Astral Deck 导出目录（空则使用 local_data/exports）")
	flag.StringVar(&AstralLogDir, "astral-log-dir", "", "Astral Deck 日志落盘目录（空则使用 local_data/logs/astral-deck）")
	flag.Int64Var(&AstralLogSegmentMB, "astral-log-segment-mb", 4, "Astral Deck 单段日志滚动阈值 MiB")
	flag.IntVar(&AstralLogRetentionDays, "astral-log-retention-days", 7, "Astral Deck 日志保留天数；<=0 关闭按天清理")
	flag.Int64Var(&AstralLogMaxMB, "astral-log-max-mb", 64, "Astral Deck 日志落盘总上限 MiB；<0 关闭上限")
}