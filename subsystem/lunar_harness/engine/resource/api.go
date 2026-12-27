package resource

// api.go 句柄系统的对外门面：解析 / 大纲 / 列表 / 搜索 / 摘要 / 删除
//
// 这些接口只做「初始化检查 + 编排」，具体 SQL 在 url_master.go / handles.go / query.go。

import (
	"LunarSubsystem/LunarHarness/engine/pathutil"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"LunarSubsystem/LunarHarness/engine/config"
)

// FindByURL 按链接地址查找已登记资源（不要求已绑定句柄）
func FindByURL(rawURL string) (Resource, bool) {
	if err := EnsureReady(); err != nil {
		return Resource{}, false
	}
	return archiveDB.FindResourceByURL(strings.TrimSpace(rawURL))
}

// LocalPathURL 把 /file/read/ 地址（相对路由或完整 http 地址）解析为本地绝对路径
func LocalPathURL(rawURL string) (string, bool) {
	abs, err := resolveLocalSource(rawURL)
	if err != nil {
		return "", false
	}
	return abs, true
}

// IsLocalVideoURL 判断地址是否指向本机视频文件（按本地字节魔数校验）
func IsLocalVideoURL(rawURL string) bool {
	abs, ok := LocalPathURL(rawURL)
	if !ok {
		return false
	}
	return DetectStorageKind(ClassifyInput{
		SourceKind: SourceKindPath,
		Source:     abs,
		LocalPath:  abs,
	}).Kind == KindVideo
}

// Outline 返回资源大纲（段落表 + 规范句柄）
func Outline(rawHandle string) ([]Section, string, error) {
	if err := EnsureReady(); err != nil {
		return nil, "", err
	}
	handle, ok := ParseHandle(rawHandle)
	if !ok || handle.Seq <= 0 {
		return nil, "", fmt.Errorf("%s", ErrHandleInvalid)
	}
	res, found := archiveDB.GetResourceByHandle(handle.Kind, handle.Seq)
	if !found {
		return nil, "", fmt.Errorf("%s", ErrHandleInvalid)
	}
	if entityUnavailable(res) {
		// 有文本描述：句柄保留（只降级 lost）；无描述：归档孤儿。
		// 无论是否有描述，实体丢失都统一透出 ErrFileLost，不得吞掉错误。
		_ = archiveDB.preserveOrArchive(res, gcOrphanReason(res))
		return nil, "", fmt.Errorf("%s", ErrFileLost)
	}
	archiveDB.markGCCurrentCall(res.Handle)
	sections, err := archiveDB.ListSectionsByURL(res.URL)
	if err != nil {
		return nil, "", err
	}
	// 段落表为空但实体在位：现场解析并回填
	if len(sections) == 0 && res.Kind == KindDocument && res.State == StateActive && res.BlobPath != "" {
		abs := filepath.Join(filepath.Clean(config.LocalDir), filepath.FromSlash(res.BlobPath))
		if data, readErr := os.ReadFile(abs); readErr == nil {
			drafts := ParseMarkdownSections(stripBOM(string(data)))
			if len(drafts) > 0 {
				if err := archiveDB.ReplaceSections(res.ID, drafts); err == nil {
					sections, _ = archiveDB.ListSectionsByURL(res.URL)
				}
			}
		}
	}
	return sections, res.Handle, nil
}

// Resolve 按句柄解析资源条目（不读取正文）
func Resolve(rawHandle string) (Resource, error) {
	if err := EnsureReady(); err != nil {
		return Resource{}, err
	}
	handle, ok := ParseHandle(rawHandle)
	if !ok || handle.Seq <= 0 {
		return Resource{}, fmt.Errorf("%s", ErrHandleInvalid)
	}
	res, found := archiveDB.GetResourceByHandle(handle.Kind, handle.Seq)
	if !found {
		return Resource{}, fmt.Errorf("%s", ErrHandleInvalid)
	}
	if entityUnavailable(res) {
		_ = archiveDB.preserveOrArchive(res, gcOrphanReason(res))
		return Resource{}, fmt.Errorf("%s", ErrFileLost)
	}
	archiveDB.markGCCurrentCall(res.Handle)
	return res, nil
}

// Lookup 只读取资源记录，不校验实体、不删除失效句柄
func Lookup(rawHandle string) (Resource, bool) {
	if err := EnsureReady(); err != nil {
		return Resource{}, false
	}
	handle, ok := ParseHandle(rawHandle)
	if !ok || handle.Seq <= 0 {
		return Resource{}, false
	}
	return archiveDB.GetResourceByHandle(handle.Kind, handle.Seq)
}

// List 列出资源（kind 为空表示全部）
func List(kind string, limit int) ([]Resource, error) {
	if err := EnsureReady(); err != nil {
		return nil, err
	}
	return archiveDB.ListResources(trimKind(kind), limit)
}

// ListMatching 按文件名 / 路径 / 地址 / 标题子串过滤资源（kind 为空表示全部）
//
// 与 Search 的区别：只做目录级过滤（不检索解析文本与段落），返回完整资源记录，
// 供「按路径或文件夹名列出句柄」使用。
func ListMatching(kind string, keywords []string, limit int) ([]Resource, error) {
	if err := EnsureReady(); err != nil {
		return nil, err
	}
	return archiveDB.ListResourcesMatching(trimKind(kind), keywords, limit)
}

// Search 跨资源搜索
func Search(query, kind string, limit int) ([]SearchHit, error) {
	if err := EnsureReady(); err != nil {
		return nil, err
	}
	return archiveDB.SearchResources(query, trimKind(kind), limit)
}

// HandleOf 由类型码与序号构造规范句柄
func HandleOf(kind string, seq int64) string {
	return FormatHandle(kind, seq)
}

// PointsOf 返回句柄在 GC 表中记录的调用积分（无记录视为 0）
func PointsOf(handle string) int {
	if handle == "" || EnsureReady() != nil {
		return 0
	}
	return archiveDB.pointsOf(handle)
}

// GCTrackedPath 判断路径是否在积分回收范围（multimedia 根媒体）
func GCTrackedPath(rel, kind string) bool {
	rel = pathutil.NormalizeRel(rel)
	return gcTrackablePath(rel, kind)
}

// GCCyclesLeft 持续未使用时，距积分回收还剩几次结算
func GCCyclesLeft(points int) int {
	left := points - GCPointsMin
	if left < 0 {
		return 0
	}
	return left
}

// ByHash 按类型码与内容哈希解析资源
func ByHash(kind, hash string) (Resource, bool) {
	if err := EnsureReady(); err != nil {
		return Resource{}, false
	}
	return archiveDB.FindResourceByHash(kind, hash)
}

// SetResourceContentHash 为尚无内容指纹的资源回填已知指纹（远程媒体落盘后使用）
func SetResourceContentHash(id int64, hash string) error {
	if err := EnsureReady(); err != nil {
		return err
	}
	return archiveDB.UpdateResourceContentHash(id, hash)
}

// ParsedDescriptionByHash 取同一内容任一资源的既有有效描述及其来源。
//
// 同一张图可能在聊天、表情包、生成产物三处各有一条记录（路径不同，内容哈希相同）：
// 其中一条已经看过并写了描述，另一条副本不应该再花一次视觉模型调用。
func ParsedDescriptionByHash(kind, hash string) (string, string) {
	hash = strings.TrimSpace(hash)
	if hash == "" {
		return "", ""
	}
	if err := EnsureReady(); err != nil {
		return "", ""
	}
	for _, res := range archiveDB.ListResourcesByHash(hash) {
		if res.Kind != kind {
			continue
		}
		if text := DescriptionOf(res); text != "" {
			source := strings.TrimSpace(res.ParseSource)
			if source == "" {
				source = DescriptionSourceManual
			}
			return text, source
		}
	}
	return "", ""
}

// MarkLost 标记资源实体已丢失（GC 回收后调用）
func MarkLost(id int64) error {
	if err := EnsureReady(); err != nil {
		return err
	}
	return archiveDB.MarkState(id, StateLost)
}

// Stats 目录统计
func Stats() (StatsReport, error) {
	if err := EnsureReady(); err != nil {
		return StatsReport{}, err
	}
	return archiveDB.Stats()
}

// ReplaceSections 全量替换资源段落表
func ReplaceSections(id int64, drafts []SectionDraft) error {
	if err := EnsureReady(); err != nil {
		return err
	}
	return archiveDB.ReplaceSections(id, drafts)
}

// Delete 显式删除资源（解除句柄绑定；归档私有副本一并移除）
func Delete(rawHandle string) error {
	if err := EnsureReady(); err != nil {
		return err
	}
	handle, ok := ParseHandle(rawHandle)
	if !ok || handle.Seq <= 0 {
		return fmt.Errorf("%s", ErrHandleInvalid)
	}
	res, found := archiveDB.GetResourceByHandle(handle.Kind, handle.Seq)
	if !found {
		return fmt.Errorf("%s", ErrHandleInvalid)
	}
	// 只有归档自己写入的副本可以删；前端/用户文件必须保留
	if res.BlobOwned && res.BlobPath != "" && requiresBlobRemoval(res) {
		abs := filepath.Join(filepath.Clean(config.LocalDir), filepath.FromSlash(res.BlobPath))
		_ = os.Remove(abs)
	}
	return archiveDB.DeleteResource(res.ID)
}

// requiresBlobRemoval 是否允许删除实体（派生缓存永不由句柄层删除）
func requiresBlobRemoval(res Resource) bool {
	return IsStoragePath(res.BlobPath) && !IsDerivedStoragePath(res.BlobPath)
}

// ForgetPath 移除某实体路径对应的全部句柄映射
func ForgetPath(rel string) {
	RemoveHandlesForPath(rel)
}

// HasDescription 资源是否带有当前有效的统一描述。
// UI 展示、渲染命中与 GC 保护共用 DescriptionOf 口径，避免各模块自行判定。
func HasDescription(res Resource) bool {
	return DescriptionOf(res) != ""
}

// GCProtected 资源是否受描述保护（有有效描述时实体丢失也不得按孤儿清理）
func GCProtected(res Resource) bool {
	return HasDescription(res)
}

// ParseTextOfResource 读取资源记录上的有效描述（未解析、失败或过期返回空串）
func ParseTextOfResource(rawHandle string) string {
	res, ok := Lookup(rawHandle)
	if !ok {
		return ""
	}
	return DescriptionOf(res)
}

// RefreshDocumentSections 重新解析文档段落（阅读者导入后调用）
func RefreshDocumentSections(handle string) {
	res, err := Resolve(handle)
	if err != nil || res.Kind != KindDocument || res.BlobPath == "" {
		return
	}
	abs := filepath.Join(filepath.Clean(config.LocalDir), filepath.FromSlash(res.BlobPath))
	refreshDocumentSections(res, abs)
}
