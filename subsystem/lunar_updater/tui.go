package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

var spinFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

type tickMsg struct{}

var (
	colAccent = lipgloss.Color("#7DCFFF")
	colMuted  = lipgloss.Color("#565F89")
	colText   = lipgloss.Color("#C0CAF5")
	colOK     = lipgloss.Color("#9ECE6A")
	colWarn   = lipgloss.Color("#E0AF68")
	colErr    = lipgloss.Color("#F7768E")
	colSel    = lipgloss.Color("#1F2335")

	styleTitle  = lipgloss.NewStyle().Bold(true).Foreground(colAccent)
	styleMuted  = lipgloss.NewStyle().Foreground(colMuted)
	styleText   = lipgloss.NewStyle().Foreground(colText)
	styleOK     = lipgloss.NewStyle().Foreground(colOK)
	styleWarn   = lipgloss.NewStyle().Foreground(colWarn)
	styleErr    = lipgloss.NewStyle().Foreground(colErr)
	styleTabOn  = lipgloss.NewStyle().Bold(true).Foreground(colAccent).Padding(0, 1)
	styleTabOff = lipgloss.NewStyle().Foreground(colMuted).Padding(0, 1)
	styleSel    = lipgloss.NewStyle().Background(colSel).Foreground(colAccent).Bold(true)
	styleBar    = lipgloss.NewStyle().Foreground(colAccent)
	styleBox    = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(colMuted).Padding(1, 2)
)

type releasesMsg struct {
	rels []*UpdateRelease
	err  error
	at   time.Time
}

type installProgressMsg struct {
	phase string
	pct   int
	msg   string
}

type installDoneMsg struct {
	state *State
	err   error
}

type model struct {
	cfg      *ReleaseConfig
	root     string
	channel  *ChannelConfig
	rows     []Row
	releases []*UpdateRelease
	cursor   int
	tab      int
	loading  bool
	since    time.Time
	problem  string
	current  string
	status   string
	width    int
	height   int

	help    bool
	detail  bool
	confirm bool

	installCh  chan tea.Msg
	installing bool
	installed  bool
	instPhase  string
	instPct    int
	instMsg    string
	instErr    string

	spinFrame int
}

func newModel(cfg *ReleaseConfig, root string) model {
	m := model{cfg: cfg, root: root, channel: cfg.effectiveChannel(), loading: true}
	if rels, at, err := loadReleaseCache(root, m.channel.ID); err == nil && len(rels) > 0 {
		m.releases = rels
		m.since = at
		m.loading = false
	}
	m.current = currentVersion(root)
	m.refreshRows()
	return m
}

func styleAccent() lipgloss.Style { return lipgloss.NewStyle().Foreground(colAccent) }

func (m *model) refreshRows() {
	m.rows = nil
	for _, rel := range m.releases {
		if rel.Index == nil {
			m.rows = append(m.rows, Row{Release: rel})
			continue
		}
		for i := range rel.Index.Packages {
			pkg := &rel.Index.Packages[i]
			if pkg.Kind != "update" {
				continue
			}
			m.rows = append(m.rows, Row{Release: rel, Package: pkg})
		}
	}
	if m.cursor >= len(m.rows) {
		m.cursor = max(0, len(m.rows)-1)
	}
}

func (m model) latest() *Row {
	for i := range m.rows {
		if m.rows[i].Package != nil && m.rows[i].Release != nil && m.rows[i].Release.Valid {
			return &m.rows[i]
		}
	}
	return nil
}

func (m model) currentRow() *Row {
	for i := range m.rows {
		if m.rows[i].Release != nil && m.rows[i].Release.Valid && CompareTagNatural(m.rows[i].Release.Index.Version, m.current) == 0 {
			return &m.rows[i]
		}
	}
	return nil
}

func (m model) Init() tea.Cmd {
	return tea.Batch(fetchCmd(m.cfg, m.channel), tickCmd())
}

func tickCmd() tea.Cmd {
	return tea.Tick(300*time.Millisecond, func(time.Time) tea.Msg { return tickMsg{} })
}

func fetchCmd(cfg *ReleaseConfig, ch *ChannelConfig) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		rels, err := fetchReleases(ctx, cfg, ch)
		return releasesMsg{rels: rels, err: err, at: time.Now()}
	}
}

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case tickMsg:
		m.spinFrame = (m.spinFrame + 1) % len(spinFrames)
		if m.installing || m.loading {
			return m, tickCmd()
		}
		return m, nil
	case releasesMsg:
		m.loading = false
		m.since = msg.at
		if msg.err != nil {
			m.problem = msg.err.Error()
			m.status = "刷新失败：" + shortErr(msg.err)
			break
		}
		m.problem = ""
		m.releases = msg.rels
		m.refreshRows()
		saveReleaseCache(m.root, m.channel.ID, msg.rels)
		m.status = fmt.Sprintf("已刷新 · %s · %d 个发布", msg.at.Format("15:04:05"), len(msg.rels))
	case installProgressMsg:
		m.instPhase, m.instPct, m.instMsg = msg.phase, msg.pct, msg.msg
		return m, waitInstall(m.installCh)
	case installDoneMsg:
		m.installing = false
		if msg.err != nil {
			m.instErr = msg.err.Error()
			m.status = "安装失败：" + shortErr(msg.err)
			logf("[ERROR] 安装失败: %v", msg.err)
			break
		}
		m.current = currentVersion(m.root)
		m.status = "安装完成 · 关闭更新器后将启动主程序"
		m.installed = true
		m.instPct = 100
		m.instPhase = "完成"
		m.instMsg = "全部文件已提交"
		logf("[INFO] 安装完成，当前版本 %s", m.current)
	case tea.KeyMsg:
		if m.installing {
			if msg.String() == "ctrl+c" {
				return m, tea.Quit
			}
			return m, nil
		}
		switch msg.String() {
		case "ctrl+c", "q":
			return m, tea.Quit
		case "?":
			m.help = !m.help
		case "esc":
			if m.confirm {
				m.confirm = false
			} else if m.detail {
				m.detail = false
			} else if m.help {
				m.help = false
			}
		case "tab":
			m.tab = (m.tab + 1) % 2
		case "1":
			m.tab = 0
		case "2":
			m.tab = 1
		case "left", "[", "shift+tab":
			m.switchChannel(-1)
			return m, fetchCmd(m.cfg, m.channel)
		case "right", "]":
			m.switchChannel(1)
			return m, fetchCmd(m.cfg, m.channel)
		case "up", "k":
			if m.cursor > 0 {
				m.cursor--
			}
		case "down", "j":
			if m.cursor < len(m.rows)-1 {
				m.cursor++
			}
		case "home", "g":
			m.cursor = 0
		case "end", "G":
			m.cursor = max(0, len(m.rows)-1)
		case "r":
			m.loading = true
			m.status = "正在刷新…"
			return m, fetchCmd(m.cfg, m.channel)
		case "d":
			if len(m.rows) > 0 {
				m.detail = !m.detail
			}
		case "enter":
			if m.confirm {
				m.confirm = false
				return m.startInstall()
			}
			if len(m.rows) == 0 {
				break
			}
			row := m.rows[m.cursor]
			if row.Package == nil || row.Release == nil || !row.Release.Valid {
				m.status = "该发布不可安装：" + rowProblem(row)
				break
			}
			m.confirm = true
		}
	}
	return m, nil
}

func (m *model) switchChannel(delta int) {
	idx := 0
	for i := range m.cfg.Channels {
		if m.cfg.Channels[i].ID == m.channel.ID {
			idx = i
		}
	}
	idx = (idx + delta + len(m.cfg.Channels)) % len(m.cfg.Channels)
	m.channel = &m.cfg.Channels[idx]
	m.cfg.Channel = m.channel.ID
	if err := persistChannel(m.root, m.channel.ID); err != nil {
		logf("[WARN] 保存通道选择失败: %v", err)
	}
	m.releases = nil
	m.rows = nil
	m.cursor = 0
	m.loading = true
	m.status = "已切换到" + m.channel.Name + "，正在刷新…"
	m.problem = ""
}

func (m model) startInstall() (tea.Model, tea.Cmd) {
	row := m.rows[m.cursor]
	m.installing = true
	m.detail = false
	m.instErr = ""
	m.instPct = 0
	m.instPhase = "准备"
	m.instMsg = "正在准备下载"
	m.installCh = make(chan tea.Msg, 200)
	cfg, root, rel, pkg := m.cfg, m.root, row.Release, row.Package
	ch := m.installCh
	go func() {
		defer close(ch)
		ctx, cancel := context.WithTimeout(context.Background(), time.Duration(cfg.DownloadTimeoutSecs)*time.Second)
		defer cancel()
		_, err := installPackage(ctx, cfg, root, rel, pkg,
			func(p Progress) {
				ch <- installProgressMsg{phase: phaseLabel(p.Phase), pct: p.Percent, msg: p.Message}
			},
			func(t TransferProgress) {
				ch <- installProgressMsg{phase: "下载", pct: t.Percent, msg: t.Message}
			})
		if err != nil {
			ch <- installDoneMsg{err: err}
			return
		}
		st, _ := readState(root)
		ch <- installDoneMsg{state: st}
	}()
	return m, waitInstall(ch)
}

func waitInstall(ch chan tea.Msg) tea.Cmd {
	return func() tea.Msg {
		msg, ok := <-ch
		if !ok {
			return nil
		}
		return msg
	}
}

func phaseLabel(p string) string {
	switch p {
	case "download":
		return "下载"
	case "extract":
		return "解压"
	case "verify_manifest":
		return "校验"
	case "prepared":
		return "备份"
	case "backup":
		return "备份"
	case "applying":
		return "写入"
	case "committed":
		return "完成"
	case "rolling_back":
		return "回滚"
	case "rolled_back":
		return "已回滚"
	}
	return p
}

func shortErr(err error) string {
	if err == nil {
		return ""
	}
	s := strings.TrimSpace(err.Error())
	if len(s) > 120 {
		s = s[:120] + "…"
	}
	return s
}

func rowProblem(r Row) string {
	if r.Release != nil && r.Release.Problem != "" {
		return r.Release.Problem
	}
	return "缺少 update 包"
}

func (m model) View() string {
	if m.width == 0 {
		return "正在初始化终端…"
	}
	var b strings.Builder
	header := styleTitle.Render("星月智能 · 更新中心")
	chanText := styleMuted.Render("通道 ") + styleOK.Render(m.channel.Name)
	gap := m.width - lipgloss.Width(header) - lipgloss.Width(chanText) - 2
	if gap < 1 {
		gap = 1
	}
	b.WriteString(header)
	b.WriteString(strings.Repeat(" ", gap))
	b.WriteString(chanText)
	b.WriteString("\n")
	b.WriteString(styleMuted.Render(strings.Repeat("─", max(10, m.width-1))))
	b.WriteString("\n")

	b.WriteString(styleMuted.Render("当前版本 "))
	b.WriteString(styleText.Render(orDash(m.current)))
	if latest := m.latest(); latest != nil {
		b.WriteString("    ")
		b.WriteString(styleMuted.Render("最新 "))
		b.WriteString(styleOK.Render(latest.Release.Index.Version))
		if rel := VersionRelation(m.current, latest.Release.Index.Version); rel != "" {
			b.WriteString("  ")
			b.WriteString(styleMuted.Render("(" + relationLabel(rel) + ")"))
		}
	}
	b.WriteString("\n\n")

	b.WriteString(m.tabs())
	b.WriteString("\n\n")
	switch m.tab {
	case 1:
		b.WriteString(m.versionView())
	default:
		b.WriteString(m.packagesView())
	}

	b.WriteString("\n")
	b.WriteString(styleMuted.Render(strings.Repeat("─", max(10, m.width-1))))
	b.WriteString("\n")
	if m.installing {
		b.WriteString(m.installView())
	} else {
		b.WriteString(styleMuted.Render("↑↓ 选择   Enter 安装   d 详情   r 刷新   ←/→ 切换通道   Tab 切换页   ? 帮助   q 退出"))
		b.WriteString("\n")
	}
	if m.status != "" {
		b.WriteString(styleMuted.Render("› "))
		b.WriteString(styleText.Render(truncateText(m.status, max(20, m.width-4))))
		b.WriteString("\n")
	}
	if m.help {
		b.WriteString("\n")
		b.WriteString(m.helpView())
	}
	if m.detail {
		b.WriteString("\n")
		b.WriteString(m.detailView())
	}
	if m.confirm {
		b.WriteString("\n")
		b.WriteString(m.confirmView())
	}
	return b.String()
}

func (m model) tabs() string {
	on, off := styleTabOn, styleTabOff
	if m.tab == 0 {
		return on.Render("● 更新包") + off.Render("○ 版本信息")
	}
	return off.Render("○ 更新包") + on.Render("● 版本信息")
}

func orDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "未知（主程序尚未写入版本信标）"
	}
	return s
}

func (m model) packagesView() string {
	if m.loading && len(m.rows) == 0 {
		return "  " + styleAccent().Render(spinFrames[m.spinFrame]) + styleMuted.Render(" 正在读取发布列表…") + "\n"
	}
	if len(m.rows) == 0 {
		msg := "  当前通道没有可安装的 update 包\n"
		if m.problem != "" {
			msg += "  " + styleErr.Render(truncateText(m.problem, max(20, m.width-4))) + "\n"
		}
		return msg
	}
	var b strings.Builder
	b.WriteString(styleMuted.Render(fmt.Sprintf("  %-2s %-8s %-18s %-9s %10s  %s", "", "状态", "版本", "类型", "大小", "发布时间")))
	b.WriteString("\n")
	visible := m.height - 12
	if visible < 3 {
		visible = 3
	}
	start := 0
	if m.cursor >= visible {
		start = m.cursor - visible + 1
	}
	for i := start; i < len(m.rows) && i < start+visible; i++ {
		r := m.rows[i]
		mark := "  "
		if i == m.cursor {
			mark = "▶ "
		}
		line := fmt.Sprintf("%s%-8s %-18s %-9s %10s  %s", mark, statusLabel(r, m.current), versionOf(r), kindOf(r), sizeOf(r), timeOf(r))
		if i == m.cursor {
			b.WriteString(styleSel.Render(padRight(line, min(m.width-1, 96))))
			b.WriteString("\n")
		} else {
			b.WriteString(styleText.Render(line))
			b.WriteString("\n")
		}
		if r.Release != nil && !r.Release.Valid {
			b.WriteString("   ")
			b.WriteString(styleWarn.Render(truncateText(rowProblem(r), max(20, m.width-8))))
			b.WriteString("\n")
		}
	}
	if len(m.rows) > visible {
		b.WriteString(styleMuted.Render(fmt.Sprintf("  … 共 %d 项，当前 %d/%d", len(m.rows), m.cursor+1, len(m.rows))))
		b.WriteString("\n")
	}
	return b.String()
}

func statusLabel(r Row, current string) string {
	if r.Release == nil || !r.Release.Valid {
		return "不可用"
	}
	if r.Release.Index == nil {
		return "无索引"
	}
	switch VersionRelation(current, r.Release.Index.Version) {
	case relationNewer:
		return "可升级"
	case relationSame:
		return "重装"
	case relationOlder:
		return "降级"
	}
	return "未知"
}

func versionOf(r Row) string {
	if r.Release != nil && r.Release.Index != nil {
		return r.Release.Index.Version
	}
	if r.Release != nil {
		return r.Release.Tag
	}
	return "-"
}

func kindOf(r Row) string {
	if r.Package != nil {
		return r.Package.Kind
	}
	return "-"
}

func sizeOf(r Row) string {
	if r.Package != nil && r.Package.Bytes > 0 {
		return humanBytes(r.Package.Bytes)
	}
	return "-"
}

func timeOf(r Row) string {
	if r.Release != nil && !r.Release.CreatedAt.IsZero() {
		return r.Release.CreatedAt.Format("01-02 15:04")
	}
	return "-"
}

func (m model) versionView() string {
	var b strings.Builder
	rows := [][2]string{
		{"当前版本", orDash(m.current)},
		{"更新通道", m.channel.Name + "（" + m.channel.ID + "）"},
	}
	if latest := m.latest(); latest != nil {
		rows = append(rows,
			[2]string{"最新版本", latest.Release.Index.Version},
			[2]string{"版本关系", statusLabel(*latest, m.current)},
			[2]string{"应用版本", orDash(latest.Release.Index.AppVersion)},
			[2]string{"发布时间", latest.Release.CreatedAt.Format("2006-01-02 15:04")},
			[2]string{"包体积", humanBytes(latest.Package.Bytes) + fmt.Sprintf("（%d 个文件）", latest.Package.Files)},
		)
	} else {
		rows = append(rows, [2]string{"最新版本", "当前通道暂无可用更新包"})
	}
	for _, r := range rows {
		b.WriteString("  ")
		b.WriteString(styleMuted.Render(padRight(r[0], 10)))
		b.WriteString(styleText.Render(r[1]))
		b.WriteString("\n")
	}
	if latest := m.latest(); latest != nil && latest.Release.Body != "" {
		b.WriteString("\n  ")
		b.WriteString(styleMuted.Render("变更说明"))
		b.WriteString("\n")
		for _, line := range wrapText(latest.Release.Body, max(20, m.width-6)) {
			b.WriteString("  ")
			b.WriteString(styleText.Render(line))
			b.WriteString("\n")
		}
	}
	if m.problem != "" {
		b.WriteString("\n  ")
		b.WriteString(styleErr.Render(m.problem))
		b.WriteString("\n")
	}
	return b.String()
}

func (m model) installView() string {
	width := max(20, min(60, m.width-8))
	bar := renderBar(width, m.instPct)
	phase := m.instPhase
	if phase == "" {
		phase = "准备"
	}
	line := "  " + styleAccent().Render(phase) + "  " + styleBar.Render(bar) + fmt.Sprintf(" %3d%%", m.instPct)
	if m.instMsg != "" {
		line += "\n  " + styleMuted.Render(truncateText(m.instMsg, max(20, m.width-6)))
	}
	if m.instErr != "" {
		line += "\n  " + styleErr.Render(truncateText(m.instErr, max(20, m.width-6)))
	}
	return line + "\n"
}

func renderBar(width, pct int) string {
	if width < 10 {
		width = 10
	}
	fill := width * pct / 100
	return "[" + strings.Repeat("█", fill) + strings.Repeat("░", width-fill) + "]"
}

func (m model) helpView() string {
	lines := []string{
		"↑ / ↓      在更新包列表中选择",
		"Enter      安装当前选中的更新包（会再次确认）",
		"d          查看选中包的详情",
		"r          重新读取发布列表",
		"← / →      切换更新通道（stable / beta / dev）",
		"Tab / 1 / 2 切换「更新包」与「版本信息」页",
		"q          退出更新器",
		"",
		"安装前更新器已请求主程序退出；安装期间请勿启动主程序。",
		"日志：" + logFilePath,
	}
	return styleBox.Render(strings.Join(lines, "\n"))
}

func (m model) detailView() string {
	if len(m.rows) == 0 {
		return ""
	}
	r := m.rows[m.cursor]
	var lines []string
	lines = append(lines, styleTitle.Render("更新包详情"))
	if r.Release != nil {
		lines = append(lines, "版本      "+versionOf(r))
		lines = append(lines, "Tag       "+r.Release.Tag)
		lines = append(lines, "通道      "+func() string {
			if r.Release.Index != nil {
				return r.Release.Index.Channel
			}
			return "-"
		}())
		lines = append(lines, "发布时间  "+r.Release.CreatedAt.Format("2006-01-02 15:04"))
	}
	if r.Package != nil {
		lines = append(lines, fmt.Sprintf("文件      %d 个 · %s", r.Package.Files, humanBytes(r.Package.Bytes)))
		lines = append(lines, fmt.Sprintf("分卷      %d 个", len(r.Package.Volumes)))
		if r.Package.BaseVersion != "" {
			lines = append(lines, "基准版本  "+r.Package.BaseVersion)
		}
		var names []string
		for _, v := range r.Package.Volumes {
			names = append(names, fmt.Sprintf("%s (%s)", v.Name, humanBytes(v.Size)))
		}
		lines = append(lines, "附件      "+strings.Join(names, "、"))
	}
	if r.Release != nil && r.Release.Body != "" {
		lines = append(lines, "", styleMuted.Render("发布说明"))
		lines = append(lines, wrapText(r.Release.Body, max(20, min(90, m.width-10)))...)
	}
	if r.Release != nil && !r.Release.Valid {
		lines = append(lines, "", styleWarn.Render(rowProblem(r)))
	}
	return styleBox.Render(strings.Join(lines, "\n"))
}

func (m model) confirmView() string {
	if len(m.rows) == 0 {
		return ""
	}
	r := m.rows[m.cursor]
	target := versionOf(r)
	rel := ""
	if r.Release != nil && r.Release.Index != nil {
		rel = VersionRelation(m.current, r.Release.Index.Version)
	}
	title := "确认安装 " + target + " ？"
	if rel == relationOlder {
		title = "确认降级到 " + target + " ？"
	}
	lines := []string{
		styleTitle.Render(title),
		"",
		"当前版本  " + orDash(m.current),
		"目标版本  " + target,
		"包体积    " + sizeOf(r),
		"",
		styleMuted.Render("安装期间会备份旧文件；失败会自动回滚。"),
		styleMuted.Render("Enter 确认    Esc 取消"),
	}
	return styleBox.Render(strings.Join(lines, "\n"))
}

func padRight(s string, n int) string {
	w := lipgloss.Width(s)
	if w >= n {
		return s
	}
	return s + strings.Repeat(" ", n-w)
}

func wrapText(s string, width int) []string {
	var out []string
	for _, raw := range strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
		line := []rune(strings.TrimRight(raw, " "))
		if len(line) == 0 {
			out = append(out, "")
			continue
		}
		for len(line) > width {
			cut := width
			for cut > width/2 && line[cut-1] == ' ' {
				cut--
			}
			out = append(out, string(line[:cut]))
			line = line[cut:]
			for len(line) > 0 && line[0] == ' ' {
				line = line[1:]
			}
		}
		out = append(out, string(line))
	}
	return out
}

func persistChannel(root, id string) error {
	data, err := os.ReadFile(updaterConfigPath(root))
	if err != nil {
		return err
	}
	text := string(data)
	lines := strings.Split(text, "\n")
	found := false
	for i, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "channel:") {
			lines[i] = "channel: " + id
			found = true
			break
		}
	}
	if !found {
		lines = append([]string{"channel: " + id}, lines...)
	}
	return writeFileAtomic(updaterConfigPath(root), []byte(strings.Join(lines, "\n")), 0o644)
}
