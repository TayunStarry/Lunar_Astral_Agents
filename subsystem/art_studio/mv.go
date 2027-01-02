package main

// mv.go：音乐 MV 统一作品目录与 HTML 预览生成。
//
// 一次音乐 MV 创作的五大资产全部收进同一个作品文件夹：
//   local_data/multimedia/generated/mv/<作品名>/
//     <作品名>.wav      音乐
//     lyrics.txt        歌词
//     timeline.json     时间轴
//     mv.html           HTML MV 预览（可直接双击运行，仅引用同目录相对资源）
//     mv.webm / mv.mp4  可选视频文件
//     shot-01.png...    分镜配图
//
// 不写独立资源台账；目录本身就是作品，[资源库] 直接扫描磁盘呈现。

import (
	"encoding/json"
	"fmt"
	"html/template"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	mvGeneratedRoot = "multimedia/generated/mv"
	mvHTMLName      = "mv.html"
	mvLyricsName    = "lyrics.txt"
	mvTimelineName  = "timeline.json"
	mvVideoBase     = "mv"
)

/***** 请求与响应结构 *****/

type mvLineTime struct {
	Text  string  `json:"text"`
	Start float64 `json:"start"`
	End   float64 `json:"end"`
}

type mvScene struct {
	Index      int          `json:"index"`
	Tag        string       `json:"tag"`
	TagLabel   string       `json:"tagLabel"`
	Text       string       `json:"text"`
	Lines      []string     `json:"lines"`
	TimedLines []mvLineTime `json:"timedLines"`
	Start      float64      `json:"start"`
	End        float64      `json:"end"`
	Shot       string       `json:"shot"`
	Motion     string       `json:"motion"`
	Prompt     string       `json:"prompt"`
	ImageIndex int          `json:"imageIndex"`
	Image      string       `json:"image,omitempty"`
}

type mvAudioInput struct {
	Path    string `json:"path"`
	URL     string `json:"url"`
	Name    string `json:"name"`
	DataURL string `json:"dataUrl"`
}

type mvImageInput struct {
	Index   int    `json:"index"`
	Path    string `json:"path"`
	URL     string `json:"url"`
	DataURL string `json:"dataUrl"`
	Name    string `json:"name"`
}

type mvTimelineInput struct {
	Duration float64      `json:"duration"`
	TotalMs  float64      `json:"totalMs"`
	Lines    []mvLineTime `json:"lines"`
}

type mvBuildRequest struct {
	Title        string          `json:"title"`
	Duration     float64         `json:"duration"`
	Audio        mvAudioInput    `json:"audio"`
	Lyrics       string          `json:"lyrics"`
	Timeline     mvTimelineInput `json:"timeline"`
	Scenes       []mvScene       `json:"scenes"`
	Images       []mvImageInput  `json:"images"`
	VideoDataURL string          `json:"videoDataUrl"`
}

type mvAssetRef struct {
	Index int    `json:"index,omitempty"`
	Name  string `json:"name"`
	Path  string `json:"path"`
	URL   string `json:"url"`
}

type mvBuildResult struct {
	Title      string       `json:"title"`
	Folder     string       `json:"folder"`
	Dir        string       `json:"dir"`
	Kind       string       `json:"kind"`
	Duration   float64      `json:"duration"`
	Audio      mvAssetRef   `json:"audio"`
	HTML       mvAssetRef   `json:"html"`
	Video      *mvAssetRef  `json:"video"`
	Lyrics     mvAssetRef   `json:"lyrics"`
	Timeline   mvAssetRef   `json:"timeline"`
	Images     []mvAssetRef `json:"images"`
	Scenes     []mvScene    `json:"scenes"`
	Poster     string       `json:"poster"`
	SceneCount int          `json:"sceneCount"`
}

type mvHTMLData struct {
	Title        string
	Audio        string
	Seconds      string
	DurationText string
	SceneCount   int
	LineCount    int
	ScenesJSON   template.JS
}

// handleMVBuild 收集一次 MV 创作的全部资产，写入同一个作品文件夹并生成 HTML 预览。
// POST /api/mv/build
func (a *App) handleMVBuild(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "只支持 POST")
		return
	}
	var req mvBuildRequest
	if err := decodeJSONBody(r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	result, err := a.buildMVWorkspace(req)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "mv": result})
}

// buildMVWorkspace 把音乐、歌词、时间轴、分镜配图、MV 页面与可选视频统一落盘到一个作品目录。
func (a *App) buildMVWorkspace(req mvBuildRequest) (mvBuildResult, error) {
	lyrics := strings.ReplaceAll(strings.TrimSpace(req.Lyrics), "\r\n", "\n")
	if len(req.Scenes) == 0 {
		return mvBuildResult{}, fmt.Errorf("没有可用的 MV 分镜，请先连接歌词与时间轴")
	}
	if strings.TrimSpace(req.Audio.Path) == "" && strings.TrimSpace(req.Audio.DataURL) == "" {
		return mvBuildResult{}, fmt.Errorf("缺少歌曲音频文件")
	}
	duration := resolveMVDuration(req)
	if duration <= 0 {
		return mvBuildResult{}, fmt.Errorf("无法确定 MV 时长：请连接有效时间轴")
	}
	if lyrics == "" {
		parts := make([]string, 0, len(req.Scenes))
		for _, s := range req.Scenes {
			parts = append(parts, strings.Join(s.Lines, "\n"))
		}
		lyrics = strings.TrimSpace(strings.Join(parts, "\n\n"))
	}

	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = strings.TrimSpace(req.Audio.Name)
		if ext := filepath.Ext(title); ext != "" {
			title = strings.TrimSuffix(title, ext)
		}
	}
	if title == "" {
		title = "音乐MV-" + time.Now().Format("20060102-150405")
	}
	title = safeBaseName(title, "未命名MV")

	root := filepath.Join(a.DataRoot, filepath.FromSlash(mvGeneratedRoot))
	if err := os.MkdirAll(root, 0o755); err != nil {
		return mvBuildResult{}, fmt.Errorf("创建 MV 作品目录失败：%w", err)
	}
	folder := uniqueFolderName(root, title)
	workDir := filepath.Join(root, folder)
	dirRel := path.Join(mvGeneratedRoot, folder)
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		return mvBuildResult{}, fmt.Errorf("创建 MV 作品目录失败：%w", err)
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.RemoveAll(workDir)
		}
	}()

	// 1) 音乐：复制（而不是搬运）到作品目录，统一命名为 <作品名>.<扩展名>。
	audioBytes, audioExt, err := a.readMVAssetBytes(req.Audio.Path, req.Audio.DataURL, audioExts, ".wav")
	if err != nil {
		return mvBuildResult{}, fmt.Errorf("读取歌曲音频失败：%w", err)
	}
	if !audioExts[audioExt] {
		return mvBuildResult{}, fmt.Errorf("不支持的音频格式：%s", audioExt)
	}
	audioName := folder + audioExt
	audioAbs := filepath.Join(workDir, audioName)
	if err := os.WriteFile(audioAbs, audioBytes, 0o644); err != nil {
		return mvBuildResult{}, fmt.Errorf("写入歌曲音频失败：%w", err)
	}
	audioRel := path.Join(dirRel, audioName)
	audioRef := mvAssetRef{Name: audioName, Path: audioRel, URL: fileURLFor(audioRel)}

	// 2) 配图：按分镜顺序统一命名为 shot-01.<ext>。
	imageRefs := make([]mvAssetRef, 0, len(req.Images))
	imageNames := make([]string, 0, len(req.Images))
	for i, item := range req.Images {
		if strings.TrimSpace(item.Path) == "" && strings.TrimSpace(item.DataURL) == "" {
			continue
		}
		data, ext, err := a.readMVAssetBytes(item.Path, item.DataURL, imageExts, ".png")
		if err != nil {
			return mvBuildResult{}, fmt.Errorf("读取第 %d 张分镜配图失败：%w", i+1, err)
		}
		if !imageExts[ext] {
			return mvBuildResult{}, fmt.Errorf("不支持的图像格式：%s", ext)
		}
		name := fmt.Sprintf("shot-%02d%s", i+1, ext)
		if err := os.WriteFile(filepath.Join(workDir, name), data, 0o644); err != nil {
			return mvBuildResult{}, fmt.Errorf("写入第 %d 张分镜配图失败：%w", i+1, err)
		}
		rel := path.Join(dirRel, name)
		imageNames = append(imageNames, name)
		imageRefs = append(imageRefs, mvAssetRef{
			Index: i, Name: name, Path: rel, URL: fileURLFor(rel),
		})
	}

	// 3) 歌词与时间轴写入作品目录。
	lyricsAbs := filepath.Join(workDir, mvLyricsName)
	if err := os.WriteFile(lyricsAbs, []byte(lyrics+"\n"), 0o644); err != nil {
		return mvBuildResult{}, fmt.Errorf("写入歌词失败：%w", err)
	}
	lyricsRef := mvAssetRef{Name: mvLyricsName, Path: path.Join(dirRel, mvLyricsName), URL: fileURLFor(path.Join(dirRel, mvLyricsName))}

	timelineLines := normalizeMVTimelineLines(req.Timeline.Lines, req.Scenes)
	timelineDoc := map[string]any{
		"version":  1,
		"title":    title,
		"duration": roundSecond(duration),
		"totalMs":  int64(duration*1000 + 0.5),
		"audio":    audioName,
		"lines":    timelineLines,
	}
	timelineRaw, err := json.MarshalIndent(timelineDoc, "", "  ")
	if err != nil {
		return mvBuildResult{}, fmt.Errorf("序列化时间轴失败：%w", err)
	}
	timelineAbs := filepath.Join(workDir, mvTimelineName)
	if err := os.WriteFile(timelineAbs, append(timelineRaw, '\n'), 0o644); err != nil {
		return mvBuildResult{}, fmt.Errorf("写入时间轴失败：%w", err)
	}
	timelineRef := mvAssetRef{Name: mvTimelineName, Path: path.Join(dirRel, mvTimelineName), URL: fileURLFor(path.Join(dirRel, mvTimelineName))}

	// 4) 归一化分镜时间与配图映射；时间轴与段落边界严格连续。
	scenes := normalizeMVScenes(req.Scenes, duration, imageNames)

	// 5) 渲染可直接运行的 HTML MV（相对引用同目录音频、配图与时间轴信息）。
	htmlData, err := buildMVHTMLData(title, audioName, duration, scenes, timelineLines)
	if err != nil {
		return mvBuildResult{}, err
	}
	htmlText, err := renderMVHTML(htmlData)
	if err != nil {
		return mvBuildResult{}, fmt.Errorf("渲染 MV 页面失败：%w", err)
	}
	htmlAbs := filepath.Join(workDir, mvHTMLName)
	if err := os.WriteFile(htmlAbs, []byte(htmlText), 0o644); err != nil {
		return mvBuildResult{}, fmt.Errorf("写入 MV 页面失败：%w", err)
	}
	htmlRel := path.Join(dirRel, mvHTMLName)
	htmlRef := mvAssetRef{Name: mvHTMLName, Path: htmlRel, URL: fileURLFor(htmlRel)}

	// 6) 可选视频文件（浏览器实时录制得到的 WebM/MP4）。
	var videoRef *mvAssetRef
	if data, ext, ok, err := decodeMVVideoDataURL(req.VideoDataURL); err != nil {
		return mvBuildResult{}, err
	} else if ok {
		videoName := mvVideoBase + ext
		videoAbs := filepath.Join(workDir, videoName)
		if err := os.WriteFile(videoAbs, data, 0o644); err != nil {
			return mvBuildResult{}, fmt.Errorf("写入 MV 视频失败：%w", err)
		}
		rel := path.Join(dirRel, videoName)
		videoRef = &mvAssetRef{Name: videoName, Path: rel, URL: fileURLFor(rel)}
	}

	poster := ""
	if len(imageRefs) > 0 {
		poster = imageRefs[0].URL
	}
	cleanup = false
	return mvBuildResult{
		Title:      title,
		Folder:     folder,
		Dir:        dirRel,
		Kind:       "mv",
		Duration:   roundSecond(duration),
		Audio:      audioRef,
		HTML:       htmlRef,
		Video:      videoRef,
		Lyrics:     lyricsRef,
		Timeline:   timelineRef,
		Images:     imageRefs,
		Scenes:     scenes,
		Poster:     poster,
		SceneCount: len(scenes),
	}, nil
}

// resolveMVDuration 从请求时长、时间轴与分镜边界推导整曲时长（秒）。
func resolveMVDuration(req mvBuildRequest) float64 {
	best := req.Duration
	if best <= 0 {
		best = req.Timeline.Duration
	}
	if best <= 0 && req.Timeline.TotalMs > 0 {
		best = req.Timeline.TotalMs / 1000
	}
	for _, line := range req.Timeline.Lines {
		if line.End > best {
			best = line.End
		}
	}
	for _, scene := range req.Scenes {
		if scene.End > best {
			best = scene.End
		}
		for _, line := range scene.TimedLines {
			if line.End > best {
				best = line.End
			}
		}
	}
	return best
}

// normalizeMVTimelineLines 把解析出的时间轴整理为与统一 timeline.json 一致的结构。
func normalizeMVTimelineLines(lines []mvLineTime, scenes []mvScene) []mvLineTime {
	out := make([]mvLineTime, 0, len(lines))
	for _, line := range lines {
		text := strings.TrimSpace(line.Text)
		if text == "" {
			continue
		}
		s := roundSecond(maxFloat(0, line.Start))
		e := roundSecond(maxFloat(s, line.End))
		out = append(out, mvLineTime{Text: text, Start: s, End: e})
	}
	if len(out) > 0 {
		return out
	}
	for _, scene := range scenes {
		for _, line := range scene.TimedLines {
			if strings.TrimSpace(line.Text) == "" {
				continue
			}
			out = append(out, mvLineTime{
				Text:  strings.TrimSpace(line.Text),
				Start: roundSecond(maxFloat(0, line.Start)),
				End:   roundSecond(maxFloat(line.Start, line.End)),
			})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Start < out[j].Start })
	return out
}

// normalizeMVScenes 让分镜区间首尾相接：第一幕从 0 开始，下一幕从当前段落起唱点切换，最后一幕延续到整曲结尾。
func normalizeMVScenes(raw []mvScene, duration float64, imageNames []string) []mvScene {
	scenes := make([]mvScene, 0, len(raw))
	for _, item := range raw {
		originalTimed := append([]mvLineTime(nil), item.TimedLines...)
		if len(item.Lines) == 0 && len(originalTimed) > 0 {
			for _, line := range originalTimed {
				item.Lines = append(item.Lines, line.Text)
			}
		}
		if len(item.Lines) == 0 && strings.TrimSpace(item.Text) != "" {
			for _, line := range strings.Split(item.Text, "\n") {
				if strings.TrimSpace(line) != "" {
					item.Lines = append(item.Lines, strings.TrimSpace(line))
				}
			}
		}
		if len(item.Lines) == 0 {
			continue
		}
		item.Index = len(scenes)
		if item.Tag == "" {
			item.Tag = "verse"
		}
		if item.TagLabel == "" {
			item.TagLabel = mvTagLabel(item.Tag)
		}
		item.Text = strings.Join(item.Lines, "\n")
		item.TimedLines = originalTimed
		item.Image = ""
		scenes = append(scenes, item)
	}
	if len(scenes) == 0 {
		return scenes
	}
	if duration <= 0 {
		duration = 1
	}
	// 若时间轴未给出分镜边界，按分镜内歌词行数均分整曲时长。
	hasBoundary := false
	for _, s := range scenes {
		if s.Start > 0 || s.End > 0 {
			hasBoundary = true
			break
		}
	}
	if !hasBoundary {
		totalWeight := 0
		weights := make([]int, len(scenes))
		for i, s := range scenes {
			w := len(s.Lines)
			if w < 1 {
				w = 1
			}
			weights[i] = w
			totalWeight += w
		}
		cursor := 0.0
		for i := range scenes {
			span := duration * float64(weights[i]) / float64(totalWeight)
			scenes[i].Start = cursor
			scenes[i].End = cursor + span
			cursor += span
		}
	}
	// 修复缺省边界并保证严格递增。
	for i := range scenes {
		if scenes[i].Start < 0 {
			scenes[i].Start = 0
		}
		if scenes[i].End <= scenes[i].Start {
			if i+1 < len(scenes) && scenes[i+1].Start > scenes[i].Start {
				scenes[i].End = scenes[i+1].Start
			} else {
				scenes[i].End = scenes[i].Start + 0.5
			}
		}
		if i == 0 {
			scenes[i].Start = 0
		}
	}
	for i := 0; i < len(scenes); i++ {
		if i+1 < len(scenes) {
			nextStart := scenes[i+1].Start
			if nextStart <= scenes[i].Start {
				nextStart = scenes[i].Start + 0.05
				scenes[i+1].Start = nextStart
			}
			scenes[i].End = nextStart
		} else {
			if duration > scenes[i].Start {
				scenes[i].End = duration
			}
		}
		if scenes[i].End <= scenes[i].Start {
			scenes[i].End = scenes[i].Start + 0.2
		}
	}
	for i := range scenes {
		scenes[i].Start = roundSecond(clampFloat(scenes[i].Start, 0, duration))
		scenes[i].End = roundSecond(clampFloat(scenes[i].End, scenes[i].Start, duration))
		// 为每句歌词补齐行内时间；缺失时按幕时长均分。
		if len(scenes[i].TimedLines) != len(scenes[i].Lines) {
			originalTimed := append([]mvLineTime(nil), scenes[i].TimedLines...)
			start := scenes[i].Start
			end := scenes[i].End
			span := (end - start) / float64(maxInt(1, len(scenes[i].Lines)))
			scenes[i].TimedLines = make([]mvLineTime, 0, len(scenes[i].Lines))
			for j, line := range scenes[i].Lines {
				ls := start + span*float64(j)
				le := ls + span
				// 若原始分镜带句级时间，优先沿用。
				if j < len(originalTimed) && originalTimed[j].Text == line && originalTimed[j].End > 0 {
					ls = clampFloat(originalTimed[j].Start, 0, duration)
					le = clampFloat(originalTimed[j].End, ls, duration)
				}
				scenes[i].TimedLines = append(scenes[i].TimedLines, mvLineTime{Text: line, Start: roundSecond(ls), End: roundSecond(le)})
			}
		} else {
			for j := range scenes[i].TimedLines {
				scenes[i].TimedLines[j].Start = roundSecond(clampFloat(scenes[i].TimedLines[j].Start, 0, duration))
				scenes[i].TimedLines[j].End = roundSecond(clampFloat(scenes[i].TimedLines[j].End, scenes[i].TimedLines[j].Start, duration))
			}
		}
		scenes[i].Start = roundSecond(scenes[i].Start)
		scenes[i].End = roundSecond(scenes[i].End)
		scenes[i].Image = ""
		if len(imageNames) > 0 {
			idx := scenes[i].ImageIndex
			if idx < 0 || idx >= len(imageNames) {
				idx = i % len(imageNames)
			}
			scenes[i].ImageIndex = idx
			scenes[i].Image = "./" + imageNames[idx]
		} else {
			scenes[i].ImageIndex = -1
		}
	}
	return scenes
}

func mvTagLabel(tag string) string {
	switch strings.ToLower(strings.TrimSpace(tag)) {
	case "verse":
		return "主歌"
	case "chorus":
		return "副歌"
	case "bridge":
		return "桥段"
	case "outro":
		return "尾声"
	case "intro":
		return "前奏"
	case "interlude":
		return "间奏"
	case "prechorus", "pre-chorus":
		return "预副歌"
	case "hook":
		return "副歌"
	default:
		return tag
	}
}

func buildMVHTMLData(title, audioName string, duration float64, scenes []mvScene, timelineLines []mvLineTime) (mvHTMLData, error) {
	type htmlScene struct {
		Index      int          `json:"index"`
		Tag        string       `json:"tag"`
		TagLabel   string       `json:"tagLabel"`
		Lines      []string     `json:"lines"`
		TimedLines []mvLineTime `json:"timedLines"`
		Start      float64      `json:"start"`
		End        float64      `json:"end"`
		Shot       string       `json:"shot"`
		Motion     string       `json:"motion"`
		Image      string       `json:"image"`
	}
	payload := make([]htmlScene, 0, len(scenes))
	for _, s := range scenes {
		payload = append(payload, htmlScene{
			Index: s.Index, Tag: s.Tag, TagLabel: s.TagLabel,
			Lines: s.Lines, TimedLines: s.TimedLines,
			Start: s.Start, End: s.End, Shot: s.Shot, Motion: s.Motion, Image: s.Image,
		})
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return mvHTMLData{}, fmt.Errorf("序列化分镜失败：%w", err)
	}
	lineCount := 0
	for _, s := range scenes {
		lineCount += len(s.Lines)
	}
	return mvHTMLData{
		Title:        title,
		Audio:        "./" + audioName,
		Seconds:      strconv.FormatFloat(roundSecond(duration), 'f', 2, 64),
		DurationText: formatClock(duration),
		SceneCount:   len(scenes),
		LineCount:    lineCount,
		ScenesJSON:   template.JS(raw),
	}, nil
}

func renderMVHTML(data mvHTMLData) (string, error) {
	tpl, err := template.New("mv").Parse(mvHTMLTemplate)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	if err := tpl.Execute(&b, data); err != nil {
		return "", err
	}
	return b.String(), nil
}

// readMVAssetBytes 优先从 local_data/multimedia 内的真实路径读取；否则解码 data URL。
func (a *App) readMVAssetBytes(relPath, dataURL string, allowed map[string]bool, fallbackExt string) ([]byte, string, error) {
	if rel := cleanMVAssetPath(relPath); rel != "" {
		ext := strings.ToLower(filepath.Ext(rel))
		if !allowed[ext] {
			return nil, "", fmt.Errorf("不支持的资源类型：%s", ext)
		}
		first := strings.Split(filepath.ToSlash(rel), "/")[0]
		if first != "multimedia" {
			return nil, "", fmt.Errorf("资源路径必须位于 local_data/multimedia 下")
		}
		abs := filepath.Join(a.DataRoot, filepath.FromSlash(rel))
		raw, err := os.ReadFile(abs)
		if err != nil {
			return nil, "", fmt.Errorf("读取文件失败：%w", err)
		}
		return raw, ext, nil
	}
	dataURL = strings.TrimSpace(dataURL)
	if dataURL == "" {
		return nil, "", fmt.Errorf("缺少文件内容")
	}
	data, mimeType, err := decodeDataURL(dataURL)
	if err != nil {
		return nil, "", err
	}
	ext := extFromMime(mimeType, allowed, fallbackExt)
	if !allowed[ext] {
		return nil, "", fmt.Errorf("不支持的资源类型：%s", ext)
	}
	if len(data) == 0 {
		return nil, "", fmt.Errorf("文件内容为空")
	}
	return data, ext, nil
}

func cleanMVAssetPath(raw string) string {
	rel := strings.TrimSpace(raw)
	if rel == "" {
		return ""
	}
	rel = strings.ReplaceAll(rel, "\\", "/")
	if idx := strings.Index(rel, "/api/library/file/"); idx >= 0 {
		rel = rel[idx+len("/api/library/file/"):]
	}
	if idx := strings.Index(rel, "/file/read/"); idx >= 0 {
		rel = rel[idx+len("/file/read/"):]
	}
	// 去掉查询串与 URL 编码（逐段解码）。
	if q := strings.IndexByte(rel, '?'); q >= 0 {
		rel = rel[:q]
	}
	parts := strings.Split(rel, "/")
	decoded := make([]string, 0, len(parts))
	for _, part := range parts {
		if part == "" || part == "." {
			continue
		}
		decoded = append(decoded, part)
	}
	joined := path.Clean(strings.Join(decoded, "/"))
	if joined == "." || strings.HasPrefix(joined, "..") || strings.HasPrefix(joined, "/") {
		return ""
	}
	return joined
}

func extFromMime(mimeType string, allowed map[string]bool, fallback string) string {
	mt := strings.ToLower(strings.TrimSpace(mimeType))
	if i := strings.IndexByte(mt, ';'); i >= 0 {
		mt = strings.TrimSpace(mt[:i])
	}
	candidates := []string{}
	if exts, err := mime.ExtensionsByType(mt); err == nil {
		candidates = append(candidates, exts...)
	}
	switch mt {
	case "image/jpeg":
		candidates = append([]string{".jpg"}, candidates...)
	case "image/png":
		candidates = append([]string{".png"}, candidates...)
	case "image/webp":
		candidates = append([]string{".webp"}, candidates...)
	case "audio/wav", "audio/x-wav", "audio/wave":
		candidates = append([]string{".wav"}, candidates...)
	case "audio/mpeg":
		candidates = append([]string{".mp3"}, candidates...)
	case "audio/ogg":
		candidates = append([]string{".ogg"}, candidates...)
	case "audio/mp4":
		candidates = append([]string{".m4a"}, candidates...)
	}
	for _, ext := range candidates {
		ext = strings.ToLower(ext)
		if ext == ".jpeg" {
			ext = ".jpg"
		}
		if allowed[ext] {
			return ext
		}
	}
	return fallback
}

func decodeMVVideoDataURL(dataURL string) ([]byte, string, bool, error) {
	raw := strings.TrimSpace(dataURL)
	if raw == "" {
		return nil, "", false, nil
	}
	data, mimeType, err := decodeDataURL(raw)
	if err != nil {
		return nil, "", false, fmt.Errorf("解析 MV 视频数据失败：%w", err)
	}
	if len(data) == 0 {
		return nil, "", false, fmt.Errorf("MV 视频内容为空")
	}
	mt := strings.ToLower(mimeType)
	ext := ".webm"
	if strings.Contains(mt, "mp4") {
		ext = ".mp4"
	}
	return data, ext, true, nil
}

// uniqueFolderName 在指定作品根目录（如 multimedia/generated/mv 或 performances）下分配不冲突的作品文件夹名。
func uniqueFolderName(root, base string) string {
	name := base
	for i := 2; i < 1000; i++ {
		if _, err := os.Stat(filepath.Join(root, name)); os.IsNotExist(err) {
			return name
		}
		name = fmt.Sprintf("%s-%d", base, i)
	}
	return fmt.Sprintf("%s-%d", base, time.Now().Unix())
}

func clampFloat(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if hi > lo && v > hi {
		return hi
	}
	return v
}

func roundSecond(v float64) float64 {
	return float64(int64(v*100+0.5)) / 100
}

func maxFloat(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func formatClock(sec float64) string {
	s := int(sec + 0.5)
	if s < 0 {
		s = 0
	}
	return fmt.Sprintf("%02d:%02d", s/60, s%60)
}

// mvHTMLTemplate 可直接双击运行的 HTML MV 预览：深空月色视觉、歌词随唱高亮、分镜按段落切换。
// 仅引用同目录相对资源，不依赖任何外部 CDN 或脚本。
const mvHTMLTemplate = `<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{.Title}} · 音乐 MV</title>
<style>
  :root { --ink:#f5f1ff; --muted:#b9b0d3; --accent:#b79bff; --accent-2:#ff8fc7; --glass:rgba(16,13,25,.66); }
  * { box-sizing: border-box; }
  html, body { height: 100%; margin: 0; background: #07060c; color: var(--ink); font-family: "Microsoft YaHei", "PingFang SC", "Segoe UI", system-ui, sans-serif; overflow: hidden; }
  .mv-root { position: relative; width: 100vw; height: 100vh; min-height: 320px; overflow: hidden; display: flex; flex-direction: column; cursor: pointer; outline: none; }
  .mv-bg { position: absolute; inset: -3%; background-position: center; background-size: cover; opacity: 0; transition: opacity .85s ease; will-change: opacity; }
  .mv-bg.active { opacity: 1; }
  .mv-shade { position: absolute; inset: 0; background: radial-gradient(ellipse at 50% 38%, transparent 20%, rgba(4,3,9,.46) 72%, rgba(4,3,9,.85) 100%), linear-gradient(180deg, rgba(4,3,9,.45), rgba(4,3,9,.12) 38%, rgba(4,3,9,.8)); pointer-events: none; }
  .mv-top { position: relative; z-index: 2; display: flex; align-items: flex-start; justify-content: space-between; gap: 18px; padding: 28px 34px 0; pointer-events: none; }
  .mv-title { font-size: clamp(20px, 3.2vw, 42px); font-weight: 750; letter-spacing: .04em; text-shadow: 0 4px 24px rgba(0,0,0,.7); }
  .mv-meta { flex: none; font-size: clamp(11px, 1.25vw, 14px); color: var(--muted); background: var(--glass); border: 1px solid rgba(255,255,255,.14); border-radius: 999px; padding: 5px 14px; backdrop-filter: blur(10px); }
  .mv-lyrics { position: relative; z-index: 2; flex: 1; min-height: 0; display: flex; flex-direction: column; align-items: center; justify-content: center; gap: clamp(5px, 1vh, 12px); padding: 12px 8vw; pointer-events: none; }
  .mv-line { margin: 0; max-width: min(920px, 92vw); text-align: center; font-size: clamp(18px, 3.4vw, 44px); font-weight: 700; letter-spacing: .05em; line-height: 1.32; color: rgba(245,241,255,.38); text-shadow: 0 3px 18px rgba(0,0,0,.85); transition: color .28s ease, transform .28s ease, opacity .28s ease; }
  .mv-line.active { color: #fff; transform: scale(1.03); text-shadow: 0 0 22px rgba(183,155,255,.65), 0 4px 22px rgba(0,0,0,.9); }
  .mv-controls { position: relative; z-index: 3; display: flex; align-items: center; gap: 12px; padding: 12px 28px 24px; background: linear-gradient(180deg, transparent, rgba(4,3,9,.7)); cursor: default; }
  .mv-play { width: 42px; height: 42px; flex: none; border-radius: 50%; border: 1px solid rgba(255,255,255,.24); background: rgba(20,16,32,.72); color: #fff; display: grid; place-items: center; cursor: pointer; backdrop-filter: blur(10px); }
  .mv-play:hover { background: rgba(183,155,255,.32); border-color: rgba(183,155,255,.55); }
  .mv-play svg { width: 17px; height: 17px; fill: currentColor; }
  .mv-play .i-pause { display: none; }
  .mv-root.playing .mv-play .i-play { display: none; }
  .mv-root.playing .mv-play .i-pause { display: block; }
  .mv-time { flex: none; min-width: 92px; text-align: center; font-size: 12px; color: var(--muted); font-variant-numeric: tabular-nums; font-family: Consolas, "Cascadia Code", monospace; }
  .mv-seek { --pct: 0%; flex: 1; min-width: 0; height: 20px; appearance: none; -webkit-appearance: none; background: transparent; cursor: pointer; }
  .mv-seek::-webkit-slider-runnable-track { height: 5px; border-radius: 999px; background: linear-gradient(90deg, var(--accent) 0%, var(--accent-2) var(--pct), rgba(255,255,255,.2) var(--pct)); }
  .mv-seek::-webkit-slider-thumb { appearance: none; -webkit-appearance: none; width: 14px; height: 14px; margin-top: -4.5px; border-radius: 50%; background: #fff; box-shadow: 0 0 0 3px rgba(183,155,255,.35); }
  .mv-seek::-moz-range-track { height: 5px; border-radius: 999px; background: rgba(255,255,255,.2); }
  .mv-seek::-moz-range-progress { height: 5px; border-radius: 999px; background: linear-gradient(90deg, var(--accent), var(--accent-2)); }
  .mv-seek::-moz-range-thumb { width: 14px; height: 14px; border: 0; border-radius: 50%; background: #fff; }
  .mv-badge { flex: none; font-size: 11px; letter-spacing: .18em; color: var(--accent); border: 1px solid rgba(183,155,255,.35); border-radius: 6px; padding: 2px 7px; }
  .mv-hint { position: absolute; z-index: 3; right: 34px; top: 76px; font-size: 11px; color: rgba(255,255,255,.62); background: var(--glass); border-radius: 999px; padding: 4px 10px; pointer-events: none; }
  @media (max-width: 640px) { .mv-top { padding: 16px 16px 0; } .mv-title { font-size: 19px; } .mv-controls { padding: 8px 12px 14px; gap: 8px; } .mv-time { min-width: 86px; font-size: 10.5px; } .mv-badge { display: none; } }
  @media (prefers-reduced-motion: reduce) { .mv-bg, .mv-line { transition: none; } }
</style>
</head>
<body>
<div class="mv-root" id="mv-root" tabindex="0" aria-label="{{.Title}} 音乐 MV 预览">
  <div class="mv-bg" id="mv-bg-a"></div>
  <div class="mv-bg active" id="mv-bg-b"></div>
  <div class="mv-shade"></div>
  <header class="mv-top">
    <div class="mv-title">{{.Title}}</div>
    <div class="mv-meta" id="mv-scene-tag">{{.SceneCount}} 幕 · {{.LineCount}} 行歌词</div>
  </header>
  <div class="mv-hint" id="mv-hint">点击画面或空格播放 · ←/→ 跳转</div>
  <main class="mv-lyrics" id="mv-lyrics" aria-live="polite"></main>
  <footer class="mv-controls">
    <button class="mv-play" id="mv-play" type="button" aria-label="播放 / 暂停">
      <svg class="i-play" viewBox="0 0 24 24" aria-hidden="true"><path d="M8 5.5v13l10.5-6.5L8 5.5z"/></svg>
      <svg class="i-pause" viewBox="0 0 24 24" aria-hidden="true"><rect x="7" y="5.5" width="3.6" height="13" rx="1"/><rect x="13.4" y="5.5" width="3.6" height="13" rx="1"/></svg>
    </button>
    <span class="mv-time" id="mv-time">00:00 / {{.DurationText}}</span>
    <input class="mv-seek" id="mv-seek" type="range" min="0" max="1000" step="1" value="0" aria-label="MV 播放进度">
    <span class="mv-badge">MV</span>
  </footer>
  <audio id="mv-audio" preload="metadata" src="{{.Audio}}"></audio>
</div>
<script>
(function () {
  'use strict';
  var SCENES = {{.ScenesJSON}};
  var root = document.getElementById('mv-root');
  var audio = document.getElementById('mv-audio');
  var lyricsEl = document.getElementById('mv-lyrics');
  var tagEl = document.getElementById('mv-scene-tag');
  var timeEl = document.getElementById('mv-time');
  var seekEl = document.getElementById('mv-seek');
  var playBtn = document.getElementById('mv-play');
  var hintEl = document.getElementById('mv-hint');
  var bgA = document.getElementById('mv-bg-a');
  var bgB = document.getElementById('mv-bg-b');
  var DURATION = Number(audio.dataset && audio.dataset.seconds) || {{.Seconds}} || 0;
  var activeBg = bgB;
  var currentScene = -1;
  var currentImage = '';
  var lineEls = [];
  var dragging = false;
  var rafId = 0;

  function pad(n) { return String(n).padStart(2, '0'); }
  function clock(sec) {
    var s = Math.max(0, Math.floor(Number(sec) || 0));
    return pad(Math.floor(s / 60)) + ':' + pad(s % 60);
  }
  function duration() {
    if (isFinite(audio.duration) && audio.duration > 0) return audio.duration;
    return DURATION || 1;
  }
  function backgroundFor(scene, idx) {
    if (scene && scene.image) {
      return { image: 'url("' + scene.image.replace(/"/g, '%22') + '")', color: '#0a0812' };
    }
    var hue = (idx * 53 + 248) % 360;
    var gaps = (idx % 3) + 1;
    return {
      image: 'radial-gradient(circle at 28% 24%, hsla(' + hue + ',68%,58%,.34), transparent 48%), linear-gradient(140deg, hsl(' + hue + ',42%,16%), hsl(' + ((hue + 48) % 360) + ',48%,8%) 78%)',
      color: '#0a0812'
    };
  }
  function setBackground(scene, idx) {
    var key = scene && scene.image ? scene.image : ('grad-' + idx);
    if (key === currentImage) return;
    currentImage = key;
    var bg = backgroundFor(scene, idx);
    var next = activeBg === bgA ? bgB : bgA;
    var prev = activeBg;
    next.style.backgroundImage = bg.image;
    next.style.backgroundColor = bg.color;
    next.classList.add('active');
    prev.classList.remove('active');
    activeBg = next;
  }
  function sceneAt(t) {
    var total = duration();
    for (var i = 0; i < SCENES.length; i++) {
      var s = SCENES[i];
      var start = Number(s.start) || 0;
      var end = Number(s.end) || 0;
      if (i === SCENES.length - 1 && end < total) end = total;
      var last = i === SCENES.length - 1;
      if (t >= start && (t < end || (last && t >= start))) return i;
    }
    return t < (Number(SCENES[0] && SCENES[0].start) || 0) ? 0 : Math.max(0, SCENES.length - 1);
  }
  function renderScene(idx) {
    if (idx === currentScene) return;
    currentScene = idx;
    var scene = SCENES[idx] || { lines: [], timedLines: [] };
    tagEl.textContent = (scene.tagLabel || scene.tag || '') + ' · ' + String(idx + 1) + '/' + SCENES.length + ' 幕' + (scene.shot ? ' · ' + scene.shot : '');
    setBackground(scene, idx);
    lyricsEl.innerHTML = '';
    lineEls = [];
    var timed = Array.isArray(scene.timedLines) && scene.timedLines.length ? scene.timedLines : [];
    if (!timed.length) {
      var lines = scene.lines || [];
      var start = Number(scene.start) || 0;
      var end = Number(scene.end) || (start + 1);
      var span = (end - start) / Math.max(1, lines.length);
      timed = lines.map(function (text, i) { return { text: text, start: start + span * i, end: start + span * (i + 1) }; });
    }
    timed.forEach(function (line, i) {
      var p = document.createElement('p');
      p.className = 'mv-line' + (i === 0 ? ' active' : '');
      p.textContent = line.text || '';
      lyricsEl.appendChild(p);
      lineEls.push({ el: p, start: Number(line.start) || 0, end: Number(line.end) || 0 });
    });
  }
  function highlight(t) {
    if (!lineEls.length) return;
    var active = 0;
    for (var i = 0; i < lineEls.length; i++) {
      if (t + 0.04 >= lineEls[i].start) active = i;
    }
    for (var j = 0; j < lineEls.length; j++) lineEls[j].el.classList.toggle('active', j === active);
  }
  function updateUI() {
    var d = duration();
    var t = Math.min(Number(audio.currentTime) || 0, d);
    if (!SCENES.length) return;
    var idx = sceneAt(t);
    renderScene(idx);
    highlight(t);
    if (!dragging) {
      var v = d > 0 ? Math.round((t / d) * 1000) : 0;
      seekEl.value = String(v);
      seekEl.style.setProperty('--pct', (v / 10).toFixed(1) + '%');
    }
    timeEl.textContent = clock(t) + ' / ' + clock(d);
    root.classList.toggle('playing', !audio.paused);
  }
  function loop() {
    updateUI();
    if (!audio.paused) rafId = requestAnimationFrame(loop);
  }
  function toggle() {
    if (audio.paused) {
      var p = audio.play();
      if (p && typeof p.catch === 'function') p.catch(function () {});
    } else {
      audio.pause();
    }
  }
  playBtn.addEventListener('click', function (e) { e.stopPropagation(); toggle(); });
  root.addEventListener('click', function (e) {
    if (e.target.closest('.mv-controls')) return;
    toggle();
  });
  seekEl.addEventListener('pointerdown', function () { dragging = true; });
  seekEl.addEventListener('input', function () {
    var d = duration();
    var v = Number(seekEl.value) || 0;
    seekEl.style.setProperty('--pct', (v / 10).toFixed(1) + '%');
    if (audio.readyState >= 1) audio.currentTime = (v / 1000) * d;
    updateUI();
  });
  function endDrag() { dragging = false; updateUI(); }
  seekEl.addEventListener('pointerup', endDrag);
  seekEl.addEventListener('pointercancel', endDrag);
  seekEl.addEventListener('change', endDrag);
  audio.addEventListener('loadedmetadata', function () {
    if (isFinite(audio.duration) && audio.duration > 0) {
      DURATION = audio.duration;
      if (SCENES.length) {
        var last = SCENES[SCENES.length - 1];
        if ((Number(last.end) || 0) < DURATION) last.end = DURATION;
      }
    }
    updateUI();
  });
  audio.addEventListener('play', function () {
    root.classList.add('playing');
    if (hintEl) hintEl.style.display = 'none';
    if (!rafId) rafId = requestAnimationFrame(loop);
  });
  audio.addEventListener('pause', function () {
    root.classList.remove('playing');
    if (rafId) { cancelAnimationFrame(rafId); rafId = 0; }
    updateUI();
  });
  audio.addEventListener('ended', function () {
    root.classList.remove('playing');
    if (rafId) { cancelAnimationFrame(rafId); rafId = 0; }
    updateUI();
  });
  document.addEventListener('keydown', function (e) {
    var d = duration();
    if (e.code === 'Space') { e.preventDefault(); toggle(); }
    else if (e.code === 'ArrowLeft') { audio.currentTime = Math.max(0, (Number(audio.currentTime) || 0) - 5); updateUI(); }
    else if (e.code === 'ArrowRight') { audio.currentTime = Math.min(d, (Number(audio.currentTime) || 0) + 5); updateUI(); }
  });
  SCENES.forEach(function (s) { if (s.image) { var im = new Image(); im.src = s.image; } });
  if (SCENES.length) { renderScene(0); updateUI(); }
})();
</script>
</body>
</html>
`
