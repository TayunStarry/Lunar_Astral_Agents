package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

// findSevenZip 在程序根、配置路径与系统安装路径中查找 7z。
func findSevenZip(root, configured string) (string, error) {
	var candidates []string
	if configured != "" {
		if filepath.IsAbs(configured) {
			candidates = append(candidates, configured)
		} else {
			candidates = append(candidates, filepath.Join(root, configured))
		}
	}
	candidates = append(candidates,
		filepath.Join(root, "local_data", "engine", "7zip", "7z.exe"),
		`C:\Program Files\7-Zip\7z.exe`,
		`C:\Program Files (x86)\7-Zip\7z.exe`,
	)
	if p, err := exec.LookPath("7z"); err == nil {
		candidates = append(candidates, p)
	}
	for _, p := range candidates {
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p, nil
		}
	}
	return "", fmt.Errorf("未找到 7z（请安装 7-Zip，或把 7z.exe 放到 local_data/engine/7zip/，或配置 paths.seven_zip）")
}

// testArchive 用 7z t 校验分卷完整性。
func testArchive(sevenZip, firstVolume string) error {
	out, err := newArchiveCommand(sevenZip, "t", firstVolume).CombinedOutput()
	if err != nil {
		return fmt.Errorf("7z 完整性测试失败: %v: %s", err, truncateText(string(out), 800))
	}
	return nil
}

// extractVolumes 解压分卷到目标目录。
func extractVolumes(sevenZip, firstVolume, dest string) error {
	if err := ensureDir(dest); err != nil {
		return err
	}
	out, err := newArchiveCommand(sevenZip, "x", "-y", "-o"+dest, firstVolume).CombinedOutput()
	if err != nil {
		return fmt.Errorf("7z 解压失败: %v: %s", err, truncateText(string(out), 800))
	}
	return nil
}

// packVolumes 用 7z 把 files 列表压成分卷；返回按卷号排序的分卷路径。
func packVolumes(sevenZip, root, outBase string, listFile string, volumeMB, level int) ([]string, error) {
	if volumeMB <= 0 || volumeMB > 95 {
		volumeMB = 95
	}
	if level <= 0 || level > 9 {
		level = 9
	}
	matches, _ := filepath.Glob(outBase + ".7z*")
	for _, m := range matches {
		_ = os.Remove(m)
	}
	args := []string{
		"a", "-t7z",
		fmt.Sprintf("-v%dm", volumeMB),
		fmt.Sprintf("-mx=%d", level),
		"-mmt",
		"-bso0", "-bsp0",
		outBase + ".7z",
		"@" + listFile,
	}
	cmd := newArchiveCommand(sevenZip, args...)
	cmd.Dir = root
	output, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("7z 打包失败: %v: %s", err, truncateText(string(output), 1000))
	}
	volumes, err := filepath.Glob(outBase + ".7z*")
	if err != nil || len(volumes) == 0 {
		return nil, fmt.Errorf("未找到 7z 分卷产物")
	}
	sort.Slice(volumes, func(i, j int) bool { return volumeIndex(volumes[i]) < volumeIndex(volumes[j]) })
	return volumes, nil
}

func volumeIndex(path string) int {
	base := filepath.Base(path)
	idx := strings.LastIndex(base, ".7z.")
	if idx < 0 {
		return 0
	}
	n := 0
	fmt.Sscanf(base[idx+4:], "%d", &n)
	return n
}

func assetPrefix(kind, version string) string {
	return kind + "-" + version
}

// stashManifest 暂存程序根下同名清单文件，打包结束后恢复。
func stashManifest(path string) (func(), error) {
	if !fileExists(path) {
		return func() { _ = os.Remove(path) }, nil
	}
	backup := path + ".bak"
	if err := os.Rename(path, backup); err != nil {
		return nil, fmt.Errorf("暂存同名清单失败: %w", err)
	}
	return func() {
		_ = os.Remove(path)
		_ = os.Rename(backup, path)
	}, nil
}
