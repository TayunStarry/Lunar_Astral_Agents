package asciipath

// path.go 给外部程序准备 ASCII 输入别名与输出暂存路径。
//
// 只处理「路径交给外部程序」这一场景：名字由路径的 crc32 派生，稳定可复现，
// 不依赖任何词典，也不改写最终落盘的中文路径。

import (
	"fmt"
	"hash/crc32"
	"os"
	"path/filepath"
)

// IsASCII 判断路径是否只含 ASCII 字符。
func IsASCII(text string) bool {
	for _, r := range text {
		if r > 0x7f {
			return false
		}
	}
	return true
}

// HashTag 返回文本的 8 位十六进制 crc32，作为派生 ASCII 名字的稳定后缀。
func HashTag(text string) string {
	return fmt.Sprintf("%08x", crc32.ChecksumIEEE([]byte(text)))
}

// AliasFile 为外部程序准备 ASCII 输入路径。
//
// 已是 ASCII 或路径为空时原样返回；含中文时在 AliasDir 下建立指向原文件的
// 硬链接（跨卷失败退软链接，目录只能软链接），返回别名路径。
func AliasFile(localDir, path string) (string, error) {
	if path == "" || IsASCII(path) {
		return path, nil
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return "", err
	}
	dir := filepath.Join(localDir, AliasDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	alias := filepath.Join(dir, "alias-"+HashTag(abs)+filepath.Ext(abs))
	if _, statErr := os.Stat(alias); statErr == nil {
		return alias, nil
	}
	_ = os.Remove(alias)
	if info.IsDir() {
		if err := os.Symlink(abs, alias); err != nil {
			return "", err
		}
		return alias, nil
	}
	if err := os.Link(abs, alias); err == nil {
		return alias, nil
	}
	if err := os.Symlink(abs, alias); err != nil {
		return "", err
	}
	return alias, nil
}

// Cleanup 清空别名与暂存目录，返回清理掉的条目数与首个错误。
//
// 两个目录都只存放「单次外部程序调用」的中间物：别名按路径 crc32 稳定派生、
// 需要时随时重建，暂存件在 commit 时已被搬走。启动时整体清空，既回收硬链接
// 残留（源文件删除后别名仍占着同一份内容），也清掉异常中断留下的半成品。
// 清空必须在任何外部程序调用之前完成，否则可能删掉正在使用的别名。
func Cleanup(localDir string) (int, error) {
	removed := 0
	var firstErr error
	for _, rel := range []string{AliasDir, OutputDir} {
		dir := filepath.Join(localDir, rel)
		entries, err := os.ReadDir(dir)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		for _, entry := range entries {
			if err := os.RemoveAll(filepath.Join(dir, entry.Name())); err != nil {
				if firstErr == nil {
					firstErr = err
				}
				continue
			}
			removed++
		}
	}
	return removed, firstErr
}

// OutputPath 为外部程序准备 ASCII 输出落点。
//
// 已是 ASCII 时原样返回且 commit 为空操作；含中文时返回 OutputDir 下的暂存路径，
// 外部程序成功写完后由 commit 把产物搬回最终路径。
func OutputPath(localDir, final string) (string, func() error, error) {
	noop := func() error { return nil }
	if final == "" || IsASCII(final) {
		return final, noop, nil
	}
	dir := filepath.Join(localDir, OutputDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", nil, err
	}
	abs, err := filepath.Abs(final)
	if err != nil {
		return "", nil, err
	}
	stage := filepath.Join(dir, "out-"+HashTag(abs)+filepath.Ext(abs))
	commit := func() error {
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			return err
		}
		return os.Rename(stage, abs)
	}
	return stage, commit, nil
}
