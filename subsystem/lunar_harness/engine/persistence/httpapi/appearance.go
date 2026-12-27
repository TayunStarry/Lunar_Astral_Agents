package httpapi

// appearance.go 全端统一背景壁纸（主控端选择，访客端 / 资源库 / 记忆库 / 数据库共用）。
//
// 背景支持内置预设（随二进制嵌入 frontend/background）与用户导入图片。
// 选择结果存放在 local_data/config/appearance.yaml；导入图片存 local_data/config/backgrounds/，
// 只保留当前使用的一张。端点与版本管理器的外观接口保持同构：
//
//	GET  /appearance                     读取当前背景与预设清单
//	POST /appearance                     选择预设 / 自定义 / 无背景
//	POST /appearance/background/upload   导入本地图片并立即设为背景
//	GET  /backgrounds/preset/{name}      读取内嵌预设
//	GET  /backgrounds/custom/{name}      读取导入图片

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"

	assets "LunarSubsystem/AssetsEmbed"
	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/internal/httpjson"
)

// BackgroundPreset 内置背景预设。
type BackgroundPreset struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	File     string `json:"file"`
	Tone     string `json:"tone"` // light | dark
	Featured bool   `json:"featured"`
	URL      string `json:"url"`
}

// CustomBackground 当前已导入的自定义背景（没有时为空）。
type CustomBackground struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

// Appearance 背景外观回执。
type Appearance struct {
	Background string            `json:"background"` // preset:<id> | custom:<file> | none
	URL        string            `json:"url"`
	Presets    []BackgroundPreset `json:"presets"`
	Custom     *CustomBackground  `json:"custom,omitempty"`
}

const (
	defaultBackground = "preset:tree-water"
	appearanceName    = "appearance"
	// 两个背景资源端点以子树前缀注册（见 server/variable.go），路径中没有 {name} 通配符，
	// 不能依赖 r.PathValue 取名，而应从 URL.Path 截去前缀。
	presetBackgroundPrefix = "/backgrounds/preset/"
	customBackgroundPrefix = "/backgrounds/custom/"
)

// backgroundRequestName 从子树前缀路径中取单段文件名；越界或多层路径返回空串。
func backgroundRequestName(r *http.Request, prefix string) string {
	rest := strings.TrimPrefix(r.URL.Path, prefix)
	if rest == r.URL.Path || rest == "" || strings.Contains(rest, "/") || strings.Contains(rest, "\\") {
		return ""
	}
	return rest
}

// backgroundPresets 与版本管理器共用同一份预设清单与图片资源。
var backgroundPresets = []struct {
	ID       string
	Name     string
	File     string
	Tone     string
	Featured bool
}{
	{ID: "tree-water", Name: "月泉之树", File: "tree-water.webp", Tone: "dark", Featured: true},
	{ID: "tree-fire", Name: "星火之树", File: "tree-fire.webp", Tone: "dark", Featured: true},
	{ID: "mist", Name: "晨雾", File: "mist.webp", Tone: "light"},
	{ID: "moonsea", Name: "月海", File: "moonsea.webp", Tone: "light"},
	{ID: "starfield", Name: "星野", File: "starfield.webp", Tone: "dark"},
	{ID: "ink", Name: "墨夜", File: "ink.webp", Tone: "dark"},
}

type appearanceConfig struct {
	Background string `json:"background"`
}

var appearanceMu sync.Mutex

// backgroundsDir 导入图片目录（与外观配置同级的 backgrounds/）。
func backgroundsDir() string {
	return filepath.Join(config.ConfigDir(), "backgrounds")
}

// AppearanceHandler 处理 /appearance：GET 读取 / POST 选择背景。
func AppearanceHandler(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		httpjson.Write(w, http.StatusOK, currentAppearance())
	case http.MethodPost, http.MethodPut:
		var body appearanceConfig
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
			writeError(w, http.StatusBadRequest, "外观请求解析失败: "+err.Error())
			return
		}
		value := strings.TrimSpace(body.Background)
		if !validBackground(value) {
			writeError(w, http.StatusBadRequest, "背景取值无效")
			return
		}
		appearanceMu.Lock()
		err := saveAppearance(value)
		appearanceMu.Unlock()
		if err != nil {
			writeError(w, http.StatusInternalServerError, "保存外观配置失败: "+err.Error())
			return
		}
		httpjson.Write(w, http.StatusOK, currentAppearance())
	default:
		writeError(w, http.StatusMethodNotAllowed, "仅支持 GET / POST")
	}
}

// BackgroundUploadHandler 处理 POST /appearance/background/upload：导入图片并设为背景。
func BackgroundUploadHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "仅支持 POST")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 26<<20)
	if err := r.ParseMultipartForm(26 << 20); err != nil {
		writeError(w, http.StatusBadRequest, "读取上传表单失败: "+err.Error())
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		writeError(w, http.StatusBadRequest, "缺少上传文件")
		return
	}
	defer file.Close()
	name, err := saveUploadedBackground(file, header.Size)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	value := "custom:" + name
	appearanceMu.Lock()
	saveErr := saveAppearance(value)
	appearanceMu.Unlock()
	if saveErr != nil {
		writeError(w, http.StatusInternalServerError, "保存外观配置失败: "+saveErr.Error())
		return
	}
	httpjson.Write(w, http.StatusOK, currentAppearance())
}

// PresetBackgroundHandler 处理 GET /backgrounds/preset/{name}：输出内嵌预设。
func PresetBackgroundHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "只支持 GET", http.StatusMethodNotAllowed)
		return
	}
	name := backgroundRequestName(r, presetBackgroundPrefix)
	var presetFile string
	for _, p := range backgroundPresets {
		if p.File == name {
			presetFile = p.File
			break
		}
	}
	if presetFile == "" {
		http.NotFound(w, r)
		return
	}
	data, err := assets.ReadBackgroundPreset(presetFile)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", backgroundContentType(presetFile))
	w.Header().Set("Cache-Control", "public, max-age=86400")
	_, _ = w.Write(data)
}

// CustomBackgroundHandler 处理 GET /backgrounds/custom/{name}：输出导入图片。
func CustomBackgroundHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "只支持 GET", http.StatusMethodNotAllowed)
		return
	}
	name := backgroundRequestName(r, customBackgroundPrefix)
	if !safeBackgroundName(name) {
		http.NotFound(w, r)
		return
	}
	path := filepath.Join(backgroundsDir(), name)
	full, err := filepath.Abs(path)
	if err != nil || filepath.Dir(full) != mustAbs(backgroundsDir()) {
		http.NotFound(w, r)
		return
	}
	data, err := os.ReadFile(full)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", backgroundContentType(name))
	// 文件名是内容哈希，内容变化必然换名，可长期缓存
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	_, _ = w.Write(data)
}

// currentAppearance 组装当前外观回执（配置缺失或非法时回退到默认预设）。
func currentAppearance() Appearance {
	value := loadBackground()
	dto := Appearance{
		Background: value,
		URL:        backgroundURL(value),
		Presets:    presetList(),
	}
	if custom := latestCustomBackground(); custom != "" {
		dto.Custom = &CustomBackground{Name: custom, URL: "/backgrounds/custom/" + custom}
	}
	return dto
}

// presetList 返回全部内置预设（附带可直接引用的地址）。
func presetList() []BackgroundPreset {
	out := make([]BackgroundPreset, 0, len(backgroundPresets))
	for _, p := range backgroundPresets {
		out = append(out, BackgroundPreset{
			ID:       p.ID,
			Name:     p.Name,
			File:     p.File,
			Tone:     p.Tone,
			Featured: p.Featured,
			URL:      "/backgrounds/preset/" + p.File,
		})
	}
	return out
}

// loadBackground 读取当前背景取值。
func loadBackground() string {
	raw, err := config.ReadConfigJSON(config.ConfigDir(), appearanceName)
	if err != nil {
		return defaultBackground
	}
	var cfg appearanceConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return defaultBackground
	}
	value := strings.TrimSpace(cfg.Background)
	if value == "" {
		return defaultBackground
	}
	if !validBackground(value) {
		return "none"
	}
	return value
}

// saveAppearance 写入当前背景取值。
func saveAppearance(value string) error {
	doc, err := json.Marshal(appearanceConfig{Background: value})
	if err != nil {
		return err
	}
	return config.WriteConfigJSON(config.ConfigDir(), appearanceName, doc)
}

// validBackground 判断背景取值是否合法：none / 已登记预设 / 已存在的导入图。
func validBackground(value string) bool {
	if value == "" {
		return false
	}
	if value == "none" {
		return true
	}
	if id, ok := strings.CutPrefix(value, "preset:"); ok {
		for _, p := range backgroundPresets {
			if p.ID == id {
				return true
			}
		}
		return false
	}
	if name, ok := strings.CutPrefix(value, "custom:"); ok {
		if !safeBackgroundName(name) {
			return false
		}
		info, err := os.Stat(filepath.Join(backgroundsDir(), name))
		return err == nil && !info.IsDir()
	}
	return false
}

// backgroundURL 把背景取值转换为可直接使用的地址；none 返回空串。
func backgroundURL(value string) string {
	if id, ok := strings.CutPrefix(value, "preset:"); ok {
		for _, p := range backgroundPresets {
			if p.ID == id {
				return "/backgrounds/preset/" + p.File
			}
		}
		return ""
	}
	if name, ok := strings.CutPrefix(value, "custom:"); ok && safeBackgroundName(name) {
		return "/backgrounds/custom/" + name
	}
	return ""
}

// latestCustomBackground 返回导入目录中唯一的背景文件名（没有时为空串）。
func latestCustomBackground() string {
	entries, err := os.ReadDir(backgroundsDir())
	if err != nil {
		return ""
	}
	for _, entry := range entries {
		if !entry.IsDir() && safeBackgroundName(entry.Name()) {
			return entry.Name()
		}
	}
	return ""
}

// safeBackgroundName 只接受 backgrounds/ 下的单层图片文件名。
func safeBackgroundName(name string) bool {
	if name == "" || name != filepath.Base(name) || strings.Contains(name, "..") {
		return false
	}
	switch strings.ToLower(filepath.Ext(name)) {
	case ".png", ".jpg", ".jpeg", ".webp", ".gif":
		return true
	default:
		return false
	}
}

// backgroundContentType 按扩展名给出响应类型。
func backgroundContentType(name string) string {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".svg":
		return "image/svg+xml"
	case ".webp":
		return "image/webp"
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	default:
		return "application/octet-stream"
	}
}

// saveUploadedBackground 校验并保存导入图片，返回内容哈希文件名。
// 只保留当前一张导入图，避免配置目录无限增长。
func saveUploadedBackground(src io.Reader, size int64) (string, error) {
	if size <= 0 || size > 24*1024*1024 {
		return "", fmt.Errorf("图片大小需在 24 MB 以内")
	}
	head := make([]byte, 512)
	n, _ := io.ReadFull(src, head)
	head = head[:n]
	var ext string
	switch http.DetectContentType(head) {
	case "image/png":
		ext = ".png"
	case "image/jpeg":
		ext = ".jpg"
	case "image/webp":
		ext = ".webp"
	case "image/gif":
		ext = ".gif"
	default:
		return "", fmt.Errorf("仅支持 PNG / JPEG / WebP / GIF 图片")
	}

	dir := backgroundsDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("创建背景目录失败: %w", err)
	}
	tmp, err := os.CreateTemp(dir, "upload-*.part")
	if err != nil {
		return "", err
	}
	tmpName := tmp.Name()
	defer func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}()
	h := sha256.New()
	// 嗅探已经消费了文件头，必须先把已读的 head 写回，再从流的当前位置拷贝剩余字节，
	// 否则落盘文件会缺失前 512 字节而损坏。
	if _, err := io.MultiWriter(tmp, h).Write(head); err != nil {
		return "", err
	}
	if _, err := io.Copy(io.MultiWriter(tmp, h), src); err != nil {
		return "", err
	}
	if err := tmp.Sync(); err != nil {
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	name := fmt.Sprintf("%x%s", h.Sum(nil)[:8], ext)
	if err := os.Rename(tmpName, filepath.Join(dir, name)); err != nil {
		return "", err
	}
	// 清掉其它导入图，只保留当前这张
	entries, _ := os.ReadDir(dir)
	for _, entry := range entries {
		if entry.IsDir() || entry.Name() == name {
			continue
		}
		_ = os.Remove(filepath.Join(dir, entry.Name()))
	}
	return name, nil
}

// mustAbs 返回绝对路径（失败时返回空串，使上层的目录比对不通过）。
func mustAbs(dir string) string {
	full, err := filepath.Abs(dir)
	if err != nil {
		return ""
	}
	return full
}