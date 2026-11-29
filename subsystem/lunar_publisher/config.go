package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

const defaultPublisherYAML = `# 星月智能 · 发布器配置
# 本文件含发布令牌，已被 .gitignore 排除，禁止提交、禁止随包分发。
schema: 1
channel: stable

repo:
  owner: TayunStarry
  repo: LunarHarnessFlash
  branch: main
  token: null

paths:
  exe: Lunar_Harness.exe
  apk: Lunar_Android.apk
  updater: Lunar_Updater.exe
  publisher: Lunar_Publisher.exe
  engine_dir: local_data/engine
  models_dir: local_data/models
  docs_dir: local_data/references
  extensions_dir: local_data/package
  output_dir: .publish/packages
  seven_zip: null

channels:
  - id: stable
    name: 稳定通道
    tag_prefix: v
    tag_regex: '^v[0-9]{2}\.[0-9]{4}\.[0-9]{4}$'
  - id: beta
    name: 测试通道
    tag_prefix: beta-v
    tag_regex: '^beta-v[0-9]{2}\.[0-9]{4}\.[0-9]{4}$'
  - id: dev
    name: 开发通道
    tag_prefix: dev-v
    tag_regex: '^dev-v[0-9]{2}\.[0-9]{4}\.[0-9]{4}$'

online:
  local_only_kinds: [model, full]
  local_only_over_mb: 300
  prompt_upload: true
  update_auto_upload: true

storage:
  quota_mb: 1024
  volume_mb: 95
  keep_versions: 10

pack_level: 9
notes_dir: local_data/release-notes
`

const defaultUpdaterYAMLForPublisher = `# 星月智能 · 更新器配置（不含发布令牌）
schema: 1
channel: stable

repo:
  owner: TayunStarry
  repo: LunarHarnessFlash
  read_token: null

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

type legacyRelease struct {
	GiteeOwner   string   `json:"gitee_owner" yaml:"gitee_owner"`
	GiteeRepo    string   `json:"gitee_repo" yaml:"gitee_repo"`
	GiteeToken   string   `json:"gitee_token" yaml:"gitee_token"`
	ProgramFiles []string `json:"program_files" yaml:"program_files"`
	Include      []string `json:"include" yaml:"include"`
}

func publisherConfigPath(root string) string {
	return filepath.Join(root, "local_data", "config", "publisher.yaml")
}

func loadPublisherConfig(root string) (*PublisherConfig, error) {
	path := publisherConfigPath(root)
	var cfg PublisherConfig
	if err := readYAML(path, &cfg); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			if err := migrateLegacyConfig(root); err != nil {
				return nil, err
			}
			if err := readYAML(path, &cfg); err != nil {
				return nil, fmt.Errorf("读取新生成的发布器配置失败: %w", err)
			}
		} else {
			return nil, err
		}
	}
	if cfg.Repo == nil {
		cfg.Repo = &RepoConfig{}
	}
	if cfg.Schema != 1 {
		return nil, fmt.Errorf("不支持的发布器配置 schema: %d", cfg.Schema)
	}
	if cfg.Channel == "" {
		cfg.Channel = "stable"
	}
	if len(cfg.Channels) == 0 {
		cfg.Channels = []ChannelConfig{{ID: "stable", Name: "稳定通道", TagPrefix: "v", TagRegex: `^v[0-9]{2}\.[0-9]{4}\.[0-9]{4}$`}}
	}
	if cfg.Storage.VolumeMB <= 0 || cfg.Storage.VolumeMB > 95 {
		cfg.Storage.VolumeMB = 95
	}
	if cfg.Storage.QuotaMB <= 0 {
		cfg.Storage.QuotaMB = 1024
	}
	if cfg.PackLevel <= 0 || cfg.PackLevel > 9 {
		cfg.PackLevel = 9
	}
	if cfg.Paths.OutputDir == "" {
		cfg.Paths.OutputDir = ".publish/packages"
	}
	if cfg.Paths.Exe == "" {
		cfg.Paths.Exe = "Lunar_Harness.exe"
	}
	if cfg.Paths.Updater == "" {
		cfg.Paths.Updater = "Lunar_Updater.exe"
	}
	if cfg.Paths.Publisher == "" {
		cfg.Paths.Publisher = "Lunar_Publisher.exe"
	}
	if cfg.NotesDir == "" {
		cfg.NotesDir = "local_data/release-notes"
	}
	if cfg.Paths.Exe != "" {
		cfg.ProgramFiles = []string{cfg.Paths.Exe}
	}
	return &cfg, nil
}

// migrateLegacyConfig 首次启动时从旧 release.yaml 迁移令牌与仓库信息，
// 只写入受 gitignore 保护的 publisher.yaml；旧文件随后删除。
func migrateLegacyConfig(root string) error {
	if _, err := os.Stat(publisherConfigPath(root)); err == nil {
		return nil
	}
	legacyPath := filepath.Join(root, "local_data", "config", "release.yaml")
	var old legacyRelease
	hasLegacy := false
	if err := readYAML(legacyPath, &old); err == nil {
		hasLegacy = true
	}

	cfg := defaultPublisherYAML
	if hasLegacy && old.GiteeToken != "" {
		cfg = strings.Replace(cfg, "  token: null", "  token: "+strings.TrimSpace(old.GiteeToken), 1)
	}
	if err := writeFileAtomic(publisherConfigPath(root), []byte(cfg), 0o600); err != nil {
		return fmt.Errorf("生成发布器配置失败: %w", err)
	}
	updaterPath := filepath.Join(root, "local_data", "config", "updater.yaml")
	if _, err := os.Stat(updaterPath); os.IsNotExist(err) {
		_ = writeFileAtomic(updaterPath, []byte(defaultUpdaterYAMLForPublisher), 0o644)
	}
	if hasLegacy {
		if err := os.Remove(legacyPath); err != nil && !os.IsNotExist(err) {
			logf("[WARN] 删除旧 release.yaml 失败: %v", err)
		}
	}
	logf("[INFO] 已生成发布器配置 %s（含令牌，已 gitignore）", publisherConfigPath(root))
	return nil
}

func (c *PublisherConfig) channel() *ChannelConfig {
	for i := range c.Channels {
		if strings.EqualFold(c.Channels[i].ID, c.Channel) {
			return &c.Channels[i]
		}
	}
	return &c.Channels[0]
}

func (c *PublisherConfig) isLocalOnly(kind string) bool {
	if kind == "model" || kind == "full" {
		return true
	}
	for _, k := range c.Online.LocalOnlyKinds {
		if strings.EqualFold(k, kind) {
			return true
		}
	}
	return false
}

func resolvePublisherRoot(rootFlag string) (string, error) {
	if rootFlag != "" {
		return filepath.Abs(rootFlag)
	}
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.Dir(exe), nil
}

func readYAML(path string, out any) error {
	return readYAMLFile(path, out)
}

func writeYAML(path string, v any) error {
	data, err := yaml.Marshal(v)
	if err != nil {
		return err
	}
	return writeFileAtomic(path, data, 0o600)
}
