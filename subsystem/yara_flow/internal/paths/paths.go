// Package paths 统一定位 YaraFlow 的运行时目录与仓库共享目录。
//
// 运行时目录（AppDir）是存放 configs/、data/、log/、plugins/、models/ 的目录，
// 也就是本子系统源码所在的 subsystem/yara_flow；构建产物 YaraFlow.exe 输出在仓库根目录，
// 因此不能再按进程工作目录拼 "./YaraFlow/..."。
package paths

import (
	"os"
	"path/filepath"
)

var appDir string

func init() {
	appDir = locateAppDir()
	if appDir == "" {
		if wd, err := os.Getwd(); err == nil {
			appDir = wd
		}
	}
}

// AppDir 返回运行时目录的绝对路径。
func AppDir() string {
	return appDir
}

// Join 拼接运行时目录下的路径。
func Join(elem ...string) string {
	return filepath.Join(append([]string{appDir}, elem...)...)
}

// Shared 拼接仓库共享 local_data 下的路径（与主程序共用同一份 lunar_config.json 等）。
func Shared(elem ...string) string {
	repoRoot := filepath.Dir(filepath.Dir(appDir))
	return filepath.Join(append([]string{repoRoot, "local_data"}, elem...)...)
}

// locateAppDir 从可执行文件目录与工作目录分别向上查找运行时目录：
// 运行时目录以 configs/config_template.yaml 为标记。
func locateAppDir() string {
	var starts []string
	if exe, err := os.Executable(); err == nil {
		starts = append(starts, filepath.Dir(exe))
	}
	if wd, err := os.Getwd(); err == nil {
		starts = append(starts, wd)
	}

	for _, start := range starts {
		for dir := start; ; dir = filepath.Dir(dir) {
			if isAppDir(dir) {
				return dir
			}
			parent := filepath.Dir(dir)
			if parent == dir {
				break
			}
		}
		// 可执行文件在仓库根目录时，运行时目录位于 subsystem/yara_flow。
		if candidate := filepath.Join(start, "subsystem", "yara_flow"); isAppDir(candidate) {
			return candidate
		}
	}
	return ""
}

func isAppDir(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, "configs", "config_template.yaml"))
	return err == nil
}
