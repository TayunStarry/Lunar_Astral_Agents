package assets

// guide.go 内嵌的离线文档。
//
// docs/ 下的文件随可执行文件发布，但不进入 /assets/ 静态资源树：
// 它们由程序在特定时机写入用户可读的位置（如首次启动的模型下载指南），
// 不需要通过 HTTP 对外暴露。

import _ "embed"

//go:embed docs/models-guide.html
var modelsGuideHTML string

// ModelsGuideHTML 返回模型下载指南的 HTML 内容。
func ModelsGuideHTML() string {
	return modelsGuideHTML
}
