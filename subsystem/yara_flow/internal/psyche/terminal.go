package psyche

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// 长驻终端：给她一个"后台跑着、随时能看输出"的进程。
// 只用日志文件收输出，不做交互式 stdin——跑 dev server、看长时间任务足够，
// 也避免管道阻塞和按键协议这些容易出问题的地方。

const (
	termLogDir       = "tmp/terminal"
	termReadMaxLines = 200
	termLogMaxBytes  = 1 << 20
)

type termSession struct {
	id      int
	title   string
	command string
	dir     string
	logPath string
	cmd     *exec.Cmd
	cleanup func()
	started time.Time

	mu      sync.Mutex
	running bool
	exit    string
}

type terminalManager struct {
	mu     sync.Mutex
	nextID int
	terms  map[int]*termSession
}

func newTerminalManager() *terminalManager {
	return &terminalManager{nextID: 1, terms: make(map[int]*termSession)}
}

// open 在沙箱里起一个后台进程，输出写进日志文件，返回会话号。
func (m *terminalManager) open(box *Sandbox, command, dirRel, title string) (int, error) {
	if box == nil {
		return 0, fmt.Errorf("文件生活未启用")
	}
	command = strings.TrimSpace(command)
	if command == "" {
		return 0, fmt.Errorf("没给要跑的命令")
	}
	root, err := box.Resolve(".")
	if err != nil {
		return 0, err
	}
	dir := root
	if strings.TrimSpace(dirRel) != "" {
		p, rerr := box.Resolve(dirRel)
		if rerr != nil {
			return 0, fmt.Errorf("工作目录只能留在办公根目录里：%v", rerr)
		}
		info, serr := os.Stat(p)
		if serr != nil || !info.IsDir() {
			return 0, fmt.Errorf("工作目录不存在：%s", dirRel)
		}
		if !pathWithin(root, CanonicalPath(p)) {
			return 0, fmt.Errorf("工作目录只能是办公根目录里的子目录")
		}
		dir = p
	}
	name, args, err := shellInvocation(command)
	if err != nil {
		return 0, err
	}
	sb, err := prepareShellSandbox(root)
	if err != nil {
		return 0, err
	}
	logDir, derr := box.Resolve(termLogDir)
	if derr != nil {
		return 0, derr
	}
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		return 0, fmt.Errorf("建日志目录失败：%w", err)
	}

	m.mu.Lock()
	id := m.nextID
	m.nextID++
	m.mu.Unlock()

	logPath := filepath.Join(logDir, fmt.Sprintf("%04d-%d.log", id, time.Now().Unix()))
	logFile, lerr := os.Create(logPath)
	if lerr != nil {
		return 0, fmt.Errorf("建日志文件失败：%w", lerr)
	}

	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Env = sb.env
	cmd.SysProcAttr = sb.sys
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		_ = os.Remove(logPath)
		return 0, fmt.Errorf("启动失败：%w", err)
	}

	sess := &termSession{
		id:      id,
		title:   strings.TrimSpace(title),
		command: command,
		dir:     dir,
		logPath: logPath,
		cmd:     cmd,
		cleanup: sb.cleanup,
		started: time.Now(),
		running: true,
	}
	go func() {
		werr := cmd.Wait()
		sess.mu.Lock()
		sess.running = false
		if werr != nil {
			sess.exit = firstLine(werr.Error())
		} else {
			sess.exit = "已退出（0）"
		}
		sess.mu.Unlock()
		_ = logFile.Close()
	}()

	m.mu.Lock()
	m.terms[id] = sess
	m.mu.Unlock()
	return id, nil
}

// read 取会话日志的末尾若干行；进程还在跑的时候也能看到已有输出。
func (m *terminalManager) read(id, maxLines int) (string, error) {
	sess := m.get(id)
	if sess == nil {
		return "", fmt.Errorf("没有这个终端会话：%d", id)
	}
	if maxLines <= 0 || maxLines > termReadMaxLines {
		maxLines = 80
	}
	data, err := os.ReadFile(sess.logPath)
	if err != nil {
		return "", fmt.Errorf("读日志失败：%w", err)
	}
	if len(data) > termLogMaxBytes {
		data = data[len(data)-termLogMaxBytes:]
	}
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	if len(lines) > maxLines {
		lines = lines[len(lines)-maxLines:]
	}
	out := strings.TrimRight(strings.Join(lines, "\n"), "\n")
	if strings.TrimSpace(out) == "" {
		out = "（还没有输出）"
	}
	sess.mu.Lock()
	running, exit := sess.running, sess.exit
	sess.mu.Unlock()
	if running {
		return out + "\n…（还在跑）", nil
	}
	if exit != "" {
		return out + "\n…（" + exit + "）", nil
	}
	return out, nil
}

// list 列出这次任务起过的后台终端。
func (m *terminalManager) list() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.terms) == 0 {
		return "现在没有后台终端"
	}
	var b strings.Builder
	for id := 1; id < m.nextID; id++ {
		sess, ok := m.terms[id]
		if !ok {
			continue
		}
		sess.mu.Lock()
		state := "已退出"
		if sess.running {
			state = "运行中"
		}
		exit := sess.exit
		sess.mu.Unlock()
		line := fmt.Sprintf("#%d %s：%s（%s", id, state, cleanText(sess.command, 60), humanSize(fileSize(sess.logPath)))
		if exit != "" {
			line += "，" + exit
		}
		b.WriteString(line + "）\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

// close 结束一个后台终端（结束整棵进程树），已经退出的只做清理。
func (m *terminalManager) close(id int) error {
	m.mu.Lock()
	sess, ok := m.terms[id]
	if ok {
		delete(m.terms, id)
	}
	m.mu.Unlock()
	if !ok {
		return fmt.Errorf("没有这个终端会话：%d", id)
	}
	sess.mu.Lock()
	running := sess.running
	sess.mu.Unlock()
	if running && sess.cmd != nil && sess.cmd.Process != nil {
		killProcessTree(sess.cmd.Process.Pid)
	}
	if sess.cleanup != nil {
		sess.cleanup()
	}
	return nil
}

// closeAll 收尾时把还活着的终端全部结束，避免任务结束后留下进程。
func (m *terminalManager) closeAll() {
	m.mu.Lock()
	ids := make([]int, 0, len(m.terms))
	for id := range m.terms {
		ids = append(ids, id)
	}
	m.mu.Unlock()
	for _, id := range ids {
		_ = m.close(id)
	}
}

func (m *terminalManager) get(id int) *termSession {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.terms[id]
}

func fileSize(p string) int64 {
	if info, err := os.Stat(p); err == nil {
		return info.Size()
	}
	return 0
}
