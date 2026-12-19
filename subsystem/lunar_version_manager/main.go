package main

// 星月智能 · 版本管理器（Lunar_VersionManager.exe）
//
// 面向普通用户的图形化版本管理器：
//   - 启动第一动作关闭主程序（LunarHarnessFlash / Lunar_Harness.exe）
//   - 在线更新：从 Git 仓库拉取 update / diff / engine / full 包，下载、校验、事务安装
//   - 打包发布：自由组合 exe / dll / apk / 文档等文件或文件夹，制作完整包与差分包并上传
//   - 模型库：按内嵌链接表从 ModelScope 下载 GGUF（模型不再打包）
//   - 外观：浅色 / 深色 / 跟随系统，内置背景预设与图片导入
//
// 界面为本地 WebUI（WebView2 原生窗口），不暴露终端。后端仍是同一个 Go 进程。

import (
	"flag"
	"fmt"
	"os"
)

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	fs := flag.NewFlagSet("Lunar_VersionManager", flag.ContinueOnError)
	rootFlag := fs.String("root", "", "程序根目录（默认：可执行文件所在目录）")
	channelFlag := fs.String("channel", "", "覆盖配置中的通道（stable/beta/dev）")
	noWindow := fs.Bool("no-window", false, "只启动本地服务，不打开窗口（仅用于调试）")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	root, err := resolveRoot(*rootFlag)
	if err != nil {
		showFatal("无法确定程序目录", err.Error())
		return 1
	}
	if err := ensureRootDir(root); err != nil {
		showFatal("程序目录不可用", err.Error())
		return 1
	}
	if err := initLog(root); err != nil {
		showFatal("初始化日志失败", err.Error())
		return 1
	}
	defer closeLog()
	logf("[INFO] 版本管理器启动 root=%s", root)

	cfg, err := ensureManagerConfig(root)
	if err != nil {
		showFatal("读取配置失败", err.Error())
		return 1
	}
	if *channelFlag != "" {
		cfg.Channel = *channelFlag
	}
	if cfg.channelByID(cfg.Channel) == nil {
		showFatal("通道无效", fmt.Sprintf("配置中的通道 %q 不存在", cfg.Channel))
		return 1
	}
	backupKeep = cfg.BackupKeep

	// 启动第一动作：关闭主程序，失败则不进入界面
	wasRunning, err := stopRunningMain(root, cfg)
	if err != nil {
		logf("[ERROR] %v", err)
		showFatal("无法关闭主程序", err.Error())
		return 1
	}

	unlock, err := acquireManagerLock(root)
	if err != nil {
		logf("[ERROR] %v", err)
		showFatal("版本管理器已在运行", err.Error())
		return 1
	}
	stopHB := make(chan struct{})
	go heartbeatLoop(managerLockPath(root), stopHB)

	if recovered, rerr := RecoverOnStart(root); rerr != nil {
		logf("[ERROR] %v", rerr)
		showFatal("恢复上次安装失败", rerr.Error())
		close(stopHB)
		unlock()
		return 1
	} else if recovered {
		logf("[INFO] 启动时已从上次中断的安装事务回滚")
	}

	app, err := newApp(root, cfg, wasRunning)
	if err != nil {
		showFatal("初始化失败", err.Error())
		close(stopHB)
		unlock()
		return 1
	}
	url, srv, err := startServer(app)
	if err != nil {
		showFatal("启动界面服务失败", err.Error())
		close(stopHB)
		unlock()
		return 1
	}
	app.server = srv
	logf("[INFO] 本地界面已启动 %s", url)

	if *noWindow {
		fmt.Println(url)
		<-app.quitCh
	} else {
		runDesktop(url, app.quitCh)
	}
	app.shutdown()

	close(stopHB)
	unlock()

	if cfg.RelaunchOnExit && app.relaunchRequested() {
		exe := app.pathOf(cfg.Paths.Exe)
		if err := restartProgram(exe, cfg.RestartArgs); err != nil {
			logf("[WARN] 重启主程序失败: %v", err)
		} else {
			logf("[INFO] 已拉起主程序: %s", exe)
		}
	}
	return 0
}
