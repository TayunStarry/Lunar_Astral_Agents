package main

import "YaraFlow/internal/preflight"

// 自检必须在 config.Init / logger.Init 之前执行：首次启动时先补齐运行目录，
// 再把无法自动获取的外部资源提示出来。main() 里没有更早的注入点，
// 因此放在包初始化阶段（go 保证包级 init 先于 main 执行）。
func init() {
	preflight.Run()
}
