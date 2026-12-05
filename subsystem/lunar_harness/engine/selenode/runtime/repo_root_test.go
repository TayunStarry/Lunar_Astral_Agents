package runtime

import (
	"path/filepath"
	stdruntime "runtime"
	"testing"
)

// repoRoot 从测试文件位置解析仓库根。
//
// 同包用例会把工作目录切到仓库根（models.yaml 里是相对路径），
// 因此后续用例不能再依赖相对 cwd 的 filepath.Abs 计算根目录。
func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := stdruntime.Caller(0)
	if !ok {
		t.Fatal("定位测试文件失败")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "../../../../.."))
}
