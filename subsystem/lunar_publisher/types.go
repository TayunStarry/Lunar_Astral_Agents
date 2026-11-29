package main

// RepoConfig 发布仓库。
type RepoConfig struct {
	Owner  string `json:"owner"`
	Repo   string `json:"repo"`
	Branch string `json:"branch"`
	Token  string `json:"token"`
}

// PathsConfig 发布素材位置（相对程序根）。
type PathsConfig struct {
	Exe           string `json:"exe"`
	Apk           string `json:"apk"`
	Updater       string `json:"updater"`
	Publisher     string `json:"publisher"`
	EngineDir     string `json:"engine_dir"`
	ModelsDir     string `json:"models_dir"`
	DocsDir       string `json:"docs_dir"`
	ExtensionsDir string `json:"extensions_dir"`
	OutputDir     string `json:"output_dir"`
	SevenZip      string `json:"seven_zip"`
}

// OnlineConfig 在线分发限制。
type OnlineConfig struct {
	LocalOnlyOverMB  int      `json:"local_only_over_mb"`
	LocalOnlyKinds   []string `json:"local_only_kinds"`
	PromptUpload     bool     `json:"prompt_upload"`
	UpdateAutoUpload bool     `json:"update_auto_upload"`
}

// StorageConfig Gitee 配额（MB）。
type StorageConfig struct {
	QuotaMB      int `json:"quota_mb"`
	VolumeMB     int `json:"volume_mb"`
	KeepVersions int `json:"keep_versions"`
}

// PublisherConfig 发布器配置（local_data/config/publisher.yaml，含令牌，禁止提交）。
type PublisherConfig struct {
	Schema    int             `json:"schema"`
	Repo      *RepoConfig     `json:"repo"`
	Paths     PathsConfig     `json:"paths"`
	Channels  []ChannelConfig `json:"channels"`
	Channel   string          `json:"channel"`
	Online    OnlineConfig    `json:"online"`
	Storage   StorageConfig   `json:"storage"`
	PackLevel int             `json:"pack_level"`
	NotesDir  string          `json:"notes_dir"`

	ProgramFiles []string `json:"-"`
}

// ReleaseConfig 兼容进程/打包辅助代码。
type ReleaseConfig = PublisherConfig

// procInfo 进程信息。
type procInfo struct {
	PID int
	Exe string
}

// ChannelConfig 通道与 tag 规则。
type ChannelConfig struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	TagPrefix  string `json:"tag_prefix"`
	TagRegex   string `json:"tag_regex"`
	Prerelease bool   `json:"prerelease"`
}

// FileEntry 包内文件。
type FileEntry struct {
	Path   string `json:"path"`
	Group  string `json:"group,omitempty"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
	HadOld bool   `json:"had_old,omitempty"`
}

// Volume 分卷。
type Volume struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// InstallInfo 安装约束。
type InstallInfo struct {
	Restart            bool   `json:"restart"`
	RequiresAppVersion string `json:"requires_app_version"`
}

// Manifest 包清单。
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

// PackageInfo release.json 中的包条目。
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

// ReleaseIndex 发布索引。
type ReleaseIndex struct {
	Schema      int           `json:"schema"`
	Channel     string        `json:"channel"`
	Version     string        `json:"version"`
	AppVersion  string        `json:"app_version"`
	PublishedAt string        `json:"published_at"`
	Packages    []PackageInfo `json:"packages"`
}

// BuildResult 一次构建产物。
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
}

// UploadResult 上传结果。
type UploadResult struct {
	ReleaseID  int64  `json:"release_id"`
	ReleaseURL string `json:"release_url"`
	Uploaded   bool   `json:"uploaded"`
	Reason     string `json:"reason"`
	Bytes      int64  `json:"bytes"`
}

// Progress 进度。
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

// Ledger 本地构建账本（.publish/ledger.json）。
type Ledger struct {
	Schema int           `json:"schema"`
	Builds []BuildResult `json:"builds"`
}
