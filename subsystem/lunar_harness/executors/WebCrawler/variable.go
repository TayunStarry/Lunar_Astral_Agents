package WebCrawler

// variable.go 全局变量与常量集中声明（类型定义见 type.go）。

import (
	"regexp"
	"time"
)

const (
	// webSearchPagesHardCap 页面条目总数的硬上限（含首页 1 条）
	webSearchPagesHardCap = 10
	// cachePreviewRunes 写入「近期已访问」缓存时的正文预览长度。
	// 仅用于缓存识别标记，不参与任何摘要模型的内容处理预算。
	cachePreviewRunes = 512
	// detailWindowCloseTimeout 逐扇关闭详情页窗口时，等待单扇窗口完全退出
	// （消息循环返回并销毁原生对象）的上限；超时仅告警并继续，避免搜索流程被卡死。
	detailWindowCloseTimeout = 3 * time.Second
)

// 工具名
const (
	// ToolCrawl 多引擎降级检索 + 详情页并发采集
	ToolCrawl = "web_crawl"
	// ToolReadURL 指定页面读取
	ToolReadURL = "web_read_url"
)

// engineFallbackOrder 搜索引擎降级顺序：bing → baidu → sogou
var engineFallbackOrder = []searchEngine{
	{
		name:      "bing",
		searchURL: "https://cn.bing.com/search?q=",
		container: "#b_results > li.b_algo",
		link:      "h2 a",
		snippet:   ".b_caption p, .b_caption, p",
	},
	{
		name:      "baidu",
		searchURL: "https://www.baidu.com/s?wd=",
		container: "#content_left > div",
		link:      "h3 a",
		snippet:   `.c-abstract, span[class*="content-right"], [class*="abstract"], p`,
	},
	{
		name:      "sogou",
		searchURL: "https://www.sogou.com/web?query=",
		container: "div.rb, div.vrwrap",
		link:      "h3 a",
		snippet:   ".str-text-info, .str_info, p",
	},
}

var (
	// pageCountRe 指令中的「前N个/页/条」数量要求
	pageCountRe = regexp.MustCompile(`前\s*([0-9]+|[０-９]+)\s*[个页条]`)
)
