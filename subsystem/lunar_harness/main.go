package main

import (
	"flag"
	"fmt"
	"os"
	"time"

	"LunarSubsystem/LunarHarness/app"
	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/logbuf"
	"LunarSubsystem/LunarHarness/engine/logger"
	"LunarSubsystem/LunarHarness/engine/runmode"
	"LunarSubsystem/LunarHarness/engine/sound"
	"LunarSubsystem/LunarHarness/internal/instance"
	"LunarSubsystem/LunarHarness/internal/version"
	"LunarSubsystem/LunarHarness/server"
)

// main 程序唯一入口（Windows 上只有控制台形态）：
// 先做单实例闸门，再接管 stdout 日志管线，随后走标准装配流程，
// 最后以全屏 Astral Deck 终端控制台承载运行状态监控、执行流程、智能体实况、
// 参数配置与日志查看/导出（旧 Bubble Tea 控制台不再作为主界面），
// 并由宿主导入前自动打开前端群聊窗口（开发者模式下不自动弹出，窗口全关不退出控制台）。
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
	// local_data/logs/app-YYYYMMDD.log（与常规日志同一文件，扁平落盘），
	// 而不是只落在被管道接走、随进程一起消失的 stderr。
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
	logbuf.Install()

	// 构建版本号注入控制台：运行实况屏显示本次编译产物的版本。
	logbuf.SetBuildVersion(version.Tag())

	// 预绑定监听器交由 HTTP 服务复用（避免预检与正式绑定之间的竞态窗口）
	server.SetPreboundListener(ln)

	// 版本信标：启动时把本次构建版本写到 local_data/config/version.json。
	// 这是主程序唯一与更新相关的动作——版本管理器只读该文件判断当前版本，
	// 下载 / 安装 / 回滚全部由 subsystem/lunar_version_manager 独立完成。
	if err := writeVersionBeacon(version.Tag()); err != nil {
		logger.Warn("LunarHarness", "版本信标写入失败（版本管理器将退回安装状态记录）：%v", err)
	}

	// 运行模式同步：纯服务器模式走完整装配 + 门控（见 app/pure_server_mode.go），
	// 不再为 -ai-server 保留独立的轻量启动路径。
	app.InitPureServerMode()

	// 装配各子系统（传输层 / 人格层 / 引擎层 / HTTP 服务；日志经管线进入遥测与 Astral Deck）
	app.Assemble()

	// 可观测性与人工中断钩子：流式实况、模型计量、KV 统计与取消运行入口
	app.WireObservabilityHooks()

	// 打开前端群聊窗口（/）。记忆库、数据库与琉璃应用界面由前端按需打开。
	// 开发诊断模式（system.developer 或 --developer）下不主动弹出前端，避免抢占焦点。
	// 纯服务器模式下前端暂停，不自动打开；关闭开关后由切换入口恢复。
	if runmode.PureServerMode() {
		logger.Info("LunarHarness", "纯服务器模式：跳过自动打开前端群聊窗口")
	} else if config.Developer {
		logger.Info("LunarHarness", "开发诊断模式：跳过自动打开前端群聊窗口")
	} else {
		app.OpenFrontendChat()
	}

	// Astral Deck 全屏控制台（tcell）：阻塞直至用户退出（Ctrl+C / q / 退出确认）
	// HTTPS 共享代理由控制台宿主后端按 system.auto_https_proxy 接管启停。
	if err := app.RunAstralDeck(app.AstralOptionsFromConfig()); err != nil {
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
//  1. 必须在 logbuf.Install() **之前**调用——此后 stdout/stderr 会被日志管线接管，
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
