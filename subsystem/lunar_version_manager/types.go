package main

import "time"

// ==== 配置 ====

// RepoConfig 发布与更新共用的代码仓库。
type RepoConfig struct {
	Owner  string `yaml:"owner" json:"owner"`
	Repo   string `yaml:"repo" json:"repo"`
	Branch string `yaml:"branch" json:"branch"`
	Token  string `yaml:"token" json:"token"`
}

// ChannelConfig 一个版本通道：同一仓库内以 tag 前缀区分。
type ChannelConfig struct {
	ID         string `yaml:"id" json:"id"`
	Name       string `yaml:"name" json:"name"`
	TagPrefix  string `yaml:"tag_prefix" json:"tag_prefix"`
	TagRegex   string `yaml:"tag_regex" json:"tag_regex"`
	Prerelease bool   `yaml:"prerelease" json:"prerelease"`
}

// PathsConfig 发行物与素材位置（相对程序根）。
//
// 只描述「会被打包或安装的内容」：主程序、艺术工坊、安卓客户端、版本管理器自身、
// 推理引擎、文档、扩展包。模型目录不参与打包（模型由模型库按链接下载）。
type PathsConfig struct {
	Exe           string `yaml:"exe" json:"exe"`
	ArtStudio     string `yaml:"art_studio" json:"art_studio"`
	Apk           string `yaml:"apk" json:"apk"`
	Manager       string `yaml:"manager" json:"manager"`
	EngineDir     string `yaml:"engine_dir" json:"engine_dir"`
	ModelsDir     string `yaml:"models_dir" json:"models_dir"`
	DocsDir       string `yaml:"docs_dir" json:"docs_dir"`
	ExtensionsDir string `yaml:"extensions_dir" json:"extensions_dir"`
	OutputDir     string `yaml:"output_dir" json:"output_dir"`
	SevenZip      string `yaml:"seven_zip" json:"seven_zip"`
}

// OnlineConfig 在线分发限制。
type OnlineConfig struct {
	LocalOnlyKinds   []string `yaml:"local_only_kinds" json:"local_only_kinds"`
	LocalOnlyOverMB  int      `yaml:"local_only_over_mb" json:"local_only_over_mb"`
	UpdateAutoUpload bool     `yaml:"update_auto_upload" json:"update_auto_upload"`
}

// StorageConfig Gitee 配额与分卷。
type StorageConfig struct {
	QuotaMB      int `yaml:"quota_mb" json:"quota_mb"`
	VolumeMB     int `yaml:"volume_mb" json:"volume_mb"`
	KeepVersions int `yaml:"keep_versions" json:"keep_versions"`
}

// ModelScopeConfig ModelScope 发布令牌（用于上传推理引擎运行库）。
type ModelScopeConfig struct {
	Token string `yaml:"token" json:"token"`
}

// ManagerConfig 版本管理器配置（local_data/config/version_manager.yaml，含令牌，禁止提交）。
type ManagerConfig struct {
	Schema     int               `yaml:"schema" json:"schema"`
	Channel    string            `yaml:"channel" json:"channel"`
	Repo       *RepoConfig       `yaml:"repo" json:"repo"`
	ModelScope *ModelScopeConfig `yaml:"modelscope" json:"modelscope"`
	Channels   []ChannelConfig   `yaml:"channels" json:"channels"`

	TargetDir string `yaml:"target_dir" json:"target_dir"`

	Paths PathsConfig `yaml:"paths" json:"paths"`

	Online  OnlineConfig  `yaml:"online" json:"online"`
	Storage StorageConfig `yaml:"storage" json:"storage"`

	PackLevel           int    `yaml:"pack_level" json:"pack_level"`
	NotesDir            string `yaml:"notes_dir" json:"notes_dir"`
	BackupKeep          int    `yaml:"backup_keep" json:"backup_keep"`
	DownloadTimeoutSecs int    `yaml:"download_timeout_seconds" json:"download_timeout_seconds"`
	DownloadRetries     int    `yaml:"download_retries" json:"download_retries"`

	Appearance Appearance `yaml:"appearance" json:"appearance"`
}

// ReleaseConfig 供事务/进程辅助沿用旧命名。
type ReleaseConfig = ManagerConfig

// ==== 自由组合（Recipe） ====

// RecipeItem 组合中的一个单位：某个文件或某个文件夹。
// Include / Exclude 为按文件名（basename）匹配的通配模式，可留空。
type RecipeItem struct {
	Path     string   `json:"path"`
	Kind     string   `json:"kind"` // file | dir
	Group    string   `json:"group"`
	Include  []string `json:"include,omitempty"`
	Exclude  []string `json:"exclude,omitempty"`
	Required bool     `json:"required,omitempty"`
}

// Recipe 一次打包的完整配方（记录进清单，可复现）。
type Recipe struct {
	Preset string       `json:"preset,omitempty"`
	Items  []RecipeItem `json:"items"`
}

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

// RuntimeRef 运行库与先验路由模型的统一外部来源（ModelScope）。
// Gitee 只分发可执行文件，引擎 DLL 与 Lunar-QuadCore 专用工具模型按此来源下载。
type RuntimeRef struct {
	Provider string `json:"provider" yaml:"provider"`
	Repo     string `json:"repo" yaml:"repo"`
	Revision string `json:"revision" yaml:"revision"`
	Homepage string `json:"homepage" yaml:"homepage"`
}

// InstallInfo 包的安装约束。
type InstallInfo struct {
	Restart            bool   `json:"restart"`
	RequiresAppVersion string `json:"requires_app_version"`
	RequiresRuntime    bool   `json:"requires_runtime"`
}

// Manifest 包内清单（.lunar_package_manifest.json，schema 3）。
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
	Recipe  *Recipe     `json:"recipe,omitempty"`
	Runtime *RuntimeRef `json:"runtime,omitempty"`
}

// ReleaseAsset 发布附件。
type ReleaseAsset struct {
	Name   string
	Size   int64
	URL    string
	SHA256 string
}

// PackageInfo release.json 中的一个包。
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

// ReleaseIndex 发布索引（release.json，schema 3）。
type ReleaseIndex struct {
	Schema      int           `json:"schema"`
	Channel     string        `json:"channel"`
	Version     string        `json:"version"`
	AppVersion  string        `json:"app_version"`
	PublishedAt string        `json:"published_at"`
	Runtime     *RuntimeRef   `json:"runtime,omitempty"`
	Packages    []PackageInfo `json:"packages"`
}

// UpdateRelease 解析后的远程发布。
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

// UpdateRow 更新列表中的一行（包级）。
type UpdateRow struct {
	Release *UpdateRelease
	Package *PackageInfo
}

// BuildResult 一次构建产物（同时写入本地账本）。
type BuildResult struct {
	Kind         string   `json:"kind"`
	Version      string   `json:"version"`
	Channel      string   `json:"channel"`
	AppVersion   string   `json:"app_version"`
	BaseVersion  string   `json:"base_version"`
	BuildID      string   `json:"build_id"`
	ManifestPath string   `json:"manifest_path"`
	Volumes      []Volume `json:"volumes"`
	Bytes        int64    `json:"bytes"`
	Files        int      `json:"files"`
	OutputDir    string   `json:"output_dir"`
	Storage      string   `json:"storage"`
	BuiltAt      string   `json:"built_at"`
	Scope        []string `json:"scope"`
	Recipe       *Recipe  `json:"recipe,omitempty"`
	Restart      bool     `json:"restart"`
}

// CleanupReport 发布前自动清理的结果摘要。
type CleanupReport struct {
	RemovedReleases []string `json:"removed_releases"`
	RemovedPackages []string `json:"removed_packages"`
	KeptReleases    []string `json:"kept_releases"`
	FreedBytes      int64    `json:"freed_bytes"`
	UsedBytes       int64    `json:"used_bytes"`
	QuotaBytes      int64    `json:"quota_bytes"`
	KeepVersions    int      `json:"keep_versions"`
}

// UploadResult 上传结果。
type UploadResult struct {
	ReleaseID       int64                `json:"release_id"`
	ReleaseURL      string               `json:"release_url"`
	Uploaded        bool                 `json:"uploaded"`
	Reason          string               `json:"reason"`
	Bytes           int64                `json:"bytes"`
	Cleanup         *CleanupReport       `json:"cleanup,omitempty"`
	RuntimeUploaded int                  `json:"runtime_uploaded,omitempty"`
	RuntimeSkipped  int                  `json:"runtime_skipped,omitempty"`
	RuntimeBytes    int64                `json:"runtime_bytes,omitempty"`
	RuntimeURL      string               `json:"runtime_url,omitempty"`
	Runtime         *RuntimeUploadResult `json:"runtime,omitempty"`
}

// Ledger 本地构建账本（.update/ledger.json）。
type Ledger struct {
	Schema int           `json:"schema"`
	Builds []BuildResult `json:"builds"`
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
	Schema       int            `json:"schema"`
	Nonce        string         `json:"nonce"`
	Phase        string         `json:"phase"`
	Target       string         `json:"target"`
	FromVersion  string         `json:"from_version"`
	ToVersion    string         `json:"to_version"`
	Staging      string         `json:"staging"`
	Backup       string         `json:"backup"`
	CreatedDirs  []string       `json:"created_dirs"`
	Files        []FileEntry    `json:"files"`
	StateBefore  *State         `json:"state_before,omitempty"`
	StateAfter   *State         `json:"state_after,omitempty"`
	BeaconBefore *VersionBeacon `json:"beacon_before,omitempty"`
	BeaconAfter  *VersionBeacon `json:"beacon_after,omitempty"`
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

// DiffSummary 一次差分包的结果摘要。
type DiffSummary struct {
	BaseVersion  string
	Added        int
	Changed      int
	Unchanged    int
	Removed      int
	ChangedPaths []string
	Result       *BuildResult
}
