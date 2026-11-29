package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	defaultBackupKeep  = 3
	defaultWaitTimeout = 300
	fileMoveAttempts   = 40
	fileMoveInterval   = 250 * time.Millisecond
	unlockPollInterval = 300 * time.Millisecond
	lockHeartbeat      = 2 * time.Minute
	lockStaleAfter     = 15 * time.Minute

	updateDirName     = ".update"
	updateStateFile   = "state.json"
	updateJournalFile = "journal.json"
	updateSchema      = 2
	manifestFileName  = ".lunar_package_manifest.json"
	versionBeaconRel  = "local_data/config/version.json"
	staleWorkAge      = 24 * time.Hour
	backupDirName     = "backup"
	stagingDirName    = "staging"
	downloadDirName   = "download"
	trashDirName      = "trash"

	phasePrepared    = "prepared"
	phaseBackup      = "backup"
	phaseApplying    = "applying"
	phaseCommitted   = "committed"
	phaseRollingBack = "rolling_back"
	phaseRolledBack  = "rolled_back"
)

const defaultUpdaterYAML = `# 星月智能 · 更新器配置（不含发布令牌）
schema: 1
channel: stable

repo:
  owner: TayunStarry
  repo: LunarHarnessFlash
  read_token: null          # 公开仓库留空；私有仓库填只读令牌

channels:
  - id: stable
    name: 稳定通道
    tag_regex: '^v[0-9]{2}\.[0-9]{4}\.[0-9]{4}$'
    prerelease: false
  - id: beta
    name: 测试通道
    tag_regex: '^beta-v[0-9]{2}\.'
    prerelease: true
  - id: dev
    name: 开发通道
    tag_regex: '^dev-v[0-9]{2}\.'
    prerelease: true

# 主程序文件：用于启动时定位并终止正在运行的星月智能
program_files:
  - Lunar_Harness.exe

target_dir: "."
terminate_grace_seconds: 15
terminate_kill_descendants: true

backup_keep: 3
download_timeout_seconds: 1800
download_retries: 3

restart_after_install: true
relaunch_on_exit: true
restart_args: []
`

func updaterConfigPath(root string) string {
	return filepath.Join(root, "local_data", "config", "updater.yaml")
}

func loadUpdaterConfig(root string) (*UpdaterConfig, error) {
	path := updaterConfigPath(root)
	var cfg UpdaterConfig
	if err := readYAMLFile(path, &cfg); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("未找到更新器配置: %s（可删除后由更新器自动生成）", path)
		}
		return nil, err
	}
	if cfg.Repo == nil {
		cfg.Repo = &RepoConfig{}
	}
	cfg.GiteeOwner = cfg.Repo.Owner
	cfg.GiteeRepo = cfg.Repo.Repo
	cfg.GiteeToken = cfg.Repo.Token
	if cfg.Channel == "" {
		cfg.Channel = "stable"
	}
	if len(cfg.Channels) == 0 {
		cfg.Channels = []ChannelConfig{{ID: "stable", Name: "稳定通道", TagRegex: `^v[0-9]{2}\.[0-9]{4}\.[0-9]{4}$`}}
	}
	if len(cfg.ProgramFiles) == 0 {
		cfg.ProgramFiles = []string{"Lunar_Harness.exe"}
	}
	if cfg.BackupKeep <= 0 {
		cfg.BackupKeep = defaultBackupKeep
	}
	if cfg.TerminateGraceSeconds <= 0 {
		cfg.TerminateGraceSeconds = 15
	}
	if cfg.DownloadRetries <= 0 {
		cfg.DownloadRetries = 3
	}
	if cfg.DownloadTimeoutSecs <= 0 {
		cfg.DownloadTimeoutSecs = 1800
	}
	return &cfg, nil
}

func ensureUpdaterConfig(root string) (*UpdaterConfig, error) {
	if _, err := os.Stat(updaterConfigPath(root)); os.IsNotExist(err) {
		if werr := writeFileAtomic(updaterConfigPath(root), []byte(defaultUpdaterYAML), 0o644); werr != nil {
			return nil, fmt.Errorf("生成默认更新器配置失败: %w", werr)
		}
		logf("[INFO] 已生成默认更新器配置: %s", updaterConfigPath(root))
	}
	return loadUpdaterConfig(root)
}

func (c *UpdaterConfig) channelByID(id string) *ChannelConfig {
	for i := range c.Channels {
		if strings.EqualFold(c.Channels[i].ID, id) {
			return &c.Channels[i]
		}
	}
	return nil
}

func (c *UpdaterConfig) effectiveChannel() *ChannelConfig {
	if ch := c.channelByID(c.Channel); ch != nil {
		return ch
	}
	return &c.Channels[0]
}

func resolveTargetRoot(c *UpdaterConfig) (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	base := filepath.Dir(exe)
	if c == nil || c.TargetDir == "" || c.TargetDir == "." {
		return base, nil
	}
	if filepath.IsAbs(c.TargetDir) {
		return c.TargetDir, nil
	}
	return filepath.Abs(filepath.Join(base, c.TargetDir))
}
