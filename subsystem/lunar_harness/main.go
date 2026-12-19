package main

import (
	"flag"
	"fmt"
	"os"
	"time"

	"LunarSubsystem/LunarHarness/app"
	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/console"
	"LunarSubsystem/LunarHarness/engine/console/logger"
	"LunarSubsystem/LunarHarness/engine/sound"
	"LunarSubsystem/LunarHarness/internal/instance"
	"LunarSubsystem/LunarHarness/internal/version"
	"LunarSubsystem/LunarHarness/server"
)

// main 程序唯一入口（Windows 上只有控制台形态）：
// 先做单实例闸门，再接管 stdout 日志管线，随后走标准装配流程，
// 最后以全屏 TUI 控制台承载日志视图、运行状态、智能体实况与运维功能，
// 并由控制台代为打开前端群聊窗口（开发者模式下不自动弹出，窗口全关不退出控制台）。
//
// 框架定位是 Lunar Harness Flash：轻量上下文密度 + 快速上下文交接。统一推理引擎
// 按「模型指纹 + 智能体标识」保存完整上下文 KV 快照，模型卸载时寄存、重新装载时
// 恢复；智能体互调与模型切换不重复 prefill。
func main() {
	flag.Parse()

	// 关闭助手模式：由单实例闸门或编译脚本自拉起，处置旧实例后立即退出。
	// 必须在崩溃接管与子系统装配之前分流，避免助手进程自己也去抢端口。
	if pid, ok := instance.CloseInstanceArg(flag.Args()); ok {
		os.Exit(instance.CloseInstance(pid))
	}

	// 崩溃输出必须最早期接管：此后任何 goroutine 的未恢复 panic 都会写进
	// local_data/logs/crash.log，而不是只落在被管道接走、随进程一起消失的 stderr。
	installCrashOutput()

	// 单实例闸门：必须在装配任何子系统之前。
	// Windows 允许同一端口被多个套接字绑定（Go 不设置 SO_EXCLUSIVEADDRUSE），
	// 重复启动时两个实例会同时「监听成功」——后启动者接管 HTTP 端口、两边各自拉起模型服务
	// 并互抢端口，表现为「前端 404 → 前后端一起崩溃退出」，且因为没有可见提示而被当成崩溃。
	//
	// 端口被占用且确有本程序的旧实例在运行时，销毁旧的、启动新的：
	// 关闭旧实例的控制台窗口让它按正常路径退出（同时收掉终端页面），超时再强制终止。
	ln, err := server.ListenInstance(config.BasicPort, config.AllowLAN)
	if err != nil {
		if instance.TerminateRunning() {
			ln, err = server.ListenInstance(config.BasicPort, config.AllowLAN)
		}
		if err != nil {
			exitVisible(err.Error() + "\n  端口仍被占用：未发现可关闭的旧实例，或旧实例未能退出。\n" +
				"  请检查占用端口的程序，或用 -basic-port 指定不同端口。")
		}
	}
	// 日志管线安装必须最早期：接管 stdout/stderr，启动期日志不逃逸到终端
	console.Install()

	// 构建版本号注入控制台：运行实况屏显示本次编译产物的版本。
	console.SetBuildVersion(version.Tag())

	// 纯 AI 服务模式：同一个可执行文件，只装载统一推理引擎与模型服务端点。
	// 人格层、生活系统、分镜与前端一律不装配——这是「把 Selenode 当 AI 服务器用」
	// 的唯一形态，不再单独编译第二个 exe。
	if config.AIServerMode {
		if err := app.RunAIServer(ln); err != nil {
			logger.Error("LunarHarness", "纯 AI 服务模式异常退出: %v", err)
		}
		instance.ReleaseConsole()
		os.Exit(0)
	}

	// 预绑定监听器交由 HTTP 服务复用（避免预检与正式绑定之间的竞态窗口）
	server.SetPreboundListener(ln)

	// 版本信标：启动时把本次构建版本写到 local_data/config/version.json。
	// 这是主程序唯一与更新相关的动作——版本管理器只读该文件判断当前版本，
	// 下载 / 安装 / 回滚全部由 subsystem/lunar_version_manager 独立完成。
	if err := writeVersionBeacon(version.Tag()); err != nil {
		logger.Warn("LunarHarness", "版本信标写入失败（版本管理器将退回安装状态记录）：%v", err)
	}

	// 端口基准注入 TUI：代理屏的提示值必须来自真实配置。
	console.SetProxyDefaults(config.BasicPort, config.ProxyPort, map[int]string{
		config.BasicPort: "Web 服务（前端与 API）",
	})

	// HTTPS 桥接自动启动：由 system.auto_https_proxy 控制（默认关闭）。
	// 开启后控制台首帧即用默认参数（BasicPort / ProxyPort / 首个本机 IP）启动代理，
	// 代理屏仍可随时手动停止或改参数重启。
	console.SetAutoProxyStart(config.AutoHTTPSProxy)

	// 装配各子系统（传输层 / 人格层 / 引擎层 / HTTP 服务；日志经管线进入 TUI 视图）
	app.Assemble()

	// 前端管理钩子：在线探针与窗口唤起器注入 TUI 管理屏
	app.WireTUIFrontendHooks()

	// 数据导出钩子：控制台「数据导出」屏据此把原始日志 / 智能体上下文落盘
	app.WireTUIDataDumpHooks()

	// 控制台观测与人工入口钩子：工具列表、核心智能实况计量、桌面操纵入口
	app.WireTUIEngineHooks()

	// 统一推理运行时状态钩子：控制台「推理实况」屏展示引擎就绪、后端与槽位在位
	app.WireTUIRuntimeHooks()

	// 打开前端群聊窗口（/）。资源库与琉璃应用界面由前端按需打开。
	// 开发者模式（system.developer 或 --developer）下**不主动弹出前端**：
	// 调试时只看控制台即可，避免窗口抢占焦点、遮挡日志；
	// 需要看页面时仍可在「运行实况」屏的前端窗口区块手动唤起（入口键 1）。
	if config.Developer {
		logger.Info("LunarHarness", "开发者模式：跳过自动打开前端群聊窗口（可在控制台「运行实况」按 1 手动唤起）")
	} else {
		app.OpenFrontendChat()
	}

	// TUI 全屏控制台：阻塞直至用户退出（主菜单 x / Ctrl+C / 中断信号）
	if err := console.Run(); err != nil {
		logger.Error("LunarHarness", "TUI 控制台异常退出: %v", err)
	}

	// 控制台退出后优雅关闭全部子系统
	app.GracefulShutdown("TUI 控制台已退出")

	// 关闭终端：一般退出时一并解除控制台挂接，独立控制台随最后一个客户端离开销毁，
	// 避免在编译等场景下遗留一个已经失去机能的终端页面（与用户共用终端时不影响对方）。
	instance.ReleaseConsole()

	// 确保进程彻底退出（Windows 上 WebView2 COM 可能残留引用）
	os.Exit(0)
}

// exitVisible 打印启动期致命错误并退出。
//
// 两条硬要求：
//  1. 必须在 console.Install() **之前**调用——此后 stdout/stderr 会被日志管线接管，
//     写出去的内容只会进 TUI 的环形缓冲，在控制台界面上永远看不到（这正是"窗口一闪
//     就没了、完全不知道发生了什么"的成因）；
//  2. 双击启动时控制台会随进程退出而关闭，因此要留出阅读时间，否则再清楚的原因也读不到。
func exitVisible(msg string) {
	fmt.Fprintf(os.Stderr, "\n[星月智能] 启动失败：%s\n\n", msg)
	fmt.Fprintln(os.Stderr, "（本窗口将在 15 秒后自动关闭，按回车立即退出）")
	// 端口被占用等服务级启动失败：日志管线尚未安装，直接同步播放失败音效
	sound.FailureBlocking()
	done := make(chan struct{})
	go func() {
		b := make([]byte, 1)
		_, _ = os.Stdin.Read(b)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(15 * time.Second):
	}
	os.Exit(1)
}
