package Vision

// media.go 视觉理解入口：图片 / 动图 / 视频统一走这里
//
// 查询语义（与句柄系统约定一致）：
//   已有描述 → 直接返回，零模型调用；
//   没有描述 → 图片走原图引用，动图整体视为一个视频切片，返回后写回资源目录；
//   句柄失效 / 本体丢失 → 返回错误，由句柄层走「找不到」流程。
// 定向问题只回本次调用，不覆盖共用描述。
//
// 视频与动图只把原始 URL + 时间区间交给引擎，抽帧由原生媒体层自动定档。

import (
	"fmt"
	"math/rand"
	"strings"
	"sync"

	"LunarSubsystem/LunarHarness/engine/console/logger"
	"LunarSubsystem/LunarHarness/engine/multimodal"
	"LunarSubsystem/LunarHarness/engine/resource"
	"LunarSubsystem/LunarHarness/engine/resourcehub"
	"LunarSubsystem/LunarHarness/protocol/agentbase"
)

// ResolveHandle 把句柄或路径统一解析为资源句柄（路径支持完整 / 相对 / 纯文件名）
func ResolveHandle(input string) (string, error) {
	input = strings.TrimSpace(input)
	if input == "" {
		return "", fmt.Errorf("文件或句柄不能为空")
	}
	match, err := resourcehub.ResolveToHandle(input, []string{resource.StorageRootDocuments, resource.StorageRootMultimedia})
	if err != nil {
		return "", err
	}
	return match.Handle, nil
}

// runMu 串行化视觉理解运行（共享模型通道与实况流）
var runMu sync.Mutex

// DescribeMedia 取回图片 / 动图的内容描述
//
// @param input    资源句柄（@I.007），或完整 / 相对 / 纯文件名路径
// @param question 可选定向问题（非空时不读缓存、不写缓存）
// @return 描述文本；句柄失效或本体丢失时返回错误
func DescribeMedia(input, question string) (string, error) {
	handle, err := ResolveHandle(input)
	if err != nil {
		return "", err
	}

	runMu.Lock()
	defer runMu.Unlock()

	question = strings.TrimSpace(question)
	res, err := resource.Resolve(handle)
	if err != nil {
		return "", err
	}
	if res.State != resource.StateActive {
		return "", fmt.Errorf("%s 的本体已丢失", handle)
	}
	if res.Kind != resource.KindImage && res.Kind != resource.KindAnimated {
		return "", fmt.Errorf("%s 不是图片或动图", handle)
	}
	// 已有未过期的解析文本且无定向问题：直接命中（本地图片按本地档，不设 TTL）
	if cached := strings.TrimSpace(res.ParseText); cached != "" && question == "" &&
		resource.ParseTextFresh(res, resource.ParseCategoryOf(res)) {
		return cached, nil
	}
	// 同一内容的其他副本已经看过：直接复用，不再调用视觉模型。
	if question == "" {
		if text := resource.ParsedTextByHash(res.Kind, res.ContentHash); text != "" {
			storeResourceSummary(res, text)
			return text, nil
		}
	}

	// 动图与视频同链路：整段动画就是一个切片，由引擎从动图容器自动抽帧。
	if res.Kind == resource.KindAnimated {
		return watchSlices(res, []multimodal.WatchSlice{{Index: 1}}, "动图", question)
	}
	return describeStaticImage(res, "", question)
}

// DescribeVideoURL 解读视频地址（本地 /file/read/ 地址或远程地址）。
//
// 视频不再单独建 @V 句柄：QQ 等渠道把视频落到 multimedia/ 后登记成资源，
// 这里把原始 URL 与切片区间交给引擎，抽帧由原生媒体层完成。
func DescribeVideoURL(rawURL, question string) (string, error) {
	runMu.Lock()
	defer runMu.Unlock()

	res, found := resource.FindByURL(rawURL)
	if !found {
		res = resource.Resource{Kind: resource.KindVideo, URL: rawURL}
	}
	return watchSlices(res, slicesForDuration(res.DurationMS), "视频", strings.TrimSpace(question))
}

// slicesForDuration 按时长切分观看区间；时长未知时整段作为一个切片。
func slicesForDuration(durationMS int64) []multimodal.WatchSlice {
	duration := float64(durationMS) / 1000
	if duration <= 0 {
		return []multimodal.WatchSlice{{Index: 1}}
	}
	segments := multimodal.SplitMediaSegments(duration, multimodal.WatchMaxSlices)
	slices := make([]multimodal.WatchSlice, len(segments))
	for i, segment := range segments {
		slices[i] = multimodal.WatchSlice{Index: i + 1, Start: segment.Start, End: segment.End}
	}
	return slices
}

// WatchRandomSegment 让视觉理解只看视频中随机的一个切片，返回观看感受与实际观看区间。
//
// 切片长度与整段观看完全一致（multimodal.MediaChunkSeconds，默认 60 秒）。
// durationSeconds 由调用方提供（例如 B 站视频信息里的时长）。
func WatchRandomSegment(rawURL string, durationSeconds float64, question string) (string, multimodal.MediaSegment, error) {
	runMu.Lock()
	defer runMu.Unlock()

	if durationSeconds <= 0 {
		return "", multimodal.MediaSegment{}, fmt.Errorf("无法确定视频时长，不能随机观看片段")
	}
	segment, err := randomWatchSegment(durationSeconds, rand.Intn)
	if err != nil {
		return "", multimodal.MediaSegment{}, err
	}
	res, found := resource.FindByURL(rawURL)
	if !found {
		res = resource.Resource{Kind: resource.KindVideo, URL: rawURL}
	}
	slice := multimodal.WatchSlice{Index: 1, Start: segment.Start, End: segment.End}
	desc, err := watchSlices(res, []multimodal.WatchSlice{slice}, "视频", strings.TrimSpace(question))
	return desc, segment, err
}

// randomWatchSegment 在视频时长内随机取一个切片（长度 MediaChunkSeconds，不足则看完整段）。
//
// pick 是随机源（入参是合法起点的个数），测试可用确定值替换。
func randomWatchSegment(duration float64, pick func(n int) int) (multimodal.MediaSegment, error) {
	if duration < minWatchSegmentSeconds {
		return multimodal.MediaSegment{}, fmt.Errorf("视频太短（%.1f 秒），没有可观看的画面", duration)
	}
	chunk := float64(multimodal.MediaChunkSeconds)
	if duration <= chunk {
		return multimodal.MediaSegment{Start: 0, End: duration}, nil
	}
	maxStart := int(duration - chunk)
	offset := 0
	if pick != nil {
		offset = pick(maxStart + 1)
	}
	if offset < 0 {
		offset = 0
	}
	if offset > maxStart {
		offset = maxStart
	}
	return multimodal.MediaSegment{Start: float64(offset), End: float64(offset) + chunk}, nil
}

// storeResourceSummary 把视觉理解写回资源目录（定向问题的答复不入库）
func storeResourceSummary(res resource.Resource, text string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	// 没有目录记录的资源（例如只按路径传进来的临时副本）无处写回，直接跳过。
	if res.ID <= 0 {
		return
	}
	if err := resource.SetSummary(res.ID, agentbase.CutRunes(text, summaryStoreChars), nil); err != nil {
		logger.Warn("CrystalAstral", "视觉理解：写入 %s 描述失败: %v", res.Handle, err)
	}
}
