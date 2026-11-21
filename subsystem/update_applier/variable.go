package main

import (
	"flag"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// ==== 更新器常量与参数集中区 ====

const (
	// defaultBackupKeep 未显式配置时的备份保留次数
	defaultBackupKeep = 3
	// defaultWaitTimeout 等待主程序退出的默认超时（秒）
	defaultWaitTimeout = 300
	// fileMoveAttempts 单文件搬迁的尝试次数（应对主程序退出/句柄释放延迟）
	fileMoveAttempts = 40
	// fileMoveInterval 单文件搬迁重试间隔
	fileMoveInterval = 250 * time.Millisecond
	// unlockPollInterval 主程序文件解锁探测的轮询间隔
	unlockPollInterval = 300 * time.Millisecond
	// lockHeartbeat 持有单实例锁时刷新时间戳的间隔（避免长时间开窗被误判为过期锁）
	lockHeartbeat = 2 * time.Minute
)

// ==== 事务核心常量 ====

const (
	// updateDirName 更新器工作区目录名（位于程序根目录，与目标同卷）
	updateDirName = ".update"
	// updateStateFile 安装状态文件名
	updateStateFile = "state.json"
	// updateJournalFile 事务日志文件名
	updateJournalFile = "journal.json"
	// applyLockFile 单实例锁文件名
	applyLockFile = "apply.lock"
	// updateSchema 事务日志与状态的版本号
	updateSchema = 1
	// manifestFileName 更新包内文件清单的保留名（位于包根目录）
	manifestFileName = ".lunar_update_manifest.json"
	// versionBeaconRel 主程序版本信标相对路径（主程序启动时只读写出）
	versionBeaconRel = "local_data/config/version.json"
	// staleWorkAge 无事务日志时可清理的下载/解压残留年龄
	staleWorkAge = 24 * time.Hour
	// backupDirName 备份子目录名
	backupDirName = "backup"
	// stagingDirName 解压子目录名
	stagingDirName = "staging"
	// downloadDirName 下载子目录名
	downloadDirName = "download"
	// trashDirName 回滚暂存子目录名
	trashDirName = "trash"
)

// ==== 事务阶段 ====

const (
	// phasePrepared 计划已落盘，尚未改动目标
	phasePrepared = "prepared"
	// phaseBackup 正在把旧文件移入备份
	phaseBackup = "backup"
	// phaseApplying 正在把新文件移入目标
	phaseApplying = "applying"
	// phaseCommitted 新文件与状态均已落盘
	phaseCommitted = "committed"
	// phaseRollingBack 正在回滚
	phaseRollingBack = "rolling_back"
	// phaseRolledBack 回滚完成
	phaseRolledBack = "rolled_back"
)

// ==== TUI 常量 ====

const (
	// uiBrand 标题栏品牌名
	uiBrand = "星月智能 · 更新器"
	// uiLogLimit 内存日志环形缓冲上限
	uiLogLimit = 500
	// uiNoticeTTL 结果提示保留时长
	uiNoticeTTL = 8 * time.Second
	// logRingLimit 内存日志缓冲行数（界面补读上限）
	logRingLimit = uiLogLimit
	// uiFrameMinWidth / uiFrameMinHeight 可交互的最小终端尺寸
	// 高度 = 标题 4 行 + 操作 9 行 + 任务 5 行 + 日志 5 行（含面板边框）+ 键位栏 1 行
	uiFrameMinWidth  = 52
	uiFrameMinHeight = 24
	// uiSizePollInterval 终端尺寸轮询间隔（Windows 上 bubbletea 不主动上报缩放）
	uiSizePollInterval = 250 * time.Millisecond
	// uiLogPaneMin 日志区最少行数
	uiLogPaneMin = 3
)

// 焦点区域
const (
	focusActions = iota
	focusLogs
)

// 操作项（单屏菜单顺序）
const (
	actionCheck = iota
	actionInstall
	actionPick
	actionPublish
	actionPack
	actionOpenLog
	actionQuit
	actionCount
)

// actionNames 操作菜单文案
var actionNames = [actionCount]string{
	"检查更新",
	"下载并安装",
	"选择版本",
	"打包并上传",
	"仅打包（不上传）",
	"打开日志目录",
	"退出",
}

// installStage* 安装流水线阶段（界面展示用，与事务阶段区分）
const (
	stageIdle       = "idle"
	stageChecking   = "checking"
	stageDownload   = "download"
	stageArchive    = "archive"
	stageExtracting = "extract"
	stageManifest   = "manifest"
	stageWaiting    = "waiting"
	stagePrepared   = "prepared"
	stageBackup     = "backup"
	stageApplying   = "applying"
	stageCommitted  = "committed"
	stageRolledBack = "rolled_back"
	stageFailed     = "failed"
)

// defaultTarget 程序根目录默认值：更新器与主程序同层编译，取自身所在目录
func defaultTarget() string {
	if exe, err := os.Executable(); err == nil {
		return filepath.Dir(exe)
	}
	return "."
}

var (
	// targetDir 覆盖目标（程序根目录，默认取自身所在目录——与主程序同层）
	targetDir = flag.String("target", defaultTarget(), "程序根目录（覆盖目标，默认为自身所在目录）")
	// logPath 日志文件路径（空时写入 {target}/local_data/logs/update_apply.log）
	logPath = flag.String("log", "", "日志文件路径（空时写入 target/local_data/logs/update_apply.log）")
	// headless 不进入 TUI：用于运维脚本（配合 -pack / -publish）
	headless = flag.Bool("headless", false, "不进入 TUI，按 -pack / -publish 执行一次后退出")
	// packOnly 仅打包（不联网）
	packOnly = flag.Bool("pack", false, "仅生成更新包分卷与清单，不上传")
	// publishNow 打包并上传到 Gitee Release
	publishNow = flag.Bool("publish", false, "打包并上传到 Gitee Release")
	// versionFlag 打包/发布使用的版本号（空时自动生成）
	versionFlag = flag.String("version", "", "打包/发布使用的版本号（空时自动生成）")
	// waitTimeout 等待主程序退出的超时（秒）
	waitTimeout = flag.Int("timeout", defaultWaitTimeout, "等待主程序退出的超时（秒）")
)

var (
	// backupKeep 覆盖前备份的保留次数（启动时由 release.yaml 的 backup_keep 覆盖）
	backupKeep = defaultBackupKeep
	// logFile 日志文件句柄（打开失败时为 nil，仅回退标准输出）
	logFile *os.File
	// logHook 日志钩子：TUI 运行时接管日志输出，避免 stdout 污染界面
	logHook func(string)
	// logFilePath 实际日志文件路径（空表示未落盘）
	logFilePath string
	// logInitErr 日志初始化失败原因（目录不可写 / 文件打不开），界面与标准错误都要能看到
	logInitErr error

	// logRing 内存日志环形缓冲：界面按 Seq 补读，避免通道拥塞时丢日志
	logRingMu  sync.Mutex
	logRing    []logEntry
	logRingSeq int64
)

// logSink 输出一条已格式化的日志行（内存缓冲 + 文件始终落盘，控制台由 logHook 决定）
func logSink(line string) {
	rememberLog(line)
	if logHook != nil {
		logHook(line)
	} else {
		_, _ = os.Stdout.WriteString(line + "\n")
	}
	if logFile != nil {
		_, _ = logFile.WriteString(line + "\n")
	}
}

// rememberLog 记录一条日志到内存环形缓冲
func rememberLog(line string) {
	logRingMu.Lock()
	defer logRingMu.Unlock()
	logRingSeq++
	logRing = append(logRing, logEntry{Seq: logRingSeq, Line: line})
	if len(logRing) > logRingLimit {
		logRing = logRing[len(logRing)-logRingLimit:]
	}
}

// readLogRing 取出 after 之后的所有日志行，返回新游标
func readLogRing(after int64) ([]logEntry, int64) {
	logRingMu.Lock()
	defer logRingMu.Unlock()
	out := make([]logEntry, 0, 8)
	last := after
	for _, e := range logRing {
		if e.Seq > after {
			out = append(out, e)
			last = e.Seq
		}
	}
	return out, last
}

// logLocationText 日志落盘位置（界面展示用）
func logLocationText() string {
	if logInitErr != nil {
		return "写入失败：" + logInitErr.Error()
	}
	if logFilePath == "" {
		return "未启用文件日志"
	}
	return logFilePath
}
