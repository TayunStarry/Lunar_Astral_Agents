package main

import (
	"fmt"
	"testing"
	"time"
)

func TestTUIDesignPreview(t *testing.T) {
	m := newTestModel()
	m.width, m.height = 120, 36
	m.curVersion = "v2026.11.20-1200"
	m.startAt = time.Now().Add(-3 * time.Minute)
	m.releases = []UpdateRelease{
		{Tag: "v2026.11.22-0900", CreatedAt: time.Now().Format(time.RFC3339), Valid: true, Body: "修复安装回滚与日志视图"},
		{Tag: "v2026.11.20-1200", CreatedAt: "2026-11-20T12:00:00Z", Valid: true},
		{Tag: "v2026.11.18-1800", CreatedAt: "2026-11-18T18:00:00Z", Valid: false, Problem: "缺分卷"},
	}
	m.relIdx = 0
	m.state = &State{Version: "v2026.11.20-1200", InstalledAt: "2026-11-20T12:03:00Z", LastResult: "ok"}
	m.progTargets = []string{"app.exe"}
	m.progPids = []int{48212}
	m.logs = []uiLogLine{
		{At: time.Now().Add(-40 * time.Second), Text: "更新器已启动 · 目标 D:\\Lunar_Astral_Agents"},
		{At: time.Now().Add(-39 * time.Second), Text: "当前版本 v2026.11.20-1200"},
		{At: time.Now().Add(-12 * time.Second), Text: "[publish] 阶段 archive：压缩分卷"},
		{At: time.Now().Add(-8 * time.Second), Text: "[WARN] 主程序仍在运行，等待退出"},
	}
	fmt.Println("=== WIDE 120x36 ===")
	fmt.Println(m.View())

	m.focus = focusLogs
	fmt.Println("=== WIDE LOG FOCUS ===")
	fmt.Println(m.View())

	m.focus = focusActions
	m.width, m.height = 80, 24
	fmt.Println("=== NARROW 80x24 ===")
	fmt.Println(m.View())

	m.width, m.height = 96, 24
	fmt.Println("=== WIDE MIN 96x24 ===")
	fmt.Println(m.View())

	m.install = uiInstallState{Stage: stageDownload, Detail: "下载 3 个分卷", Percent: 46, Downloaded: 48 << 20, DownloadTotal: 104 << 20, FromVersion: "v1", ToVersion: "v2"}
	m.pickerOpen = true
	fmt.Println("=== PICKER ===")
	fmt.Println(m.View())
}
