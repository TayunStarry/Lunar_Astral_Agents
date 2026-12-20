// Command astral is the Astral Deck terminal observation console.
//
// It is an independent TUI (tcell) that talks to the runtime only through the
// versioned deck/v1 contract. It never imports the legacy console packages.
package main

import (
	"flag"
	"fmt"
	"os"

	"LunarSubsystem/AstralDeck/internal/backend"
	"LunarSubsystem/AstralDeck/internal/httpdeck"
	"LunarSubsystem/AstralDeck/internal/ui"
)

const defaultGateway = "http://127.0.0.1:18764"

func main() {
	var (
		demo     = flag.Bool("demo", false, "使用内置演示数据源（不连接网关）")
		gateway  = flag.String("gateway", "", "astral-gateway 地址（默认 "+defaultGateway+"；指定后覆盖 --demo）")
		noColor  = flag.Bool("no-color", false, "关闭颜色，仅用字形与反显表达状态")
		ascii    = flag.Bool("ascii", false, "使用 ASCII 边框与状态字形")
		noMouse  = flag.Bool("no-mouse", false, "关闭鼠标捕获")
		reduced  = flag.Bool("reduced-motion", false, "降低刷新频率（1 秒），减少动态重绘")
		exportTo = flag.String("export-dir", backend.DefaultExportDir(), "导出目录（仅演示后端直接使用；网关模式以服务端为准）")
		logDir   = flag.String("log-dir", "", "演示后端日志落盘目录（分段 JSONL；留空仅内存）")
		logSegMB = flag.Int64("log-segment-mb", 4, "单段日志滚动阈值 MiB（--log-dir 生效时）")
		logDays  = flag.Int("log-retention-days", 7, "日志保留天数；<=0 关闭按天清理")
		logMaxMB = flag.Int64("log-max-mb", 64, "日志持久化总大小上限 MiB；<0 关闭上限")
	)
	flag.Usage = func() {
		fmt.Fprintf(flag.CommandLine.Output(), "Astral Deck — 现代化终端观测台（deck/v1）\n\n")
		fmt.Fprintf(flag.CommandLine.Output(), "用法:\n  astral --demo\n  astral --gateway http://127.0.0.1:18764\n\n选项:\n")
		flag.PrintDefaults()
	}
	flag.Parse()

	var be backend.Backend
	gatewayMode := *gateway != "" || !*demo
	if gatewayMode {
		base := *gateway
		if base == "" {
			base = defaultGateway
		}
		be = httpdeck.NewHTTP(base)
	} else {
		maxBytes := *logMaxMB << 20
		if *logMaxMB < 0 {
			maxBytes = -1
		}
		be = backend.NewDemo(backend.DemoOptions{
			ExportDir: *exportTo, LogDir: *logDir, LogSegmentBytes: *logSegMB << 20,
			LogRetentionDays: *logDays, LogMaxBytes: maxBytes,
		})
	}
	defer be.Close()

	th := ui.NewTheme(*noColor, *ascii)
	th.NoMouse = *noMouse
	th.ReducedMotion = *reduced
	app := ui.NewApp(be, th, *exportTo)
	if err := app.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "astral:", err)
		os.Exit(1)
	}
}
