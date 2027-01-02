package database

// database.go 统一管理 local_data/database 的目录布局与路径解析。
//
// database/ 下除特殊目录 kv/（KV 快照仓库，保留原有 blocks/entries/tmp 结构）外，
// 其余文件一律按文件后缀分文件夹存放：
//   - .bin                         → bin/
//   - .db / .db-wal / .db-shm 等   → db/（SQLite 主库与 WAL/SHM/journal 必须始终同目录）
//   - .json                        → json/
//   - .txt                         → txt/
//   - 其余后缀                     → 小写后缀名目录
//
// 所有读写 database/ 文件的代码都应通过本包解析路径，不自行拼接目录。

import (
	"os"
	"path/filepath"
	"strings"
)

const (
	// RootDirName 数据目录名（相对 LocalDir）。
	RootDirName = "database"
	// SpecialKV 唯一不按后缀分文件夹的特殊目录名。
	SpecialKV = "kv"

	// BinDirName .bin 分区文件目录。
	BinDirName = "bin"
	// DBDirName .db 系列数据库文件目录。
	DBDirName = "db"
	// JSONDirName .json 文件目录。
	JSONDirName = "json"
	// TextDirName .txt 文本文件目录。
	TextDirName = "txt"
	// MiscDirName 无后缀文件的兜底目录。
	MiscDirName = "misc"
)

// dbSeriesSuffixes 归入 db/ 的数据库系列后缀（小写）。
// SQLite 的 -wal / -shm / -journal 必须与主库保持同目录，因此一并归入 db/。
var dbSeriesSuffixes = []string{
	".db", ".db-wal", ".db-shm", ".db-journal", ".db3",
	".sqlite", ".sqlite-wal", ".sqlite-shm", ".sqlite-journal",
	".sqlite3", ".sqlite3-wal", ".sqlite3-shm", ".sqlite3-journal",
}

// Root 返回 database 根目录绝对/相对路径。
func Root(localDir string) string {
	return filepath.Join(localDir, RootDirName)
}

// DirFor 返回 database 下指定分类目录的路径。
func DirFor(localDir, folder string) string {
	return filepath.Join(Root(localDir), folder)
}

// BinDir 返回 .bin 文件目录。
func BinDir(localDir string) string { return DirFor(localDir, BinDirName) }

// DBDir 返回 .db 系列文件目录。
func DBDir(localDir string) string { return DirFor(localDir, DBDirName) }

// JSONDir 返回 .json 文件目录。
func JSONDir(localDir string) string { return DirFor(localDir, JSONDirName) }

// TextDir 返回 .txt 文件目录。
func TextDir(localDir string) string { return DirFor(localDir, TextDirName) }

// KVDir 返回特殊目录 kv/ 的路径（不参与后缀分类）。
func KVDir(localDir string) string { return DirFor(localDir, SpecialKV) }

// FolderFor 返回文件名应归属的目录名（仅按文件名后缀判断）。
func FolderFor(name string) string {
	base := strings.ToLower(filepath.Base(name))
	if isDBSeries(base) {
		return DBDirName
	}
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(base), "."))
	switch ext {
	case "bin":
		return BinDirName
	case "json":
		return JSONDirName
	case "txt":
		return TextDirName
	case "":
		return MiscDirName
	}
	if folder := sanitizeFolder(ext); folder != "" {
		return folder
	}
	return MiscDirName
}

func isDBSeries(lowerName string) bool {
	for _, suffix := range dbSeriesSuffixes {
		if strings.HasSuffix(lowerName, suffix) {
			return true
		}
	}
	return false
}

// sanitizeFolder 只允许小写字母、数字、下划线与连字符作为目录名。
func sanitizeFolder(ext string) string {
	if ext == "" {
		return ""
	}
	for _, r := range ext {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			continue
		}
		return ""
	}
	return ext
}

// PathFor 返回文件名在 database 下的规范路径（localDir/database/<后缀目录>/<文件名>）。
// name 必须是纯文件名，不能包含目录。
func PathFor(localDir, name string) string {
	return filepath.Join(Root(localDir), FolderFor(name), filepath.Base(name))
}

// RelFor 返回文件名相对 LocalDir 的规范路径（database/<后缀目录>/<文件名>，使用正斜杠）。
func RelFor(name string) string {
	base := filepath.Base(name)
	return RootDirName + "/" + FolderFor(base) + "/" + base
}

// EnsureLayout 创建 database 根目录及标准后缀目录（不触碰 kv/）。
func EnsureLayout(localDir string) error {
	for _, folder := range []string{BinDirName, DBDirName, JSONDirName, TextDirName} {
		if err := os.MkdirAll(DirFor(localDir, folder), 0o755); err != nil {
			return err
		}
	}
	return nil
}
