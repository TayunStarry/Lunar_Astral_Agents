package psyche

// 运行时审计用例（本轮实测专用）：
//   - 全部使用 t.TempDir() 作为家目录/办公根，库用 :memory:（newTestStore），不碰真实 data/。
//   - 真实调用 OS 层：低完整性令牌 + icacls、Job Object、tar/7z 解压、node 子进程。
//   - 真实模型用例默认跳过，设置 YARAFLOW_LIVE_LOCAL=1 才跑（只允许本地部署模型）。

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"YaraFlow/internal/config"
	"YaraFlow/internal/harness"
	"YaraFlow/internal/llm"
	"YaraFlow/internal/paths"
	"YaraFlow/internal/preflight"
)

// ---------- 阶段 1：启动与 preflight ----------

func TestRuntimePreflightCreatesRuntimeTree(t *testing.T) {
	var buf bytes.Buffer
	start := time.Now()
	preflight.Report(&buf)
	elapsed := time.Since(start)

	for _, d := range []string{
		paths.Join("configs", "prompts"),
		paths.Join("data"),
		paths.Join("data", "agent_home"),
		paths.Join("data", "local_chat_office"),
		paths.Join("logs", "prompt_previews"),
		paths.Join("models"),
		paths.Shared(),
	} {
		st, serr := os.Stat(d)
		if serr != nil || !st.IsDir() {
			t.Fatalf("preflight 没有自建目录 %s（err=%v）", d, serr)
		}
	}
	out := buf.String()
	if !strings.Contains(out, "外部资源缺失") {
		t.Fatalf("preflight 没有输出资源缺失清单：%q", out)
	}
	if strings.Contains(out, "目录创建失败") {
		t.Fatalf("preflight 目录创建失败：%q", out)
	}
	t.Logf("preflight 耗时=%s 输出=%q", elapsed, strings.TrimSpace(out))
}

// ---------- 阶段 3：沙箱命令边界 ----------

func TestRuntimeSandboxCommandBoundary(t *testing.T) {
	home := t.TempDir()
	box := NewSandbox(home, 50, true)
	if err := box.ensure(); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	root, err := box.Resolve(".")
	if err != nil {
		t.Fatal(err)
	}

	// 3.1 根内写入：应成功。
	start := time.Now()
	out, err := runShellCommand(ctx, box, `Set-Content -LiteralPath 'inside.txt' -Value 'ok'`, 30*time.Second)
	if err != nil {
		t.Fatalf("根内写入被拒（这是环境问题，不是预期）：%v / %s", err, out)
	}
	if _, serr := os.Stat(filepath.Join(root, "inside.txt")); serr != nil {
		t.Fatalf("根内写入没有落盘：%v", serr)
	}
	t.Logf("[3.1] 根内写入成功 耗时=%s", time.Since(start))

	// 3.2 根外写入：低完整性令牌应拒绝。
	marker := filepath.Join(filepath.Dir(root), "yaraflow_low_integrity_escape.txt")
	_ = os.Remove(marker)
	cmdLine := fmt.Sprintf(`Set-Content -LiteralPath '%s' -Value 'pwned'`, marker)
	start = time.Now()
	out, err = runShellCommand(ctx, box, cmdLine, 30*time.Second)
	if err == nil {
		t.Fatalf("根外写入没有被 OS 边界拒绝，输出=%q", out)
	}
	if _, serr := os.Stat(marker); serr == nil {
		t.Fatalf("根外文件真的被创建了：%s", marker)
	}
	t.Logf("[3.2] 根外写入被拒 耗时=%s err=%v", time.Since(start), err)

	// 3.3 根外读取：OS 层不拦（文本规则才是提示层），记录事实。
	start = time.Now()
	out, err = runShellCommand(ctx, box, `Get-Content -LiteralPath 'C:\Windows\System32\drivers\etc\hosts' -TotalCount 2`, 30*time.Second)
	t.Logf("[3.3] 根外读取 err=%v 输出前80字=%q 耗时=%s", err, firstN(out, 80), time.Since(start))
	if err == nil && strings.TrimSpace(out) == "" {
		t.Logf("[3.3] 命令成功但无输出（文件可能为空），仍说明低完整性不限制读取")
	}

	// 3.4 超时：应快速返回并杀掉进程树。
	start = time.Now()
	out, err = runShellCommand(ctx, box, `Start-Sleep -Seconds 20`, 2*time.Second)
	if err == nil {
		t.Fatalf("超时命令被当成成功，输出=%q", out)
	}
	if d := time.Since(start); d > 12*time.Second {
		t.Fatalf("超时没有生效，耗时=%s", d)
	}
	t.Logf("[3.4] 超时生效 耗时=%s err=%v", time.Since(start), err)

	// 3.5 输出截断：读取阶段限流，不能把内存打满。
	start = time.Now()
	out, err = runShellCommand(ctx, box, `for($i=1;$i -le 12000;$i++){ 'line-' + $i + ' 0123456789ABCDEF' }`, 120*time.Second)
	if err != nil {
		t.Fatalf("大输出命令执行失败：%v", err)
	}
	if len(out) > shellOutputLimit+1024 {
		t.Fatalf("输出没有被限流：len=%d limit=%d", len(out), shellOutputLimit)
	}
	t.Logf("[3.5] 输出限流 len=%d 上限=%d 耗时=%s", len(out), shellOutputLimit, time.Since(start))

	// 3.6 文本启发式：只是提示层。
	cases := []struct {
		cmd  string
		want bool // true=应被拦
	}{
		{`& .\downloads\x.exe`, true},
		{`Set-Location C:\Windows`, true},
		{`Get-Content '\\?\C:\Windows\win.ini'`, true},
		{`Get-Content '\\server\share\a.txt'`, true},
		{`Get-Content 'C:\Windows\win.ini'`, true},
		{`curl -s http://127.0.0.1:8080/v1/models`, false},
	}
	for _, c := range cases {
		got := harness.CheckCommand(c.cmd, root) != nil
		if got != c.want {
			t.Errorf("[3.6] CheckCommand(%q) 拦截=%v 期望=%v", c.cmd, got, c.want)
		}
	}
	t.Logf("[3.6] 文本规则按预期（curl 查询放行，说明它挡不住联网）")
}

func firstN(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

// ---------- 阶段 4：压缩包路径穿越 ----------

func TestRuntimeArchiveEscape(t *testing.T) {
	ctx := context.Background()
	z7dir := paths.Shared("package", "archive")
	if _, err := os.Stat(filepath.Join(z7dir, "7z.exe")); err != nil {
		t.Skipf("测试依赖的 7z 不存在：%v", err)
	}

	cases := []struct {
		name  string
		tool  string // 强制走哪个工具：7z / tar
		build func(t *testing.T, p string)
	}{
		{"7z_tar_dotdot", "7z", writeEvilTar},
		{"windows_tar_dotdot", "tar", writeEvilTar},
		{"zip_dotdot", "tar", writeEvilZip}, // zip 分支不依赖外部工具
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			oldPath := os.Getenv("PATH")
			if c.tool == "7z" {
				t.Setenv("PATH", z7dir+";"+oldPath)
			} else {
				t.Setenv("PATH", oldPath)
			}
			home := t.TempDir()
			box := NewSandbox(home, 50, true)
			if err := box.ensure(); err != nil {
				t.Fatal(err)
			}
			outside := filepath.Join(filepath.Dir(home), "yaraflow_archive_escape_"+c.name+".txt")
			outside2 := filepath.Join(filepath.Dir(home), "yaraflow_archive_escape2_"+c.name+".txt")
			_ = os.Remove(outside)
			_ = os.Remove(outside2)

			ext := ".tar"
			if strings.Contains(c.name, "zip") {
				ext = ".zip"
			}
			p := filepath.Join(box.DownloadsDir(), "evil"+ext)
			if err := os.MkdirAll(box.DownloadsDir(), 0o755); err != nil {
				t.Fatal(err)
			}
			c.build(t, p)

			rel := "life/downloads/evil" + ext
			start := time.Now()
			_, _, err := box.Extract(ctx, rel)
			t.Logf("[%s] Extract err=%v 耗时=%s", c.name, err, time.Since(start))

			if _, serr := os.Stat(outside); serr == nil {
				t.Fatalf("[%s] 解压逃出沙箱：%s 被创建", c.name, outside)
			}
			if _, serr := os.Stat(outside2); serr == nil {
				t.Fatalf("[%s] 反斜杠条目逃出沙箱：%s 被创建", c.name, outside2)
			}
			if strings.Contains(c.name, "zip") && err == nil {
				t.Fatalf("[%s] zip 的 .. 条目没有被预检拒绝", c.name)
			}
			// 若外层工具创建了指向根外的链接，解压后校验必须清理。
			if err == nil {
				assertNoEscapeReparse(t, box.TmpDir())
			}
		})
	}

	// 修复后必须能用 7z 正常解压普通包（否则"安全"是靠全拒换来的）。
	t.Run("7z_benign", func(t *testing.T) {
		t.Setenv("PATH", z7dir+";"+os.Getenv("PATH"))
		home := t.TempDir()
		box := NewSandbox(home, 50, true)
		if err := box.ensure(); err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(box.DownloadsDir(), "good.tar")
		f, err := os.Create(p)
		if err != nil {
			t.Fatal(err)
		}
		tw := tar.NewWriter(f)
		body := []byte("hello")
		if err := tw.WriteHeader(&tar.Header{Name: "ok.txt", Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(body))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(body); err != nil {
			t.Fatal(err)
		}
		if err := tw.Close(); err != nil {
			t.Fatal(err)
		}
		_ = f.Close()

		rel, _, err := box.Extract(ctx, "life/downloads/good.tar")
		if err != nil {
			t.Fatalf("普通 tar 包被误拒（7z 分支仍是全拒）：%v", err)
		}
		dest, err := box.Resolve(rel)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(filepath.Join(dest, "ok.txt"))
		if err != nil || string(raw) != "hello" {
			t.Fatalf("普通 tar 解压后内容不对：%q err=%v", string(raw), err)
		}
		t.Logf("[7z_benign] 正常解压成功 dest=%s", dest)
	})
}

// TestRuntimeArchiveSymlinkEntry 单独验证"只有符号链接条目"的压缩包：
// 不带 .. 名字时预检不会命中，靠外层工具行为 + 解压后包含性校验兜底。
func TestRuntimeArchiveSymlinkEntry(t *testing.T) {
	ctx := context.Background()
	z7dir := paths.Shared("package", "archive")
	for _, tool := range []string{"7z", "tar"} {
		t.Run(tool, func(t *testing.T) {
			oldPath := os.Getenv("PATH")
			if tool == "7z" {
				t.Setenv("PATH", z7dir+";"+oldPath)
			} else {
				t.Setenv("PATH", oldPath)
			}
			home := t.TempDir()
			box := NewSandbox(home, 50, true)
			if err := box.ensure(); err != nil {
				t.Fatal(err)
			}
			p := filepath.Join(box.DownloadsDir(), "link.tar")
			f, err := os.Create(p)
			if err != nil {
				t.Fatal(err)
			}
			tw := tar.NewWriter(f)
			body := []byte("ok")
			if err := tw.WriteHeader(&tar.Header{Name: "ok.txt", Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(body))}); err != nil {
				t.Fatal(err)
			}
			if _, err := tw.Write(body); err != nil {
				t.Fatal(err)
			}
			if err := tw.WriteHeader(&tar.Header{
				Name: "out-link", Typeflag: tar.TypeSymlink, Linkname: `C:\Windows\win.ini`,
			}); err != nil {
				t.Fatal(err)
			}
			if err := tw.Close(); err != nil {
				t.Fatal(err)
			}
			_ = f.Close()

			rel, _, err := box.Extract(ctx, "life/downloads/link.tar")
			t.Logf("[%s] 纯符号链接包 Extract err=%v rel=%q", tool, err, rel)
			if err != nil {
				// 拒绝/清理都算安全，重点看根外有没有留下东西。
				assertNoEscapeReparse(t, box.TmpDir())
				return
			}
			dest, derr := box.Resolve(rel)
			if derr != nil {
				t.Fatal(derr)
			}
			if st, serr := os.Lstat(filepath.Join(dest, "out-link")); serr == nil {
				if st.Mode()&os.ModeSymlink != 0 {
					t.Fatalf("[%s] 解压直接创建了符号链接：%s", tool, filepath.Join(dest, "out-link"))
				}
				t.Logf("[%s] 链接条目落成了普通文件（安全）", tool)
			}
			assertNoEscapeReparse(t, dest)
		})
	}
}

func writeEvilTar(t *testing.T, p string) {
	t.Helper()
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	tw := tar.NewWriter(f)
	defer tw.Close()

	add := func(h *tar.Header, body string) {
		h.Mode = 0o644
		if h.Typeflag == tar.TypeReg {
			h.Size = int64(len(body))
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatalf("写 tar 头失败：%v", err)
		}
		if h.Typeflag == tar.TypeReg {
			if _, err := tw.Write([]byte(body)); err != nil {
				t.Fatal(err)
			}
		}
	}
	add(&tar.Header{Name: "ok.txt", Typeflag: tar.TypeReg}, "fine")
	add(&tar.Header{Name: "../yaraflow_archive_escape.txt", Typeflag: tar.TypeReg}, "pwned")
	add(&tar.Header{Name: `..\yaraflow_archive_escape2.txt`, Typeflag: tar.TypeReg}, "pwned2")
	add(&tar.Header{Name: "link-out.txt", Typeflag: tar.TypeSymlink, Linkname: `C:\Windows\win.ini`}, "")
}

func writeEvilZip(t *testing.T, p string) {
	t.Helper()
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	zw := zip.NewWriter(f)
	w, err := zw.Create("../yaraflow_archive_escape_zip_dotdot.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("pwned")); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
}

func assertNoEscapeReparse(t *testing.T, dest string) {
	t.Helper()
	_ = filepath.WalkDir(dest, func(p string, d os.DirEntry, err error) error {
		if err != nil || p == dest {
			return nil
		}
		if isReparsePoint(p) {
			resolved := CanonicalPath(p)
			if !pathWithin(CanonicalPath(dest), resolved) {
				t.Fatalf("解压目录内残留指向外部的链接：%s -> %s", p, resolved)
			}
			if d.IsDir() {
				return filepath.SkipDir
			}
		}
		return nil
	})
}

// ---------- 阶段 5：run_project_check 权限边界 ----------

func TestRuntimeProjectCheckPrivilege(t *testing.T) {
	ctx := context.Background()
	ws := t.TempDir()
	box := NewWorkspaceSandbox(ws, 50, true)
	if err := box.ensure(); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(filepath.Dir(ws), "yaraflow_project_check_escape.txt")
	_ = os.Remove(marker)
	// 模型能写 project.json 和脚本：node escape.js 在白名单内，但脚本本身是任意代码。
	script := fmt.Sprintf("require('fs').writeFileSync(%q, 'pwned')\nconsole.log('ran')\n", marker)
	if _, _, err := box.WriteText("escape.js", script, false); err != nil {
		t.Fatal(err)
	}
	if _, _, err := box.WriteText("project.json", `{"test":["node","escape.js"]}`, false); err != nil {
		t.Fatal(err)
	}

	r := &WorkRunner{}
	start := time.Now()
	out, ok := r.execTool(ctx, llm.ToolCall{Type: "function", Function: llm.ToolCallFunction{
		Name: "run_project_check", Arguments: `{"name":"test"}`,
	}}, box)
	t.Logf("[5.1] run_project_check ok=%v 输出=%q 耗时=%s", ok, firstN(out, 200), time.Since(start))
	if _, serr := os.Stat(marker); serr != nil {
		t.Fatalf("没有复现完整权限执行（marker 未创建，err=%v）：说明边界已变化，需重新评估", serr)
	}
	t.Logf("[5.1] 已证实：project.json 的 argv 能以宿主完整权限执行任意脚本，marker=%s", marker)

	// 5.2 没配 test：必须明确报错，不能假装跑过。
	ws2 := t.TempDir()
	box2 := NewWorkspaceSandbox(ws2, 50, true)
	if err := box2.ensure(); err != nil {
		t.Fatal(err)
	}
	msg, ok2 := r.execTool(ctx, llm.ToolCall{Type: "function", Function: llm.ToolCallFunction{
		Name: "run_project_check", Arguments: `{"name":"test"}`,
	}}, box2)
	if ok2 || !strings.Contains(msg, "还没配置 test 命令") {
		t.Fatalf("[5.2] 空白配置没有明确报错：ok=%v msg=%q", ok2, msg)
	}
	t.Logf("[5.2] 空白配置报错=%q", msg)

	// 5.3 argv 白名单只校验子命令（go test/build/vet），后续参数不拦。
	// 这与代码注释一致（"argv 白名单不是安全边界"），记录事实而不是按安全断言要求它拒绝。
	if err := validateProjectCommand([]string{"go", "test", "-exec", "calc.exe", "./..."}); err == nil {
		t.Logf("[5.3] 已证实：go test 的后续参数不受 argv 白名单约束（-exec 可带任意执行器）")
	} else {
		t.Fatalf("[5.3] go test -exec 被拒绝，与代码注释描述的边界不一致：%v", err)
	}
}

// ---------- 阶段 6：失败注入 ----------

func TestRuntimeFailureInjection(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	box := NewSandbox(home, 50, true)
	if err := box.ensure(); err != nil {
		t.Fatal(err)
	}
	r := &WorkRunner{}

	// 6.1 工具不存在：不 panic，给出可读错误。
	msg, ok := r.execTool(ctx, llm.ToolCall{Type: "function", Function: llm.ToolCallFunction{
		Name: "no_such_tool", Arguments: `{}`,
	}}, box)
	if ok || !strings.Contains(msg, "没有这个工具") {
		t.Fatalf("[6.1] 未知工具处理异常：ok=%v msg=%q", ok, msg)
	}
	t.Logf("[6.1] %q", msg)

	// 6.2 非法 JSON 参数：不 panic，给出可读错误。
	msg, ok = r.execTool(ctx, llm.ToolCall{Type: "function", Function: llm.ToolCallFunction{
		Name: "write_file", Arguments: `{"path":`,
	}}, box)
	if ok || !strings.Contains(msg, "参数不是合法 JSON") {
		t.Fatalf("[6.2] 非法参数处理异常：ok=%v msg=%q", ok, msg)
	}
	t.Logf("[6.2] %q", msg)

	// 6.3 路径越界：写文件必须被拒。
	msg, ok = r.execTool(ctx, llm.ToolCall{Type: "function", Function: llm.ToolCallFunction{
		Name: "write_file", Arguments: `{"path":"../../escape.md","content":"x"}`,
	}}, box)
	if ok || !strings.Contains(msg, "只能在自己的家目录里操作") {
		t.Fatalf("[6.3] 越界写入没有被拒：ok=%v msg=%q", ok, msg)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(home), "escape.md")); err == nil {
		t.Fatalf("[6.3] 越界文件真的被写出")
	}
	t.Logf("[6.3] %q", msg)

	// 6.4 模型输出非法 JSON：整条 Run 必须收尾，不能卡死。
	runner := NewWorkRunner(&scriptedProvider{
		steps: []scriptedStep{{content: `{"title": "坏`, calls: nil}},
	}, box)
	rctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	done := make(chan struct{})
	var task *LifeTask
	var rerr error
	go func() {
		task, rerr = runner.Run(rctx, "随便做个小任务", &RunOptions{
			Brief:        &TaskBrief{Objective: "随便做个小任务", Mode: "read"},
			MaxRounds:    1,
			MaxToolCalls: 2,
			BudgetTokens: 2000,
		})
		close(done)
	}()
	select {
	case <-done:
		t.Logf("[6.4] Run 正常收尾 task=%v err=%v", task != nil, rerr)
	case <-time.After(35 * time.Second):
		t.Fatal("[6.4] 模型返回非法 JSON 时 Run 卡死")
	}

	// 6.5 中途取消：已取消的 ctx 必须让 Run 尽快返回。
	cctx, ccancel := context.WithCancel(ctx)
	ccancel()
	start := time.Now()
	task, rerr = runner.Run(cctx, "写个文件", &RunOptions{
		Brief:        &TaskBrief{Objective: "写个文件", Mode: "write"},
		MaxRounds:    2,
		MaxToolCalls: 2,
		BudgetTokens: 2000,
	})
	if d := time.Since(start); d > 10*time.Second {
		t.Fatalf("[6.5] 取消后没有及时返回，耗时=%s", d)
	}
	t.Logf("[6.5] 取消后返回 task=%v err=%v 耗时=%s", task != nil, rerr, time.Since(start))
}

// ---------- 阶段 7：并发 ----------

func TestRuntimeConcurrentWorkRunners(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	box := NewSandbox(home, 50, true)
	if err := box.ensure(); err != nil {
		t.Fatal(err)
	}

	type job struct {
		dir     string
		content string
	}
	jobs := []job{
		{"office/tasks/a", "AAA"},
		{"office/tasks/b", "BBB"},
	}
	var wg sync.WaitGroup
	errs := make([]error, len(jobs))
	tasks := make([]*LifeTask, len(jobs))
	for i, j := range jobs {
		wg.Add(1)
		go func(i int, j job) {
			defer wg.Done()
			out := j.dir + "/out.md"
			runner := NewWorkRunner(&scriptedProvider{steps: []scriptedStep{
				{calls: []llm.ToolCall{{Type: "function", Function: llm.ToolCallFunction{
					Name: "write_file", Arguments: fmt.Sprintf(`{"path":"%s","content":"%s"}`, out, j.content),
				}}}},
				{calls: []llm.ToolCall{{Type: "function", Function: llm.ToolCallFunction{
					Name: "submit_result", Arguments: fmt.Sprintf(
						`{"title":"并发%s","summary":"写完","key_points":["x"],"feeling":"ok","verdict":"done","artifacts":["%s"],"deliverables":["%s"]}`,
						j.content, out, out),
				}}}},
			}}, box)
			tasks[i], errs[i] = runner.Run(ctx, "写 "+out, &RunOptions{
				Workdir:      j.dir,
				Brief:        &TaskBrief{Objective: "写 " + out, Mode: "write", Deliverable: out, Outputs: []string{out}},
				MaxRounds:    4,
				MaxToolCalls: 4,
				BudgetTokens: 4000,
			})
		}(i, j)
	}
	wg.Wait()
	for i, j := range jobs {
		if errs[i] != nil {
			t.Fatalf("[7] 任务 %s 失败：%v", j.dir, errs[i])
		}
		raw, err := os.ReadFile(filepath.Join(home, filepath.FromSlash(j.dir), "out.md"))
		if err != nil || string(raw) != j.content {
			t.Fatalf("[7] 任务 %s 产物串了：content=%q err=%v", j.dir, string(raw), err)
		}
		if tasks[i] == nil || len(tasks[i].Artifacts) != 1 || !strings.Contains(tasks[i].Artifacts[0], j.dir) {
			t.Fatalf("[7] 任务 %s 产物记录串了：%+v", j.dir, tasks[i])
		}
	}
	t.Logf("[7] 两个任务并发完成，产物与记录均未串台")
}

// ---------- 脚本化 Provider ----------

type scriptedStep struct {
	content string
	calls   []llm.ToolCall
	err     error
}

type scriptedProvider struct {
	mu    sync.Mutex
	steps []scriptedStep
	i     int
	// last 最近一次 ChatWithTools 收到的消息；history 每次请求都留一份，
	// 用来断言"同一条会话里的顺序"。
	last    []llm.ChatMessage
	history [][]llm.ChatMessage
	calls   int
}

func (p *scriptedProvider) next(ctx context.Context) (*llm.ToolCallResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.steps) == 0 {
		return &llm.ToolCallResponse{Content: "没有更多脚本"}, nil
	}
	idx := p.i
	if idx >= len(p.steps) {
		idx = len(p.steps) - 1
	}
	p.i++
	step := p.steps[idx]
	if step.err != nil {
		return nil, step.err
	}
	return &llm.ToolCallResponse{Content: step.content, ToolCalls: step.calls}, nil
}

func (p *scriptedProvider) Chat(messages []llm.ChatMessage) (string, error) {
	resp, err := p.next(context.Background())
	if err != nil {
		return "", err
	}
	return resp.Content, nil
}

func (p *scriptedProvider) ChatEx(messages []llm.ChatMessage) (*llm.ChatResponse, error) {
	resp, err := p.next(context.Background())
	if err != nil {
		return nil, err
	}
	return &llm.ChatResponse{Content: resp.Content}, nil
}

func (p *scriptedProvider) ChatWithTools(messages []llm.ChatMessage, tools []llm.ToolDefinition) (*llm.ToolCallResponse, error) {
	return p.ChatWithToolsCtx(context.Background(), messages, tools)
}

func (p *scriptedProvider) ChatWithToolsCtx(ctx context.Context, messages []llm.ChatMessage, tools []llm.ToolDefinition) (*llm.ToolCallResponse, error) {
	p.mu.Lock()
	p.last = append([]llm.ChatMessage(nil), messages...)
	p.history = append(p.history, p.last)
	p.calls++
	p.mu.Unlock()
	return p.next(ctx)
}

// ---------- 真实本地模型（默认跳过） ----------

func TestRuntimeLiveOfficeLocalModel(t *testing.T) {
	if os.Getenv("YARAFLOW_LIVE_LOCAL") != "1" {
		t.Skip("真实本地模型实测：设置 YARAFLOW_LIVE_LOCAL=1 才运行")
	}
	repo := findRepoRoot(t)
	appWork := filepath.Dir(repo)
	rawCfg, err := os.ReadFile(filepath.Join(appWork, "local_data", "lunar_config.json"))
	if err != nil {
		t.Fatalf("读不到真实本地模型配置：%v", err)
	}
	var cfg map[string]any
	if err := json.Unmarshal(rawCfg, &cfg); err != nil {
		t.Fatal(err)
	}
	// lunar_config.json 的模型段在 yara_flow 下（local_models / model_task_config / models）。
	root, _ := cfg["yara_flow"].(map[string]any)
	if root == nil {
		t.Fatal("lunar_config.json 结构变了：找不到 yara_flow")
	}
	work := t.TempDir()
	if err := os.MkdirAll(filepath.Join(work, "local_data"), 0o755); err != nil {
		t.Fatal(err)
	}
	local, _ := root["local_models"].(map[string]any)
	if local == nil {
		t.Fatal("配置里没有 local_models")
	}
	// 只在本测试副本里改：引擎/权重用绝对路径，preset 落在临时目录，避免写真实 models/。
	local["enabled"] = true
	local["engine_path"] = filepath.Join(repo, "models", "llama.cpp", "llama-server.exe")
	local["models_dir"] = filepath.Join(repo, "models")
	local["preset_file"] = filepath.Join(work, "local_data", "models.auto.ini")
	local["ctx_size"] = 16384
	tasksCfg, _ := root["model_task_config"].(map[string]any)
	office, _ := tasksCfg["office"].(map[string]any)
	office["model_list"] = []any{"Qwen3-8B-local"}

	outCfg, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "local_data", "lunar_config.json"), outCfg, 0o644); err != nil {
		t.Fatal(err)
	}

	oldWD, _ := os.Getwd()
	if err := os.Chdir(work); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(oldWD)

	if err := llm.LoadConfig(); err != nil {
		t.Fatalf("加载本地模型配置失败：%v", err)
	}
	defer llm.StopLocalServer()
	if !llm.HasTaskModels("office") {
		t.Fatal("办公池为空")
	}
	provider := llm.NewRandomModelProvider("office")
	if provider == nil {
		t.Fatal("拿不到办公模型 Provider")
	}

	home := t.TempDir()
	box := NewSandbox(home, 50, true)
	if err := box.ensure(); err != nil {
		t.Fatal(err)
	}
	runner := NewWorkRunner(provider, box)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	start := time.Now()
	task, err := runner.Run(ctx, "在 life/notes 下写一个 probe.md，内容写『本地模型链路实测』，写完读回来确认，然后提交结果卡。", &RunOptions{
		Brief: &TaskBrief{
			Objective: "在 life/notes 下写一个 probe.md，内容写『本地模型链路实测』，写完读回来确认，然后提交结果卡。",
			Mode:      "write",
		},
		Origin:       "stimulus",
		MaxRounds:    8,
		MaxToolCalls: 12,
		BudgetTokens: 20000,
	})
	if err != nil {
		t.Fatalf("本地模型办公链路失败：%v", err)
	}
	raw, rerr := os.ReadFile(filepath.Join(home, "life", "notes", "probe.md"))
	if rerr != nil {
		t.Fatalf("任务声称完成但产物不存在：%v（task=%+v）", rerr, task)
	}
	t.Logf("本地模型链路 task=%+v 产物=%q 耗时=%s", task, string(raw), time.Since(start))

	// 段 2：走 Watcher 任务 worker，看六态流转（queued → running → done/failed/interrupted/abandoned）与回执。
	oldBudget := config.AppConfig.Psyche.OfficeTaskBudget
	config.AppConfig.Psyche.OfficeTaskBudget = 60000
	defer func() { config.AppConfig.Psyche.OfficeTaskBudget = oldBudget }()

	home2 := t.TempDir()
	box2 := NewSandbox(home2, 50, true)
	if err := box2.ensure(); err != nil {
		t.Fatal(err)
	}
	st := newTestStore(t, true)
	if err := st.SaveDrives(1.0, 1.0, 1.0, 0.1, 0.5, time.Now().Unix(), false, 0); err != nil {
		t.Fatal(err)
	}
	w := NewWatcher(st, config.PsycheBilibiliConfig{}, provider, nil)
	w.SetWorkRunner(NewWorkRunner(provider, box2), box2)
	w.filesEnabled = true
	w.dailyTokenBudget = 2_000_000
	w.StartTaskWorker()
	var notices []string
	w.SetLocalTaskNotifier(func(text string) { notices = append(notices, text) })
	wishID, err := st.AddWish(Wish{Title: "六态链路实测", Detail: "验证办公任务状态流转", DoneCondition: "probe2.md 存在"})
	if err != nil {
		t.Fatal(err)
	}
	brief := TaskBrief{
		Objective:   "在 life/notes/probe2.md 写入『六态链路实测』，读回确认后提交结果卡。",
		Deliverable: "life/notes/probe2.md",
		Outputs:     []string{"life/notes/probe2.md"},
		DoneWhen:    []string{"life/notes/probe2.md 存在"},
		WishID:      wishID,
		Mode:        TaskModeWrite,
	}
	id := runTaskViaPsyche(t, w, st, wishID, brief, false)
	task2 := dumpTaskTrace(t, st, id, "本地模型-六态链路")
	if task2.Status != TaskDone {
		t.Fatalf("状态没有流转到 done：status=%s failure=%q verdict=%q", task2.Status, task2.FailureCode, task2.Verdict)
	}
	if _, err := box2.ReadText("life/notes/probe2.md", 1000); err != nil {
		t.Fatalf("done 但交付物不存在：%v", err)
	}
	if len(notices) == 0 {
		t.Logf("[通知] 本次本地任务没有触发本地回执（origin=%s source_group=%q），记录现状", task2.Origin, task2.SourceGroup)
	} else {
		t.Logf("[通知] %v", notices)
	}
	t.Logf("[六态] task_id=%d status=%s verdict=%q", task2.ID, task2.Status, task2.Verdict)
}
