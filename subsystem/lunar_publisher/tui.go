package main

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

var (
	pAccent = lipgloss.Color("#7DCFFF")
	pMuted  = lipgloss.Color("#565F89")
	pText   = lipgloss.Color("#C0CAF5")
	pOK     = lipgloss.Color("#9ECE6A")
	pWarn   = lipgloss.Color("#E0AF68")
	pErr    = lipgloss.Color("#F7768E")
	pSel    = lipgloss.Color("#1F2335")

	pTitle   = lipgloss.NewStyle().Bold(true).Foreground(pAccent)
	pMutedS  = lipgloss.NewStyle().Foreground(pMuted)
	pTextS   = lipgloss.NewStyle().Foreground(pText)
	pOKS     = lipgloss.NewStyle().Foreground(pOK)
	pWarnS   = lipgloss.NewStyle().Foreground(pWarn)
	pErrS    = lipgloss.NewStyle().Foreground(pErr)
	pSelS    = lipgloss.NewStyle().Background(pSel).Foreground(pAccent).Bold(true)
	pAccentS = lipgloss.NewStyle().Foreground(pAccent)
	pBox     = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(pMuted).Padding(1, 2)
)

var pubFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

type action struct {
	Kind  string
	Title string
	Desc  string
}

var pubActions = []action{
	{"update", "更新包", "APK + 主程序 + 引擎 DLL（排除 CUDA 三件）+ 文档"},
	{"engine", "引擎包", "仅引擎目录 DLL（包含 CUDA 三件）"},
	{"patch", "补丁包", "仅主程序可执行文件"},
	{"model", "模型包", "仅模型目录（仅本地/网盘）"},
	{"full", "整合包", "EXE + 模型 + 引擎 + 文档 + 扩展包（仅本地/网盘）"},
	{"diff", "差分包", "相对最近整合包新增或变更的 EXE / 引擎 / 模型"},
}

type pubTickMsg struct{}
type pubProgressMsg struct {
	phase string
	pct   int
	msg   string
}
type pubBuildDoneMsg struct {
	result *BuildResult
	err    error
}
type pubUploadDoneMsg struct {
	res *UploadResult
	err error
}

type pubModel struct {
	cfg           *PublisherConfig
	root          string
	cursor        int
	version       string
	editVersion   bool
	confirm       bool
	building      bool
	uploading     bool
	phase         string
	pct           int
	detailMsg     string
	last          *BuildResult
	lastUpload    *UploadResult
	askUpload     bool
	status        string
	problem       string
	width, height int
	frame         int
	spinFrame     int
	ch            chan tea.Msg
	chKind        string
}

func newPublisherModel(cfg *PublisherConfig, root string) pubModel {
	m := pubModel{cfg: cfg, root: root, version: suggestVersion(root, cfg.channel())}
	m.status = "就绪"
	if tokenPresent(cfg) {
		m.status = "已检测到发布令牌（未校验）"
	} else {
		m.status = "未配置发布令牌：只生成本地包"
	}
	return m
}

func (m pubModel) Init() tea.Cmd { return pubTickCmd() }

func pubTickCmd() tea.Cmd {
	return tea.Tick(250*time.Millisecond, func(time.Time) tea.Msg { return pubTickMsg{} })
}

func (m pubModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case pubTickMsg:
		m.spinFrame = (m.spinFrame + 1) % len(pubFrames)
		if m.building || m.uploading {
			return m, pubTickCmd()
		}
		return m, nil
	case pubProgressMsg:
		m.phase, m.pct, m.detailMsg = msg.phase, msg.pct, msg.msg
		return m, waitPub(m.ch)
	case pubBuildDoneMsg:
		m.building = false
		if msg.err != nil {
			m.problem = msg.err.Error()
			m.status = "构建失败：" + shortErr(msg.err)
			logf("[ERROR] 构建失败: %v", msg.err)
			return m, nil
		}
		m.last = msg.result
		m.status = fmt.Sprintf("构建完成 · %s · %s · %d 卷", msg.result.Version, humanBytes(msg.result.Bytes), len(msg.result.Volumes))
		m.pct = 100
		m.phase = "完成"
		m.detailMsg = "产物已落盘"
		if reason := localOnlyReason(m.cfg, msg.result); reason != "" {
			m.status = "构建完成，仅本地交付：" + reason
			return m, nil
		}
		if !tokenPresent(m.cfg) {
			m.status = "构建完成，未配置令牌：仅本地"
			return m, nil
		}
		if shouldAutoUpload(m.cfg, msg.result.Kind) {
			m.status = "构建完成，检测到令牌，自动上传…"
			return m.startUpload(msg.result)
		}
		m.askUpload = true
		m.status = "构建完成 · 是否上传到 Gitee？"
	case pubUploadDoneMsg:
		m.uploading = false
		if msg.err != nil {
			m.problem = msg.err.Error()
			m.status = "上传失败，本地包已保留：" + shortErr(msg.err)
			logf("[ERROR] 上传失败: %v", msg.err)
			return m, nil
		}
		m.lastUpload = msg.res
		m.status = "上传完成：" + msg.res.ReleaseURL
		m.pct = 100
		m.phase = "上传完成"
	case tea.KeyMsg:
		if m.building || m.uploading {
			if msg.String() == "ctrl+c" {
				return m, tea.Quit
			}
			return m, nil
		}
		if m.editVersion {
			return m.handleVersionEdit(msg)
		}
		if m.askUpload {
			switch strings.ToLower(msg.String()) {
			case "y", "enter":
				m.askUpload = false
				return m.startUpload(m.last)
			case "n", "esc":
				m.askUpload = false
				m.status = "已跳过上传，本地包保留"
			}
			return m, nil
		}
		switch msg.String() {
		case "ctrl+c", "q":
			return m, tea.Quit
		case "esc":
			m.confirm = false
			m.askUpload = false
		case "up", "k":
			if m.cursor > 0 {
				m.cursor--
			}
		case "down", "j":
			if m.cursor < len(pubActions)-1 {
				m.cursor++
			}
		case "v":
			m.editVersion = true
			m.status = "编辑版本 tag，Enter 确认"
		case "c":
			m.cycleChannel()
		case "o":
			m.openOutput()
		case "enter":
			if m.confirm {
				m.confirm = false
				return m.startBuild()
			}
			m.confirm = true
		case "b":
			m.confirm = true
		}
	}
	return m, nil
}

func (m pubModel) handleVersionEdit(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.editVersion = false
		m.status = "已取消版本编辑"
	case "enter":
		m.editVersion = false
		if m.version == "" {
			m.version = suggestVersion(m.root, m.cfg.channel())
		}
		m.status = "版本已设为 " + m.version
	case "backspace":
		if len(m.version) > 0 {
			m.version = m.version[:len(m.version)-1]
		}
	default:
		if len(msg.Runes) > 0 {
			for _, r := range msg.Runes {
				if r >= 0x20 && r != 0x7f {
					m.version += string(r)
				}
			}
		}
	}
	return m, nil
}

func (m *pubModel) cycleChannel() {
	idx := 0
	for i := range m.cfg.Channels {
		if m.cfg.Channels[i].ID == m.cfg.Channel {
			idx = i
		}
	}
	idx = (idx + 1) % len(m.cfg.Channels)
	m.cfg.Channel = m.cfg.Channels[idx].ID
	m.version = suggestVersion(m.root, m.cfg.channel())
	m.status = "通道切换为 " + m.cfg.channel().Name + " · 版本建议 " + m.version
}

func (m *pubModel) openOutput() {
	dir := packagesRoot(m.root)
	if m.last != nil {
		dir = filepath.Join(m.root, filepath.FromSlash(m.last.OutputDir))
	}
	if err := exec.Command("explorer", dir).Start(); err != nil {
		m.status = "打开目录失败：" + err.Error()
	}
}

func (m pubModel) startBuild() (tea.Model, tea.Cmd) {
	act := pubActions[m.cursor]
	m.building = true
	m.problem = ""
	m.pct = 0
	m.phase = "准备"
	m.detailMsg = "正在枚举文件"
	m.ch = make(chan tea.Msg, 300)
	ch := m.ch
	kind, version, base := act.Kind, m.version, ""
	if kind == "diff" {
		if b := latestLedgerBuild(m.root, "full"); b != nil {
			base = ""
		} else {
			base = ""
		}
	}
	go func() {
		defer close(ch)
		result, err := buildOne(m.root, m.cfg, kind, version, base, func(p Progress) {
			ch <- pubProgressMsg{phase: p.Phase, pct: p.Percent, msg: p.Message}
		})
		ch <- pubBuildDoneMsg{result: result, err: err}
	}()
	return m, waitPub(ch)
}

func (m pubModel) startUpload(result *BuildResult) (tea.Model, tea.Cmd) {
	m.uploading = true
	m.askUpload = false
	m.pct = 0
	m.phase = "上传"
	m.ch = make(chan tea.Msg, 300)
	ch := m.ch
	cfg, root := m.cfg, m.root
	go func() {
		defer close(ch)
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Hour)
		defer cancel()
		up, err := uploadOne(ctx, root, cfg, result, func(p Progress) {
			ch <- pubProgressMsg{phase: p.Phase, pct: p.Percent, msg: p.Message}
			if p.Detail != "" {
				ch <- pubProgressMsg{phase: p.Phase, pct: p.Percent, msg: p.Detail}
			}
		})
		ch <- pubUploadDoneMsg{res: up, err: err}
	}()
	return m, waitPub(ch)
}

func waitPub(ch chan tea.Msg) tea.Cmd {
	return func() tea.Msg {
		msg, ok := <-ch
		if !ok {
			return nil
		}
		return msg
	}
}

func (m pubModel) View() string {
	if m.width == 0 {
		return "正在初始化终端…"
	}
	var b strings.Builder
	head := pTitle.Render("星月智能 · 发布中心")
	status := pMutedS.Render("通道 ") + pOKS.Render(m.cfg.channel().Name)
	if tokenPresent(m.cfg) {
		status += "  " + pMutedS.Render("令牌 ") + pOKS.Render("已配置")
	} else {
		status += "  " + pMutedS.Render("令牌 ") + pWarnS.Render("未配置")
	}
	gap := m.width - lipgloss.Width(head) - lipgloss.Width(status) - 2
	if gap < 1 {
		gap = 1
	}
	b.WriteString(head)
	b.WriteString(strings.Repeat(" ", gap))
	b.WriteString(status)
	b.WriteString("\n")
	b.WriteString(pMutedS.Render(strings.Repeat("─", max(20, m.width-1))))
	b.WriteString("\n")

	b.WriteString("  ")
	b.WriteString(pMutedS.Render("版本 "))
	b.WriteString(pTextS.Render(m.version))
	if m.editVersion {
		b.WriteString(pAccentS.Render("▏"))
		b.WriteString(pMutedS.Render("  输入中…"))
	}
	b.WriteString("    ")
	b.WriteString(pMutedS.Render("产物目录 "))
	b.WriteString(pTextS.Render(".publish/packages"))
	b.WriteString("\n\n")

	for i, a := range pubActions {
		mark := "  "
		if i == m.cursor {
			mark = "▶ "
		}
		line := fmt.Sprintf("%s%d %-8s %s", mark, i+1, a.Title, a.Desc)
		if i == m.cursor {
			b.WriteString(pSelS.Render(padRight2(line, min(96, m.width-1))))
			b.WriteString("\n")
		} else {
			b.WriteString(pTextS.Render(line))
			b.WriteString("\n")
		}
		if a.Kind == "diff" {
			if lb := latestLedgerBuild(m.root, "full"); lb != nil {
				b.WriteString("   ")
				b.WriteString(pMutedS.Render("基准整合包 " + lb.Version + "（本地账本）"))
				b.WriteString("\n")
			} else {
				b.WriteString("   ")
				b.WriteString(pWarnS.Render("尚无整合包构建记录，差分包会失败"))
				b.WriteString("\n")
			}
		}
	}

	b.WriteString("\n")
	b.WriteString(pMutedS.Render(strings.Repeat("─", max(20, m.width-1))))
	b.WriteString("\n")
	if m.building || m.uploading {
		width := max(12, min(50, m.width-10))
		fill := width * m.pct / 100
		bar := "[" + strings.Repeat("█", fill) + strings.Repeat("░", width-fill) + "]"
		b.WriteString("  ")
		b.WriteString(pAccentS.Render(pubFrames[m.spinFrame]))
		b.WriteString(" ")
		b.WriteString(pAccentS.Render(m.phase))
		b.WriteString(" ")
		b.WriteString(bar)
		b.WriteString(fmt.Sprintf(" %3d%%\n", m.pct))
		b.WriteString("  ")
		b.WriteString(pMutedS.Render(truncateText(m.detailMsg, max(20, m.width-4))))
		b.WriteString("\n")
	} else {
		b.WriteString(pMutedS.Render("↑↓ 选择   Enter 构建   v 改版本   c 切通道   o 打开产物   q 退出"))
		b.WriteString("\n")
	}
	if m.last != nil {
		b.WriteString("  ")
		b.WriteString(pMutedS.Render("最近构建 "))
		b.WriteString(pTextS.Render(m.last.Kind + " " + m.last.Version))
		b.WriteString(pMutedS.Render(" · "))
		b.WriteString(pTextS.Render(filepath.Join(m.root, filepath.FromSlash(m.last.OutputDir))))
		b.WriteString("  ")
		b.WriteString(storageBadge(m.last.Storage))
		b.WriteString("\n")
	}
	if m.lastUpload != nil {
		b.WriteString("  ")
		b.WriteString(pMutedS.Render("上传 "))
		b.WriteString(pOKS.Render(m.lastUpload.ReleaseURL))
		b.WriteString("\n")
	}
	if m.status != "" {
		b.WriteString("  ")
		b.WriteString(pMutedS.Render("› "))
		b.WriteString(pTextS.Render(truncateText(m.status, max(20, m.width-4))))
		b.WriteString("\n")
	}
	if m.problem != "" {
		b.WriteString("  ")
		b.WriteString(pErrS.Render(truncateText(m.problem, max(20, m.width-4))))
		b.WriteString("\n")
	}

	if m.confirm {
		b.WriteString("\n")
		b.WriteString(m.confirmView())
	}
	if m.askUpload {
		b.WriteString("\n")
		b.WriteString(m.askUploadView())
	}
	return b.String()
}

func storageBadge(s string) string {
	if s == "gitee" {
		return pOKS.Render("[已上传]")
	}
	return pWarnS.Render("[仅本地]")
}

func (m pubModel) confirmView() string {
	act := pubActions[m.cursor]
	policy := "构建后按策略决定是否上传"
	if m.cfg.isLocalOnly(act.Kind) {
		policy = "仅本地交付（请上传网盘）"
	} else if act.Kind == "update" && tokenPresent(m.cfg) {
		policy = "构建后检测令牌，自动上传更新包"
	} else if tokenPresent(m.cfg) {
		policy = "构建完成后询问是否上传"
	} else {
		policy = "未配置令牌，仅本地"
	}
	lines := []string{
		pTitle.Render("构建 " + act.Title + " ？"),
		"",
		"版本    " + m.version,
		"范围    " + act.Desc,
		"策略    " + policy,
		"",
		pMutedS.Render("Enter 开始    Esc 取消"),
	}
	return pBox.Render(strings.Join(lines, "\n"))
}

func (m pubModel) askUploadView() string {
	lines := []string{
		pTitle.Render("上传 " + m.last.Kind + " " + m.last.Version + " ？"),
		"",
		"大小    " + humanBytes(m.last.Bytes),
		"文件    " + fmt.Sprintf("%d 个 · %d 个分卷", m.last.Files, len(m.last.Volumes)),
		"",
		pMutedS.Render("y / Enter 上传    n / Esc 仅本地"),
	}
	return pBox.Render(strings.Join(lines, "\n"))
}

func padRight2(s string, n int) string {
	w := lipgloss.Width(s)
	if w >= n {
		return s
	}
	return s + strings.Repeat(" ", n-w)
}

func shortErr(err error) string {
	if err == nil {
		return ""
	}
	s := strings.TrimSpace(err.Error())
	if len(s) > 150 {
		s = s[:150] + "…"
	}
	return s
}
