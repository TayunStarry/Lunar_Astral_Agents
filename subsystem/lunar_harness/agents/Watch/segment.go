package Watch

// segment.go 请视觉理解看这条视频里随机的一分钟，并把感受写回视频页 @V 句柄。
//
// 观看本身不在这里实现：视觉理解（agents/Vision）已有一条完整的「60 秒切片 + 抽帧 +
// 观感」管线，本文件只做三件事：把 B 站视频落到本地多媒体目录、请它看一段、
// 按句柄系统既有的「已有描述优先」约定把感受写成视频页 @V 的解析文本。
// 之后任何 fetch_resources @V 都会直接命中这段现成描述，不需要再走模型。

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"

	"LunarSubsystem/LunarHarness/agents/Vision"
	"LunarSubsystem/LunarHarness/engine/bilibili"
	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/console/logger"
	"LunarSubsystem/LunarHarness/engine/multimodal"
	"LunarSubsystem/LunarHarness/engine/netsource"
	"LunarSubsystem/LunarHarness/engine/resource"
)

// 本地视频副本目录（相对 LocalDir）：与资源库同一处，按 BV 号只留一份。
const watchLibraryDir = "multimedia"

// WatchSegment 观看这条视频里随机的一分钟，返回观感与观看区间。
func WatchSegment(ctx context.Context, bvid string) (string, multimodal.MediaSegment, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	bvid = bvFrom(bvid)
	if bvid == "" {
		return "", multimodal.MediaSegment{}, fmt.Errorf("不是有效的 BV 号")
	}
	video, err := bilibili.FetchVideo(bvid)
	if err != nil {
		return "", multimodal.MediaSegment{}, fmt.Errorf("读取视频信息失败: %w", err)
	}
	if video.Cid <= 0 {
		return "", multimodal.MediaSegment{}, fmt.Errorf("《%s》缺少 cid，无法观看", video.Title)
	}
	playURL, err := bilibili.PlayURL(bvid, video.Cid, watchQuality)
	if err != nil {
		return "", multimodal.MediaSegment{}, fmt.Errorf("读取播放地址失败: %w", err)
	}
	localURL, err := ensureLocalVideo(ctx, bvid, playURL)
	if err != nil {
		return "", multimodal.MediaSegment{}, err
	}

	desc, segment, err := Vision.WatchRandomSegment(localURL, float64(video.Duration), "")
	if err != nil {
		return "", segment, fmt.Errorf("观看《%s》失败: %w", video.Title, err)
	}
	storeVideoSummary(bvid, video.Title, desc)
	logger.Info(Module, "观看《%s》%s–%s", video.Title,
		multimodal.FormatSeconds(segment.Start), multimodal.FormatSeconds(segment.End))
	return desc, segment, nil
}

// ensureLocalVideo 把播放地址下载到多媒体目录并返回 /file/read/ 地址。
//
// 同一 BV 号只落一份：已存在直接复用，重复观看不再下载。
func ensureLocalVideo(ctx context.Context, bvid, target string) (string, error) {
	rel := watchLibraryDir + "/watch_" + bvid + ".mp4"
	localURL := resource.FileReadURL(rel)
	if abs, ok := resource.LocalPathURL(localURL); ok {
		if info, statErr := os.Stat(abs); statErr == nil && !info.IsDir() {
			return localURL, nil
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return "", fmt.Errorf("构造下载请求失败: %w", err)
	}
	// B 站 CDN 会校验来源页，缺 UA / Referer 会直接 403。
	req.Header.Set("User-Agent", bilibili.UserAgent)
	req.Header.Set("Referer", bilibili.Referer)
	client := netsource.NewHTTPClient(watchDownloadTimeout, netsource.ShouldSkipVerify(target))
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("下载视频失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("下载视频失败: HTTP %d", resp.StatusCode)
	}
	dir := filepath.Join(config.LocalDir, filepath.FromSlash(watchLibraryDir))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("创建媒体目录失败: %w", err)
	}
	path := filepath.Join(dir, "watch_"+bvid+".mp4")
	file, err := os.Create(path)
	if err != nil {
		return "", fmt.Errorf("创建视频文件失败: %w", err)
	}
	if err := netsource.CopyLimited(file, resp.Body, maxWatchVideoBytes); err != nil {
		file.Close()
		_ = os.Remove(path)
		return "", fmt.Errorf("下载视频失败: %w", err)
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(path)
		return "", fmt.Errorf("写入视频失败: %w", err)
	}
	return localURL, nil
}

// storeVideoSummary 把观看感受写成视频页 @V 的解析文本，并返回该句柄。
//
// 句柄渲染本来就「已有解析文本直接返回」，这里只负责产出那段文本；
// 已经在别处留过更早的描述时，用本次观看结果覆盖（本次是同一视频的更新感受）。
// 句柄返回给工具结果，月华之后可以直接 fetch_resources 取回这段观感。
func storeVideoSummary(bvid, title, desc string) (string, error) {
	page := videoLink(bvid)
	res, err := resource.AdmitURL(resource.URLAdmitInput{
		URL:     page,
		Title:   title,
		Summary: desc,
		Origin:  resource.OriginToolOutput,
	})
	if err != nil {
		return "", fmt.Errorf("登记视频页失败: %w", err)
	}
	if err := resource.SetParseText(page, desc); err != nil {
		logger.Warn(Module, "写回视频页解析文本失败: %v", err)
	}
	return res.Handle, nil
}
