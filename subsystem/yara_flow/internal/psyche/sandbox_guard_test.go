package psyche

import (
	"archive/zip"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// makeJunction 用 mklink /J 建目录 junction；平台不支持或权限不足时跳过。
func makeJunction(t *testing.T, link, target string) {
	t.Helper()
	if runtime.GOOS != "windows" {
		t.Skip("junction 只在 Windows 上可用")
	}
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
		t.Skipf("建不了 junction（%v）：%s", err, out)
	}
}

// S1：根内的 junction 指向根外时，写 link/new/x.md 必须被拒绝，且不能真的落盘。
func TestResolveRejectsJunctionEscape(t *testing.T) {
	home := t.TempDir()
	outside := t.TempDir()
	box := NewSandbox(home, 10, true)
	link := filepath.Join(home, "link")
	makeJunction(t, link, outside)

	if _, err := box.Resolve("link/new/x.md"); err == nil {
		t.Fatal("经 junction 越界的路径必须被拒绝")
	}
	if _, _, err := box.WriteText("link/new/x.md", "x", false); err == nil {
		t.Fatal("经 junction 越界的写入必须被拒绝")
	}
	if _, err := os.Stat(filepath.Join(outside, "new", "x.md")); err == nil {
		t.Fatal("越界写入不应落到根外")
	}
}

// M1：办公区本身是 junction 时，选择/执行两侧都用规范化后的根，读写照常可用。
func TestWorkspaceSandboxJunctionRootCanonicalized(t *testing.T) {
	real := t.TempDir()
	root := filepath.Join(t.TempDir(), "office-link")
	makeJunction(t, root, real)

	box := NewWorkspaceSandbox(root, 10, true)
	if box.home != CanonicalPath(real) {
		t.Fatalf("沙箱根应规范化为 junction 的真实目标，got %s want %s", box.home, CanonicalPath(real))
	}
	if _, err := box.Resolve("notes/a.md"); err != nil {
		t.Fatalf("junction 办公区内的路径应可用: %v", err)
	}
	if _, _, err := box.WriteText("a.md", "ok", false); err != nil {
		t.Fatalf("junction 办公区内写入应可用: %v", err)
	}
	if _, err := os.Stat(filepath.Join(real, "a.md")); err != nil {
		t.Fatalf("写入应落在真实目标目录: %v", err)
	}
}

// L3/M2：输出在读取阶段就限流，不会因为一条命令刷屏把内存打满。
func TestBoundedOutputLimitsMemory(t *testing.T) {
	out := newBoundedOutput(1000)
	chunk := []byte(strings.Repeat("x", 1024))
	for i := 0; i < 512; i++ {
		if _, err := out.Write(chunk); err != nil {
			t.Fatal(err)
		}
	}
	text := out.String()
	if len(text) > 2000 {
		t.Fatalf("限流后的输出仍过大：%d 字节", len(text))
	}
	if !strings.Contains(text, "省略") {
		t.Fatal("超过上限时应提示中间已省略")
	}
}

// M2：超时必须结束子进程，不能一直等到命令自己结束。
func TestRunCommandTimeoutKillsTree(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("用 ping 验证 Windows 进程树终止")
	}
	if _, err := exec.LookPath("ping"); err != nil {
		t.Skip("机器上没有 ping")
	}
	start := time.Now()
	_, err := runCommand(context.Background(), 500*time.Millisecond, t.TempDir(), "ping", "-n", "20", "127.0.0.1")
	if err == nil {
		t.Fatal("超时命令应返回错误")
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("超时后没有及时结束：%v", elapsed)
	}
}

// L2：zip slip 条目（../ 越界）必须在解压前被拒绝。
func TestExtractRejectsZipSlipEntry(t *testing.T) {
	home := t.TempDir()
	box := NewSandbox(home, 10, true)
	dir := box.DownloadsDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	zipPath := filepath.Join(dir, "slip.zip")
	f, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	w, err := zw.Create("../escaped.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("x")); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	_, _, err = box.Extract(context.Background(), dirLifeDownloads+"/slip.zip")
	if err == nil {
		t.Fatal("越界条目应被拒绝")
	}
	if !strings.Contains(err.Error(), "越界") {
		t.Fatalf("错误应说明越界：%v", err)
	}
	if _, serr := os.Stat(filepath.Join(home, "escaped.txt")); serr == nil {
		t.Fatal("不应解压到家目录")
	}
}

// L1：硬链接可能指向根外内容，搜索时不应把它的内容读进结果。
func TestSearchTextSkipsHardLink(t *testing.T) {
	base := t.TempDir()
	home := filepath.Join(base, "home")
	outside := filepath.Join(base, "outside")
	for _, d := range []string{home, outside} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	secret := filepath.Join(outside, "secret.md")
	if err := os.WriteFile(secret, []byte("TOPSECRET-CONTENT"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(secret, filepath.Join(home, "linked.md")); err != nil {
		t.Skipf("建不了硬链接：%v", err)
	}

	box := NewSandbox(home, 10, true)
	got, err := box.SearchText(".", "TOPSECRET", 10)
	if err != nil {
		t.Fatal(err)
	}
	// 命中时结果会带上这一行内容；"没找到包含「TOPSECRET」的文字"本身不含 CONTENT。
	if strings.Contains(got, "TOPSECRET-CONTENT") {
		t.Fatalf("搜索不应读到硬链接指向的根外内容：%s", got)
	}
}

// M3：内网/回环地址与非法协议必须被拒绝。
func TestPublicURLRejectsPrivateTargets(t *testing.T) {
	for _, u := range []string{
		"http://127.0.0.1/x", "http://10.0.0.8/x", "http://192.168.1.1/x",
		"http://[::1]/x", "http://localhost/x", "http://169.254.1.1/x",
		"http://100.64.0.1/x", "ftp://example.com/x",
	} {
		if isPublicHTTPURL(u) {
			t.Fatalf("应拒绝：%s", u)
		}
	}
	if !isPublicHTTPURL("http://93.184.216.34/x") {
		t.Fatal("公网地址应允许")
	}
}

// M2：宿主环境里的密钥不能透给模型写的命令。
func TestSandboxEnvDropsSecrets(t *testing.T) {
	t.Setenv("YARAFLOW_TEST_SECRET", "s3cr3t")
	env := strings.Join(sandboxEnvWith(nil), "\n")
	if strings.Contains(env, "YARAFLOW_TEST_SECRET") {
		t.Fatal("密钥类环境变量不应被继承")
	}
	if !strings.Contains(env, "PATH=") {
		t.Fatal("PATH 应保留，否则工具链找不到")
	}
}
