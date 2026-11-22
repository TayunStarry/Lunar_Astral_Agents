package main

// ==== 更新器 TUI：自适应单屏渲染 ====
//
// 布局按终端宽度分两档：
//   - 宽屏（≥96 列）：左「操作」/ 右「运行状态 + 任务」/ 底部整宽「日志」；
//   - 窄屏：操作、任务、日志自上而下堆叠。
// 面板统一圆角边框，焦点面板用品牌紫描边；每行宽度恒等于终端可用列宽，
// 中文与框线按显示列宽计算，避免右侧边框错位。

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
)

const (
	// uiWideWidth 进入双栏布局的最小可用列宽
	uiWideWidth = 96
	// uiHeaderRows 标题区固定行数：品牌 / 通道 / 主程序 / 空行
	uiHeaderRows = 4
)

// View 单屏渲染入口
func (m *uiModel) View() string {
	width := maxInt(20, m.width-1)

	if m.width < uiFrameMinWidth || m.height < uiFrameMinHeight {
		lines := m.headerLines(width)
		lines = append(lines, m.shortLine(width), m.footerLine(width))
		return m.render(lines, width)
	}

	bodyH := maxInt(3, m.height-uiHeaderRows-1)
	lines := m.headerLines(width)

	switch {
	case m.showHelp:
		lines = append(lines, m.helpPanel(width, bodyH)...)
	case m.pickerOpen:
		lines = append(lines, m.pickerPanel(width, bodyH)...)
	case m.layout().wide:
		lines = append(lines, m.wideBody(width, bodyH)...)
	default:
		lines = append(lines, m.narrowBody(width, bodyH)...)
	}

	lines = append(lines, m.footerLine(width))
	return m.render(lines, width)
}

// render 统一裁剪到终端宽度与高度
func (m *uiModel) render(lines []string, width int) string {
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		out = append(out, truncTo(line, width))
	}
	return strings.Join(fitLines(out, m.height), "\n")
}

// uiLayout 当前终端尺寸下的分区高度（含面板边框）
type uiLayout struct {
	wide    bool
	opsH    int
	statusH int
	taskH   int
	logH    int
}

// layout 计算分区高度，保证日志区至少 uiLogPaneMin 行内容
func (m *uiModel) layout() uiLayout {
	width := maxInt(20, m.width-1)
	bodyH := maxInt(1, m.height-uiHeaderRows-1)
	var l uiLayout

	if width >= uiWideWidth && bodyH >= 18 {
		l.wide = true
		l.opsH = clampInt(bodyH*2/3, 13, 22)
		l.logH = bodyH - l.opsH - 1
		if l.logH < uiLogPaneMin+2 {
			l.opsH = bodyH - uiLogPaneMin - 3
			l.logH = bodyH - l.opsH - 1
		}
		l.statusH = clampInt(l.opsH*2/5, 9, 11)
		l.taskH = l.opsH - l.statusH - 1
		if l.taskH < 5 {
			l.taskH = 5
			l.statusH = l.opsH - l.taskH - 1
		}
		return l
	}

	// 窄屏：操作面板固定容纳 7 项，任务区 5-8 行，其余全部给日志
	l.opsH = minInt(9, maxInt(5, bodyH-10))
	l.taskH = clampInt(bodyH-l.opsH-uiLogPaneMin-2, 5, 8)
	l.logH = bodyH - l.opsH - l.taskH
	return l
}

// wideBody 双栏正文：左操作、右状态与任务、底部整宽日志
func (m *uiModel) wideBody(width, bodyH int) []string {
	l := m.layout()
	leftW := clampInt(width/3, 38, 48)
	if leftW > width-41 {
		leftW = width - 41
	}
	if leftW < 34 {
		leftW = 34
	}
	rightW := width - leftW - 1

	left := panelLines("操作", m.actionBody(leftW-4, l.opsH-2), leftW, l.opsH, m.focus == focusActions)

	right := panelLines("运行状态", m.statusBody(rightW-4, l.statusH-2), rightW, l.statusH, false)
	right = append(right, "")
	right = append(right, panelLines(m.taskTitle(), m.taskBody(rightW-4, l.taskH-2), rightW, l.taskH, false)...)

	out := make([]string, 0, bodyH)
	for i := 0; i < l.opsH; i++ {
		out = append(out, fitWidth(left[i], leftW)+" "+right[i])
	}
	out = append(out, "")
	out = append(out, panelLines(m.logTitle(), m.logLines(width-4, l.logH-2), width, l.logH, m.focus == focusLogs)...)
	return out
}

// narrowBody 窄屏正文：操作、任务、日志自上而下
func (m *uiModel) narrowBody(width, bodyH int) []string {
	l := m.layout()
	out := make([]string, 0, bodyH)
	out = append(out, panelLines("操作", m.actionBody(width-4, l.opsH-2), width, l.opsH, m.focus == focusActions)...)
	out = append(out, panelLines(m.taskTitle(), m.taskBody(width-4, l.taskH-2), width, l.taskH, false)...)
	out = append(out, panelLines(m.logTitle(), m.logLines(width-4, l.logH-2), width, l.logH, m.focus == focusLogs)...)
	return out
}

// panelLines 生成恰好 w 列 × h 行的圆角面板
func panelLines(title string, body []string, w, h int, focused bool) []string {
	if h <= 0 || w <= 0 {
		return nil
	}
	if w < 4 || h < 3 {
		return fitLines(body, h)
	}

	border := panelBorderStyle
	titleSty := panelTitleMuted
	if focused {
		border = panelBorderFocused
		titleSty = panelTitleStyle
	}

	innerW := w - 2
	titleText := truncTo(title, maxInt(1, innerW-4))
	fill := w - (2 + 1 + dispWidth(titleText) + 1) - 1
	if fill < 0 {
		fill = 0
	}
	top := border.Render("╭─") + " " + titleSty.Render(titleText) + " " +
		border.Render(strings.Repeat("─", fill)+"╮")

	out := make([]string, 0, h)
	out = append(out, top)
	for i := 0; i < h-2; i++ {
		text := ""
		if i < len(body) {
			text = body[i]
		}
		out = append(out, border.Render("│")+" "+fitWidth(text, innerW-2)+" "+border.Render("│"))
	}
	out = append(out, border.Render("╰"+strings.Repeat("─", w-2)+"╯"))
	return out
}

// headerLines 品牌、通道、主程序三行信息
func (m *uiModel) headerLines(width int) []string {
	brand := brandStyle.Render("✦ " + uiBrand)
	right := m.statusPill()
	line1 := brand
	if gap := width - dispWidth(brand) - dispWidth(right); gap > 0 {
		line1 += strings.Repeat(" ", gap) + right
	} else {
		line1 = truncTo(brand+" "+right, width)
	}

	channel := "-"
	if m.cfg != nil {
		channel = repoLabel(m.cfg)
	}
	latest := "-"
	if len(m.releases) > 0 {
		latest = m.releases[0].Tag
	}
	sep := dimStyle.Render("   ·   ")
	line2 := dimStyle.Render("当前 ") + valueStyle.Render(versionOrDash(m.curVersion)) +
		sep + dimStyle.Render("更新通道 ") + valueStyle.Render(channel) +
		sep + dimStyle.Render("最新 ") + valueStyle.Render(latest)
	if m.relLoading {
		line2 += dimStyle.Render("   检查中…")
	}

	line3 := dimStyle.Render("主程序 ") + m.programBadge()
	if m.state != nil && m.state.Version != "" {
		line3 += dimStyle.Render("   ·   上次安装 ") + valueStyle.Render(m.state.Version) +
			dimStyle.Render(" · "+shortTime(m.state.InstalledAt)+" · "+dashIfEmpty(m.state.LastResult))
	}

	return []string{truncTo(line1, width), truncTo(line2, width), truncTo(line3, width), ""}
}

// statusPill 标题栏右侧的状态胶囊：进行中 > 结果提示 > 可更新 > 就绪
func (m *uiModel) statusPill() string {
	switch {
	case m.installBusy():
		return pillBusy.Render("● 安装 · " + installStageLabel(m.install.Stage))
	case m.publish.Busy:
		label := "打包中"
		if m.editUpload {
			label = "打包上传中"
		}
		return pillBusy.Render("● " + label)
	case m.relLoading:
		return pillBusy.Render("● 检查更新")
	}

	if m.notice != "" && time.Since(m.noticeAt) < uiNoticeTTL {
		if m.noticeErr {
			return pillErr.Render("✗ " + m.notice)
		}
		return pillOK.Render("✓ " + m.notice)
	}

	if len(m.releases) > 0 {
		switch m.selectedRelation() {
		case relationNewer:
			return pillAccent.Render("↑ 有可用更新")
		case relationOlder:
			return pillWarn.Render("↓ 已选旧版本")
		}
	}
	return pillIdle.Render("● 就绪 · " + time.Since(m.startAt).Round(time.Second).String())
}

// programBadge 主程序存活状态
func (m *uiModel) programBadge() string {
	switch {
	case m.progErr != nil:
		return errStyle.Render("✗ 检测失败")
	case len(m.progPids) > 0:
		return okStyle.Render(fmt.Sprintf("● 运行中 · PID %d", m.progPids[0]))
	case len(m.progTargets) == 0 && len(m.progMissing) > 0:
		return warnStyle.Render("! 未找到程序文件")
	}
	return dimStyle.Render("○ 未运行")
}

// shortLine 终端过小时的提示
func (m *uiModel) shortLine(width int) string {
	msg := fmt.Sprintf("终端过小（%d×%d），请放大到 ≥%d×%d", m.width, m.height, uiFrameMinWidth, uiFrameMinHeight)
	return warnStyle.Render(truncTo(msg, width))
}

// shortTime 把 ISO 时间压成 "01-02 15:04"
func shortTime(value string) string {
	if value == "" {
		return "-"
	}
	for _, layout := range []string{time.RFC3339, "2006-01-02 15:04:05", "2006-01-02T15:04:05"} {
		if t, err := time.Parse(layout, value); err == nil {
			return t.Format("01-02 15:04")
		}
	}
	return value
}

// actionDescriptions 操作说明（宽屏双行模式使用）
var actionDescriptions = [actionCount]string{
	"拉取更新通道的发布列表",
	"下载、校验并写入当前版本",
	"切换安装目标版本",
	"打包分卷并上传到 Release",
	"只生成本地更新包，不联网",
	"在资源管理器中定位日志文件",
	"关闭更新器",
}

// actionBody 操作列表；高度充足时用「名称 + 说明」双行卡片
func (m *uiModel) actionBody(width, height int) []string {
	if width <= 4 || height <= 0 {
		return nil
	}
	rich := height >= 14
	out := make([]string, 0, actionCount*2)

	for i := 0; i < actionCount; i++ {
		name := fmt.Sprintf("%d  %s", i+1, actionNames[i])
		hint := m.actionHint(i)
		selected := i == m.action
		gap := width - 2 - dispWidth(name) - dispWidth(hint)

		var row string
		switch {
		case selected:
			raw := "▸ " + name
			if hint != "" && gap > 0 {
				raw += strings.Repeat(" ", gap) + hint
			}
			row = rowSelected.Render(fitWidth(raw, width))
		case hint != "" && gap > 0:
			row = "  " + textStyle.Render(name) + strings.Repeat(" ", gap) + dimStyle.Render(hint)
		default:
			row = "  " + textStyle.Render(truncTo(name, maxInt(1, width-2)))
		}
		out = append(out, row)

		if rich {
			desc := "    " + actionDescriptions[i]
			if selected {
				out = append(out, rowSelected.Render(fitWidth(desc, width)))
			} else {
				out = append(out, faintStyle.Render(truncTo(desc, width)))
			}
		}
	}
	return out
}

// actionHint 每个操作右侧的当前状态（紧凑写法，为宽屏左栏留出空间）
func (m *uiModel) actionHint(index int) string {
	switch index {
	case actionCheck:
		if m.relLoading {
			return "检查中…"
		}
		if m.relErr != nil {
			return "失败"
		}
		if len(m.releases) == 0 {
			return "尚未检查"
		}
		return fmt.Sprintf("%d 个版本", len(m.releases))
	case actionInstall:
		if m.installBusy() {
			return "进行中"
		}
		if len(m.releases) == 0 || m.relIdx < 0 || m.relIdx >= len(m.releases) {
			return "先检查更新"
		}
		arrow := "→"
		switch m.selectedRelation() {
		case relationNewer:
			arrow = "↑"
		case relationSame:
			arrow = "="
		case relationOlder:
			arrow = "↓"
		}
		return arrow + " " + m.releases[m.relIdx].Tag
	case actionPick:
		if len(m.releases) == 0 {
			return "先检查更新"
		}
		if m.relIdx < 0 || m.relIdx >= len(m.releases) {
			return "未选择"
		}
		return m.releases[m.relIdx].Tag
	case actionPublish, actionPack:
		if m.publish.Busy {
			return "进行中"
		}
		version := strings.TrimSpace(m.publish.Version)
		if version == "" {
			version = currentOrDefaultTag(m.root)
		}
		return version
	case actionOpenLog:
		return "日志文件"
	}
	return ""
}

// statusBody 运行状态面板
func (m *uiModel) statusBody(width, height int) []string {
	if width <= 0 || height <= 0 {
		return nil
	}
	rows := make([]string, 0, 7)
	rows = append(rows, kvLine("主程序", m.programBadge(), width))
	rows = append(rows, kvLine("当前版本", valueStyle.Render(versionOrDash(m.curVersion)), width))

	latest := "-"
	if len(m.releases) > 0 {
		latest = m.releases[0].Tag
	}
	rows = append(rows, kvLine("最新版本", valueStyle.Render(latest)+"  "+m.relationBadge(), width))

	channel := "-"
	if m.cfg != nil {
		channel = repoLabel(m.cfg)
	}
	rows = append(rows, kvLine("更新通道", valueStyle.Render(channel), width))

	if m.state != nil && m.state.Version != "" {
		rows = append(rows, kvLine("上次安装",
			valueStyle.Render(m.state.Version)+
				dimStyle.Render(" · "+shortTime(m.state.InstalledAt)+" · "+dashIfEmpty(m.state.LastResult)), width))
	} else {
		rows = append(rows, kvLine("上次安装", dimStyle.Render("暂无记录"), width))
	}
	rows = append(rows, kvLine("运行时长", dimStyle.Render(time.Since(m.startAt).Round(time.Second).String()), width))
	if height >= 7 && m.root != "" {
		rows = append(rows, kvLine("工作目录", faintStyle.Render(m.root), width))
	}
	return rows
}

// relationBadge 目标版本与当前版本的关系
func (m *uiModel) relationBadge() string {
	if len(m.releases) == 0 {
		return dimStyle.Render("—")
	}
	switch m.selectedRelation() {
	case relationNewer:
		return cursorStyle.Render("↑ 可升级")
	case relationSame:
		return okStyle.Render("✓ 已最新")
	case relationOlder:
		return warnStyle.Render("↓ 降级")
	}
	return dimStyle.Render("未知")
}

// kvLine 状态面板的「标签 + 值」行，标签列固定 9 列
func kvLine(label, value string, width int) string {
	const labelW = 9
	if width <= labelW+1 {
		return truncTo(label+" "+value, width)
	}
	return dimStyle.Render(fitWidth(label, labelW)) + " " + truncTo(value, width-labelW-1)
}

// taskTitle 任务面板标题，随任务形态变化
func (m *uiModel) taskTitle() string {
	switch {
	case m.confirm != nil:
		return "任务 · 等待确认"
	case m.editingVersion:
		return "任务 · 版本号"
	case m.publish.Busy:
		if m.editUpload {
			return "任务 · 打包上传"
		}
		return "任务 · 打包"
	case m.installBusy():
		return "任务 · 安装"
	case m.install.Stage == stageFailed:
		return "任务 · 安装失败"
	case m.install.Stage == stageCommitted:
		return "任务 · 安装完成"
	}
	return "任务"
}

// taskBody 任务面板内容：确认、输入、进度、结果与就绪提示
func (m *uiModel) taskBody(width, height int) []string {
	if width <= 0 || height <= 0 {
		return nil
	}
	rows := make([]string, 0, height)

	if m.confirm != nil {
		rows = append(rows, fitWidth(warnStyle.Render("◆ "+m.confirm.Title), width))
		rows = appendWrapped(rows, m.confirm.Detail, width, maxInt(0, height-2), dimStyle)
		rows = append(rows, fitWidth(
			keyStyle.Render("Y")+hintStyle.Render(" 确认")+
				dimStyle.Render("     ")+
				keyStyle.Render("N / Esc")+hintStyle.Render(" 取消"), width))
		return capRows(rows, height)
	}

	if m.editingVersion {
		rows = append(rows, fitWidth(dimStyle.Render("版本号 ")+valueStyle.Render(m.versionInput+"▌"), width))
		rows = append(rows, fitWidth(dimStyle.Render("Enter 开始打包 · Esc 取消"), width))
		return capRows(rows, height)
	}

	if m.publish.Busy {
		mode := "打包并上传"
		if !m.editUpload {
			mode = "打包"
		}
		label := cursorStyle.Render("◆ " + mode + " · " + publishStageLabel(m.publish.Stage))
		pct := dimStyle.Render(fmt.Sprintf("%d%%", m.publish.Percent))
		rows = append(rows, fitWidth(label+"   "+pct, width))
		rows = append(rows, fitWidth(progressBar(m.publish.Percent, minInt(48, maxInt(6, width-2))), width))
		rows = appendWrapped(rows, m.publish.Detail, width, maxInt(0, height-len(rows)), dimStyle)
		if summary := m.volumeSummary(); summary != "" && len(rows) < height {
			rows = append(rows, fitWidth(dimStyle.Render(summary), width))
		}
		return capRows(rows, height)
	}

	if m.installBusy() {
		label := cursorStyle.Render("◆ 安装 · " + installStageLabel(m.install.Stage))
		pct := dimStyle.Render(fmt.Sprintf("%d%%", m.install.Percent))
		rows = append(rows, fitWidth(label+"   "+pct, width))
		rows = append(rows, fitWidth(progressBar(m.install.Percent, minInt(48, maxInt(6, width-2))), width))
		if height >= 5 && len(rows) < height {
			rows = append(rows, m.installPipeline(width))
		}

		detail := m.install.Detail
		if m.install.DownloadTotal > 0 {
			detail += fmt.Sprintf(" · %s/%s", humanSize(m.install.Downloaded), humanSize(m.install.DownloadTotal))
		}
		if m.install.FilesTotal > 0 {
			detail += fmt.Sprintf(" · 文件 %d/%d", m.install.FilesDone, m.install.FilesTotal)
		}
		rows = appendWrapped(rows, detail, width, maxInt(0, height-len(rows)), dimStyle)
		if m.install.VerifyResult != "" && len(rows) < height {
			rows = append(rows, fitWidth(okStyle.Render("✓ "+m.install.VerifyResult), width))
		}
		return capRows(rows, height)
	}

	switch m.install.Stage {
	case stageFailed:
		rows = append(rows, fitWidth(errStyle.Render("✗ 安装失败"), width))
		rows = appendWrapped(rows, m.install.Detail, width, maxInt(0, height-2), dimStyle)
		if len(rows) < height {
			rows = append(rows, fitWidth(faintStyle.Render("完整原因见日志；按 1 重新检查更新"), width))
		}
		return capRows(rows, height)
	case stageCommitted:
		rows = append(rows, fitWidth(okStyle.Render("✓ 安装完成"), width))
		rows = appendWrapped(rows, m.install.Detail, width, maxInt(0, height-1), dimStyle)
		return capRows(rows, height)
	}

	if m.publish.Err != nil {
		rows = append(rows, fitWidth(errStyle.Render("✗ 打包上传失败"), width))
		rows = appendWrapped(rows, m.publish.Err.Error(), width, maxInt(0, height-1), dimStyle)
		return capRows(rows, height)
	}

	rows = append(rows, fitWidth(cursorStyle.Render("◆ 就绪"), width))
	if len(m.releases) > 0 {
		idx := clampInt(m.relIdx, 0, len(m.releases)-1)
		rows = append(rows, fitWidth(
			dimStyle.Render("安装目标 ")+valueStyle.Render(m.releases[idx].Tag)+
				dimStyle.Render(" · "+relationLabel(m.selectedRelation())), width))
	} else {
		rows = append(rows, fitWidth(dimStyle.Render("尚未检查更新"), width))
	}
	if len(rows) < height {
		rows = append(rows, m.installPipeline(width))
	}
	if len(rows) < height {
		rows = append(rows, fitWidth(faintStyle.Render("↑/↓ 选择操作 · Enter 执行 · Tab 查看日志"), width))
	}
	return capRows(rows, height)
}

// installPipeline 安装流程指示：已过阶段绿、当前阶段高亮、未到阶段灰
func (m *uiModel) installPipeline(width int) string {
	stages := []string{"查询", "下载", "解压", "校验", "等待", "写入"}
	current := installStageIndex(m.install.Stage)
	parts := make([]string, 0, len(stages)*2)
	for i, stage := range stages {
		switch {
		case current < 0:
			parts = append(parts, dimStyle.Render(stage))
		case i < current:
			parts = append(parts, okStyle.Render(stage))
		case i == current:
			parts = append(parts, cursorStyle.Render("["+stage+"]"))
		default:
			parts = append(parts, faintStyle.Render(stage))
		}
		if i < len(stages)-1 {
			parts = append(parts, faintStyle.Render(" → "))
		}
	}
	return fitWidth(dimStyle.Render("流程 ")+strings.Join(parts, ""), width)
}

// installStageIndex 把安装阶段映射到流程指示的序号（-1 表示尚未开始）
func installStageIndex(stage string) int {
	switch stage {
	case stageChecking:
		return 0
	case stageDownload:
		return 1
	case stageArchive, stageExtracting:
		return 2
	case stageManifest:
		return 3
	case stageWaiting, stagePrepared:
		return 4
	case stageBackup, stageApplying, stageCommitted:
		return 5
	}
	return -1
}

// publishStageLabel 打包阶段中文名
func publishStageLabel(stage string) string {
	switch stage {
	case "scan":
		return "扫描文件"
	case "manifest":
		return "生成清单"
	case "hash":
		return "计算哈希"
	case "archive":
		return "压缩分卷"
	case "upload":
		return "上传分卷"
	case "done":
		return "完成"
	case "failed":
		return "失败"
	}
	if stage == "" {
		return "准备中"
	}
	return stage
}

// volumeSummary 分卷上传概况
func (m *uiModel) volumeSummary() string {
	total := len(m.publish.Volumes)
	if total == 0 {
		return ""
	}
	done, uploading, failed := 0, 0, 0
	for _, v := range m.publish.Volumes {
		switch v.State {
		case "done":
			done++
		case "uploading":
			uploading++
		case "failed":
			failed++
		}
	}
	out := fmt.Sprintf("分卷 %d 个 · 完成 %d", total, done)
	if uploading > 0 {
		out += fmt.Sprintf(" · 上传中 %d", uploading)
	}
	if failed > 0 {
		out += fmt.Sprintf(" · 失败 %d", failed)
	}
	return out
}

// progressBar 文本进度条：品牌紫填充 + 结构灰空槽
func progressBar(percent, width int) string {
	percent = clampInt(percent, 0, 100)
	if width < 4 {
		width = 4
	}
	filled := percent * width / 100
	return progressFill.Render(strings.Repeat("█", filled)) +
		progressEmpty.Render(strings.Repeat("░", width-filled))
}

// appendWrapped 把长文本按面板宽度折行后追加，limit 为最多追加行数
func appendWrapped(rows []string, text string, width, limit int, style lipgloss.Style) []string {
	if limit <= 0 || strings.TrimSpace(text) == "" {
		return rows
	}
	for i, part := range wrapPlain(text, width) {
		if i >= limit {
			break
		}
		rows = append(rows, fitWidth(style.Render(part), width))
	}
	return rows
}

// capRows 裁剪到面板内容高度
func capRows(rows []string, height int) []string {
	if len(rows) <= height {
		return rows
	}
	return rows[:height]
}

// logTitle 日志面板标题
func (m *uiModel) logTitle() string {
	follow := "跟随中"
	if !m.logFollow {
		follow = "已暂停"
	}
	return fmt.Sprintf("日志 · %d 条 · %s", len(m.logs), follow)
}

// logWidth 日志正文可用列宽（含时间前缀）
func (m *uiModel) logWidth() int {
	return maxInt(12, m.width-5)
}

// logPaneHeight 日志区内容高度（不含面板边框）
func (m *uiModel) logPaneHeight() int {
	if m.width < uiFrameMinWidth || m.height < uiFrameMinHeight {
		return 1
	}
	return maxInt(1, m.layout().logH-2)
}

// wrappedLogs 按显示宽度折行后的日志行
func (m *uiModel) wrappedLogs(width int) []string {
	const prefixWidth = 9
	textWidth := maxInt(4, width-prefixWidth)
	out := make([]string, 0, len(m.logs))
	for _, entry := range m.logs {
		parts := wrapPlain(entry.Text, textWidth)
		style := logTextStyle(entry.Text)
		for i, part := range parts {
			prefix := strings.Repeat(" ", prefixWidth)
			if i == 0 {
				prefix = entry.At.Format("15:04:05") + " "
			}
			out = append(out, dimStyle.Render(prefix)+style.Render(part))
		}
	}
	return out
}

// logTextStyle 按日志级别着色
func logTextStyle(text string) lipgloss.Style {
	switch {
	case strings.Contains(text, "[ERROR]"):
		return errStyle
	case strings.Contains(text, "[WARN]"):
		return warnStyle
	}
	return textStyle
}

// logLines 取日志可视窗口
func (m *uiModel) logLines(width, height int) []string {
	if height <= 0 {
		return nil
	}
	lines := m.wrappedLogs(width)
	offset := m.logOffset
	if m.logFollow {
		offset = maxInt(0, len(lines)-height)
	}
	offset = clampInt(offset, 0, maxInt(0, len(lines)-height))

	window := make([]string, 0, height)
	for i := 0; i < height; i++ {
		index := offset + i
		if index < len(lines) {
			window = append(window, lines[index])
			continue
		}
		window = append(window, "")
	}
	return window
}

// pickerPanel 版本选择器面板
func (m *uiModel) pickerPanel(width, height int) []string {
	title := fmt.Sprintf("选择安装版本 · 共 %d 个 · Enter 确认 · Esc 取消", len(m.releases))
	inner := maxInt(4, width-4)
	visible := maxInt(1, height-2)
	start := clampInt(m.pickerIdx-visible/2, 0, maxInt(0, len(m.releases)-visible))

	rows := make([]string, 0, visible)
	for i := 0; i < visible; i++ {
		index := start + i
		if index >= len(m.releases) {
			break
		}
		rel := m.releases[index]
		selected := index == m.pickerIdx
		mark := "  "
		if selected {
			mark = "▸ "
		}

		meta := "  " + shortTime(rel.CreatedAt)
		badge := ""
		if rel.Tag == m.curVersion {
			badge += "  " + "当前"
		}
		if !rel.Valid {
			badge += "  " + "不完整"
		}

		if selected {
			raw := mark + rel.Tag + meta + badge
			if rel.Body != "" && inner > 58 {
				raw += "  " + oneLine(rel.Body)
			}
			rows = append(rows, rowSelected.Render(fitWidth(raw, inner)))
			continue
		}

		line := mark + valueStyle.Render(rel.Tag) + dimStyle.Render(meta)
		if rel.Tag == m.curVersion {
			line += "  " + dimStyle.Render("当前")
		}
		if !rel.Valid {
			line += "  " + errStyle.Render("不完整")
		}
		if rel.Body != "" && inner > 58 {
			line += "  " + dimStyle.Render(oneLine(rel.Body))
		}
		rows = append(rows, truncTo(line, inner))
	}
	return panelLines(title, rows, width, height, true)
}

// oneLine 正文压成单行摘要
func oneLine(text string) string {
	return strings.Join(strings.Fields(text), " ")
}

// helpPanel 键位帮助面板
func (m *uiModel) helpPanel(width, height int) []string {
	sections := []struct {
		Title string
		Hints []uiKeyHint
	}{
		{"导航", []uiKeyHint{
			{"↑/↓ · k/j", "选择操作；日志焦点下滚动"},
			{"1-7", "直接定位操作项"},
			{"Enter", "执行当前操作"},
		}},
		{"任务", []uiKeyHint{
			{"Y / N", "危险动作确认 / 取消"},
			{"Esc", "取消输入、关闭弹层"},
		}},
		{"日志", []uiKeyHint{
			{"Tab", "在操作区与日志区之间切换"},
			{"PgUp/PgDn", "日志翻页"},
			{"Home/End", "跳到日志首尾"},
			{"f", "切换日志是否跟随最新"},
		}},
		{"系统", []uiKeyHint{
			{"r", "重新检查更新"},
			{"? / Esc", "打开 / 关闭帮助"},
			{"X / Ctrl+C", "退出更新器"},
		}},
	}

	rows := make([]string, 0, 24)
	for _, sec := range sections {
		rows = append(rows, panelTitleStyle.Render(sec.Title))
		for _, hint := range sec.Hints {
			key := fmt.Sprintf("  %-16s", hint.Key)
			rows = append(rows, keyStyle.Render(key)+textStyle.Render(hint.Label))
		}
	}
	return panelLines("键位帮助 · ? 或 Esc 关闭", rows, width, height, true)
}

// footerLine 底部键位栏
func (m *uiModel) footerLine(width int) string {
	var line string
	switch {
	case m.confirm != nil:
		line = keyStyle.Render("Y") + hintStyle.Render(" 确认") + dimStyle.Render("  ·  ") +
			keyStyle.Render("N / Esc") + hintStyle.Render(" 取消")
	case m.editingVersion:
		line = keyStyle.Render("Enter") + hintStyle.Render(" 开始") + dimStyle.Render("  ·  ") +
			keyStyle.Render("Esc") + hintStyle.Render(" 取消")
	case m.showHelp:
		line = keyStyle.Render("?") + hintStyle.Render(" 或 ") +
			keyStyle.Render("Esc") + hintStyle.Render(" 关闭帮助")
	case m.pickerOpen:
		line = keyStyle.Render("↑/↓") + hintStyle.Render(" 选择版本") + dimStyle.Render("  ·  ") +
			keyStyle.Render("Enter") + hintStyle.Render(" 确认") + dimStyle.Render("  ·  ") +
			keyStyle.Render("Esc") + hintStyle.Render(" 取消")
	case m.focus == focusLogs:
		line = keyStyle.Render("↑/↓") + hintStyle.Render(" 滚动") + dimStyle.Render("  ·  ") +
			keyStyle.Render("PgUp/PgDn") + hintStyle.Render(" 翻页") + dimStyle.Render("  ·  ") +
			keyStyle.Render("f") + hintStyle.Render(" 跟随") + dimStyle.Render("  ·  ") +
			keyStyle.Render("Tab / Esc") + hintStyle.Render(" 返回操作")
	default:
		line = keyStyle.Render("↑/↓") + hintStyle.Render(" 选择") + dimStyle.Render("  ·  ") +
			keyStyle.Render("Enter") + hintStyle.Render(" 执行") + dimStyle.Render("  ·  ") +
			keyStyle.Render("1-7") + hintStyle.Render(" 直达") + dimStyle.Render("  ·  ") +
			keyStyle.Render("Tab") + hintStyle.Render(" 日志") + dimStyle.Render("  ·  ") +
			keyStyle.Render("?") + hintStyle.Render(" 帮助") + dimStyle.Render("  ·  ") +
			keyStyle.Render("X") + hintStyle.Render(" 退出")
	}
	return truncTo(line, width)
}
