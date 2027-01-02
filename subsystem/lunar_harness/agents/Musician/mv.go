package Musician

// mv.go 音乐 MV 产物：把整曲、歌词、时间轴、分镜与页面统一收进一个作品文件夹。
//
// 统一存储规范（与 Art Studio /api/mv/build 对齐）：
//   local_data/multimedia/generated/mv/<作品名>/
//     <作品名>.wav      音乐
//     lyrics.txt        歌词
//     timeline.json     时间轴（与 Art Studio 同一 schema）
//     mv.html           HTML MV 页面（同级相对引用音频与配图）
//     shot-01.png...    分镜配图（由绘制阶段落在同目录）
//
// 组成方式：
//   - 背景是分镜图片，按「歌词正文行号」绑定，再由歌词时间轴换算成显示区间；
//   - 播放位置进入某幅分镜的区间时切换该幅，相邻分镜首尾相接、互不重叠；
//   - 歌词行的时间优先由强制对齐取真实演唱起点，对齐不可用时退回字词权重估算，
//     页面只展示最终生效的时间轴，不提供手动对时入口；
//   - 页面只引用同目录相对路径的图片与音频，不依赖任何外部 CDN。

import (
	"encoding/json"
	"fmt"
	"html/template"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"

	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/logger"
	"LunarSubsystem/LunarHarness/engine/resource"
	"LunarSubsystem/SelenodeRuntime/musicgen"
)

// docResult MV 页面的落盘结果。
type docResult struct {
	// Rel 页面相对 local_data 的路径
	Rel string
	// Handle 页面资源句柄（登记失败时为空）
	Handle string
}

// mvLineView 页面中的一行歌词。
type mvLineView struct {
	// Text 歌词正文
	Text string
	// Section 结构段中文标签
	Section string
	// ShowSection 是否展示结构段标签
	ShowSection bool
	// Start 开始时间（秒，保留两位）
	Start string
	// End 结束时间（秒，保留两位）
	End string
}

// mvShotView 页面中的一幅分镜。
type mvShotView struct {
	// Line 该分镜从第几句歌词正文开始
	Line int
	// Image 相对页面目录的图片地址
	Image string
	// Alt 无障碍描述
	Alt string
	// Start 该分镜开始显示的时间（秒）
	Start string
	// End 该分镜结束显示的时间（秒）：下一幅分镜的起点或整曲结尾
	End string
}

// mvPage MV 页面模板数据。
type mvPage struct {
	// Title 曲名
	Title string
	// Meta 一行元信息
	Meta string
	// Audio 相对页面目录的音频地址
	Audio string
	// DurationText 时长文本
	DurationText string
	// Seconds 整曲秒数（供页面在元数据未就绪时兜底）
	Seconds string
	// Lines 歌词行
	Lines []mvLineView
	// Shots 分镜
	Shots []mvShotView
	// ShotCount 分镜数量
	ShotCount int
	// LineCount 歌词行数
	LineCount int
	// TimelineCalibrated 时间轴是否已用 ASR 校准
	TimelineCalibrated bool
}

// writeMV 生成并写入统一作品文件夹：mv.html、lyrics.txt、timeline.json 与音乐/配图同目录。
//
// 歌词时间轴由调用方（Perform）在整曲完成后统一校准，本函数只消费结果：
// 页面展示的起唱点与音乐消息下发给前端的歌词严格同源。
func writeMV(plan mvPlan, audio musicgen.Result, shots []paintedShot, folder string, calibrated bool) (docResult, error) {
	duration := audio.Duration
	if duration <= 0 {
		duration = plan.Duration
	}
	workRel := path.Join(imageOutputRoot, folder)
	workAbs := filepath.Join(config.LocalDir, filepath.FromSlash(workRel))
	if err := os.MkdirAll(workAbs, 0o755); err != nil {
		return docResult{}, fmt.Errorf("创建 MV 作品目录失败：%w", err)
	}

	page, err := buildMVPage(plan, audio, shots, workRel, duration, calibrated)
	if err != nil {
		return docResult{}, err
	}
	content, err := renderMVPage(page)
	if err != nil {
		return docResult{}, fmt.Errorf("MV 页面模板渲染失败：%w", err)
	}

	htmlAbs := filepath.Join(workAbs, mvHTMLFile)
	if err := os.WriteFile(htmlAbs, []byte(content), 0o644); err != nil {
		return docResult{}, fmt.Errorf("MV 页面写入失败：%w", err)
	}
	if err := writeMVTimeline(workAbs, plan, audio, duration); err != nil {
		return docResult{}, err
	}
	if err := os.WriteFile(filepath.Join(workAbs, mvLyricsFile), []byte(strings.TrimSpace(plan.Lyrics)+"\n"), 0o644); err != nil {
		return docResult{}, fmt.Errorf("MV 歌词写入失败：%w", err)
	}

	htmlRel := path.Join(workRel, mvHTMLFile)
	handle := ""
	if canonicalRel, h, rerr := resource.RegisterAbsPath(htmlAbs); rerr != nil {
		logger.Warn(module, "["+roleLabel+"] MV 页面资源登记失败（不影响页面访问）：%v", rerr)
	} else if strings.TrimSpace(h) != "" {
		handle = h
		_ = canonicalRel
	}
	return docResult{Rel: htmlRel, Handle: handle}, nil
}

// mvTimelineDoc 统一时间轴文档：与 Art Studio timeline.json 同一 schema。
type mvTimelineDoc struct {
	Version  int              `json:"version"`
	Title    string           `json:"title"`
	Duration float64          `json:"duration"`
	TotalMs  int64            `json:"totalMs"`
	Audio    string           `json:"audio"`
	Lines    []mvTimelineLine `json:"lines"`
}

// mvTimelineLine 时间轴中的一行歌词。
type mvTimelineLine struct {
	Text  string  `json:"text"`
	Start float64 `json:"start"`
	End   float64 `json:"end"`
}

// writeMVTimeline 写入与 Art Studio 相同结构的 timeline.json。
func writeMVTimeline(workAbs string, plan mvPlan, audio musicgen.Result, duration float64) error {
	lines := make([]mvTimelineLine, 0, len(plan.Lines))
	for _, line := range plan.Lines {
		lines = append(lines, mvTimelineLine{
			Text:  line.Text,
			Start: roundMVSecond(line.Start),
			End:   roundMVSecond(line.End),
		})
	}
	audioName := path.Base(strings.ReplaceAll(strings.TrimSpace(audio.RelPath), "\\", "/"))
	if audioName == "" || audioName == "." {
		audioName = filepath.Base(workAbs) + audioFileExt
	}
	doc := mvTimelineDoc{
		Version:  1,
		Title:    plan.Title,
		Duration: roundMVSecond(duration),
		TotalMs:  int64(duration*1000 + 0.5),
		Audio:    audioName,
		Lines:    lines,
	}
	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化 MV 时间轴失败：%w", err)
	}
	if err := os.WriteFile(filepath.Join(workAbs, mvTimelineFile), append(raw, '\n'), 0o644); err != nil {
		return fmt.Errorf("MV 时间轴写入失败：%w", err)
	}
	return nil
}

func roundMVSecond(v float64) float64 {
	return float64(int64(v*100+0.5)) / 100
}

// buildMVPage 解析图片与音频的同目录相对链接，组装模板数据。
func buildMVPage(plan mvPlan, audio musicgen.Result, shots []paintedShot, workRel string, duration float64, calibrated bool) (mvPage, error) {
	audioSrc, err := audioLink(workRel, audio)
	if err != nil {
		return mvPage{}, err
	}
	shotViews := make([]mvShotView, 0, len(shots))
	for _, shot := range bindShotTimeline(shots, plan.Lines, duration) {
		src, err := imageLink(workRel, shot.handle)
		if err != nil {
			return mvPage{}, err
		}
		shotViews = append(shotViews, mvShotView{
			Line:  shot.line,
			Image: src,
			Alt:   shot.alt,
			Start: strconv.FormatFloat(shot.start, 'f', 2, 64),
			End:   strconv.FormatFloat(shot.end, 'f', 2, 64),
		})
	}

	lineViews := make([]mvLineView, 0, len(plan.Lines))
	for _, line := range plan.Lines {
		lineViews = append(lineViews, mvLineView{
			Text:        line.Text,
			Section:     line.SectionLabel,
			ShowSection: line.ShowSection,
			Start:       strconv.FormatFloat(line.Start, 'f', 2, 64),
			End:         strconv.FormatFloat(line.End, 'f', 2, 64),
		})
	}

	return mvPage{
		Title:              plan.Title,
		Meta:               describePlan(plan, duration, len(shotViews)),
		Audio:              audioSrc,
		DurationText:       formatDuration(duration),
		Seconds:            strconv.FormatFloat(duration, 'f', 2, 64),
		Lines:              lineViews,
		Shots:              shotViews,
		ShotCount:          len(shotViews),
		LineCount:          len(lineViews),
		TimelineCalibrated: calibrated,
	}, nil
}

// boundShot 一幅分镜及其在整曲中的显示区间。
type boundShot struct {
	line   int
	handle string
	alt    string
	start  float64
	end    float64
}

// bindShotTimeline 把已绘制的分镜严格绑定到歌词时间轴。
//
// 规则：
//   - 起点取所绑定歌词行的开始时间，终点取下一幅分镜的起点，最后一幅到整曲结束；
//     因此相邻分镜的区间首尾相接、互不重叠，A 分镜的画面不会落进 B 分镜的展示区间；
//   - 两幅分镜之间存在空档（例如中间某幅绘制失败）时，上一幅的区间自然延续到
//     下一幅正式开始的时刻，播放器不会闪回第一幅；
//   - 行号越界、不递增或起点重复的分镜直接丢弃（宁可少一幅，也不串位）。
func bindShotTimeline(shots []paintedShot, lines []lyricLine, duration float64) []boundShot {
	if len(shots) == 0 || len(lines) == 0 {
		return nil
	}
	if duration <= 0 {
		duration = lines[len(lines)-1].End
	}

	kept := make([]paintedShot, 0, len(shots))
	prevLine := 0
	for _, shot := range shots {
		if shot.Line < 1 || shot.Line > len(lines) || shot.Line <= prevLine {
			logger.Warn(module, "["+roleLabel+"] 分镜行号 %d 越界或未递增，已跳过", shot.Line)
			continue
		}
		prevLine = shot.Line
		kept = append(kept, shot)
	}

	out := make([]boundShot, 0, len(kept))
	for _, shot := range kept {
		start := clampSecond(lines[shot.Line-1].Start, duration)
		if n := len(out); n > 0 && start <= out[n-1].start {
			logger.Warn(module, "["+roleLabel+"] 第 %d 句分镜与上一幅起点重合，已合并", shot.Line)
			continue
		}
		out = append(out, boundShot{
			line:   shot.Line,
			handle: shot.Handle,
			alt:    shot.Alt,
			start:  start,
			end:    duration,
		})
	}
	for i := range out {
		if i+1 < len(out) {
			out[i].end = out[i+1].start
		}
	}
	return out
}

// clampSecond 把秒数夹紧到 [0, duration]。
func clampSecond(value, duration float64) float64 {
	if value < 0 {
		return 0
	}
	if duration > 0 && value > duration {
		return duration
	}
	return value
}

// renderMVPage 用固定模板渲染页面。
func renderMVPage(page mvPage) (string, error) {
	tpl, err := template.New("mv").Parse(mvHTMLTemplate)
	if err != nil {
		return "", err
	}
	var builder strings.Builder
	if err := tpl.Execute(&builder, page); err != nil {
		return "", err
	}
	return builder.String(), nil
}

// imageLink 把图片句柄解析为相对页面目录的链接。
func imageLink(docDirRel, handle string) (string, error) {
	entry, err := resource.Resolve(handle)
	if err != nil {
		return "", fmt.Errorf("解析分镜资源 %s 失败：%w", handle, err)
	}
	srcRel := path.Clean(strings.ReplaceAll(strings.TrimSpace(entry.BlobPath), "\\", "/"))
	if srcRel == "" || srcRel == "." {
		return "", fmt.Errorf("分镜资源没有本地文件")
	}
	if _, err := os.Stat(filepath.Join(config.LocalDir, filepath.FromSlash(srcRel))); err != nil {
		return "", fmt.Errorf("分镜图片不存在：%w", err)
	}
	link, err := filepath.Rel(filepath.FromSlash(docDirRel), filepath.FromSlash(srcRel))
	if err != nil {
		return "", fmt.Errorf("计算分镜相对路径失败：%w", err)
	}
	link = filepath.ToSlash(link)
	if !strings.HasPrefix(link, ".") {
		link = "./" + link
	}
	return link, nil
}

// audioLink 把整曲产物解析为相对页面目录的链接。
func audioLink(docDirRel string, audio musicgen.Result) (string, error) {
	rel := strings.TrimSpace(audio.RelPath)
	if audio.Handle != "" {
		if entry, err := resource.Resolve(audio.Handle); err == nil {
			if blob := strings.TrimSpace(entry.BlobPath); blob != "" {
				rel = blob
			}
		}
	}
	if rel == "" {
		return "", fmt.Errorf("整曲没有本地文件")
	}
	srcRel := path.Clean(strings.ReplaceAll(rel, "\\", "/"))
	if _, err := os.Stat(filepath.Join(config.LocalDir, filepath.FromSlash(srcRel))); err != nil {
		return "", fmt.Errorf("整曲音频不存在：%w", err)
	}
	link, err := filepath.Rel(filepath.FromSlash(docDirRel), filepath.FromSlash(srcRel))
	if err != nil {
		return "", fmt.Errorf("计算整曲相对路径失败：%w", err)
	}
	link = filepath.ToSlash(link)
	if !strings.HasPrefix(link, ".") {
		link = "./" + link
	}
	return link, nil
}

// prepareOutputFolder 为本次 MV 选一个作品文件夹（音乐/歌词/时间轴/mv/配图统一存放）。
func prepareOutputFolder(title string) string {
	base := safeFileName(title)
	if base == "" {
		base = "未命名MV"
	}
	folder := base
	for suffix := 2; suffix < 1000; suffix++ {
		if !pathExists(path.Join(imageOutputRoot, folder)) {
			return folder
		}
		folder = fmt.Sprintf("%s-%d", base, suffix)
	}
	return fmt.Sprintf("%s-%d", base, time.Now().Unix())
}

// prepareAudioName 为演唱选一个不冲突的单曲文件名基。
// 单曲不建作品目录，直接在 multimedia/generated/music/ 下落一个 <标题>.wav。
func prepareAudioName(title string) string {
	base := safeFileName(title)
	if base == "" {
		base = "未命名乐曲"
	}
	name := base
	for suffix := 2; suffix < 1000; suffix++ {
		if !pathExists(path.Join(musicgen.MusicDir, name+audioFileExt)) {
			return name
		}
		name = fmt.Sprintf("%s-%d", base, suffix)
	}
	return fmt.Sprintf("%s-%d", base, time.Now().Unix())
}

// safeFileName 去掉 Windows 文件名非法字符并限制长度。
func safeFileName(title string) string {
	title = strings.TrimSpace(title)
	cleaned := strings.Map(func(r rune) rune {
		switch r {
		case '<', '>', ':', '"', '/', '\\', '|', '?', '*':
			return -1
		}
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, title)
	cleaned = strings.Trim(cleaned, " .")
	runes := []rune(cleaned)
	if len(runes) > 40 {
		cleaned = string(runes[:40])
	}
	return strings.TrimSpace(cleaned)
}

// pathExists 判断相对 LocalDir 的路径是否存在。
func pathExists(rel string) bool {
	_, err := os.Stat(filepath.Join(config.LocalDir, filepath.FromSlash(rel)))
	return err == nil
}
