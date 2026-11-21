package dbadmin

// files.go 数据库文件发现与路径校验。
//
// 只允许 database/ 子树内的 .db / .sqlite / .sqlite3 普通文件；
// 所有写接口与读接口都先经过 resolveDBPath，避免路径穿越。

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"LunarSubsystem/LunarHarness/engine/config"
)

// databaseDir 返回 database/ 的绝对/相对根路径。
func databaseDir() string {
	return filepath.Join(config.LocalDir, DatabaseDirName)
}

// listDatabaseFiles 递归列出 database/ 下的数据库文件。
func listDatabaseFiles() ([]DatabaseFile, error) {
	root := databaseDir()
	files := make([]DatabaseFile, 0, 8)
	err := filepath.WalkDir(root, func(full string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			// 单个目录不可读时继续扫描其余部分。
			if entry != nil && entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.IsDir() {
			return nil
		}
		if !isDBFileName(entry.Name()) {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return nil
		}
		rel, err := filepath.Rel(config.LocalDir, full)
		if err != nil {
			return nil
		}
		item := DatabaseFile{
			Name:  entry.Name(),
			Path:  filepath.ToSlash(rel),
			Size:  info.Size(),
			MTime: info.ModTime().Unix(),
		}
		tables, views, countErr := countTablesAndViews(full)
		item.Tables = tables
		item.Views = views
		if countErr != nil {
			item.Error = countErr.Error()
		}
		files = append(files, item)
		return nil
	})
	if err != nil {
		if os.IsNotExist(err) {
			return files, nil
		}
		return nil, fmt.Errorf("扫描数据库目录失败: %w", err)
	}
	sort.SliceStable(files, func(i, j int) bool {
		if files[i].MTime != files[j].MTime {
			return files[i].MTime > files[j].MTime
		}
		return files[i].Name < files[j].Name
	})
	return files, nil
}

// isDBFileName 判断文件名是否属于允许管理的数据库。
func isDBFileName(name string) bool {
	return dbExtensions[strings.ToLower(filepath.Ext(name))]
}

// normalizeRel 把用户传入的路径规整为 database/xxx 形式。
func normalizeRel(rel string) string {
	value := strings.TrimSpace(rel)
	value = strings.ReplaceAll(value, "\\", "/")
	value = path.Clean(value)
	value = strings.TrimPrefix(value, "./")
	value = strings.TrimPrefix(value, "local_data/")
	if value == "." || value == "" {
		return ""
	}
	if value == DatabaseDirName {
		return DatabaseDirName
	}
	if !strings.HasPrefix(value, DatabaseDirName+"/") {
		value = DatabaseDirName + "/" + value
	}
	return value
}

// resolveDBPath 校验并返回数据库文件的绝对/相对路径。
func resolveDBPath(rel string) (string, error) {
	normalized := normalizeRel(rel)
	if normalized == "" || normalized == DatabaseDirName {
		return "", fmt.Errorf("数据库路径不能为空")
	}
	if strings.Contains(normalized, "..") {
		return "", fmt.Errorf("数据库路径不合法")
	}
	if !strings.HasPrefix(normalized, DatabaseDirName+"/") {
		return "", fmt.Errorf("只能管理 database 目录下的数据库文件")
	}
	if !isDBFileName(normalized) {
		return "", fmt.Errorf("只支持 .db / .sqlite / .sqlite3 文件")
	}
	base := filepath.Clean(databaseDir())
	full := filepath.Clean(filepath.Join(config.LocalDir, filepath.FromSlash(normalized)))
	if full != base && !strings.HasPrefix(full, base+string(os.PathSeparator)) {
		return "", fmt.Errorf("数据库路径越出 database 目录")
	}
	info, err := os.Stat(full)
	if err != nil || info.IsDir() {
		return "", fmt.Errorf("数据库文件不存在: %s", normalized)
	}
	return full, nil
}
