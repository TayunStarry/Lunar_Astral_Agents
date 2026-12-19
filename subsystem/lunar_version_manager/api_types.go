package main

// ==== 界面接口数据类型 ====

type channelDTO struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type appInfoDTO struct {
	Version     string `json:"version"`
	Display     string `json:"display"`
	Channel     string `json:"channel"`
	ChannelName string `json:"channelName"`
	Root        string `json:"root"`
	WasRunning  bool   `json:"wasRunning"`
}

type appearanceDTO struct {
	Theme          string             `json:"theme"`
	Background     string             `json:"background"`
	BackgroundURL  string             `json:"backgroundUrl"`
	Presets        []BackgroundPreset `json:"presets"`
	OnboardingDone bool               `json:"onboardingDone"`
}

type countsDTO struct {
	Builds       int `json:"builds"`
	ModelsReady  int `json:"modelsReady"`
	ModelsTotal  int `json:"modelsTotal"`
	FullBuilds   int `json:"fullBuilds"`
	InstalledPkg int `json:"installedPackages"`
}

type pathsDTO struct {
	Root     string `json:"root"`
	Program  string `json:"program"`
	Manager  string `json:"manager"`
	Engine   string `json:"engine"`
	Docs     string `json:"docs"`
	Models   string `json:"models"`
	Output   string `json:"output"`
	Download string `json:"download"`
}

type bootstrapDTO struct {
	App        appInfoDTO    `json:"app"`
	Channels   []channelDTO  `json:"channels"`
	Appearance appearanceDTO `json:"appearance"`
	Counts     countsDTO     `json:"counts"`
	Paths      pathsDTO      `json:"paths"`
	Job        *Job          `json:"job"`
}

type updatePackageDTO struct {
	Version            string `json:"version"`
	Kind               string `json:"kind"`
	KindLabel          string `json:"kindLabel"`
	Channel            string `json:"channel"`
	Files              int    `json:"files"`
	Bytes              int64  `json:"bytes"`
	Volumes            int    `json:"volumes"`
	PublishedAt        string `json:"publishedAt"`
	Relation           string `json:"relation"`
	RelationLabel      string `json:"relationLabel"`
	Downloaded         bool   `json:"downloaded"`
	RequiresAppVersion string `json:"requiresAppVersion"`
	LocalOnly          bool   `json:"localOnly"`
}

type updateListDTO struct {
	Channel     string             `json:"channel"`
	ChannelName string             `json:"channelName"`
	Current     string             `json:"current"`
	FetchedAt   string             `json:"fetchedAt"`
	Cached      bool               `json:"cached"`
	Problem     string             `json:"problem"`
	Packages    []updatePackageDTO `json:"packages"`
}

type treeEntryDTO struct {
	Name       string `json:"name"`
	Path       string `json:"path"`
	Kind       string `json:"kind"`
	Size       int64  `json:"size"`
	Group      string `json:"group"`
	Selectable bool   `json:"selectable"`
	Reason     string `json:"reason"`
}

type treeDTO struct {
	Path    string         `json:"path"`
	Parent  string         `json:"parent"`
	Entries []treeEntryDTO `json:"entries"`
}

type buildPreviewGroup struct {
	Group string `json:"group"`
	Label string `json:"label"`
	Files int    `json:"files"`
	Bytes int64  `json:"bytes"`
}

type buildPreviewDTO struct {
	Files    int                 `json:"files"`
	Bytes    int64               `json:"bytes"`
	Groups   []buildPreviewGroup `json:"groups"`
	Warnings []string            `json:"warnings"`
}

type buildMetaDTO struct {
	Presets          []presetDTO     `json:"presets"`
	Groups           []groupDTO      `json:"groups"`
	Bases            []ledgerItemDTO `json:"bases"`
	UpdateBases      []ledgerItemDTO `json:"updateBases"`
	SuggestedVersion string          `json:"suggestedVersion"`
	Channel          string          `json:"channel"`
	ChannelName      string          `json:"channelName"`
	OutputDir        string          `json:"outputDir"`
	LastBuild        *ledgerItemDTO  `json:"lastBuild"`
	Policy           buildPolicyDTO  `json:"policy"`
	History          []ledgerItemDTO `json:"history"`
}

type presetDTO struct {
	ID          string       `json:"id"`
	Label       string       `json:"label"`
	Description string       `json:"description"`
	Mode        string       `json:"mode"`
	Publish     string       `json:"publish"`
	Items       []RecipeItem `json:"items"`
}

type groupDTO struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

type buildPolicyDTO struct {
	LocalOnlyKinds  []string `json:"localOnlyKinds"`
	LocalOnlyOverMB int      `json:"localOnlyOverMB"`
}

type ledgerItemDTO struct {
	BuildID     string `json:"buildId"`
	Kind        string `json:"kind"`
	KindLabel   string `json:"kindLabel"`
	Version     string `json:"version"`
	BaseVersion string `json:"baseVersion"`
	Bytes       int64  `json:"bytes"`
	Files       int    `json:"files"`
	Volumes     int    `json:"volumes"`
	BuiltAt     string `json:"builtAt"`
	OutputDir   string `json:"outputDir"`
	Storage     string `json:"storage"`
	Uploadable  bool   `json:"uploadable"`
	UploadBlock string `json:"uploadBlock"`
}

type buildResultDTO struct {
	ledgerItemDTO
	Diff *diffDTO `json:"diff,omitempty"`
}

type diffDTO struct {
	BaseVersion  string   `json:"baseVersion"`
	Added        int      `json:"added"`
	Changed      int      `json:"changed"`
	Unchanged    int      `json:"unchanged"`
	Removed      int      `json:"removed"`
	ChangedPaths []string `json:"changedPaths"`
}

type modelListDTO struct {
	Source   string              `json:"source"`
	Homepage string              `json:"homepage"`
	Slots    []map[string]string `json:"slots"`
	Models   []ModelDTO          `json:"models"`
}

type settingsDTO struct {
	Channel         string       `json:"channel"`
	Channels        []channelDTO `json:"channels"`
	Repo            repoDTO      `json:"repo"`
	Storage         storageDTO   `json:"storage"`
	RelaunchOnExit  bool         `json:"relaunchOnExit"`
	Paths           pathsDTO     `json:"paths"`
	TokenConfigured bool         `json:"tokenConfigured"`
}

type repoDTO struct {
	Owner  string `json:"owner"`
	Repo   string `json:"repo"`
	Branch string `json:"branch"`
	Token  string `json:"token,omitempty"`
}

type storageDTO struct {
	VolumeMB     int `json:"volumeMB"`
	QuotaMB      int `json:"quotaMB"`
	KeepVersions int `json:"keepVersions"`
}

type buildRequest struct {
	Kind        string       `json:"kind"`
	Mode        string       `json:"mode"`
	Version     string       `json:"version"`
	BaseVersion string       `json:"baseVersion"`
	ScopeAll    bool         `json:"scopeAll"`
	Items       []RecipeItem `json:"items"`
}
