package Musician

// mv.go 音乐 MV 产物：把整曲、歌词时间轴与分镜拼成一份自包含 HTML。
//
// 组成方式：
//   - 背景是分镜图片，按「歌词正文行号」绑定；
//   - 播放位置进入某一行歌词时，高亮该行并切到该行所属的分镜；
//   - 歌词行的时间优先由 ASR 校准真实演唱起点，校准不可用时退回字词权重估算，
//     页面会标注时间轴是否已校准，并保留「逐句对时」面板供手动修正；
//   - 页面只引用相对路径的图片与音频，不依赖任何外部 CDN。
//
// 图片在 multimedia/generated/<标题>/，音频在 audios/generated/<标题>/，
// HTML 落在 documents/lens/<标题>.html，
// 因此相对路径固定为 ../../multimedia/generated/<标题>/... 与 ../../audios/generated/<标题>/...

import (
	"context"
	"fmt"
	"html/template"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"

	"LunarSubsystem/LunarHarness/agents/file/FileEditor"
	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/console/logger"
	"LunarSubsystem/LunarHarness/engine/lyricsync"
	"LunarSubsystem/LunarHarness/engine/musicgen"
	"LunarSubsystem/LunarHarness/engine/resource"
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

// writeMV 生成并写入 MV 页面。
func writeMV(ctx context.Context, plan mvPlan, audio musicgen.Result, shots []paintedShot, folder string) (docResult, error) {
	duration := audio.Duration
	if duration <= 0 {
		duration = plan.Duration
	}
	// 时间轴用强制对齐拿真实起唱点：整曲 + 逐字文本一次前向，
	// 人声分离只用于定位人声区间并校正首行。对齐不可用时退回字词权重估算，
	// 页面标注「未校准」，用户仍可在「逐句对时」面板里手动修正。
	calibrated := false
	if starts, vocalEnd, ok := lyricsync.Align(ctx, audio.TrackPath, lyricTexts(plan.Lines)); ok {
		applyAlignedTimeline(plan.Lines, starts, vocalEnd)
		calibrated = true
		logger.Info(module, "["+roleLabel+"] 歌词时间轴已校准：首行 %.2fs，演唱结束 %.2fs", starts[0], vocalEnd)
	} else {
		buildTimeline(plan.Lines, duration)
		logger.Warn(module, "["+roleLabel+"] 歌词时间轴未校准，退回按字词权重估算")
	}

	page, err := buildMVPage(plan, audio, shots, duration, calibrated)
	if err != nil {
		return docResult{}, err
	}
	content, err := renderMVPage(page)
	if err != nil {
		return docResult{}, fmt.Errorf("MV 页面模板渲染失败：%w", err)
	}

	docRel := path.Join(docDisplayRoot, folder+docFileExt)
	result := FileEditor.CreateFile(docRel, content)
	if !result.OK {
		return docResult{}, fmt.Errorf("MV 页面写入失败：%s", strings.TrimSpace(result.Summary))
	}
	handle := ""
	if len(result.Handles) > 0 {
		handle = result.Handles[0]
	}
	return docResult{
		Rel:    path.Join(docRootRel, folder+docFileExt),
		Handle: handle,
	}, nil
}

// buildMVPage 解析图片与音频的相对链接，组装模板数据。
func buildMVPage(plan mvPlan, audio musicgen.Result, shots []paintedShot, duration float64, calibrated bool) (mvPage, error) {
	audioSrc, err := audioLink(docRootRel, audio)
	if err != nil {
		return mvPage{}, err
	}
	shotViews := make([]mvShotView, 0, len(shots))
	for _, shot := range shots {
		src, err := imageLink(docRootRel, shot.Handle)
		if err != nil {
			return mvPage{}, err
		}
		shotViews = append(shotViews, mvShotView{Line: shot.Line, Image: src, Alt: shot.Alt})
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
	return filepath.ToSlash(link), nil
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
	return filepath.ToSlash(link), nil
}

// prepareOutputFolder 为本次 MV 选一个图片、音频、页面都不冲突的文件夹。
func prepareOutputFolder(title string) string {
	base := safeFileName(title)
	if base == "" {
		base = "未命名MV"
	}
	folder := base
	for suffix := 2; suffix < 1000; suffix++ {
		imagesExist := pathExists(path.Join(imageOutputRoot, folder))
		audiosExist := pathExists(path.Join(musicgen.OutputRoot, folder))
		docsExist := pathExists(path.Join(docRootRel, folder+docFileExt))
		if !imagesExist && !audiosExist && !docsExist {
			return folder
		}
		folder = fmt.Sprintf("%s-%d", base, suffix)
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
