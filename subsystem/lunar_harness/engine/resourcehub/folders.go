package resourcehub

// folders.go list 模式的文件夹简述。
//
// 资源目录只索引「已绑定句柄的文件」，纯文件夹（尤其内部文件还没被引用过时）
// 在 list 里完全不可见：模型按文件夹名搜索只会得到「没有匹配」，而资源库里
// 明明能看到这个项目目录。这里按文件系统扫描 4 个存储根，用
// 「内部文件数 + 已收录句柄」描述文件夹内容，让模型先定位目录、
// 再用 path 模式读取内部文件。
//
// 范围只限 4 个存储根：database 等普通目录与派生缓存（已扁平到 local_data/cache/，
// 四棵树之外）都不参与，避免把缓存件与运行时目录当成资料；旧派生目录若删除失败，
// 仍按历史前缀整棵跳过。

import (
	"io/fs"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/resource"
)

// scanFolders 扫描存储根下的文件夹，按关键词过滤（keywords 为空表示全部）。
//
// 调用方已明确要求某一类型码时（kind 非空）不返回文件夹：文件夹没有类型码，
// 混进「只要 D 类句柄」的结果里只会干扰判断。
func scanFolders(kind string, keywords []string) []folderEntry {
	if kind != "" {
		return nil
	}
	localAbs := filepath.Clean(config.LocalDir)
	entries := map[string]*folderEntry{}
	files := 0
	for _, root := range resource.StorageRoots {
		if files >= folderScanMaxFiles {
			break
		}
		rootAbs := filepath.Join(localAbs, filepath.FromSlash(root))
		_ = filepath.WalkDir(rootAbs, func(current string, entry fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			rel, relErr := filepath.Rel(localAbs, current)
			if relErr != nil {
				return nil
			}
			relSlash := filepath.ToSlash(rel)
			if entry.IsDir() {
				// 存储根本身不算「资料文件夹」；历史派生缓存与隐藏目录直接整棵跳过
				if relSlash == root {
					return nil
				}
				if resource.IsDerivedStoragePath(relSlash) || strings.HasPrefix(entry.Name(), ".") {
					return fs.SkipDir
				}
				entries[relSlash] = &folderEntry{Rel: relSlash, Name: entry.Name()}
				return nil
			}
			if files >= folderScanMaxFiles {
				return fs.SkipAll
			}
			files++
			attachFileToFolders(entries, root, relSlash)
			return nil
		})
	}
	matches := make([]folderEntry, 0, len(entries))
	for _, entry := range entries {
		if !folderMatches(entry, keywords) {
			continue
		}
		matches = append(matches, *entry)
	}
	sort.Slice(matches, func(i, j int) bool { return matches[i].Rel < matches[j].Rel })
	return matches
}

// attachFileToFolders 把文件计入其所有上级文件夹（含多级），并登记已收录句柄。
//
// 句柄按文件路径查一次，随后分发给全部上级目录：同一文件只做一次库查询，
// 深层文件夹也能看到子目录里已收录的句柄。
func attachFileToFolders(entries map[string]*folderEntry, root, fileRel string) {
	handle := ""
	if res, ok := resource.ForPath(fileRel); ok {
		handle = res.Handle
	}
	for dir := path.Dir(fileRel); dir != "." && dir != root; dir = path.Dir(dir) {
		if !strings.HasPrefix(dir, root+"/") {
			break
		}
		entry := entries[dir]
		if entry == nil {
			continue
		}
		entry.Files++
		if handle == "" {
			continue
		}
		entry.HandleTotal++
		if len(entry.Handles) < folderHandleMax {
			entry.Handles = append(entry.Handles, handle)
		}
	}
}

// folderMatches 文件夹是否命中关键词：文件夹名或相对路径包含任一关键词即命中。
func folderMatches(entry *folderEntry, keywords []string) bool {
	if len(keywords) == 0 {
		return true
	}
	name := strings.ToLower(entry.Name)
	rel := strings.ToLower(entry.Rel)
	for _, raw := range keywords {
		keyword := strings.ToLower(strings.TrimSpace(raw))
		if keyword == "" {
			continue
		}
		if strings.Contains(name, keyword) || strings.Contains(rel, keyword) {
			return true
		}
	}
	return false
}

// renderFolderList 渲染文件夹简述块；没有匹配时返回空串。
func renderFolderList(folders []folderEntry, keywords []string) string {
	if len(folders) == 0 {
		return ""
	}
	shown := folders
	hidden := 0
	if len(shown) > folderOutputMax {
		hidden = len(shown) - folderOutputMax
		shown = shown[:folderOutputMax]
	}
	head := "资源库中的文件夹（共 " + strconv.Itoa(len(folders)) + " 个）："
	if len(keywords) > 0 {
		head = "资源库中匹配「" + strings.Join(keywords, "、") + "」的文件夹（共 " + strconv.Itoa(len(folders)) + " 个）："
	}
	lines := make([]string, 0, len(shown)+1)
	for _, folder := range shown {
		lines = append(lines, folder.Rel+" [文件夹] "+folderContentText(folder))
	}
	if hidden > 0 {
		lines = append(lines, "…另 "+strconv.Itoa(hidden)+" 个未列出，加关键词可缩小范围")
	}
	return head + "\n" + strings.Join(lines, "\n") +
		"\n文件夹本身不是句柄；读取内部文件用 fetch_resources（type=[\"path\"], query=[\"文件夹/文件名\"]）。"
}

// folderContentText 文件夹内容简述：内部文件数 + 已收录句柄。
func folderContentText(folder folderEntry) string {
	prefix := strconv.Itoa(folder.Files) + " 个文件"
	if folder.HandleTotal == 0 {
		return prefix + "，暂未收录句柄"
	}
	text := prefix + " / 已收录 " + strconv.Itoa(folder.HandleTotal) + " 个句柄：" +
		strings.Join(folder.Handles, "、")
	if folder.HandleTotal > len(folder.Handles) {
		text += " 等"
	}
	return text
}
