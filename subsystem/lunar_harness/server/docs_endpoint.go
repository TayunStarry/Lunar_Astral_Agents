package server

// docs_endpoint.go 端点自述文档端点。
//
// 文档数据由 build.ps1 在 go build 之前调用 cmd/endpointdocs 生成，落到
// subsystem/assets_embed/assets/server/endpoint_docs.gen.json，随资源模块一起嵌入：
// 解析 server/variable.go 中的 SystemEndpoints 注册表提取各端点的路径/方法/描述，
// 端点增删后重新编译文档即自动更新，无需手工维护。

import (
	"LunarSubsystem/AssetsEmbed"
	"LunarSubsystem/LunarHarness/engine/endpointdocs"
)

// docsHandler 自述文档端点：默认返回 JSON 文档，?format=html 返回可视化页面
var docsHandler = endpointdocs.Handler(assets_embed.EndpointDocs())
