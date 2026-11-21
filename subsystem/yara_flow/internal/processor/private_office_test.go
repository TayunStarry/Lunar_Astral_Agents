package processor

import (
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"YaraFlow/internal/config"
	"YaraFlow/internal/psyche"
)

// M1：办公区选择侧与执行侧使用同一套规范化——junction 指向的目录要和真实目录
// 得到同一个结果，白名单比较才不会因为口径不同把合法办公区拒掉。
func TestNormalizeOfficeWorkspaceCanonicalizesJunction(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("junction 只在 Windows 上可用")
	}
	real := t.TempDir()
	link := filepath.Join(t.TempDir(), "office-link")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, real).CombinedOutput(); err != nil {
		t.Skipf("建不了 junction（%v）：%s", err, out)
	}

	want := psyche.CanonicalPath(real)
	bot := &ChatBot{config: &config.Config{}}
	got, err := bot.normalizeOfficeWorkspace(link)
	if err != nil {
		t.Fatalf("junction 办公区应被接受: %v", err)
	}
	if got != want {
		t.Fatalf("办公区应持久化为规范化路径，got %s want %s", got, want)
	}

	// 白名单写真实目录、用户传 junction：两边规范化后应判定为同一个目录。
	bot.config.LocalChat.OfficeWhitelist = []string{real}
	if _, err := bot.normalizeOfficeWorkspace(link); err != nil {
		t.Fatalf("白名单与 junction 指向同一目录时应通过: %v", err)
	}
}
