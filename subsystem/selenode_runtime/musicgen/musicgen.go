package musicgen

// musicgen.go 整曲生成：MiniMax Music 3 的 Go 侧唯一入口。
//
// 本包只负责请求装配、产物落盘登记与时长换算；模型装载、槽位互斥与
// GGUF 调用链由本模块 runtime 包承担。音频按统一产出规范落盘：
//   - 单曲（音乐与配音）→ local_data/multimedia/generated/music/<歌名>.wav
//   - 音乐 MV 作品目录 → local_data/multimedia/generated/mv/<作品名>/<作品名>.wav
//
// MV 作品目录与分镜图片、歌词、时间轴同目录，供页面相对引用。

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"LunarSubsystem/SelenodeRuntime/host"
	"LunarSubsystem/SelenodeRuntime/runtime"
)

const (
	// module 日志模块名
	module = "MusicGen"
	// OutputRoot 媒体产物输出目录（相对 local_data）
	OutputRoot = "multimedia/generated"
	// MusicSubdir 单曲（音乐与配音）产出子目录名（相对 OutputRoot）
	MusicSubdir = "music"
	// MVSubdir 音乐 MV 作品目录子目录名（相对 OutputRoot）
	MVSubdir = "mv"
	// MusicDir 单曲产出目录（相对 local_data）
	MusicDir = OutputRoot + "/" + MusicSubdir
	// MVDir 音乐 MV 作品目录根（相对 local_data）
	MVDir = OutputRoot + "/" + MVSubdir
	// outputFormat 原生侧固定落 16bit PCM WAV
	outputFormat = "wav16"
	// fallbackSampleRate 拿不到采样率时的兜底值（Music 3 固定 44.1kHz）
	fallbackSampleRate = 44100
)

// Request 一次整曲生成请求。
type Request struct {
	// Model 音乐模型标识（角色 id 或物理 id）；为空时走引擎默认音乐模型
	Model string
	// Caption 英文音乐描述
	Caption string
	// Lyrics 带结构标签的歌词
	Lyrics string
	// Duration 目标时长（秒）
	Duration float64
	// Steps 扩散步数
	Steps int
	// Seed -1 表示随机
	Seed int64
	// LMCfg 语言模型引导强度
	LMCfg float64
	// LMTopK 语言模型采样范围
	LMTopK int
	// DitCfg DiT 引导强度
	DitCfg float64
	// PeakClip 峰值裁剪
	PeakClip int
	// Folder MV 作品文件夹名：非空时音频落在 mv/<Folder>/<Folder>.wav
	Folder string
	// Name 单曲文件名基（不含扩展名）：Folder 为空时使用，音频落在 music/<Name>.wav
	Name string
	// TaskID 可选的调用方任务 id：非空时进度登记到宿主 key "art:<TaskID>"
	TaskID string
}

// Result 一次整曲生成的产物。
type Result struct {
	// TrackPath 音频绝对路径
	TrackPath string
	// RelPath 相对 local_data 的路径（用于 /file/read 与页面相对引用）
	RelPath string
	// URL 前端可直接播放的地址
	URL string
	// Handle 音频资源句柄（登记失败时为空）
	Handle string
	// Duration 音频时长（秒）
	Duration float64
	// SampleRate 采样率
	SampleRate int
	// Seed 实际使用的随机种子
	Seed int64
}

// Generate 调用 MiniMax Music 3 生成一首完整歌曲并登记产物。
func Generate(ctx context.Context, req Request) (Result, error) {
	caption := strings.TrimSpace(req.Caption)
	lyrics := strings.TrimSpace(req.Lyrics)
	if caption == "" {
		return Result{}, fmt.Errorf("音乐描述不能为空")
	}
	if lyrics == "" {
		return Result{}, fmt.Errorf("歌词不能为空")
	}
	outRelDir, outBase, err := resolveOutput(req.Folder, req.Name)
	if err != nil {
		return Result{}, err
	}

	outDir := filepath.Join(host.LocalDir(), filepath.FromSlash(outRelDir))
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return Result{}, fmt.Errorf("创建音频目录失败：%w", err)
	}

	payload := map[string]any{
		"caption":       caption,
		"lyrics":        lyrics,
		"duration":      req.Duration,
		"steps":         req.Steps,
		"seed":          req.Seed,
		"lm_cfg":        req.LMCfg,
		"lm_top_k":      req.LMTopK,
		"dit_cfg":       req.DitCfg,
		"peak_clip":     req.PeakClip,
		"output_format": outputFormat,
		"out_dir":       outDir,
		"out_base":      outBase,
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return Result{}, fmt.Errorf("组装整曲请求失败：%w", err)
	}

	type outcome struct {
		raw string
		err error
	}
	// 原生侧生成是长时间阻塞调用：放到独立协程，调用方仍可随上下文取消返回。
	// 进度按阶段折算成整体百分比：AR 5→70%、DiT 70→92%、VAE 92→99%，
	// TUI 与链上日志共用同一份 taskprogress 快照。
	taskKey := "music:" + outBase
	if id := strings.TrimSpace(req.TaskID); id != "" {
		taskKey = "art:" + id
	}
	host.BeginTask(taskKey, outBase)
	host.ReportTask(taskKey, "准备模型与歌词", 2, 100)
	stageName := func(stage string) string {
		switch stage {
		case "ar":
			return "旋律生成 AR"
		case "dit":
			return "音色渲染 DiT"
		case "vae":
			return "声码解码 VAE"
		}
		return stage
	}
	stagePercent := func(stage string, index, total int) int {
		if total <= 0 {
			return 0
		}
		frac := float64(index) / float64(total)
		switch stage {
		case "ar":
			return 5 + int(frac*65)
		case "dit":
			return 70 + int(frac*22)
		case "vae":
			return 92 + int(frac*7)
		}
		return 0
	}
	done := make(chan outcome, 1)
	go func() {
		out, genErr := runtime.GenerateMusic(req.Model, string(raw), func(stage string, index, total int) {
			switch stage {
			case "start":
				host.Info(module, "整曲生成开始：%s", outBase)
			case "track":
				host.Info(module, "整曲生成进度：%d/%d", index+1, total)
			default:
				if pct := stagePercent(stage, index, total); pct > 0 {
					host.ReportTask(taskKey, stageName(stage), pct, 100)
				}
			}
		})
		if genErr != nil {
			host.FailTask(taskKey, genErr.Error())
		} else {
			host.EndTask(taskKey)
		}
		done <- outcome{raw: out, err: genErr}
	}()

	select {
	case <-ctx.Done():
		return Result{}, ctx.Err()
	case out := <-done:
		if out.err != nil {
			return Result{}, out.err
		}
		return finish(out.raw)
	}
}

// finish 解析原生返回值，定位 WAV 并登记资源。
func finish(raw string) (Result, error) {
	var out struct {
		Seed       int64 `json:"seed"`
		SampleRate int   `json:"sample_rate"`
		Tracks     []struct {
			Path       string `json:"path"`
			NSamples   int64  `json:"n_samples"`
			SampleRate int    `json:"sample_rate"`
		} `json:"tracks"`
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return Result{}, fmt.Errorf("解析整曲结果失败：%w", err)
	}
	if len(out.Tracks) == 0 {
		return Result{}, fmt.Errorf("整曲生成没有返回音频")
	}
	track := out.Tracks[0]
	if strings.TrimSpace(track.Path) == "" {
		return Result{}, fmt.Errorf("整曲结果缺少音频路径")
	}
	// 原生侧返回绝对路径，而 host.LocalDir() 是相对的 local_data；
	// 先统一成绝对路径再求相对路径，避免跨盘符/相对根导致 Rel 失败。
	root, err := filepath.Abs(host.LocalDir())
	if err != nil {
		return Result{}, fmt.Errorf("解析 local_data 绝对路径失败：%w", err)
	}
	trackPath := track.Path
	if !filepath.IsAbs(trackPath) {
		trackPath = filepath.Join(root, filepath.FromSlash(trackPath))
	}
	if _, err := os.Stat(trackPath); err != nil {
		return Result{}, fmt.Errorf("整曲音频不存在：%w", err)
	}

	rel, err := filepath.Rel(root, trackPath)
	if err != nil {
		return Result{}, fmt.Errorf("计算音频相对路径失败：%w", err)
	}
	rel = filepath.ToSlash(rel)

	handle := ""
	if canonical, got := host.RegisterMedia(trackPath); got != "" {
		handle = got
		if strings.TrimSpace(canonical) != "" {
			rel = filepath.ToSlash(canonical)
		}
	}

	sampleRate := track.SampleRate
	if sampleRate <= 0 {
		sampleRate = out.SampleRate
	}
	if sampleRate <= 0 {
		sampleRate = fallbackSampleRate
	}
	seconds := 0.0
	if track.NSamples > 0 {
		seconds = float64(track.NSamples) / float64(sampleRate)
	}

	return Result{
		TrackPath:  trackPath,
		RelPath:    rel,
		URL:        "/file/read/" + rel,
		Handle:     handle,
		Duration:   seconds,
		SampleRate: sampleRate,
		Seed:       out.Seed,
	}, nil
}

// resolveOutput 决定产物目录与文件名基：
// 给了 Folder 就是 MV 作品目录（generated/mv/<Folder>），
// 否则直接落单曲目录 generated/music/ 下的单文件。
func resolveOutput(folder, name string) (string, string, error) {
	if folder = strings.TrimSpace(folder); folder != "" {
		if err := checkBaseName(folder); err != nil {
			return "", "", fmt.Errorf("作品文件夹名不合法：%s", folder)
		}
		return path.Join(MVDir, folder), folder, nil
	}
	name = strings.TrimSpace(name)
	if err := checkBaseName(name); err != nil {
		return "", "", fmt.Errorf("单曲文件名不合法：%s", name)
	}
	return MusicDir, name, nil
}

// checkBaseName 只接受单层名字，避免产物写出 OutputRoot。
func checkBaseName(value string) error {
	if value == "" {
		return fmt.Errorf("名字不能为空")
	}
	if value == "." || value == ".." || strings.ContainsAny(value, "/\\") {
		return fmt.Errorf("名字不能含路径分隔符")
	}
	return nil
}
