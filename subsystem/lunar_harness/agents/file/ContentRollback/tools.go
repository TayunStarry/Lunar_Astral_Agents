package ContentRollback

// tools.go 回滚工具：列出历史版本与回滚到指定版本。

import (
	"fmt"
	"strings"

	"LunarSubsystem/LunarHarness/agents/file"
	"LunarSubsystem/LunarHarness/agents/file/FileSupport"
	"LunarSubsystem/LunarHarness/engine/resource"
)

const (
	toolList     = "rollback_list"
	toolRollback = "rollback"
)

func toolHandler(c *collector) file.Handler {
	return func(name string, args map[string]any) (file.Outcome, bool, error) {
		switch name {
		case toolList:
			return listVersions(args, c), false, nil
		case toolRollback:
			return rollback(args, c), false, nil
		default:
			return file.Failure(name, fmt.Errorf("未知工具")), false, nil
		}
	}
}

func listVersions(args map[string]any, c *collector) file.Outcome {
	rel, _, err := FileSupport.Resolve(file.StringArg(args, "path"), c.root)
	if err != nil {
		return file.Failure(toolList, err)
	}
	versions, err := FileSupport.List(rel)
	if err != nil {
		return file.Failure(toolList, err)
	}
	return file.Outcome{
		JSON:    file.JSON(map[string]any{"ok": true, "path": rel, "versions": versions}),
		Summary: fmt.Sprintf("%s 共 %d 个历史版本", rel, len(versions)),
	}
}

func rollback(args map[string]any, c *collector) file.Outcome {
	rel, _, err := FileSupport.Resolve(file.StringArg(args, "path"), c.root)
	if err != nil {
		return file.Failure(toolRollback, err)
	}
	versionID := file.StringArg(args, "version")
	if versionID == "" {
		latest, ok := FileSupport.Latest(rel)
		if !ok {
			return file.Failure(toolRollback, fmt.Errorf("没有可回滚的版本"))
		}
		versionID = latest.ID
	}
	if err := FileSupport.Restore(rel, versionID); err != nil {
		return file.Failure(toolRollback, err)
	}
	// 回滚后的内容可能与既有实体重复：以登记后的真实路径为准
	handle := ""
	if canonical, registered, regErr := resource.RegisterPath(rel); regErr == nil {
		if canonical != "" {
			rel = canonical
		}
		handle = registered
		c.addHandle(handle)
	}
	c.addChanged(rel)
	return file.Outcome{
		JSON:     file.JSON(map[string]any{"ok": true, "path": rel, "version": versionID, "handle": handle}),
		Summary:  "已回滚 " + rel + " 到版本 " + versionID,
		Mutated:  true,
		Evidence: "回滚 " + rel + " 到版本 " + versionID,
	}
}

func withHandlePaths(instruction string, handles []string) string {
	lines := make([]string, 0, len(handles))
	for _, handle := range handles {
		entry, err := resource.Resolve(handle)
		if err == nil && strings.TrimSpace(entry.BlobPath) != "" {
			lines = append(lines, "- "+handle+" → "+entry.BlobPath)
		} else {
			lines = append(lines, "- "+handle)
		}
	}
	if len(lines) == 0 {
		return instruction
	}
	return instruction + "\n\n【目标句柄】\n" + strings.Join(lines, "\n")
}
