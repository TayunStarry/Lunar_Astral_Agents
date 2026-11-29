package main

import "time"

// ==== 配置 ====

// RepoConfig 更新通道使用的代码仓库（只读凭据即可）。
type RepoConfig struct {
	Owner string `json:"owner"`
	Repo  string `json:"repo"`
	Token string `json:"read_token"`
}

// ChannelConfig 一个更新通道：同一仓库内以 tag 前缀区分。
type ChannelConfig struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	TagRegex   string `json:"tag_regex"`
	Prerelease bool   `json:"prerelease"`
}

// UpdaterConfig 更新器配置（local_data/config/updater.yaml）。
type UpdaterConfig struct {
	Schema   int             `json:"schema"`
	Channel  string          `json:"channel"`
	Repo     *RepoConfig     `json:"repo"`
	Channels []ChannelConfig `json:"channels"`

	GiteeOwner string `json:"gitee_owner"`
	GiteeRepo  string `json:"gitee_repo"`
	GiteeToken string `json:"gitee_token"`

	ProgramFiles []string `json:"program_files"`
	TargetDir    string   `json:"target_dir"`

	TerminateGraceSeconds int  `json:"terminate_grace_seconds"`
	TerminateKillChildren bool `json:"terminate_kill_descendants"`

	BackupKeep          int      `json:"backup_keep"`
	DownloadTimeoutSecs int      `json:"download_timeout_seconds"`
	DownloadRetries     int      `json:"download_retries"`
	RestartAfterInstall bool     `json:"restart_after_install"`
	RelaunchOnExit      bool     `json:"relaunch_on_exit"`
	RestartArgs         []string `json:"restart_args"`
	SevenZip            string   `json:"seven_zip"`
}

// ReleaseConfig 兼容事务层命名（下载与进程代码沿用该类型）。
type ReleaseConfig = UpdaterConfig

// ==== 包与发布 ====

// FileEntry 包清单中的一个文件。
type FileEntry struct {
	Path   string `json:"path"`
	Group  string `json:"group,omitempty"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
	HadOld bool   `json:"had_old,omitempty"`
}

// Volume 一个 7z 分卷。
type Volume struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// InstallInfo 包的安装约束。
type InstallInfo struct {
	Restart            bool   `json:"restart"`
	RequiresAppVersion string `json:"requires_app_version"`
}

// Manifest 包内清单（.lunar_package_manifest.json）。
type Manifest struct {
	Schema      int         `json:"schema"`
	Kind        string      `json:"kind"`
	Channel     string      `json:"channel"`
	Version     string      `json:"version"`
	AppVersion  string      `json:"app_version"`
	BaseVersion string      `json:"base_version"`
	BuiltAt     string      `json:"built_at"`
	BuildID     string      `json:"build_id"`
	Files       []FileEntry `json:"files"`
	Totals      struct {
		Files int   `json:"files"`
		Bytes int64 `json:"bytes"`
	} `json:"totals"`
	Volumes []Volume    `json:"volumes"`
	Install InstallInfo `json:"install"`
}

// ReleaseAsset 发布附件。
type ReleaseAsset struct {
	Name   string
	Size   int64
	URL    string
	SHA256 string
}

// PackageInfo release.json 中一个包。
type PackageInfo struct {
	Kind               string   `json:"kind"`
	Storage            string   `json:"storage"`
	DownloadBase       string   `json:"download_base"`
	AssetPrefix        string   `json:"asset_prefix"`
	ManifestAsset      string   `json:"manifest_asset"`
	Volumes            []Volume `json:"volumes"`
	Bytes              int64    `json:"bytes"`
	Files              int      `json:"files"`
	BaseVersion        string   `json:"base_version"`
	Scope              []string `json:"scope"`
	RequiresAppVersion string   `json:"requires_app_version"`
}

// ReleaseIndex 发布索引（release.json）。
type ReleaseIndex struct {
	Schema      int           `json:"schema"`
	Channel     string        `json:"channel"`
	Version     string        `json:"version"`
	AppVersion  string        `json:"app_version"`
	PublishedAt string        `json:"published_at"`
	Packages    []PackageInfo `json:"packages"`
}

// UpdateRelease 解析后的发布。
type UpdateRelease struct {
	ID        int64
	Tag       string
	Name      string
	Body      string
	CreatedAt time.Time
	Assets    []ReleaseAsset
	Index     *ReleaseIndex
	Valid     bool
	Problem   string
}

// Row 更新器列表中的一行（包级）。
type Row struct {
	Release *UpdateRelease
	Package *PackageInfo
}

// ==== 状态与事务 ====

// PackageRef 最近一次安装的包。
type PackageRef struct {
	Kind        string `json:"kind"`
	Version     string `json:"version"`
	BaseVersion string `json:"base_version"`
}

// State 安装状态（.update/state.json）。
type State struct {
	Schema      int               `json:"schema"`
	Version     string            `json:"version"`
	InstalledAt string            `json:"installed_at"`
	SourceTag   string            `json:"source_tag"`
	FileCount   int               `json:"file_count"`
	Bytes       int64             `json:"bytes"`
	LastResult  string            `json:"last_result"`
	LastError   string            `json:"last_error"`
	LastPackage *PackageRef       `json:"last_package,omitempty"`
	Components  map[string]string `json:"components,omitempty"`
}

// VersionBeacon 主程序写出的版本信标。
type VersionBeacon struct {
	Version string `json:"version"`
	WriteAt string `json:"write_at"`
}

// Journal 事务日志。
type Journal struct {
	Schema      int         `json:"schema"`
	Nonce       string      `json:"nonce"`
	Phase       string      `json:"phase"`
	Target      string      `json:"target"`
	FromVersion string      `json:"from_version"`
	ToVersion   string      `json:"to_version"`
	Staging     string      `json:"staging"`
	Backup      string      `json:"backup"`
	CreatedDirs []string    `json:"created_dirs"`
	Files       []FileEntry `json:"files"`
	StateBefore *State      `json:"state_before,omitempty"`
	StateAfter  *State      `json:"state_after,omitempty"`
}

// InstallPlan 已校验完成的安装计划。
type InstallPlan struct {
	Target      string
	Staging     string
	Backup      string
	FromVersion string
	ToVersion   string
	AppVersion  string
	Component   string
	Kind        string
	BaseVersion string
	Files       []FileEntry
}

// Progress 事务/构建进度。
type Progress struct {
	Phase    string
	Done     int
	Total    int
	Percent  int
	Message  string
	Item     int
	State    string
	Detail   string
	ItemSize int64
}

// TransferProgress 下载进度。
type TransferProgress struct {
	Asset   string
	Done    int64
	Total   int64
	Percent int
	Message string
}

// procInfo 进程信息。
type procInfo struct {
	PID int
	Exe string
}
