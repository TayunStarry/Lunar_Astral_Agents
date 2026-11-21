package psyche

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"YaraFlow/internal/config"
	"YaraFlow/internal/llm"
	"YaraFlow/internal/logger"
	"YaraFlow/internal/paths"
)

// 与本地 llama.cpp 的 --media-path 保持一致：媒体文件只有放在这个目录下，
// 模型才能通过 file://<相对路径> 读到。目录由运行时路径统一解析。
var mediaRootDir = paths.Join("data", "multimedia")

const (
	mediaSubDir = "psyche"

	// 全片抽帧最多覆盖这么久：再长解码会拖到超时，超出部分不看。
	maxVideoScanSec = 1800
	// 单次最多抽多少帧：12 帧约 1.3k prompt tokens，再多容易挤占 8k 上下文。
	mediaMaxFrames = 24
)

// MediaAsset 一个临时媒体文件（看完/听完就删）。
type MediaAsset struct {
	AbsPath string
	RelPath string // 相对 media-root，例如 psyche/BV1xx_f01.jpg
}

// URL 给全模态模型的 file:// 地址。
func (a *MediaAsset) URL() string {
	if a == nil || a.RelPath == "" {
		return ""
	}
	return "file://" + filepath.ToSlash(a.RelPath)
}

// Cleanup 删除临时文件，避免堆盘。
func (a *MediaAsset) Cleanup() {
	if a != nil && a.AbsPath != "" {
		_ = os.Remove(a.AbsPath)
	}
}

func cleanupAssets(list []*MediaAsset) {
	for _, a := range list {
		a.Cleanup()
	}
}

func mediaRootAbs() (string, error) {
	wd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	return filepath.Join(wd, mediaRootDir), nil
}

// newMediaAsset 在 media-path 的 psyche 子目录里创建一个临时文件。
func newMediaAsset(name string) (*MediaAsset, error) {
	root, err := mediaRootAbs()
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(root, mediaSubDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	cleanStaleMedia(dir)
	return &MediaAsset{
		AbsPath: filepath.Join(dir, name),
		RelPath: mediaSubDir + "/" + name,
	}, nil
}

// cleanStaleMedia 清理两小时前的临时文件：进程崩溃时留给下次启动收尾。
func cleanStaleMedia(dir string) {
	cleanDirOlderThan(dir, 2*time.Hour)
}

// CleanupMediaTemp 清理看视频/听歌留下的临时媒体，返回删除的文件数与字节数。
// 除了 psyche 子目录，也扫一遍 media-root 下的散落文件，防止旧版本留下的东西一直堆着。
func CleanupMediaTemp() (int, int64) {
	root, err := mediaRootAbs()
	if err != nil {
		return 0, 0
	}
	n1, b1 := cleanDirOlderThan(filepath.Join(root, mediaSubDir), 2*time.Hour)
	n2, b2 := cleanDirOlderThan(root, 2*time.Hour)
	if n1+n2 > 0 {
		logger.Sugar.Infow("[心灵] 已清理临时媒体",
			"files", n1+n2, "mb", float64(b1+b2)/1024/1024)
	}
	return n1 + n2, b1 + b2
}

// CleanupDirOlderThan 删除目录里超过 maxAge 的普通文件（不递归），返回数量与字节。
func CleanupDirOlderThan(dir string, maxAge time.Duration) (int, int64) {
	return cleanDirOlderThan(dir, maxAge)
}

func cleanDirOlderThan(dir string, maxAge time.Duration) (int, int64) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, 0
	}
	cutoff := time.Now().Add(-maxAge)
	var (
		count int
		bytes int64
	)
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		info, ierr := e.Info()
		if ierr != nil || info.ModTime().After(cutoff) {
			continue
		}
		path := filepath.Join(dir, e.Name())
		size := info.Size()
		if err := os.Remove(path); err == nil {
			count++
			bytes += size
		}
	}
	return count, bytes
}

// runFFmpeg 只走 argv 直调，不经过 shell；输出只保留错误摘要。
func runFFmpeg(ctx context.Context, args ...string) error {
	ff := llm.ResolveFFmpeg()
	if ff == "" {
		return fmt.Errorf("找不到 ffmpeg（可放进 bin/ffmpeg.exe）")
	}
	cctx, cancel := context.WithTimeout(ctx, 300*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, ff, args...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("ffmpeg 处理失败: %v (%s)", err, tailText(stderr.String(), 200))
	}
	return nil
}

func tailText(s string, max int) string {
	s = strings.TrimSpace(s)
	r := []rune(s)
	if len(r) > max {
		s = string(r[len(r)-max:])
	}
	return strings.ReplaceAll(s, "\n", " ")
}

func safeMediaName(s string) string {
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		}
	}
	out := b.String()
	if out == "" {
		out = fmt.Sprintf("media_%d", time.Now().UnixNano())
	}
	if len(out) > 64 {
		out = out[:64]
	}
	return out
}

// videoFrameCount 动态决定抽几帧：短视频少抽、长视频封顶。
func videoFrameCount(durationSec, maxFrames int) int {
	if maxFrames <= 0 {
		maxFrames = 12
	}
	if maxFrames > mediaMaxFrames {
		maxFrames = mediaMaxFrames
	}
	if durationSec <= 0 {
		durationSec = 60
	}
	want := durationSec/8 + 4
	if want < 6 {
		want = 6
	}
	if want > maxFrames {
		want = maxFrames
	}
	return want
}

// videoScanSeconds 决定"看"到视频的第几秒：0=整段（超长才截断），>0=只看开头这么久。
func (w *Watcher) videoScanSeconds(durationSec int) int {
	if durationSec <= 0 {
		durationSec = 60
	}
	limit := durationSec
	if w.mediaVideoSec > 0 && w.mediaVideoSec < limit {
		limit = w.mediaVideoSec
	}
	if limit > maxVideoScanSec {
		limit = maxVideoScanSec
	}
	return limit
}

// prepareVideoFrames 从视频整段均匀抽帧（覆盖开头到结尾），交给全模态模型"看"。
// 抽帧比 input_video 更省：帧数固定，token 可控，而且长视频也能看到结尾。
func (w *Watcher) prepareVideoFrames(ctx context.Context, info *VideoInfo) ([]*MediaAsset, error) {
	if info == nil || info.CID <= 0 {
		return nil, fmt.Errorf("缺少视频信息")
	}
	if llm.ResolveFFmpeg() == "" {
		return nil, fmt.Errorf("没有可用的 ffmpeg")
	}
	play, err := w.client.PlayURL(ctx, info.BVID, info.CID)
	if err != nil {
		return nil, err
	}
	stream := play.PreferredVideo()
	if stream == nil {
		return nil, fmt.Errorf("没有可下载的视频流")
	}

	scan := w.videoScanSeconds(info.Duration)
	frames := videoFrameCount(scan, w.mediaVideoFrames)
	fps := float64(frames) / float64(scan)
	if fps <= 0 {
		return nil, fmt.Errorf("抽帧参数不合法")
	}

	name := safeMediaName(info.BVID) + "_f%02d.jpg"
	asset, err := newMediaAsset(name)
	if err != nil {
		return nil, err
	}
	// newMediaAsset 只拼了文件名模板，真正的帧文件由 ffmpeg 按 %02d 输出。
	referer := strings.TrimSpace(info.URL)
	if referer == "" {
		referer = "https://www.bilibili.com/video/" + info.BVID
	}
	headers := fmt.Sprintf("Referer: %s\r\nUser-Agent: %s\r\n", referer, biliUA)
	if err := runFFmpeg(ctx,
		"-y", "-loglevel", "error",
		"-headers", headers,
		"-i", stream.BaseURL,
		"-vf", fmt.Sprintf("fps=%.6f,scale=640:-2", fps),
		"-frames:v", fmt.Sprintf("%d", frames),
		"-q:v", "3",
		asset.AbsPath,
	); err != nil {
		asset.Cleanup()
		return nil, err
	}

	dir := filepath.Dir(asset.AbsPath)
	base := strings.TrimSuffix(filepath.Base(asset.AbsPath), "%02d.jpg")
	var out []*MediaAsset
	for i := 1; i <= frames; i++ {
		name := fmt.Sprintf("%s%02d.jpg", base, i)
		p := filepath.Join(dir, name)
		if st, serr := os.Stat(p); serr != nil || st.Size() == 0 {
			continue
		}
		out = append(out, &MediaAsset{AbsPath: p, RelPath: mediaSubDir + "/" + name})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("没有抽到画面")
	}
	logger.Sugar.Infow("[心灵] 已抽取视频画面",
		"bvid", info.BVID, "frames", len(out), "cover_sec", scan, "fps", fmt.Sprintf("%.4f", fps))
	return out, nil
}

// audioSegment 音频采样片段（相对歌曲时长的起点与长度，秒）。
type audioSegment struct {
	Start int
	Dur   int
}

// audioSegments 长歌取"开头 / 中段 / 结尾"各一段拼起来，而不是只听开头。
func audioSegments(durationSec, totalSec int) []audioSegment {
	if totalSec <= 0 {
		totalSec = 60
	}
	if durationSec <= 0 || durationSec <= totalSec {
		d := durationSec
		if d <= 0 {
			d = totalSec
		}
		return []audioSegment{{Start: 0, Dur: d}}
	}
	seg := totalSec / 3
	if seg < 10 {
		seg = 10
	}
	mid := durationSec/2 - seg/2
	end := durationSec - seg
	if mid < seg {
		mid = seg
	}
	if end < mid+seg {
		end = mid + seg
	}
	if end > durationSec-seg {
		end = durationSec - seg
	}
	return []audioSegment{
		{Start: 0, Dur: seg},
		{Start: mid, Dur: seg},
		{Start: end, Dur: seg},
	}
}

func buildAudioArgs(rawURL, headers string, segs []audioSegment, outPath string) []string {
	args := []string{"-y", "-loglevel", "error"}
	for _, s := range segs {
		if headers != "" {
			args = append(args, "-headers", headers)
		}
		args = append(args, "-ss", fmt.Sprintf("%d", s.Start), "-t", fmt.Sprintf("%d", s.Dur), "-i", rawURL)
	}
	if len(segs) <= 1 {
		args = append(args, "-vn", "-ac", "1", "-ar", "16000", "-c:a", "pcm_s16le", outPath)
		return args
	}
	var fc strings.Builder
	for i := range segs {
		fmt.Fprintf(&fc, "[%d:a]aresample=16000,aformat=channel_layouts=mono[a%d];", i, i)
	}
	for i := range segs {
		fmt.Fprintf(&fc, "[a%d]", i)
	}
	fmt.Fprintf(&fc, "concat=n=%d:v=0:a=1[out]", len(segs))
	args = append(args, "-filter_complex", fc.String(), "-map", "[out]", "-c:a", "pcm_s16le", outPath)
	return args
}

// prepareBiliAudioClip 把 B 站视频里的声音按开头/中段/结尾切出来拼成一段，给全模态模型"听"。
func (w *Watcher) prepareBiliAudioClip(ctx context.Context, bvid string, cid int64, durationSec int) (*MediaAsset, error) {
	if cid <= 0 {
		return nil, fmt.Errorf("缺少 cid")
	}
	if llm.ResolveFFmpeg() == "" {
		return nil, fmt.Errorf("没有可用的 ffmpeg")
	}
	play, err := w.client.PlayURL(ctx, bvid, cid)
	if err != nil {
		return nil, err
	}
	stream := play.PreferredAudio()
	if stream == nil {
		return nil, fmt.Errorf("没有可下载的音频流")
	}

	asset, err := newMediaAsset(safeMediaName(bvid+"_audio") + ".wav")
	if err != nil {
		return nil, err
	}
	headers := fmt.Sprintf("Referer: https://www.bilibili.com/video/%s\r\nUser-Agent: %s\r\n", bvid, biliUA)
	segs := audioSegments(durationSec, w.mediaAudioSec)
	if err := runFFmpeg(ctx, buildAudioArgs(stream.BaseURL, headers, segs, asset.AbsPath)...); err != nil {
		asset.Cleanup()
		return nil, err
	}
	if st, serr := os.Stat(asset.AbsPath); serr != nil || st.Size() == 0 {
		asset.Cleanup()
		return nil, fmt.Errorf("音频片段是空的")
	}
	logger.Sugar.Infow("[心灵] 已拼接音频片段",
		"bvid", bvid, "segments", len(segs), "duration_sec", durationSec, "file", asset.RelPath)
	return asset, nil
}

// prepareRemoteAudioClip 从直链（网易云外链）按开头/中段/结尾采样；失败由调用方退回文字。
func (w *Watcher) prepareRemoteAudioClip(ctx context.Context, rawURL, key string, durationSec int) (*MediaAsset, error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return nil, fmt.Errorf("没有音频地址")
	}
	if llm.ResolveFFmpeg() == "" {
		return nil, fmt.Errorf("没有可用的 ffmpeg")
	}
	asset, err := newMediaAsset(safeMediaName(key) + ".wav")
	if err != nil {
		return nil, err
	}
	segs := audioSegments(durationSec, w.mediaAudioSec)
	if err := runFFmpeg(ctx, buildAudioArgs(rawURL, "", segs, asset.AbsPath)...); err != nil {
		asset.Cleanup()
		return nil, err
	}
	if st, serr := os.Stat(asset.AbsPath); serr != nil || st.Size() == 0 {
		asset.Cleanup()
		return nil, fmt.Errorf("音频片段是空的")
	}
	logger.Sugar.Infow("[心灵] 已拼接外链音频",
		"url", truncateRunes(rawURL, 80), "segments", len(segs), "file", asset.RelPath)
	return asset, nil
}

// summarizeWatch 优先真看：官方字幕 + 整段均匀抽帧 + 弹幕热区 + 热评一起交给模型。
// 任何一路失败都只影响那一路；画面抽不出来时仍可凭字幕/弹幕/评论理解。
// 如果模型已经看过（tokens>0）只是 JSON 没写好，就不再花第二次调用，直接用回退文案。
func (w *Watcher) summarizeWatch(ctx context.Context, info *VideoInfo, material watchMaterial, withComment, withNote bool) (*Summary, int, error) {
	w.stateMu.Lock()
	enabled := w.mediaEnabled
	whitelist := append([]config.PsycheBiliMentionTarget(nil), w.biliMentionWhitelist...)
	w.stateMu.Unlock()
	var self SelfCard
	if withComment || withNote {
		self, _ = w.store.Self()
	}
	if enabled {
		assets, err := w.prepareVideoFrames(ctx, info)
		if err == nil && len(assets) > 0 {
			defer cleanupAssets(assets)
			material.Frames = make([]string, 0, len(assets))
			for _, a := range assets {
				material.Frames = append(material.Frames, a.URL())
			}
			material.ScanSec = w.videoScanSeconds(info.Duration)
			material.FrameTimes = frameTimes(material.ScanSec, len(material.Frames))
			sum, tokens, merr := w.sum.SummarizeWatch(ctx, info, material, self, whitelist, withComment, withNote)
			if merr == nil {
				return sum, tokens, nil
			}
			if tokens > 0 {
				return sum, tokens, merr
			}
			logger.Sugar.Warnw("[心灵] 全模态看片失败，退回文字总结", "bvid", info.BVID, "error", merr)
		} else if err != nil {
			logger.Sugar.Warnw("[心灵] 抽取视频画面失败，退回文字总结", "bvid", info.BVID, "error", err)
		}
	}
	sum, tokens, err := w.sum.SummarizeWatch(ctx, info, material, self, whitelist, withComment, withNote)
	return sum, tokens, err
}

// summarizeMusic 优先真听：先试 B 站 MV 的音频，再试网易云外链；都失败退回文字总结。
func (w *Watcher) summarizeMusic(ctx context.Context, song Song, lyrics []string, hot []Comment, bili *VideoInfo, biliComments []Comment) (*Summary, int, error) {
	w.stateMu.Lock()
	enabled := w.mediaEnabled
	w.stateMu.Unlock()
	if enabled {
		var asset *MediaAsset
		if bili != nil && bili.CID > 0 {
			if a, err := w.prepareBiliAudioClip(ctx, bili.BVID, bili.CID, bili.Duration); err == nil {
				asset = a
			} else {
				logger.Sugar.Warnw("[心灵] B 站音频片段失败", "bvid", bili.BVID, "error", err)
			}
		}
		if asset == nil && song.ID > 0 {
			songSeconds := song.Duration / 1000
			if a, err := w.prepareRemoteAudioClip(ctx, neteaseOuterAudioURL(song.ID), fmt.Sprintf("ne%d", song.ID), songSeconds); err == nil {
				asset = a
			} else {
				logger.Sugar.Warnw("[心灵] 网易云音频片段失败", "song", song.Name, "error", err)
			}
		}
		if asset != nil {
			defer asset.Cleanup()
			sum, tokens, merr := w.sum.SummarizeMusicMedia(ctx, song, lyrics, hot, w.mediaAudioSec, asset.URL())
			if merr == nil {
				return sum, tokens, nil
			}
			if tokens > 0 {
				return sum, tokens, merr
			}
			logger.Sugar.Warnw("[心灵] 全模态听歌失败，退回文字总结", "song", song.Name, "error", merr)
		}
	}
	return w.sum.SummarizeMusic(ctx, song, lyrics, hot, bili, biliComments)
}
