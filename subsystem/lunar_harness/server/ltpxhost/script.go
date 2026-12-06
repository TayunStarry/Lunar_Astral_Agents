package ltpxhost

import (
	"LunarSubsystem/AssetsEmbed"
)

// script.go 页面注入型智能体脚本的读取入口。
//
// 脚本本体由 subsystem/assets_embed 的 ltpxhost/scripts 域统一嵌入：/mini-ltp-agent.js、
// /self-ltp-agent.js、/shared-input.js 三个 handler 与注入逻辑都在本包，
// 资源名与下发前缀的一致性由资源模块的测试统一守住。

// ReadScript 读取内嵌的智能体脚本。
//
// name 为脚本文件名（如 "mini_ltp_agent.js"），也接受带 "agents/" 前缀的等价写法。
// 任何取不到的名字都返回错误而非空内容——空内容
// 会让前端拿到 200 空脚本、注入静默失效，比直接 500 难排查得多。
func ReadScript(name string) ([]byte, error) {
	return assets_embed.ReadScript(name)
}
