package main

// library.go：真实磁盘资源库。
//
// 只扫描 local_data/multimedia 下的真实文件，不存在任何本地「记账」或作品台账：
// 文件从磁盘删除后，下一次 /api/library/tree 立即消失。生成物在 generated/ 下，
// 素材与上传物在其它目录下；歌词/需求文本作为真实 .txt 文件存放在 texts/ 下。

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"image/png"
	"mime"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

type LibraryEntry struct {
	Path     string `json:"path"`
	Name     string `json:"name"`
	Ext      string `json:"ext"`
	Kind     string `json:"kind"`     // image / audio / text / video / html
	Scope    string `json:"scope"`    // generated / asset
	Category string `json:"category"` // generated-image / asset-image / generated-audio / asset-audio / generated-video / generated-html / text
	Size     int64  `json:"size"`
	Mtime    int64  `json:"mtime"`
	URL      string `json:"url"`
	// Poster 视频资源的首帧封面地址（缺失或抽帧失败时前端回退到占位样式）
	Poster string `json:"poster,omitempty"`
}

type LibraryCounts struct {
	ImagesGenerated int `json:"imagesGenerated"`
	ImagesAsset     int `json:"imagesAsset"`
	AudioGenerated  int `json:"audioGenerated"`
	AudioAsset      int `json:"audioAsset"`
	VideosGenerated int `json:"videosGenerated"`
	VideosAsset     int `json:"videosAsset"`
	Htmls           int `json:"htmls"`
	Texts           int `json:"texts"`
	ImagesTotal     int `json:"imagesTotal"`
	AudioTotal      int `json:"audioTotal"`
	VideosTotal     int `json:"videosTotal"`
	HtmlsTotal      int `json:"htmlsTotal"`
}

type Library struct {
	DataRoot string
}

func NewLibrary(dataRoot string) *Library {
	return &Library{DataRoot: dataRoot}
}

var (
	imageExts = map[string]bool{".png": true, ".jpg": true, ".jpeg": true, ".webp": true, ".gif": true, ".bmp": true, ".avif": true}
	audioExts = map[string]bool{".wav": true, ".mp3": true, ".flac": true, ".ogg": true, ".m4a": true, ".aac": true, ".opus": true}
	videoExts = map[string]bool{".mp4": true, ".webm": true, ".mov": true, ".mkv": true}
	htmlExts  = map[string]bool{".html": true, ".htm": true}
	textExts  = map[string]bool{".txt": true, ".md": true, ".lrc": true}
)

func fileURLFor(rel string) string {
	parts := strings.Split(filepath.ToSlash(rel), "/")
	escaped := make([]string, 0, len(parts))
	for _, p := range parts {
		if p == "" {
			continue
		}
		escaped = append(escaped, url.PathEscape(p))
	}
	return "/api/library/file/" + strings.Join(escaped, "/")
}

func thumbURLFor(rel string) string {
	parts := strings.Split(filepath.ToSlash(rel), "/")
	escaped := make([]string, 0, len(parts))
	for _, p := range parts {
		if p == "" {
			continue
		}
		escaped = append(escaped, url.PathEscape(p))
	}
	return "/api/library/thumb/" + strings.Join(escaped, "/")
}

func makeEntry(dataRoot, rel string, info os.FileInfo) (LibraryEntry, bool) {
	rel = filepath.ToSlash(rel)
	ext := strings.ToLower(filepath.Ext(rel))
	kind := ""
	switch {
	case imageExts[ext]:
		kind = "image"
	case audioExts[ext]:
		kind = "audio"
	case videoExts[ext]:
		kind = "video"
	case htmlExts[ext]:
		kind = "html"
	case textExts[ext]:
		kind = "text"
	default:
		return LibraryEntry{}, false
	}
	scope := "asset"
	if strings.HasPrefix(rel, "multimedia/generated/") {
		scope = "generated"
	}
	category := "text"
	switch kind {
	case "image":
		category = scope + "-image"
	case "audio":
		category = scope + "-audio"
	case "video":
		category = scope + "-video"
	case "html":
		category = scope + "-html"
	}
	poster := ""
	if kind == "video" {
		poster = fmt.Sprintf("%s?v=%d", thumbURLFor(rel), info.ModTime().UnixMilli())
	}
	return LibraryEntry{
		Path:     rel,
		Name:     filepath.Base(rel),
		Ext:      ext,
		Kind:     kind,
		Scope:    scope,
		Category: category,
		Size:     info.Size(),
		Mtime:    info.ModTime().UnixMilli(),
		URL:      fileURLFor(rel),
		Poster:   poster,
	}, true
}

func (l *Library) scan() ([]LibraryEntry, LibraryCounts, bool) {
	root := filepath.Join(l.DataRoot, "multimedia")
	entries := make([]LibraryEntry, 0, 512)
	counts := LibraryCounts{}
	truncated := false
	if _, err := os.Stat(root); err != nil {
		return entries, counts, false
	}
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			name := d.Name()
			if strings.HasPrefix(name, ".") || name == "tmp" || name == "logs" || name == "thumbs" {
				return filepath.SkipDir
			}
			return nil
		}
		if len(entries) >= 6000 {
			truncated = true
			return filepath.SkipAll
		}
		info, ierr := d.Info()
		if ierr != nil {
			return nil
		}
		rel, rerr := filepath.Rel(l.DataRoot, p)
		if rerr != nil {
			return nil
		}
		entry, ok := makeEntry(l.DataRoot, rel, info)
		if !ok {
			return nil
		}
		entries = append(entries, entry)
		switch entry.Category {
		case "generated-image":
			counts.ImagesGenerated++
		case "asset-image":
			counts.ImagesAsset++
		case "generated-audio":
			counts.AudioGenerated++
		case "asset-audio":
			counts.AudioAsset++
		case "generated-video":
			counts.VideosGenerated++
		case "asset-video":
			counts.VideosAsset++
		case "generated-html", "asset-html":
			counts.Htmls++
		case "text":
			counts.Texts++
		}
		return nil
	})
	counts.ImagesTotal = counts.ImagesGenerated + counts.ImagesAsset
	counts.AudioTotal = counts.AudioGenerated + counts.AudioAsset
	counts.VideosTotal = counts.VideosGenerated + counts.VideosAsset
	counts.HtmlsTotal = counts.Htmls
	// 生成物在前、按修改时间倒序；素材在后；文本资产置后。
	order := map[string]int{
		"generated-video": 0, "generated-html": 1, "generated-image": 2, "generated-audio": 3,
		"asset-image": 4, "asset-audio": 5, "asset-video": 6, "asset-html": 7, "text": 8,
	}
	sort.SliceStable(entries, func(i, j int) bool {
		oi, oj := order[entries[i].Category], order[entries[j].Category]
		if oi != oj {
			return oi < oj
		}
		if entries[i].Mtime != entries[j].Mtime {
			return entries[i].Mtime > entries[j].Mtime
		}
		return entries[i].Path < entries[j].Path
	})
	return entries, counts, truncated
}

func (l *Library) Counts() LibraryCounts {
	_, counts, _ := l.scan()
	return counts
}

func (a *App) handleLibraryTree(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "只支持 GET")
		return
	}
	entries, counts, truncated := a.Library.scan()
	writeJSON(w, http.StatusOK, map[string]any{
		"entries":   entries,
		"counts":    counts,
		"truncated": truncated,
		"scannedAt": time.Now().UnixMilli(),
	})
}

// HandleFile 读取 local_data/multimedia 下的真实文件（支持 Range，供音频试听）。
func (l *Library) HandleFile(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeJSONError(w, http.StatusMethodNotAllowed, "只支持 GET")
		return
	}
	raw := strings.TrimPrefix(r.URL.Path, "/api/library/file/")
	decoded, err := url.PathUnescape(raw)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "非法文件路径")
		return
	}
	decoded = strings.ReplaceAll(decoded, "\\", "/")
	if decoded == "" || strings.Contains(decoded, "..") || strings.HasPrefix(decoded, "/") {
		writeJSONError(w, http.StatusBadRequest, "非法文件路径")
		return
	}
	rel := filepath.Clean(filepath.FromSlash(decoded))
	if rel == "." || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
		writeJSONError(w, http.StatusBadRequest, "非法文件路径")
		return
	}
	// 只允许读取 multimedia 根下的资源，避免越界读取其它 local_data 数据。
	first := strings.Split(filepath.ToSlash(rel), "/")[0]
	if first != "multimedia" {
		writeJSONError(w, http.StatusForbidden, "只允许读取资源库文件")
		return
	}
	absRoot, err := filepath.Abs(l.DataRoot)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "无法解析数据目录")
		return
	}
	absFile, err := filepath.Abs(filepath.Join(absRoot, rel))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "非法文件路径")
		return
	}
	check, err := filepath.Rel(absRoot, absFile)
	if err != nil || strings.HasPrefix(check, "..") || filepath.IsAbs(check) {
		writeJSONError(w, http.StatusForbidden, "非法文件路径")
		return
	}
	info, err := os.Stat(absFile)
	if err != nil || info.IsDir() {
		writeJSONError(w, http.StatusNotFound, "文件不存在")
		return
	}
	ext := strings.ToLower(filepath.Ext(absFile))
	if !imageExts[ext] && !audioExts[ext] && !videoExts[ext] && !htmlExts[ext] && !textExts[ext] {
		writeJSONError(w, http.StatusForbidden, "不支持的文件类型")
		return
	}
	ct := mime.TypeByExtension(ext)
	switch ext {
	case ".html", ".htm":
		ct = "text/html; charset=utf-8"
	case ".webm":
		ct = "video/webm"
	case ".mp4":
		ct = "video/mp4"
	case ".mov":
		ct = "video/quicktime"
	case ".mkv":
		ct = "video/x-matroska"
	}
	if ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	w.Header().Set("Cache-Control", "no-store")
	http.ServeFile(w, r, absFile)
}

// resolveThumbSource 把 /api/library/thumb/<rel> 解析为 multimedia 根下的真实视频文件。
func (l *Library) resolveThumbSource(raw string) (string, string, int, string) {
	decoded, err := url.PathUnescape(raw)
	if err != nil {
		return "", "", http.StatusBadRequest, "非法文件路径"
	}
	decoded = strings.ReplaceAll(decoded, "\\", "/")
	if decoded == "" || strings.Contains(decoded, "..") || strings.HasPrefix(decoded, "/") {
		return "", "", http.StatusBadRequest, "非法文件路径"
	}
	rel := filepath.Clean(filepath.FromSlash(decoded))
	if rel == "." || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
		return "", "", http.StatusBadRequest, "非法文件路径"
	}
	if strings.Split(filepath.ToSlash(rel), "/")[0] != "multimedia" {
		return "", "", http.StatusForbidden, "只允许读取资源库文件"
	}
	absRoot, err := filepath.Abs(l.DataRoot)
	if err != nil {
		return "", "", http.StatusInternalServerError, "无法解析数据目录"
	}
	absFile, err := filepath.Abs(filepath.Join(absRoot, rel))
	if err != nil {
		return "", "", http.StatusBadRequest, "非法文件路径"
	}
	check, err := filepath.Rel(absRoot, absFile)
	if err != nil || strings.HasPrefix(check, "..") || filepath.IsAbs(check) {
		return "", "", http.StatusForbidden, "非法文件路径"
	}
	return filepath.ToSlash(rel), absFile, 0, ""
}

// handleLibraryThumb 返回视频资源的首帧封面（磁盘缓存），供资源库卡片与播放器 poster 使用。
func (a *App) handleLibraryThumb(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeJSONError(w, http.StatusMethodNotAllowed, "只支持 GET")
		return
	}
	raw := strings.TrimPrefix(r.URL.Path, "/api/library/thumb/")
	rel, absFile, status, msg := a.Library.resolveThumbSource(raw)
	if status != 0 {
		writeJSONError(w, status, msg)
		return
	}
	if !videoExts[strings.ToLower(filepath.Ext(absFile))] {
		writeJSONError(w, http.StatusForbidden, "只支持视频文件封面")
		return
	}
	info, err := os.Stat(absFile)
	if err != nil || info.IsDir() {
		writeJSONError(w, http.StatusNotFound, "文件不存在")
		return
	}
	cachePath := a.videoThumbCachePath(rel, info)
	if thumbInfo, statErr := os.Stat(cachePath); statErr != nil || thumbInfo.Size() == 0 {
		if err := a.generateVideoThumb(r.Context(), absFile, cachePath); err != nil {
			writeJSONError(w, http.StatusNotFound, "无法生成视频首帧封面")
			return
		}
	}
	w.Header().Set("Content-Type", "image/jpeg")
	http.ServeFile(w, r, cachePath)
}

// videoThumbCachePath 按资源路径 + 大小 + 修改时间缓存首帧封面，源视频变化时自动失效。
func (a *App) videoThumbCachePath(rel string, info os.FileInfo) string {
	sum := sha1.Sum([]byte(fmt.Sprintf("%s|%d|%d", rel, info.Size(), info.ModTime().UnixNano())))
	name := hex.EncodeToString(sum[:]) + ".jpg"
	return filepath.Join(a.DataRoot, "cache", "art-studio-thumb", name)
}

// generateVideoThumb 调用 ffmpeg 抽取视频首帧并缩放为 640 宽 JPEG 封面。
func (a *App) generateVideoThumb(parent context.Context, videoAbs, cachePath string) error {
	ffmpeg := findFFmpeg(a.Root)
	if ffmpeg == "" {
		return fmt.Errorf("未找到 ffmpeg")
	}
	cacheDir := filepath.Dir(cachePath)
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return err
	}
	tmpFile, err := os.CreateTemp(cacheDir, "thumb-*.jpg")
	if err != nil {
		return err
	}
	tmpPath := tmpFile.Name()
	tmpFile.Close()
	ctx, cancel := context.WithTimeout(parent, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, ffmpeg,
		"-y", "-hide_banner", "-loglevel", "error",
		"-ss", "0", "-i", videoAbs,
		"-frames:v", "1",
		"-vf", "scale=640:-2:flags=lanczos",
		"-q:v", "4",
		tmpPath,
	)
	if err := cmd.Run(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if outInfo, statErr := os.Stat(tmpPath); statErr != nil || outInfo.Size() == 0 {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("ffmpeg 未产出有效封面")
	}
	if err := os.Rename(tmpPath, cachePath); err != nil {
		_ = os.Remove(tmpPath)
		if _, statErr := os.Stat(cachePath); statErr != nil {
			return err
		}
	}
	return nil
}

// ==== 文本 / 图片 / 音频上传（全部落成磁盘真实文件） ====

func safeBaseName(input, fallback string) string {
	name := strings.TrimSpace(input)
	if name != "" {
		name = filepath.Base(strings.ReplaceAll(name, "\\", "/"))
		if idx := strings.LastIndex(name, "."); idx > 0 {
			name = name[:idx]
		}
	}
	var b strings.Builder
	for _, r := range name {
		switch {
		case r == '<' || r == '>' || r == ':' || r == '"' || r == '/' || r == '\\' || r == '|' || r == '?' || r == '*':
			continue
		case unicode.IsControl(r):
			continue
		default:
			b.WriteRune(r)
		}
	}
	out := strings.Trim(strings.TrimSpace(b.String()), ". ")
	if out == "" {
		out = fallback
	}
	for utf8.RuneCountInString(out) > 40 {
		r := []rune(out)
		out = string(r[:40])
	}
	return out
}

func uniquePath(dir, base, ext string) string {
	if _, err := os.Stat(filepath.Join(dir, base+ext)); os.IsNotExist(err) {
		return filepath.Join(dir, base+ext)
	}
	for i := 2; i < 1000; i++ {
		candidate := fmt.Sprintf("%s-%d%s", base, i, ext)
		if _, err := os.Stat(filepath.Join(dir, candidate)); os.IsNotExist(err) {
			return filepath.Join(dir, candidate)
		}
	}
	return filepath.Join(dir, base+"-"+fmt.Sprintf("%d", time.Now().UnixNano())+ext)
}

func (l *Library) entryForAbs(abs string) (LibraryEntry, error) {
	rel, err := filepath.Rel(l.DataRoot, abs)
	if err != nil {
		return LibraryEntry{}, err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return LibraryEntry{}, err
	}
	entry, ok := makeEntry(l.DataRoot, rel, info)
	if !ok {
		return LibraryEntry{}, fmt.Errorf("不支持的文件类型")
	}
	return entry, nil
}

func (a *App) handleLibrarySaveText(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "只支持 POST")
		return
	}
	var body struct {
		Title   string `json:"title"`
		Content string `json:"content"`
	}
	if err := decodeJSONBody(r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	content := strings.ReplaceAll(body.Content, "\r\n", "\n")
	if strings.TrimSpace(content) == "" {
		writeJSONError(w, http.StatusBadRequest, "文本内容不能为空")
		return
	}
	if len(content) > 4<<20 {
		writeJSONError(w, http.StatusRequestEntityTooLarge, "文本内容超过 4MB 上限")
		return
	}
	dir := filepath.Join(a.DataRoot, "multimedia", "texts")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "创建文本素材目录失败")
		return
	}
	base := time.Now().Format("20060102-150405") + "-" + safeBaseName(body.Title, "文本")
	abs := uniquePath(dir, base, ".txt")
	if err := os.WriteFile(abs, []byte(content), 0o644); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "保存文本素材失败："+err.Error())
		return
	}
	entry, err := a.Library.entryForAbs(abs)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "entry": entry})
}

func decodeDataURL(dataURL string) ([]byte, string, error) {
	raw := strings.TrimSpace(dataURL)
	mimeType := ""
	if strings.HasPrefix(raw, "data:") {
		rest := raw[5:]
		// 媒体类型参数里可能自带逗号（如 video/webm;codecs=vp8,opus），必须先找 ;base64, 分隔符。
		if idx := strings.Index(strings.ToLower(rest), ";base64,"); idx >= 0 {
			meta := rest[:idx]
			raw = rest[idx+len(";base64,"):]
			mimeType = strings.Split(meta, ";")[0]
		} else if idx := strings.Index(rest, ","); idx >= 0 {
			meta := rest[:idx]
			raw = rest[idx+1:]
			mimeType = strings.Split(meta, ";")[0]
			if !strings.Contains(strings.ToLower(meta), ";base64") {
				return nil, "", fmt.Errorf("上传内容不是 base64 数据")
			}
		}
	}
	raw = strings.NewReplacer("\n", "", "\r", "", " ", "").Replace(raw)
	data, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		return nil, "", fmt.Errorf("上传内容不是合法 base64")
	}
	return data, mimeType, nil
}

func (a *App) handleLibraryUploadImage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "只支持 POST")
		return
	}
	var body struct {
		Name    string `json:"name"`
		DataURL string `json:"dataUrl"`
	}
	if err := decodeJSONBody(r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	data, _, err := decodeDataURL(body.DataURL)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if len(data) == 0 || len(data) > 32<<20 {
		writeJSONError(w, http.StatusBadRequest, "图片为空或超过 32MB 上限")
		return
	}
	ext := strings.ToLower(filepath.Ext(body.Name))
	if !imageExts[ext] {
		switch {
		case len(data) >= 8 && string(data[:8]) == "\x89PNG\r\n\x1a\n":
			ext = ".png"
		case len(data) >= 3 && data[0] == 0xFF && data[1] == 0xD8 && data[2] == 0xFF:
			ext = ".jpg"
		case len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP":
			ext = ".webp"
		case len(data) >= 6 && (string(data[:6]) == "GIF87a" || string(data[:6]) == "GIF89a"):
			ext = ".gif"
		case len(data) >= 2 && data[0] == 'B' && data[1] == 'M':
			ext = ".bmp"
		case len(data) >= 12 && string(data[4:8]) == "ftyp":
			ext = ".avif"
		default:
			writeJSONError(w, http.StatusBadRequest, "无法识别的图片格式（支持 png/jpg/webp/gif/bmp/avif）")
			return
		}
	}
	if ext == ".jpeg" {
		ext = ".jpg"
	}
	dir := filepath.Join(a.DataRoot, "multimedia", "uploads", "images")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "创建图片上传目录失败")
		return
	}
	base := time.Now().Format("20060102-150405") + "-" + safeBaseName(body.Name, "图片")
	abs := uniquePath(dir, base, ext)
	if err := os.WriteFile(abs, data, 0o644); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "保存上传图片失败："+err.Error())
		return
	}
	entry, err := a.Library.entryForAbs(abs)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "entry": entry})
}

func (a *App) handleLibraryUploadAudio(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "只支持 POST")
		return
	}
	var body struct {
		Name    string `json:"name"`
		DataURL string `json:"dataUrl"`
	}
	if err := decodeJSONBody(r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	data, _, err := decodeDataURL(body.DataURL)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if len(data) < 12 || string(data[:4]) != "RIFF" || string(data[8:12]) != "WAVE" {
		writeJSONError(w, http.StatusBadRequest, "只支持上传 WAV 音频（RIFF/WAVE）")
		return
	}
	if len(data) > 96<<20 {
		writeJSONError(w, http.StatusBadRequest, "音频超过 96MB 上限")
		return
	}
	dir := filepath.Join(a.DataRoot, "multimedia", "uploads", "audio")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "创建音频上传目录失败")
		return
	}
	base := time.Now().Format("20060102-150405") + "-" + safeBaseName(body.Name, "音频")
	abs := uniquePath(dir, base, ".wav")
	if err := os.WriteFile(abs, data, 0o644); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "保存上传音频失败："+err.Error())
		return
	}
	entry, err := a.Library.entryForAbs(abs)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "entry": entry})
}

// handleLibrarySaveImage 保存由本地画布处理节点（比例调整 / 长图拼接等）输出的 PNG 到生成物目录，
// 与模型生成图一样作为真实磁盘资源进入资源库；不做任何台账。
func (a *App) handleLibrarySaveImage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "只支持 POST")
		return
	}
	var body struct {
		Name    string `json:"name"`
		DataURL string `json:"dataUrl"`
	}
	if err := decodeJSONBody(r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	data, _, err := decodeDataURL(body.DataURL)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if len(data) == 0 || len(data) > 96<<20 {
		writeJSONError(w, http.StatusBadRequest, "图片为空或超过 96MB 上限")
		return
	}
	if len(data) < 8 || string(data[:8]) != "\x89PNG\r\n\x1a\n" {
		writeJSONError(w, http.StatusBadRequest, "仅支持保存 PNG 图像")
		return
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		writeJSONError(w, http.StatusBadRequest, "PNG 图像数据无法解析")
		return
	}
	dir := filepath.Join(a.DataRoot, "multimedia", "generated", "images")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "创建生成图片目录失败")
		return
	}
	base := time.Now().Format("20060102-150405") + "-" + safeBaseName(body.Name, "处理结果")
	abs := uniquePath(dir, base, ".png")
	if err := os.WriteFile(abs, data, 0o644); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "保存生成图片失败："+err.Error())
		return
	}
	entry, err := a.Library.entryForAbs(abs)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "entry": entry, "width": cfg.Width, "height": cfg.Height})
}

// handleLibraryDelete 从磁盘真实删除资源库中的文件（不删除任何目录）。
func (a *App) handleLibraryDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "只支持 POST")
		return
	}
	var body struct {
		Path string `json:"path"`
	}
	if err := decodeJSONBody(r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	rel := strings.ReplaceAll(strings.TrimSpace(body.Path), "\\", "/")
	if rel == "" || strings.Contains(rel, "..") || strings.HasPrefix(rel, "/") || !strings.HasPrefix(rel, "multimedia/") {
		writeJSONError(w, http.StatusBadRequest, "只能删除资源库 local_data/multimedia 下的文件")
		return
	}
	absRoot, err := filepath.Abs(a.DataRoot)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "无法解析数据目录")
		return
	}
	absFile, err := filepath.Abs(filepath.Join(absRoot, filepath.FromSlash(rel)))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "非法文件路径")
		return
	}
	check, err := filepath.Rel(absRoot, absFile)
	if err != nil || strings.HasPrefix(check, "..") || filepath.IsAbs(check) {
		writeJSONError(w, http.StatusForbidden, "非法文件路径")
		return
	}
	info, err := os.Stat(absFile)
	if err != nil || info.IsDir() {
		writeJSONError(w, http.StatusNotFound, "文件不存在或已被删除")
		return
	}
	if err := os.Remove(absFile); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "删除文件失败："+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "removed": rel})
}
