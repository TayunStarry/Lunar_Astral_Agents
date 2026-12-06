package runtime

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// repoRoot 从测试文件位置向上解析仓库根。
//
// 判据是仓库根的固定标记（local_data/config/models.yaml + subsystem），不依赖
// 本文件在仓库里的目录层数：模块位置变动时这里不需要跟着改。
//
// 同包用例会把工作目录切到仓库根（models.yaml 里是相对路径），
// 因此后续用例不能再依赖相对 cwd 的 filepath.Abs 计算根目录。
func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("定位测试文件失败")
	}
	dir := filepath.Dir(file)
	for i := 0; i < 8; i++ {
		if isRepoRoot(dir) {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	t.Fatalf("从 %s 向上未找到仓库根（应含 local_data/config/models.yaml 与 subsystem）", file)
	return ""
}

// isRepoRoot 判断 dir 是否为仓库根。
func isRepoRoot(dir string) bool {
	if _, err := os.Stat(filepath.Join(dir, "local_data", "config", "models.yaml")); err != nil {
		return false
	}
	if _, err := os.Stat(filepath.Join(dir, "subsystem")); err != nil {
		return false
	}
	return true
}
