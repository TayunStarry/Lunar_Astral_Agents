package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	updateDirName     = ".update"
	updateStateFile   = "state.json"
	updateJournalFile = "journal.json"
	updateSchema      = 3
	manifestFileName  = ".lunar_package_manifest.json"
	versionBeaconRel  = "local_data/config/version.json"
	staleWorkAge      = 24 * time.Hour
	backupDirName     = "backup"
	stagingDirName    = "staging"
	downloadDirName   = "download"
	trashDirName      = "trash"

	publishDirName   = ".publish"
	publishStateFile = "ledger.json"

	phasePrepared    = "prepared"
	phaseBackup      = "backup"
	phaseApplying    = "applying"
	phaseCommitted   = "committed"
	phaseRollingBack = "rolling_back"
	phaseRolledBack  = "rolled_back"
)

// ==== 日志 ====

var (
	logFile     *os.File
	logFilePath string
	logMu       sync.Mutex
	logBuffer   []string
)

// backupKeep 安装事务保留的历史备份份数（启动时由配置 backup_keep 覆盖）。
var backupKeep = 3

func logf(format string, v ...any) {
	msg := time.Now().Format("2006-01-02 15:04:05") + "  " + fmt.Sprintf(format, v...)
	logMu.Lock()
	logBuffer = append(logBuffer, msg)
	if len(logBuffer) > 400 {
		logBuffer = logBuffer[len(logBuffer)-400:]
	}
	logMu.Unlock()
	if logFile != nil {
		fmt.Fprintln(logFile, msg)
	} else {
		fmt.Println(msg)
	}
}

func closeLog() {
	if logFile != nil {
		_ = logFile.Close()
		logFile = nil
	}
}

func initLog(root string) error {
	path := filepath.Join(root, "local_data", "logs", "manager", "manager-"+time.Now().Format("20060102")+".log")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	logFile = f
	logFilePath = path
	return nil
}

func recentLogs() []string {
	logMu.Lock()
	defer logMu.Unlock()
	out := make([]string, len(logBuffer))
	copy(out, logBuffer)
	return out
}

// ==== 工作区路径 ====

func updateRoot(target string) string { return filepath.Join(target, updateDirName) }
func statePath(target string) string  { return filepath.Join(updateRoot(target), updateStateFile) }
func journalPath(target string) string {
	return filepath.Join(updateRoot(target), updateJournalFile)
}
func stagingRoot(target string) string  { return filepath.Join(updateRoot(target), stagingDirName) }
func backupRoot(target string) string   { return filepath.Join(updateRoot(target), backupDirName) }
func downloadRoot(target string) string { return filepath.Join(updateRoot(target), downloadDirName) }
func trashRoot(target string) string    { return filepath.Join(updateRoot(target), trashDirName) }
func lockDir(root string) string        { return filepath.Join(updateRoot(root), "locks") }
func managerLockPath(root string) string {
	return filepath.Join(lockDir(root), "manager.lock")
}
func cachePath(root, channel string) string {
	return filepath.Join(updateRoot(root), "cache", "releases", channel+".json")
}

// packagesRoot 构建产物根目录（与既有 .publish 账本一致）。
func packagesRoot(root string) string { return filepath.Join(root, publishDirName, "packages") }
func ledgerPath(root string) string   { return filepath.Join(root, publishDirName, publishStateFile) }

// ==== 状态读写 ====

func readState(target string) (*State, error) {
	var st State
	if err := readJSONFile(statePath(target), &st); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	return &st, nil
}

func writeState(target string, st *State) error {
	return writeJSONAtomic(statePath(target), st)
}

func versionBeaconPath(target string) string {
	return filepath.Join(target, filepath.FromSlash(versionBeaconRel))
}

func readVersionBeacon(target string) string {
	var b VersionBeacon
	if err := readJSONFile(versionBeaconPath(target), &b); err != nil {
		return ""
	}
	return b.Version
}

func readVersionBeaconFull(target string) *VersionBeacon {
	var b VersionBeacon
	if err := readJSONFile(versionBeaconPath(target), &b); err != nil {
		return nil
	}
	return &b
}

func writeVersionBeacon(target string, b *VersionBeacon) error {
	if b == nil {
		return nil
	}
	return writeJSONAtomic(versionBeaconPath(target), b)
}

// currentVersion 当前版本：优先版本信标，其次安装状态，最后空串。
func currentVersion(target string) string {
	if v := readVersionBeacon(target); v != "" {
		return v
	}
	if st, err := readState(target); err == nil && st != nil {
		return st.Version
	}
	return ""
}

// currentAppVersion 与 currentVersion 等价，保留旧命名供构建/版本建议使用。
func currentAppVersion(root string) string { return currentVersion(root) }

// currentComponents 读取已安装组件版本表。
func currentComponents(target string) map[string]string {
	st, err := readState(target)
	if err != nil || st == nil || st.Components == nil {
		return map[string]string{}
	}
	return st.Components
}

func newNonce() string {
	return time.Now().Format("20060102-150405.000000")
}

// safetyCheck 启动时确认程序根可用。
func ensureRootDir(root string) error {
	info, err := os.Stat(root)
	if err != nil {
		return fmt.Errorf("程序根目录不可用: %w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("程序根路径不是目录: %s", root)
	}
	return nil
}
