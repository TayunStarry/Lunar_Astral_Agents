package main

// ==== 更新器 TUI 样式 ====
//
// 语义色槽位：品牌紫承担焦点与主操作，青绿成功、琥珀警告、珊瑚错误，
// 灰阶承担标签、结构线与次要信息。全部使用 256 色索引，
// conhost 与 Windows Terminal 下观感一致；不引入 24 位十六进制色。

import "github.com/charmbracelet/lipgloss"

var (
	colAccent     = lipgloss.Color("213") // 品牌紫：焦点、选中、主操作
	colAccentDeep = lipgloss.Color("61")  // 深紫：选中行与状态胶囊底色
	colOnAccent   = lipgloss.Color("231") // 深底上的高对比前景
	colText       = lipgloss.Color("252")
	colDim        = lipgloss.Color("245")
	colFaint      = lipgloss.Color("240")
	colValue      = lipgloss.Color("86")
	colOK         = lipgloss.Color("82")
	colWarn       = lipgloss.Color("214")
	colErr        = lipgloss.Color("204")
	colOKDeep     = lipgloss.Color("22")
	colWarnDeep   = lipgloss.Color("94")
	colErrDeep    = lipgloss.Color("88")
)

var (
	// 品牌胶囊：标题栏左侧的身份标识
	brandStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(colOnAccent).
			Background(colAccentDeep).
			Padding(0, 1)

	titleStyle  = lipgloss.NewStyle().Bold(true).Foreground(colAccent)
	textStyle   = lipgloss.NewStyle().Foreground(colText)
	valueStyle  = lipgloss.NewStyle().Bold(true).Foreground(colValue)
	dimStyle    = lipgloss.NewStyle().Foreground(colDim)
	faintStyle  = lipgloss.NewStyle().Foreground(colFaint)
	cursorStyle = lipgloss.NewStyle().Bold(true).Foreground(colAccent)
	okStyle     = lipgloss.NewStyle().Bold(true).Foreground(colOK)
	warnStyle   = lipgloss.NewStyle().Foreground(colWarn)
	errStyle    = lipgloss.NewStyle().Bold(true).Foreground(colErr)
	keyStyle    = lipgloss.NewStyle().Bold(true).Foreground(colAccent)
	hintStyle   = lipgloss.NewStyle().Foreground(colDim)
	ruleStyle   = lipgloss.NewStyle().Foreground(colFaint)

	// 面板：焦点面板用品牌紫描边，非焦点用结构灰
	panelBorderStyle   = lipgloss.NewStyle().Foreground(colFaint)
	panelBorderFocused = lipgloss.NewStyle().Foreground(colAccent)
	panelTitleStyle    = lipgloss.NewStyle().Bold(true).Foreground(colAccent)
	panelTitleMuted    = lipgloss.NewStyle().Bold(true).Foreground(colDim)

	// 选中行：整行深紫底，光标与文字都保持高对比
	rowSelected = lipgloss.NewStyle().
			Foreground(colOnAccent).
			Background(colAccentDeep).
			Bold(true)

	// 状态胶囊
	pillIdle   = lipgloss.NewStyle().Foreground(colDim)
	pillBusy   = lipgloss.NewStyle().Foreground(colOnAccent).Background(colAccentDeep).Bold(true).Padding(0, 1)
	pillOK     = lipgloss.NewStyle().Foreground(colOnAccent).Background(colOKDeep).Bold(true).Padding(0, 1)
	pillWarn   = lipgloss.NewStyle().Foreground(colOnAccent).Background(colWarnDeep).Bold(true).Padding(0, 1)
	pillErr    = lipgloss.NewStyle().Foreground(colOnAccent).Background(colErrDeep).Bold(true).Padding(0, 1)
	pillAccent = lipgloss.NewStyle().Foreground(colAccent).Bold(true)

	// 进度条：填充用品牌紫，空槽用结构灰
	progressFill  = lipgloss.NewStyle().Foreground(colAccent)
	progressEmpty = lipgloss.NewStyle().Foreground(colFaint)
)
