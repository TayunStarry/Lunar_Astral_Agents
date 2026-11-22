package main

// ==== 更新器 TUI：单屏模型 ====
//
// 交互模型：一屏里同时看到「状态 / 操作 / 任务 / 日志」，不再用多屏与侧栏切来切去。
//   - ↑/↓ 选操作，Enter 执行；数字键 1-7 直接定位操作；
//   - Tab 在操作区与日志区之间切换焦点；
//   - 日志焦点下 ↑/↓ 滚动、PgUp/PgDn 翻页、f 切换跟随；
//   - 版本选择、版本号输入、危险确认都是就地弹层，Esc 一律取消。

import (
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// Init 首帧：启动日志监听、自动检查更新与秒级时钟
func (m *uiModel) Init() tea.Cmd {
	return tea.Batch(m.listen(), m.refreshReleases(), tickCmd())
}

// tickCmd 秒级刷新（时钟、提示过期、主程序存活）
func tickCmd() tea.Cmd {
	return tea.Tick(time.Second, func(time.Time) tea.Msg { return msgTick{} })
}

// listen 等待一条异步事件
func (m *uiModel) listen() tea.Cmd {
	ch := m.events
	return func() tea.Msg {
		msg, ok := <-ch
		if !ok {
			return nil
		}
		return msg
	}
}

// Update 处理消息
func (m *uiModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	rearm := false
	var cmds []tea.Cmd

	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case tea.KeyMsg:
		return m.handleKey(msg)
	case msgTick:
		m.refreshProgramState()
		m.drainLogs()
		return m, tickCmd()
	case msgLog:
		m.drainLogs()
		rearm = true
	case msgReleases:
		m.relLoading = false
		m.relErr = msg.Err
		if msg.Err == nil {
			m.releases = msg.Releases
			if len(m.releases) > 0 {
				m.relIdx = 0
				m.pickerIdx = clampInt(m.pickerIdx, 0, len(m.releases)-1)
				m.setNotice(fmt.Sprintf("检查完成：%d 个版本", len(m.releases)), false)
			} else {
				m.relIdx = -1
				m.setNotice("没有可用版本", true)
			}
		} else {
			m.setNotice("检查更新失败："+msg.Err.Error(), true)
		}
		rearm = true
	case msgInstallStage:
		m.install.Stage = msg.Stage
		m.install.Detail = msg.Detail
		if msg.Percent > 0 {
			m.install.Percent = msg.Percent
		}
		if msg.Verify != "" {
			m.install.VerifyResult = msg.Verify
		}
		rearm = true
	case msgDownload:
		p := msg.Progress
		m.install.Stage = stageDownload
		m.install.Detail = p.Message
		m.install.Percent = p.Percent
		m.install.Downloaded = p.Done
		m.install.DownloadTotal = p.Total
		rearm = true
	case msgInstallProgress:
		p := msg.Progress
		if p.Phase != "" {
			m.install.Stage = p.Phase
		}
		if p.Message != "" {
			m.install.Detail = p.Message
		}
		m.install.Percent = p.Percent
		m.install.FilesDone = p.Done
		m.install.FilesTotal = p.Total
		rearm = true
	case msgInstallDone:
		m.install.Err = msg.Err
		m.install.Detail = msg.Detail
		if msg.Err == nil {
			m.install.Stage = stageCommitted
			m.install.Percent = 100
			m.setNotice("安装完成", false)
		} else {
			m.install.Stage = stageFailed
			if m.install.Detail == "" {
				m.install.Detail = msg.Err.Error()
			}
			m.setNotice("安装失败", true)
		}
		m.refreshProgramState()
		rearm = true
	case msgPackProgress:
		p := msg.Progress
		m.publish.Stage = p.Phase
		m.publish.Detail = p.Message
		m.publish.Percent = clampInt(p.Percent, 0, 100)
		if p.State != "" {
			m.applyVolumeProgress(p)
		}
		rearm = true
	case msgPublishDone:
		m.publish.Busy = false
		m.publish.Err = msg.Err
		m.publish.Result = msg.Result
		m.syncVolumes(msg.Result, msg.Err)
		if msg.Err == nil && msg.Result != nil {
			m.publish.Stage = "done"
			m.publish.Percent = 100
			if m.editUpload {
				m.publish.Detail = fmt.Sprintf("已上传 %d 个分卷", len(msg.Result.Volumes))
				m.setNotice("打包上传完成", false)
			} else {
				m.publish.Detail = fmt.Sprintf("已产出 %d 个分卷（未上传）", len(msg.Result.Volumes))
				m.setNotice("打包完成", false)
			}
			cmds = append(cmds, m.refreshReleases())
		} else if msg.Err == nil {
			m.publish.Stage = "failed"
			m.publish.Err = errors.New("打包结果为空")
			m.publish.ErrStage = "pack"
			m.setNotice("打包上传失败", true)
		} else {
			if m.publish.ErrStage == "" {
				m.publish.ErrStage = m.publish.Stage
			}
			m.publish.Stage = "failed"
			m.setNotice("打包上传失败", true)
		}
		rearm = true
	}

	if rearm {
		cmds = append(cmds, m.listen())
	}
	if len(cmds) == 0 {
		return m, nil
	}
	return m, tea.Batch(cmds...)
}

// handleKey 键位分发
func (m *uiModel) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	if key == "ctrl+c" {
		return m, tea.Quit
	}

	// 危险动作确认
	if m.confirm != nil {
		switch strings.ToLower(key) {
		case "y", "enter":
			confirm := m.confirm
			m.confirm = nil
			if confirm.Kind == "quit" {
				return m, tea.Quit
			}
			return m, m.startInstall()
		case "n", "esc":
			m.confirm = nil
			m.setNotice("已取消", false)
		}
		return m, nil
	}

	// 版本号输入
	if m.editingVersion {
		return m.handleVersionEdit(msg)
	}

	// 帮助页
	if m.showHelp {
		if key == "?" || key == "esc" {
			m.showHelp = false
		}
		return m, nil
	}

	// 版本选择器
	if m.pickerOpen {
		return m.handlePickerKey(key)
	}

	switch key {
	case "x", "X":
		return m.requestQuit()
	case "?":
		m.showHelp = true
	case "r":
		if !m.relLoading {
			m.relLoading = true
			m.setNotice("正在检查更新…", false)
			return m, m.refreshReleases()
		}
	case "tab":
		if m.focus == focusActions {
			m.focus = focusLogs
		} else {
			m.focus = focusActions
		}
	case "esc":
		m.focus = focusActions
	case "up", "k":
		if m.focus == focusLogs {
			m.scrollLog(-1)
		} else {
			m.moveAction(-1)
		}
	case "down", "j":
		if m.focus == focusLogs {
			m.scrollLog(1)
		} else {
			m.moveAction(1)
		}
	case "pgup":
		if m.focus == focusLogs {
			m.scrollLog(-m.logPage())
		}
	case "pgdown":
		if m.focus == focusLogs {
			m.scrollLog(m.logPage())
		}
	case "home", "g":
		if m.focus == focusLogs {
			m.logFollow = false
			m.logOffset = 0
		}
	case "end", "G":
		if m.focus == focusLogs {
			m.logFollow = true
		}
	case "f":
		if m.focus == focusLogs {
			m.toggleLogFollow()
		}
	case "enter":
		return m.runAction()
	case "1", "2", "3", "4", "5", "6", "7":
		m.action = clampInt(int(key[0]-'1'), 0, actionCount-1)
	}
	return m, nil
}

// runAction 执行当前操作
func (m *uiModel) runAction() (tea.Model, tea.Cmd) {
	switch m.action {
	case actionCheck:
		if m.relLoading {
			return m, nil
		}
		m.relLoading = true
		m.setNotice("正在检查更新…", false)
		return m, m.refreshReleases()
	case actionInstall:
		return m.beginInstall()
	case actionPick:
		m.openPicker()
	case actionPublish:
		m.beginVersionEdit(true)
	case actionPack:
		m.beginVersionEdit(false)
	case actionOpenLog:
		m.revealLog()
	case actionQuit:
		return m.requestQuit()
	}
	return m, nil
}

// requestQuit 退出；写入阶段需要确认
func (m *uiModel) requestQuit() (tea.Model, tea.Cmd) {
	if m.install.Guarded() {
		m.confirm = &uiConfirm{
			Kind:   "quit",
			Title:  "安装正在写入，确定退出？",
			Detail: "退出可能留下未完成事务，下次启动会自动恢复。",
		}
		return m, nil
	}
	return m, tea.Quit
}

// beginInstall 校验目标版本后开始安装；降级/重装先确认
func (m *uiModel) beginInstall() (tea.Model, tea.Cmd) {
	if m.installBusy() {
		m.setNotice("安装正在进行", true)
		return m, nil
	}
	if len(m.releases) == 0 {
		m.setNotice("请先检查更新", true)
		return m, nil
	}
	if m.relIdx < 0 || m.relIdx >= len(m.releases) {
		m.openPicker()
		return m, nil
	}
	rel := m.releases[m.relIdx]
	if !rel.Valid {
		m.setNotice("该版本发布不完整："+dashIfEmpty(rel.Problem), true)
		return m, nil
	}
	switch VersionRelation(m.curVersion, rel.Tag) {
	case "older":
		m.confirm = &uiConfirm{
			Kind:   "install",
			Title:  "目标版本低于当前版本",
			Detail: "将从 " + versionOrDash(m.curVersion) + " 降级到 " + rel.Tag + "。",
		}
		return m, nil
	case "same":
		m.confirm = &uiConfirm{
			Kind:   "install",
			Title:  "目标版本与当前版本相同",
			Detail: "将对 " + rel.Tag + " 执行重装。",
		}
		return m, nil
	}
	return m, m.startInstall()
}

// openPicker 打开版本选择器
func (m *uiModel) openPicker() {
	if len(m.releases) == 0 {
		m.setNotice("请先检查更新", true)
		return
	}
	m.pickerIdx = clampInt(m.relIdx, 0, len(m.releases)-1)
	m.pickerOpen = true
}

// handlePickerKey 版本选择器按键
func (m *uiModel) handlePickerKey(key string) (tea.Model, tea.Cmd) {
	last := maxInt(0, len(m.releases)-1)
	switch key {
	case "up", "k":
		m.pickerIdx = clampInt(m.pickerIdx-1, 0, last)
	case "down", "j":
		m.pickerIdx = clampInt(m.pickerIdx+1, 0, last)
	case "home", "g":
		m.pickerIdx = 0
	case "end", "G":
		m.pickerIdx = last
	case "enter":
		if len(m.releases) > 0 {
			m.relIdx = m.pickerIdx
			m.pickerOpen = false
			m.setNotice("安装目标已切换为 "+m.releases[m.relIdx].Tag, false)
		}
	case "esc":
		m.pickerOpen = false
	}
	return m, nil
}

// beginVersionEdit 打开版本号输入
func (m *uiModel) beginVersionEdit(upload bool) {
	if m.publish.Busy {
		m.setNotice("打包任务正在进行", true)
		return
	}
	m.editUpload = upload
	m.versionInput = strings.TrimSpace(m.publish.Version)
	if m.versionInput == "" {
		m.versionInput = currentOrDefaultTag(m.root)
	}
	m.editingVersion = true
}

// handleVersionEdit 版本号输入
func (m *uiModel) handleVersionEdit(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.Type {
	case tea.KeyEnter:
		version := strings.TrimSpace(m.versionInput)
		if version == "" {
			version = currentOrDefaultTag(m.root)
		}
		m.publish.Version = version
		m.editingVersion = false
		return m, m.startPublish(m.editUpload)
	case tea.KeyEsc:
		m.editingVersion = false
	case tea.KeyBackspace:
		runes := []rune(m.versionInput)
		if len(runes) > 0 {
			m.versionInput = string(runes[:len(runes)-1])
		}
	case tea.KeyRunes:
		for _, r := range msg.Runes {
			if strings.ContainsRune("0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ.-_", r) {
				m.versionInput += string(r)
			}
		}
	}
	return m, nil
}

// moveAction 移动操作光标
func (m *uiModel) moveAction(delta int) {
	m.focus = focusActions
	m.action = clampInt(m.action+delta, 0, actionCount-1)
}

// scrollLog 滚动日志（向上滚动即暂停跟随）
func (m *uiModel) scrollLog(delta int) {
	total := len(m.wrappedLogs(m.logWidth()))
	height := m.logPaneHeight()
	maxOffset := maxInt(0, total-height)
	if m.logFollow {
		m.logOffset = maxOffset
	}
	m.logFollow = false
	m.logOffset = clampInt(m.logOffset+delta, 0, maxOffset)
}

// toggleLogFollow 切换日志跟随
func (m *uiModel) toggleLogFollow() {
	if m.logFollow {
		m.logOffset = maxInt(0, len(m.wrappedLogs(m.logWidth()))-m.logPaneHeight())
		m.logFollow = false
		return
	}
	m.logFollow = true
}

// logPage 日志翻页步长
func (m *uiModel) logPage() int {
	return maxInt(1, m.logPaneHeight()-1)
}

// revealLog 在系统文件管理器中定位日志
func (m *uiModel) revealLog() {
	if err := openLogLocation(); err != nil {
		m.setNotice(err.Error(), true)
		return
	}
	m.setNotice("已打开日志位置", false)
}

// openLogLocation 调用系统文件管理器定位日志文件
func openLogLocation() error {
	if logFilePath == "" {
		return errors.New("未启用文件日志")
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("explorer.exe", "/select,", logFilePath)
	case "darwin":
		cmd = exec.Command("open", "-R", logFilePath)
	default:
		cmd = exec.Command("xdg-open", filepath.Dir(logFilePath))
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("打开日志位置失败：%w", err)
	}
	return nil
}

// installBusy 安装流水线是否正在推进
func (m *uiModel) installBusy() bool {
	switch m.install.Stage {
	case stageChecking, stageDownload, stageArchive, stageExtracting, stageManifest,
		stageWaiting, stagePrepared, stageBackup, stageApplying:
		return true
	}
	return false
}

// Guarded 是否已进入不可安全中断的写入阶段
func (s uiInstallState) Guarded() bool {
	return s.Stage == stageBackup || s.Stage == stageApplying || s.Stage == phaseApplying
}

// setNotice 设置结果提示
func (m *uiModel) setNotice(text string, isErr bool) {
	m.notice = text
	m.noticeErr = isErr
	m.noticeAt = time.Now()
}

// appendLog 追加界面日志
func (m *uiModel) appendLog(line string) {
	m.logs = append(m.logs, uiLogLine{At: time.Now(), Text: line})
	if len(m.logs) > uiLogLimit {
		m.logs = m.logs[len(m.logs)-uiLogLimit:]
	}
}

// drainLogs 把内存环形缓冲里尚未显示的行补进界面日志
func (m *uiModel) drainLogs() {
	entries, last := readLogRing(m.logSeq)
	for _, e := range entries {
		m.appendLog(e.Line)
	}
	m.logSeq = last
}

// applyVolumeProgress 用进度消息更新单卷状态
func (m *uiModel) applyVolumeProgress(p Progress) {
	total := p.Total
	if total <= 0 {
		total = p.Item + 1
	}
	for len(m.publish.Volumes) < total {
		m.publish.Volumes = append(m.publish.Volumes, uiUploadVolume{State: "pending"})
	}
	if p.Item < 0 || p.Item >= len(m.publish.Volumes) {
		return
	}
	v := &m.publish.Volumes[p.Item]
	if p.Message != "" && v.Name == "" {
		v.Name = p.Message
	}
	if p.ItemSize > 0 {
		v.Size = p.ItemSize
	}
	if p.State != "" {
		v.State = p.State
	}
	if p.Detail != "" {
		v.Detail = p.Detail
	}
}

// syncVolumes 打包结束后用产物补齐卷名与最终状态
func (m *uiModel) syncVolumes(res *PackResult, err error) {
	if res != nil {
		for len(m.publish.Volumes) < len(res.Volumes) {
			m.publish.Volumes = append(m.publish.Volumes, uiUploadVolume{State: "pending"})
		}
		for i, vol := range res.Volumes {
			if i >= len(m.publish.Volumes) {
				break
			}
			if m.publish.Volumes[i].Name == "" {
				m.publish.Volumes[i].Name = baseName(vol)
			}
		}
	}
	if err != nil {
		marked := false
		for i := range m.publish.Volumes {
			if m.publish.Volumes[i].State == "failed" {
				marked = true
			}
		}
		if !marked {
			for i := range m.publish.Volumes {
				if m.publish.Volumes[i].State == "uploading" || m.publish.Volumes[i].State == "pending" {
					m.publish.Volumes[i].State = "failed"
					if m.publish.Volumes[i].Detail == "" {
						m.publish.Volumes[i].Detail = err.Error()
					}
					break
				}
			}
		}
		return
	}
	for i := range m.publish.Volumes {
		if m.publish.Volumes[i].State != "failed" {
			m.publish.Volumes[i].State = "done"
		}
	}
}

// selectedRelation 当前版本与安装目标的关系
func (m *uiModel) selectedRelation() string {
	if len(m.releases) == 0 || m.relIdx < 0 || m.relIdx >= len(m.releases) {
		return "unknown"
	}
	return VersionRelation(m.curVersion, m.releases[m.relIdx].Tag)
}

// versionOrDash 版本号空值显示
func versionOrDash(v string) string {
	if v == "" {
		return "未知"
	}
	return v
}

// installStageLabel 阶段中文名
func installStageLabel(stage string) string {
	switch stage {
	case stageChecking:
		return "查询版本"
	case stageDownload:
		return "下载分卷"
	case stageArchive:
		return "校验分卷"
	case stageExtracting:
		return "解压"
	case stageManifest:
		return "清单校验"
	case stageWaiting:
		return "等待主程序退出"
	case stagePrepared:
		return "写入事务日志"
	case stageBackup:
		return "备份旧文件"
	case stageApplying:
		return "覆盖新文件"
	case stageCommitted:
		return "安装完成"
	case stageRolledBack:
		return "已回滚"
	case stageFailed:
		return "失败"
	}
	return "就绪"
}
