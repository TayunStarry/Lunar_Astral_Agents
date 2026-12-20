package endpointdocs

// variable.go 自述文档的常量、方法集合与页面模板。

import "html/template"

// OpenAPIVersion 生成的文档遵循的 OpenAPI 规范版本
const OpenAPIVersion = "3.1.0"

// anyMethodKeys "ANY"（处理器不限定请求方法）展开成的标准方法集合
var anyMethodKeys = []string{"get", "put", "post", "delete", "options", "head", "patch"}

// standardMethodKeys OpenAPI 支持的全部 HTTP 方法操作键
var standardMethodKeys = map[string]bool{
	"get": true, "put": true, "post": true, "delete": true,
	"options": true, "head": true, "patch": true, "trace": true,
}

// displayMethodOrder HTML 页面中方法的遍历顺序（保证同一文档每次渲染一致）
var displayMethodOrder = []string{"get", "post", "put", "delete", "patch", "head", "options", "trace"}

// docsPageTemplate 自述文档可视化页面模板（html/template 自动转义各字段）
var docsPageTemplate = template.Must(template.New("docs").Funcs(template.FuncMap{
	"methodClass": methodClass,
}).Parse(`<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{.Doc.Info.Title}} · 服务自述文档</title>
<style>
body{font-family:"Segoe UI","Microsoft YaHei",system-ui,sans-serif;max-width:1080px;margin:2rem auto;padding:0 1rem;color:#1f2430;background:#f7f8fa}
h1{font-size:1.4rem;margin:0 0 .2rem}
.meta{color:#6b7280;font-size:.9rem;margin-bottom:1.2rem}
table{width:100%;border-collapse:collapse;background:#fff;border-radius:8px;overflow:hidden;box-shadow:0 1px 3px rgba(0,0,0,.08)}
th,td{text-align:left;padding:.55rem .8rem;border-bottom:1px solid #eef0f3;font-size:.92rem;vertical-align:top}
th{background:#f0f2f5}
tr:last-child td{border-bottom:none}
code.path{background:#eef3ff;padding:.1rem .35rem;border-radius:4px;font-size:.88em;word-break:break-all}
.method{display:inline-block;min-width:3.4em;text-align:center;padding:.12rem .4rem;border-radius:4px;font-size:.78rem;font-weight:600;color:#fff;white-space:nowrap;margin:0 .2rem .2rem 0}
.m-GET{background:#2f8f4e}.m-POST{background:#c2831b}.m-DELETE{background:#c0392b}.m-PUT{background:#2f6f9f}.m-ANY{background:#5b6b8c}.m-WS{background:#7a5ea8}.m-HEAD{background:#6b7280}.m-PATCH{background:#9a6a1b}.m-OTHER{background:#8a8f98}
.handler{color:#9aa3b2;font-size:.8rem;word-break:break-all}
footer{margin-top:1rem;color:#9aa3b2;font-size:.8rem}
</style>
</head>
<body>
<h1>{{.Doc.Info.Title}}</h1>
<div class="meta">服务标识 <code>{{.Doc.Info.XService}}</code> · 版本 <code>{{.Doc.Info.Version}}</code> · 共 {{len .Doc.Paths}} 个端点</div>
<table>
<tr><th>方法</th><th>路径</th><th>说明</th><th>处理器</th></tr>
{{range .Rows}}<tr>
<td>{{range .Labels}}<span class="method {{methodClass .}}">{{.}}</span> {{end}}</td>
<td><code class="path">{{.Path}}</code></td>
<td>{{.Summary}}</td>
<td class="handler">{{.Handler}}</td>
</tr>
{{end}}</table>
<footer>本文档由编译脚本在编译时基于端点注册表自动生成（OpenAPI {{.Doc.OpenAPI}}，结构化数据请读取本页同路径的 JSON）</footer>
</body>
</html>
`))
