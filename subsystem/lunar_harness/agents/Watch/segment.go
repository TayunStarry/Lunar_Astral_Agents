package Watch

// segment.go 从 B 站拉取视频并请视觉理解看随机一分钟，把描述写回视频页 @V 句柄。
//
// 观看本身复用视觉理解（agents/Vision）的完整管线：「60 秒随机切片 + 抽帧 + 观感」；
// 本文件只负责把 B 站视频临时落到本地、调用它、写回唯一描述并清理临时副本。

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"LunarSubsystem/LunarHarness/agents/Vision"
	"LunarSubsystem/LunarHarness/engine/bilibili"
	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/logger"
	"LunarSubsystem/LunarHarness/engine/multimodal"
	"LunarSubsystem/LunarHarness/engine/netsource"
	"LunarSubsystem/LunarHarness/engine/resource"
)

// 本地视频临时目录（相对 LocalDir）：属于资源层登记的不透明存储根，
// 下载的副本只用于本次观看，抽帧与描述完成后立即删除。
const watchLibraryDir = resource.WatchMediaDir

// watchCall 同一 BV 的单次进行中观看，供并发调用等待并共享结果。
type watchCall struct {
	done chan struct{}
	res  Result
	err  error
}

var (
	// watchCalls 进行中的观看表（key: BV 号）。
	watchCalls sync.Map
	// watchFreshHook 完整观看入口（测试可替换为确定性桩）。
	watchFreshHook = watchVideoFresh
)

// Result 一次观看的结果：片子信息、句柄、观看区间与观感。
type Result struct {
	// Title 视频标题
	Title string
	// Bvid BV 号
	Bvid string
	// Aid 视频 aid（发布评论用）
	Aid int64
	// Link 视频页地址
	Link string
	// Handle 视频页句柄（@V.xxx）；登记失败时为空
	Handle string
	// Segment 实际观看的时间区间
	Segment multimodal.MediaSegment
	// Impression 观感正文（视觉理解切片描述）
	Impression string
}

// Text 把结果排版成模型能直接说出口的工具结果。
func (r Result) Text() string {
	var builder strings.Builder
	builder.WriteString("我看了《")
	builder.WriteString(r.Title)
	builder.WriteString("》\nBV 号：")
	builder.WriteString(r.Bvid)
	builder.WriteString("\n链接：")
	builder.WriteString(r.WatchedLink())
	if r.Handle != "" {
		builder.WriteString("\n句柄：")
		builder.WriteString(r.Handle)
		builder.WriteString("（之后用 fetch_resources 取它即可拿到这段观感）")
	}
	if r.Impression != "" {
		if r.Segment.End > r.Segment.Start {
			builder.WriteString("\n观感（")
			builder.WriteString(multimodal.FormatSeconds(r.Segment.Start))
			builder.WriteString("–")
			builder.WriteString(multimodal.FormatSeconds(r.Segment.End))
			builder.WriteString("）：\n")
		} else {
			builder.WriteString("\n观感：\n")
		}
		builder.WriteString(strings.TrimSpace(r.Impression))
	}
	return builder.String()
}

// WatchedLink 带观看起点的视频地址：`?t=<秒>` 是 B 站的时间参数。
func (r Result) WatchedLink() string {
	if r.Link == "" {
		return ""
	}
	if r.Segment.Start < 1 {
		return r.Link
	}
	return fmt.Sprintf("%s?t=%d", r.Link, int(r.Segment.Start))
}

// WatchBV 对指定 BV 号执行标准观看流程：拉取视频、随机看一分钟、
// 用视觉描述智能体切片理解成文本并写回视频页 @V 描述。
func WatchBV(bvid string) (Result, error) {
	ctx, cancel := context.WithTimeout(context.Background(), autoWatchTimeout)
	defer cancel()
	bvid = bvFrom(bvid)
	if bvid == "" {
		return Result{}, fmt.Errorf("不是有效的 BV 号")
	}
	return watchVideo(ctx, bvid)
}

// WatchHandle 对已有视频页句柄取观看结果：
//   - 句柄对应的 B 站视频页已有有效描述时直接复用，不搜索、不下载、不重复视觉理解；
//   - 尚未看过时按该 BV 号走标准观看流程。
func WatchHandle(ctx context.Context, rawHandle string) (Result, error) {
	rawHandle = strings.TrimSpace(rawHandle)
	handle, ok := resource.ParseHandle(rawHandle)
	if !ok || handle.Kind != resource.KindVideo || handle.Seq <= 0 {
		return Result{}, fmt.Errorf("%s 不是有效的视频句柄", rawHandle)
	}
	res, found := resource.Lookup(rawHandle)
	if !found {
		return Result{}, fmt.Errorf("句柄 %s 不存在", rawHandle)
	}
	bvid := resource.BilibiliBvid(res.URL)
	if bvid == "" {
		return Result{}, fmt.Errorf("句柄 %s 不是哔哩哔哩视频", rawHandle)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, autoWatchTimeout)
	defer cancel()
	return watchVideo(ctx, bvid)
}

// watchVideo 获取指定 BV 的观看结果：
//   - 视频页已有有效描述时直接复用，不下载、不重复视觉理解；
//   - 同一 BV 正在观看时等待进行中的调用，共享同一份结果；
//   - 都没有才走完整观看流程。
func watchVideo(ctx context.Context, bvid string) (result Result, err error) {
	if cached, ok := cachedVideoResult(bvid); ok {
		logger.Info(Module, "复用《%s》已有切片描述 %s", cached.Title, cached.Handle)
		return cached, nil
	}
	call := &watchCall{done: make(chan struct{})}
	actual, loaded := watchCalls.LoadOrStore(bvid, call)
	if loaded {
		other := actual.(*watchCall)
		select {
		case <-other.done:
			return other.res, other.err
		case <-ctx.Done():
			return Result{}, ctx.Err()
		}
	}
	defer func() {
		call.res, call.err = result, err
		watchCalls.Delete(bvid)
		close(call.done)
	}()
	// 进入执行位后补查一次缓存：覆盖「首次检查未命中，期间前一次观看刚好写完描述并退出」的窗口。
	if cached, ok := cachedVideoResult(bvid); ok {
		logger.Info(Module, "复用《%s》已有切片描述 %s", cached.Title, cached.Handle)
		return cached, nil
	}
	return watchFreshHook(ctx, bvid)
}

// cachedVideoResult 读取视频页已登记且仍在有效期内的切片描述。
func cachedVideoResult(bvid string) (Result, bool) {
	page := videoLink(bvid)
	existing, found := resource.FindByURL(page)
	if !found || existing.Handle == "" {
		return Result{}, false
	}
	desc := resource.DescriptionOf(existing)
	if desc == "" {
		return Result{}, false
	}
	title := strings.TrimSpace(existing.Title)
	if title == "" {
		title = bvid
	}
	return Result{
		Title:      title,
		Bvid:       bvid,
		Link:       page,
		Handle:     existing.Handle,
		Impression: desc,
	}, true
}

// watchVideoFresh 拉取视频信息与播放地址 → 临时下载 → 视觉理解随机一分钟 → 写回描述。
func watchVideoFresh(ctx context.Context, bvid string) (Result, error) {
	video, err := bilibili.FetchVideo(bvid)
	if err != nil {
		return Result{}, fmt.Errorf("读取视频信息失败: %w", err)
	}
	if video.Cid <= 0 {
		return Result{}, fmt.Errorf("《%s》缺少 cid，无法观看", video.Title)
	}
	playURL, err := bilibili.PlayURL(bvid, video.Cid, watchQuality)
	if err != nil {
		return Result{}, fmt.Errorf("读取播放地址失败: %w", err)
	}
	localURL, localPath, err := downloadTempVideo(ctx, bvid, playURL)
	if err != nil {
		return Result{}, err
	}
	defer os.Remove(localPath)

	desc, segment, err := Vision.WatchRandomSegment(localURL, float64(video.Duration), "")
	if err != nil {
		return Result{}, fmt.Errorf("观看《%s》失败: %w", video.Title, err)
	}
	logger.Info(Module, "观看《%s》%s–%s", video.Title,
		multimodal.FormatSeconds(segment.Start), multimodal.FormatSeconds(segment.End))

	handle, err := storeVideoSummary(bvid, video.Title, desc)
	if err != nil {
		return Result{}, err
	}
	return Result{
		Title:      video.Title,
		Bvid:       bvid,
		Aid:        video.Aid,
		Link:       videoLink(bvid),
		Handle:     handle,
		Segment:    segment,
		Impression: desc,
	}, nil
}

// downloadTempVideo 把播放地址下载到观看临时目录并返回 /file/read/ 地址与本地路径。
func downloadTempVideo(ctx context.Context, bvid, target string) (string, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return "", "", fmt.Errorf("构造下载请求失败: %w", err)
	}
	// B 站 CDN 会校验来源页，缺 UA / Referer 会直接 403。
	req.Header.Set("User-Agent", bilibili.UserAgent)
	req.Header.Set("Referer", bilibili.Referer)
	client := netsource.NewHTTPClient(watchDownloadTimeout, netsource.ShouldSkipVerify(target))
	resp, err := client.Do(req)
	if err != nil {
		return "", "", fmt.Errorf("下载视频失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", "", fmt.Errorf("下载视频失败: HTTP %d", resp.StatusCode)
	}
	dir := filepath.Join(config.LocalDir, filepath.FromSlash(watchLibraryDir))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", "", fmt.Errorf("创建媒体目录失败: %w", err)
	}
	name := fmt.Sprintf("watch_%s_%d.mp4", bvid, time.Now().UnixNano())
	rel := watchLibraryDir + "/" + name
	path := filepath.Join(dir, name)
	file, err := os.Create(path)
	if err != nil {
		return "", "", fmt.Errorf("创建视频文件失败: %w", err)
	}
	if err := netsource.CopyLimited(file, resp.Body, maxWatchVideoBytes); err != nil {
		file.Close()
		_ = os.Remove(path)
		return "", "", fmt.Errorf("下载视频失败: %w", err)
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(path)
		return "", "", fmt.Errorf("写入视频失败: %w", err)
	}
	return resource.FileReadURL(rel), path, nil
}

// storeVideoSummary 把观看感受写成视频页 @V 的统一描述，并返回该句柄。
func storeVideoSummary(bvid, title, desc string) (string, error) {
	desc = strings.TrimSpace(desc)
	page := videoLink(bvid)
	res, err := resource.AdmitURL(resource.URLAdmitInput{
		URL:      page,
		Title:    title,
		Origin:   resource.OriginToolOutput,
		KindHint: resource.KindVideo,
	})
	if err != nil {
		return "", fmt.Errorf("登记视频页失败: %w", err)
	}
	if res.ID <= 0 {
		return res.Handle, fmt.Errorf("登记视频页未返回资源 ID")
	}
	if desc == "" {
		return res.Handle, nil
	}
	if err := resource.SetDescription(res.ID, desc, resource.DescriptionSourceBilibiliWatch); err != nil {
		return res.Handle, fmt.Errorf("写回视频页描述失败: %w", err)
	}
	return res.Handle, nil
}
