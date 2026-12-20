package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// defaultManagerYAML 首次运行生成的配置模板。
//
// 令牌只存在于本文件（0600）与环境变量，不进入任何包、不进入界面回显。
const defaultManagerYAML = `# 星月智能 · 版本管理器配置
# 负责版本更新（下载 / 校验 / 安装 / 回滚）与打包发布（分包 / 差分 / 上传）。
# Gitee 只发布可执行文件（exe / apk）及包描述文件；推理引擎 DLL 与先验路由模型统一由 ModelScope 分发：
# https://www.modelscope.cn/models/TayunStarry/Priori-Routing-1-0.8b-tool
# 模型文件名为 Priori-Routing-2-0.8b-tool.gguf（PR08v2）。
# 本文件含发布令牌，已被 .gitignore 排除，禁止提交、禁止随包分发。
schema: 3
channel: stable

repo:
  owner: TayunStarry
  repo: LunarHarnessFlash
  branch: main
  token: null              # 也可用环境变量 LUNAR_GITEE_TOKEN；留空则只读公开仓库、不上传

target_dir: "."

# 启动时立即关闭的主程序进程（找不到的文件自动跳过）
program_files:
  - Lunar_Harness.exe
  - LunarHarnessFlash.exe
terminate_grace_seconds: 15
terminate_kill_descendants: true

paths:
  exe: Lunar_Harness.exe
  apk: Lunar_Android.apk
  manager: Lunar_VersionManager.exe
  engine_dir: local_data/engine
  models_dir: local_data/models
  docs_dir: local_data/references
  extensions_dir: local_data/package
  output_dir: .update/packages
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
  local_only_kinds: [full]
  local_only_over_mb: 300
  update_auto_upload: false

storage:
  quota_mb: 1024
  volume_mb: 95
  keep_versions: 4

pack_level: 9
notes_dir: local_data/release-notes

backup_keep: 3
download_timeout_seconds: 1800
download_retries: 3
relaunch_on_exit: true
restart_args: []

# 界面外观偏好：主题 system / light / dark，背景 preset:<id> / custom:<file> / none
appearance:
  theme: system
  background: preset:tree-water
  onboarding_done: false
`

func managerConfigPath(root string) string {
	return filepath.Join(root, "local_data", "config", "version_manager.yaml")
}

func loadManagerConfig(root string) (*ManagerConfig, error) {
	path := managerConfigPath(root)
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var cfg ManagerConfig
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("解析 %s 失败: %w", path, err)
	}
	applyConfigDefaults(&cfg)
	cfg.Appearance = normalizeAppearance(root, cfg.Appearance)
	return &cfg, nil
}

func ensureManagerConfig(root string) (*ManagerConfig, error) {
	if _, err := os.Stat(managerConfigPath(root)); os.IsNotExist(err) {
		if werr := writeFileAtomic(managerConfigPath(root), []byte(defaultManagerYAML), 0o600); werr != nil {
			return nil, fmt.Errorf("生成默认版本管理器配置失败: %w", werr)
		}
		logf("[INFO] 已生成默认版本管理器配置: %s", managerConfigPath(root))
	}
	return loadManagerConfig(root)
}

// saveManagerConfig 覆盖写回配置。文件含令牌，权限固定 0600。
func saveManagerConfig(root string, cfg *ManagerConfig) error {
	data, err := yaml.Marshal(cfg)
	if err != nil {
		return err
	}
	body := "# 星月智能 · 版本管理器配置（界面保存后重写，注释不再保留）\n" + string(data)
	return writeFileAtomic(managerConfigPath(root), []byte(body), 0o600)
}

func applyConfigDefaults(cfg *ManagerConfig) {
	if cfg.Repo == nil {
		cfg.Repo = &RepoConfig{}
	}
	if cfg.Channel == "" {
		cfg.Channel = "stable"
	}
	if len(cfg.Channels) == 0 {
		cfg.Channels = []ChannelConfig{{
			ID: "stable", Name: "稳定通道", TagPrefix: "v",
			TagRegex: `^v[0-9]{2}\.[0-9]{4}\.[0-9]{4}$`,
		}}
	}
	for i := range cfg.Channels {
		if cfg.Channels[i].TagPrefix == "" {
			cfg.Channels[i].TagPrefix = "v"
		}
	}
	if len(cfg.ProgramFiles) == 0 {
		cfg.ProgramFiles = []string{"Lunar_Harness.exe", "LunarHarnessFlash.exe"}
	}
	if cfg.TerminateGraceSeconds <= 0 {
		cfg.TerminateGraceSeconds = 15
	}
	if cfg.Paths.Exe == "" {
		cfg.Paths.Exe = "Lunar_Harness.exe"
	}
	if cfg.Paths.Manager == "" {
		cfg.Paths.Manager = "Lunar_VersionManager.exe"
	}
	if cfg.Paths.EngineDir == "" {
		cfg.Paths.EngineDir = "local_data/engine"
	}
	if cfg.Paths.ModelsDir == "" {
		cfg.Paths.ModelsDir = "local_data/models"
	}
	if cfg.Paths.DocsDir == "" {
		cfg.Paths.DocsDir = "local_data/references"
	}
	if cfg.Paths.ExtensionsDir == "" {
		cfg.Paths.ExtensionsDir = "local_data/package"
	}
	if cfg.Paths.OutputDir == "" {
		cfg.Paths.OutputDir = ".update/packages"
	}
	if cfg.Storage.VolumeMB <= 0 || cfg.Storage.VolumeMB > 95 {
		cfg.Storage.VolumeMB = 95
	}
	if cfg.Storage.QuotaMB <= 0 {
		cfg.Storage.QuotaMB = 1024
	}
	if cfg.Storage.KeepVersions <= 0 {
		cfg.Storage.KeepVersions = 4
	}
	if cfg.PackLevel <= 0 || cfg.PackLevel > 9 {
		cfg.PackLevel = 9
	}
	if cfg.NotesDir == "" {
		cfg.NotesDir = "local_data/release-notes"
	}
	if cfg.BackupKeep <= 0 {
		cfg.BackupKeep = 3
	}
	if cfg.DownloadTimeoutSecs <= 0 {
		cfg.DownloadTimeoutSecs = 1800
	}
	if cfg.DownloadRetries <= 0 {
		cfg.DownloadRetries = 3
	}
	if cfg.Appearance.Theme == "" {
		cfg.Appearance.Theme = "system"
	}
	if cfg.Appearance.Background == "" {
		cfg.Appearance.Background = defaultBackground
	}
}

// token 取发布/私有读取令牌：环境变量优先于配置文件。
func (c *ManagerConfig) token() string {
	if t := strings.TrimSpace(os.Getenv("LUNAR_GITEE_TOKEN")); t != "" {
		return t
	}
	if c.Repo == nil {
		return ""
	}
	return strings.TrimSpace(c.Repo.Token)
}

func (c *ManagerConfig) channelByID(id string) *ChannelConfig {
	for i := range c.Channels {
		if strings.EqualFold(c.Channels[i].ID, id) {
			return &c.Channels[i]
		}
	}
	return nil
}

func (c *ManagerConfig) effectiveChannel() *ChannelConfig {
	if ch := c.channelByID(c.Channel); ch != nil {
		return ch
	}
	return &c.Channels[0]
}

func (c *ManagerConfig) isLocalOnly(kind string) bool {
	for _, k := range c.Online.LocalOnlyKinds {
		if strings.EqualFold(k, kind) {
			return true
		}
	}
	return false
}

// uploadBlockReason 返回该产物不可上传的原因；空串表示允许上传（仍取决于令牌）。
// Gitee 仓库只发布可执行文件层（exe / apk / 管理器 / 文档）；引擎 DLL、CUDA、扩展包一律仅本地。
func (c *ManagerConfig) uploadBlockReason(r *BuildResult) string {
	if r == nil {
		return "没有选中产物"
	}
	switch r.Kind {
	case "install", "update", "patch", "diff", "custom":
	case "full":
		return "完整包按策略仅本地交付（含推理引擎与扩展包，请离线分发；引擎运行库改由 ModelScope 提供）"
	default:
		return kindLabel(r.Kind) + "不属于可在线发布的包类型"
	}
	if c.isLocalOnly(r.Kind) {
		return kindLabel(r.Kind) + "按策略仅本地交付（请用 U 盘 / 网盘分发）"
	}
	if r.Kind == "update" && strings.TrimSpace(r.BaseVersion) == "" {
		return "更新包缺少上一版本基准，无法生成兼容更新序列"
	}
	if !isExecutableScope(r.Scope) {
		return "包内含引擎 / 扩展 / 其他非可执行层文件，按新发布架构仅本地交付（Gitee 只发布可执行文件，引擎由 ModelScope 分发）"
	}
	if r.Kind == "diff" && c.Online.LocalOnlyOverMB > 0 && r.Bytes > int64(c.Online.LocalOnlyOverMB)*1024*1024 {
		return fmt.Sprintf("差分包体积 %s 超过在线分发阈值 %d MB，仅本地交付", humanBytes(r.Bytes), c.Online.LocalOnlyOverMB)
	}
	return ""
}

// resolveRoot 解析程序根：-root > 可执行文件所在目录。
func resolveRoot(flagValue string) (string, error) {
	if flagValue != "" {
		return filepath.Abs(flagValue)
	}
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.Dir(exe), nil
}
