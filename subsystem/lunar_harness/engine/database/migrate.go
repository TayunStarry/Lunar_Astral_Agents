package database

// migrate.go database/ 目录的统一迁移与记忆库布局升级。
//
// 旧版本把文件散落在 database/ 根目录与 life/、memory/、persona/、pet/、system/
// 等语义子目录中，记忆库另有一套 layout 标记与迁移逻辑。现在数据库目录只由本包
// 统一管理：
//   - 迁移按文件后缀把全部文件归入 bin/、db/、json/、txt/ 等目录；
//   - kv/ 是特殊目录，整棵子树保持原样，不扫描、不移动；
//   - 旧记忆库升级标记 memory_layout.json 已废弃，迁移时直接移除；
//   - 冲突时不覆盖任何文件，先完成全部预检再执行移动（重复执行幂等）。

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// MoveRecord 一次文件迁移记录（相对 database 根目录，使用正斜杠）。
type MoveRecord struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// Report 一次迁移的结果。
type Report struct {
	Moved       []MoveRecord `json:"moved,omitempty"`
	Removed     []string     `json:"removed,omitempty"`
	RemovedDirs []string     `json:"removed_dirs,omitempty"`
}

// obsoleteUpgradeFiles 已废弃的旧记忆库升级标记文件。
var obsoleteUpgradeFiles = map[string]bool{
	"memory_layout.json": true,
}

type migratePlan struct {
	from string
	to   string
	rel  string
}

// Migrate 统一执行 database/ 目录规范化迁移（含记忆库布局升级）。
//
// 首次运行（database/ 不存在）只建立标准目录；之后每次启动都可安全重复调用。
// 若发现两个文件将落到同一目标路径，或目标文件已存在，返回错误且不改动任何文件。
func Migrate(localDir string) (Report, error) {
	var report Report
	if strings.TrimSpace(localDir) == "" {
		return report, fmt.Errorf("数据库迁移失败：LocalDir 为空")
	}
	root := Root(localDir)
	info, err := os.Stat(root)
	if err != nil {
		if os.IsNotExist(err) {
			if err := EnsureLayout(localDir); err != nil {
				return report, fmt.Errorf("创建数据库目录失败: %w", err)
			}
			return report, nil
		}
		return report, fmt.Errorf("读取数据库目录失败: %w", err)
	}
	if !info.IsDir() {
		return report, fmt.Errorf("数据库路径不是目录: %s", root)
	}

	var plans []migratePlan
	var obsolete []string
	var dirs []string
	kvRoot := filepath.Clean(KVDir(localDir))
	err = filepath.WalkDir(root, func(current string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		cleaned := filepath.Clean(current)
		if cleaned == root {
			return nil
		}
		if entry.IsDir() {
			if cleaned == kvRoot {
				return filepath.SkipDir
			}
			dirs = append(dirs, cleaned)
			return nil
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		name := entry.Name()
		rel, err := filepath.Rel(root, cleaned)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if obsoleteUpgradeFiles[strings.ToLower(name)] {
			obsolete = append(obsolete, cleaned)
			return nil
		}
		target := PathFor(localDir, name)
		if sameCleanPath(cleaned, target) {
			return nil
		}
		plans = append(plans, migratePlan{from: cleaned, to: target, rel: rel})
		return nil
	})
	if err != nil {
		return report, fmt.Errorf("扫描数据库目录失败: %w", err)
	}

	// 预检目标冲突：任意冲突都在真正移动前中止，避免半迁移状态。
	plannedTargets := make(map[string]string, len(plans))
	for _, plan := range plans {
		targetKey := strings.ToLower(filepath.Clean(plan.to))
		if previous, exists := plannedTargets[targetKey]; exists {
			return report, fmt.Errorf("数据库迁移冲突：%s 与 %s 都将迁移到 %s",
				relFromRoot(root, previous), plan.rel, relFromRoot(root, plan.to))
		}
		plannedTargets[targetKey] = plan.from
		if _, err := os.Stat(plan.to); err == nil {
			return report, fmt.Errorf("数据库迁移冲突：目标文件已存在 %s（来源 %s）",
				relFromRoot(root, plan.to), plan.rel)
		} else if !os.IsNotExist(err) {
			return report, fmt.Errorf("检查目标文件失败 %s: %w", plan.to, err)
		}
	}

	// 执行移动：先建目标目录，再原子 rename。
	for _, plan := range plans {
		if err := os.MkdirAll(filepath.Dir(plan.to), 0o755); err != nil {
			return report, fmt.Errorf("创建数据库分类目录失败: %w", err)
		}
		if err := os.Rename(plan.from, plan.to); err != nil {
			return report, fmt.Errorf("迁移数据库文件 %s 失败: %w", plan.rel, err)
		}
		report.Moved = append(report.Moved, MoveRecord{
			From: plan.rel,
			To:   relFromRoot(root, plan.to),
		})
	}

	// 删除旧记忆库升级标记。
	for _, path := range obsolete {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return report, fmt.Errorf("移除旧升级标记 %s 失败: %w", relFromRoot(root, path), err)
		}
		report.Removed = append(report.Removed, relFromRoot(root, path))
	}

	// 清理迁移后留下的空目录（跳过 kv/ 与根目录）。
	sort.SliceStable(dirs, func(i, j int) bool {
		return strings.Count(dirs[i], string(os.PathSeparator)) > strings.Count(dirs[j], string(os.PathSeparator))
	})
	for _, dir := range dirs {
		if dir == kvRoot || strings.HasPrefix(dir, kvRoot+string(os.PathSeparator)) {
			continue
		}
		if err := os.Remove(dir); err == nil {
			report.RemovedDirs = append(report.RemovedDirs, relFromRoot(root, dir))
		}
	}

	if err := EnsureLayout(localDir); err != nil {
		return report, fmt.Errorf("创建标准数据库目录失败: %w", err)
	}
	return report, nil
}

func sameCleanPath(a, b string) bool {
	return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
}

func relFromRoot(root, path string) string {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return filepath.ToSlash(path)
	}
	return filepath.ToSlash(rel)
}
