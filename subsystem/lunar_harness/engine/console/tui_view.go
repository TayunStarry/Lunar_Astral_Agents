package console

// tui_view.go 控制台 TUI 的渲染分发与屏元信息。

// View 渲染分发
func (m appModel) View() string {
	if m.width == 0 {
		return "正在初始化界面…"
	}
	if m.help {
		return m.viewHelp()
	}

	switch m.screen {
	case screenAgent:
		return m.viewAgent()
	case screenStats:
		return m.viewStats()
	case screenShared:
		return m.viewShared()
	case screenLogs:
		return m.viewSystemLogs()
	case screenPorts:
		return m.viewPorts()
	case screenDump:
		return m.viewDump()
	case screenTools:
		return m.viewTools()
	}
	return ""
}

// screenMeta 当前屏的展示名、上下文与键位（同一份数据驱动标题栏、底栏与帮助页）
func (m appModel) screenMeta() (name, context string, keys []keyHint) {
	switch m.screen {
	case screenAgent:
		return "推理实况", "", agentKeys(m.agent)
	case screenStats:
		return "运行实况", statsContext(m), statsKeys(m)
	case screenShared:
		return "共享与前端", sharedContext(m), sharedKeys(m)
	case screenLogs:
		return "系统日志 · " + logCategoryTitles[m.logCat], "", logsKeys()
	case screenPorts:
		return "端口释放", "", portsKeys()
	case screenDump:
		return "数据导出", dumpContextLine(m.dump), dumpKeys(m.dump)
	case screenTools:
		return "工具列表", toolsContextLine(m.tools), toolsKeys()
	}
	return "未知", "", nil
}
