package httpapi

// PackageInstallResponse 包安装响应结构体
type PackageInstallResponse struct {
	Success      bool   `json:"success"`
	Message      string `json:"message"`
	PackageName  string `json:"package_name,omitempty"`
	PackageID    string `json:"package_id,omitempty"`
	PackageTitle string `json:"package_title,omitempty"`
}

// ExportPackageRequest 包导出请求结构体
type ExportPackageRequest struct {
	PackageName string `json:"package_name"`
	Action      string `json:"action"` // "download" 或 "save"
	SavePath    string `json:"save_path,omitempty"`
}

// resourceAdmitDocumentRequest 文档入库/刷新请求
// 以「documents/原文件名」为业务身份，同一路径复用同一句柄
type resourceAdmitDocumentRequest struct {
	Path string `json:"path"` // 相对 LocalDir 的路径，如 documents/foo.md
	Name string `json:"name"` // 原始文件名
}

// memoryMessageData 记忆条目（前端图片选择器使用）
type memoryMessageData struct {
	ID         string  `json:"id"`
	Type       string  `json:"type"`
	Role       string  `json:"role"`
	Content    string  `json:"content"`
	URL        string  `json:"url,omitempty"`
	Base64     string  `json:"base64,omitempty"`
	Collection string  `json:"collection,omitempty"`
	Source     string  `json:"source,omitempty"`
	Similarity float32 `json:"similarity"`
	Timestamp  int64   `json:"timestamp,omitempty"`
}

type memoryQueryData struct {
	Query       string              `json:"query"`
	Type        string              `json:"type"`
	TopK        int                 `json:"top_k"`
	ForceGlobal bool                `json:"force_global"` // 是否强制全局检索（false=快速检索）
	Results     []memoryMessageData `json:"results"`
	TotalFound  int                 `json:"total_found"`
}

// memoryCollectionData 记忆集合概览（内容管理界面使用）。
type memoryCollectionData struct {
	Name      string `json:"name"`
	Count     int    `json:"count"`
	CreatedAt int64  `json:"created_at"`
}

// memoryCollectionsData 集合列表响应。
type memoryCollectionsData struct {
	Collections []memoryCollectionData `json:"collections"`
	Total       int                    `json:"total"`
}

// memoryEntryData 集合内单条条目（type 为 text / image）。
type memoryEntryData struct {
	ID        string `json:"id"`
	Type      string `json:"type"`
	Content   string `json:"content"`
	URL       string `json:"url,omitempty"`
	Timestamp int64  `json:"timestamp"`
}

// memoryEntriesData 集合条目列表响应。
type memoryEntriesData struct {
	Collection string            `json:"collection"`
	Entries    []memoryEntryData `json:"entries"`
	Total      int               `json:"total"`
}

// memoryCollectionRequest 新建集合请求。
type memoryCollectionRequest struct {
	Name string `json:"name"`
}

// memoryEntryRequest 新增 / 改写条目请求。
type memoryEntryRequest struct {
	Collection string `json:"collection"`
	ID         string `json:"id,omitempty"`
	Content    string `json:"content"`
	URL        string `json:"url,omitempty"`
}

// userAvatarRequest 头像映射写入 / 删除请求
type userAvatarRequest struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

// userAvatarMapData 头像映射响应：avatars 为「用户名 → 头像地址」
type userAvatarMapData struct {
	Avatars map[string]string `json:"avatars"`
	Count   int               `json:"count"`
}

// userProfileRequest 用户称呼写入请求
type userProfileRequest struct {
	Name string `json:"name"`
}

// userProfileData 用户称呼响应
type userProfileData struct {
	Name string `json:"name"`
}
