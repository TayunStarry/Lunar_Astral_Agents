package Search

// type.go 联网检索链路的类型定义。

import "LunarSubsystem/LunarHarness/executors/WebCrawler"

// reportInput 输出收口所需的一次搜索快照。
type reportInput struct {
	Instruction string
	Query       string
	EngineName  string
	Engine      WebCrawler.PageExtract
	Digest      string
	Fallback    string
	Pages       []WebCrawler.PageCapture
	Interrupted bool
	Elapsed     string
}
