// 端点自述文档生成器 —— 在编译时由 build.ps1 调用（go run ./cmd/endpointdocs）。
//
// 解析项目源码中登记全部 HTTP 端点的注册表变量（SystemEndpoints），提取每个端点的
// Path/Method/Description/Handler，生成 OpenAPI 结构（paths：路径 → 方法 → 操作）的
// endpoint_docs.gen.json。该 JSON 由统一资源模块（subsystem/assets_embed）通过 go:embed 嵌入
// 可执行文件并经 /api-docs 端点对外提供，保证自述文档与服务器实际端点一致：端点增删后重新编译，文档即自动更新。
// info.version 直接取自项目唯一版本源 internal/version。
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"LunarSubsystem/LunarHarness/engine/endpointdocs"
	"LunarSubsystem/LunarHarness/internal/version"
)

// extraFlags 接收重复的 -extra 参数（METHOD|PATH|DESCRIPTION）。
// 用于登记源码注册表变量之外、在运行时另行注册的端点（如 WebSocket /ws，
// 其处理器依赖启动期初始化的实例，无法进入包级 SystemEndpoints 字面量）。
type extraFlags []endpointdocs.Endpoint

func (e *extraFlags) String() string { return "METHOD|PATH|DESCRIPTION" }

func (e *extraFlags) Set(value string) error {
	parts := strings.SplitN(value, "|", 3)
	if len(parts) != 3 || strings.TrimSpace(parts[0]) == "" || strings.TrimSpace(parts[1]) == "" {
		return fmt.Errorf("-extra 需要格式 METHOD|PATH|DESCRIPTION，收到: %q", value)
	}
	*e = append(*e, endpointdocs.Endpoint{Method: parts[0], Path: parts[1], Description: parts[2]})
	return nil
}

// srcFiles 接收重复的 -src-more 参数（附加端点注册表源文件）。
//
// 推理引擎的端点在 SelenodeRuntime/endpoints 里维护，宿主注册表只引用它：
// 文档必须同时解析两处，否则 /agent 与 /broadcaster 会从自述文档里消失。
type srcFiles []string

func (s *srcFiles) String() string { return "PATH" }

func (s *srcFiles) Set(value string) error {
	if strings.TrimSpace(value) == "" {
		return fmt.Errorf("-src-more 需要文件路径")
	}
	*s = append(*s, value)
	return nil
}

func main() {
	var (
		service      = flag.String("service", "", "服务标识（写入 info.x-service，必填）")
		display      = flag.String("display", "", "服务显示名（写入 info.title，缺省取 -service）")
		buildVersion = flag.String("version", "", "项目版本号（YY.MMDD.HHmm）；缺省使用 internal/version 的构建注入值")
		src          = flag.String("src", "", "登记端点注册表的 Go 源文件路径（必填）")
		varName      = flag.String("var", "SystemEndpoints", "端点注册表变量名")
		varNameMore  = flag.String("var-more", "Routes", "附加注册表的变量名（-src-more 使用）")
		out          = flag.String("out", "", "输出 JSON 路径（必填）")
		docsPath     = flag.String("docs-path", "", "自述文档端点自身路径（写入 externalDocs，便于消费方发现可视化页面）")
	)
	var extras extraFlags
	flag.Var(&extras, "extra", "额外登记的端点（格式 METHOD|PATH|DESCRIPTION，可重复传入）")
	var moreSources srcFiles
	flag.Var(&moreSources, "src-more", "附加端点注册表源文件（可重复传入，变量名取 -var-more）")
	flag.Parse()

	if *service == "" || *src == "" || *out == "" {
		fmt.Fprintln(os.Stderr, "-service、-src、-out 均为必填")
		flag.Usage()
		os.Exit(2)
	}

	endpoints, err := extractEndpoints(*src, *varName)
	if err != nil {
		fail("解析端点注册表失败: %v", err)
	}
	sources := []string{filepath.Base(*src)}
	for _, more := range moreSources {
		extraEndpoints, err := extractEndpoints(more, *varNameMore)
		if err != nil {
			fail("解析附加端点注册表失败（%s）: %v", more, err)
		}
		for _, endpoint := range extraEndpoints {
			if containsEndpoint(endpoints, endpoint.Path) {
				fail("端点路径重复登记: %s（%s 与宿主注册表）", endpoint.Path, more)
			}
			endpoints = append(endpoints, endpoint)
		}
		sources = append(sources, filepath.Base(more))
	}

	// 追加注册表之外的端点；路径重复时跳过（以注册表为准，保证重复生成结果稳定）
	for _, extra := range extras {
		if containsEndpoint(endpoints, extra.Path) {
			continue
		}
		endpoints = append(endpoints, extra)
	}

	docVersion := strings.TrimSpace(*buildVersion)
	if docVersion == "" {
		docVersion = version.String()
	}
	doc := endpointdocs.Document{
		OpenAPI: endpointdocs.OpenAPIVersion,
		Info: endpointdocs.Info{
			Title:    *display,
			Version:  docVersion,
			XService: *service,
		},
		Servers:  []endpointdocs.Server{{URL: "/"}},
		XSources: sources,
		Paths:    endpointdocs.BuildPaths(endpoints),
	}
	if doc.Info.Title == "" {
		doc.Info.Title = *service
	}
	if *docsPath != "" {
		doc.ExternalDocs = &endpointdocs.ExternalDocs{
			Description: "可视化文档页面",
			URL:         *docsPath + "?format=html",
		}
	}

	if err := writeJSON(*out, doc); err != nil {
		fail("写出文档失败: %v", err)
	}
	fmt.Printf("✓ 端点自述文档已生成: %s（%d 个路径）\n", *out, len(doc.Paths))
}

// extractEndpoints 解析 Go 源文件，提取形如
//
//	var <varName> = []SystemEndpoint{{Path: "...", Handler: x, Method: "...", Description: "..."}, ...}
//
// 的端点注册表，按源码顺序返回各端点信息
func extractEndpoints(srcFile, varName string) ([]endpointdocs.Endpoint, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, srcFile, nil, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}

	for _, decl := range file.Decls {
		genDecl, ok := decl.(*ast.GenDecl)
		if !ok || genDecl.Tok != token.VAR {
			continue
		}
		for _, spec := range genDecl.Specs {
			valueSpec, ok := spec.(*ast.ValueSpec)
			if !ok || len(valueSpec.Names) == 0 || valueSpec.Names[0].Name != varName || len(valueSpec.Values) == 0 {
				continue
			}
			composite, ok := valueSpec.Values[0].(*ast.CompositeLit)
			if !ok {
				return nil, fmt.Errorf("%s: 变量 %s 的初始化表达式不是复合字面量", fset.Position(valueSpec.Pos()), varName)
			}
			var endpoints []endpointdocs.Endpoint
			for _, elt := range composite.Elts {
				endpoint, err := parseEndpoint(fset, elt)
				if err != nil {
					return nil, err
				}
				endpoints = append(endpoints, endpoint)
			}
			return endpoints, nil
		}
	}
	return nil, fmt.Errorf("未找到端点注册表变量 %s（文件: %s）", varName, srcFile)
}

// parseEndpoint 解析单个 {Path: ..., Handler: ..., Method: ..., Description: ...} 结构体字面量
func parseEndpoint(fset *token.FileSet, elt ast.Expr) (endpointdocs.Endpoint, error) {
	literal, ok := elt.(*ast.CompositeLit)
	if !ok {
		return endpointdocs.Endpoint{}, fmt.Errorf("%s: 注册表元素不是结构体字面量", fset.Position(elt.Pos()))
	}
	var endpoint endpointdocs.Endpoint
	for _, item := range literal.Elts {
		keyValue, ok := item.(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		key, ok := keyValue.Key.(*ast.Ident)
		if !ok {
			continue
		}
		switch key.Name {
		case "Path":
			endpoint.Path = stringOf(fset, keyValue.Value)
		case "Method":
			endpoint.Method = stringOf(fset, keyValue.Value)
		case "Description":
			endpoint.Description = stringOf(fset, keyValue.Value)
		case "Handler":
			endpoint.Handler = types.ExprString(keyValue.Value)
		}
	}
	if endpoint.Path == "" {
		return endpointdocs.Endpoint{}, fmt.Errorf("%s: 端点缺少 Path 字段", fset.Position(elt.Pos()))
	}
	return endpoint, nil
}

// stringOf 提取字符串字面量的实际值（处理转义序列）；非常量表达式原样记录其源码形式
func stringOf(fset *token.FileSet, expr ast.Expr) string {
	literal, ok := expr.(*ast.BasicLit)
	if !ok || literal.Kind != token.STRING {
		return types.ExprString(expr)
	}
	value, err := strconv.Unquote(literal.Value)
	if err != nil {
		return literal.Value
	}
	return value
}

// containsEndpoint 判断端点清单中是否已存在指定路径
func containsEndpoint(endpoints []endpointdocs.Endpoint, path string) bool {
	for _, endpoint := range endpoints {
		if endpoint.Path == path {
			return true
		}
	}
	return false
}

// writeJSON 以稳定格式写出文档（禁用 HTML 转义、固定缩进，便于阅读与版本对比）
func writeJSON(outPath string, doc endpointdocs.Document) error {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(doc); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		return err
	}
	return writeFileRetry(outPath, buffer.Bytes(), 0o644)
}

// writeFileRetry 写出生成物，遇到 Windows 的瞬时占用重试。
//
// 目标 JSON 会被 IDE、杀毒软件或索引服务短暂映射/持有；此时覆盖（截断）会报
// ERROR_USER_MAPPED_FILE、共享冲突或锁定冲突。这些冲突通常几十到几百毫秒内消失，
// 直接失败会让整次编译因为外部进程的扫描而中断，所以按退避节奏重试几次。
func writeFileRetry(path string, data []byte, perm os.FileMode) error {
	const (
		errSharingViolation = 32   // ERROR_SHARING_VIOLATION
		errLockViolation    = 33   // ERROR_LOCK_VIOLATION
		errUserMappedFile   = 1224 // ERROR_USER_MAPPED_FILE
	)
	var err error
	for attempt := 0; attempt < 10; attempt++ {
		if err = os.WriteFile(path, data, perm); err == nil {
			return nil
		}
		var errno syscall.Errno
		if !errors.As(err, &errno) {
			return err
		}
		switch uintptr(errno) {
		case errSharingViolation, errLockViolation, errUserMappedFile:
		default:
			return err
		}
		time.Sleep(time.Duration(attempt+1) * 100 * time.Millisecond)
	}
	return err
}

// fail 输出错误并退出（编译脚本依据退出码判定生成失败）
func fail(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "[gen_endpoint_docs] "+format+"\n", args...)
	os.Exit(1)
}
