package FileEditor

// tool_run.go 文档库项目文件的运行入口。
//
// 旧资源库运行页面已移除，主控端不再提供 HTML / JavaScript 项目文件运行能力；
// RunProject* 保留原签名供既有调用方编译，校验目标文件后返回「运行功能不可用」。

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
)

// RunProject 运行指定的 js / html 项目文件。
func RunProject(ctx context.Context, path string) OpResult {
	return runProject(ctx, path)
}

// RunProjectWithLimit 运行项目文件。
//
// timeoutSec 为历史参数，保留签名以兼容 CodeExecution 等既有调用方。
func RunProjectWithLimit(ctx context.Context, path string, timeoutSec int) OpResult {
	_ = timeoutSec
	return runProject(ctx, path)
}

// runProject 校验目标文件；主控端不提供项目运行能力。
func runProject(ctx context.Context, path string) OpResult {
	_ = ctx
	if _, err := readDocument(path); err != nil {
		return failResult(ToolRunProj, path, err)
	}
	ext := strings.ToLower(filepath.Ext(path))
	if ext != ".js" && ext != ".html" && ext != ".htm" {
		return failResult(ToolRunProj, path, fmt.Errorf("只支持运行 .js / .html / .htm 文件"))
	}
	return failResult(ToolRunProj, path, fmt.Errorf("当前环境不支持运行项目文件"))
}

// RunProjectPath 运行指定项目文件（供创作管线等进程内调用方使用）。
func RunProjectPath(path string) OpResult {
	return RunProjectPathWithLimit(path, 0)
}

// RunProjectPathWithLimit 运行项目文件。
func RunProjectPathWithLimit(path string, timeoutSec int) OpResult {
	ctx, cancel := context.WithTimeout(context.Background(), runTimeout)
	defer cancel()
	return RunProjectWithLimit(ctx, path, timeoutSec)
}
