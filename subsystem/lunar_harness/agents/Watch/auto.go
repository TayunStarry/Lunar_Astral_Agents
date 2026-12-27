package Watch

// auto.go 月华的观影工具：B 站搜索 → 随机挑一条 → 标准观看流程 → 返回文本。
//
// 调用工具时会自动打开 B 站页面并播放选中的视频；月华看完视频后的第一句发言
// 会作为视频评论发出并 @1~3 个特别关注（未登录则跳过评论）。

import (
	"context"
	"fmt"
	"math/rand"
	"strings"

	"LunarSubsystem/LunarHarness/engine/bilibili"
	"LunarSubsystem/LunarHarness/engine/logger"
)

// randIntn 随机数入口（测试可替换为确定性桩）。
var randIntn = rand.Intn

// Run 执行一次观影：搜索相关视频，从结果里随机挑一条走标准观看流程。
func Run(ctx context.Context, instruction string) (Result, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, autoWatchTimeout)
	defer cancel()

	keyword := watchSearchKeyword(instruction)
	if keyword == "" {
		keyword = strings.TrimSpace(instruction)
	}
	if keyword == "" {
		return Result{}, fmt.Errorf("想看的条件为空")
	}
	candidates, err := bilibili.SearchVideos(keyword, searchCandidates)
	if err != nil {
		return Result{}, fmt.Errorf("搜索 B 站视频失败: %w", err)
	}
	if len(candidates) == 0 {
		return Result{}, fmt.Errorf("没有搜到「%s」相关的视频", keyword)
	}
	choice := candidates[randIntn(len(candidates))]
	result, err := watchVideo(ctx, choice.Bvid)
	if err != nil {
		return Result{}, err
	}

	// 缓存命中时结果里只有既有描述，没有 aid；发评论前补一次轻量视频信息查询，
	// 不触发下载与视觉理解。
	if result.Aid <= 0 {
		if video, infoErr := bilibili.FetchVideo(choice.Bvid); infoErr != nil {
			logger.Warn(Module, "读取视频 aid 失败（跳过视频评论）: %v", infoErr)
		} else {
			result.Aid = video.Aid
			if strings.TrimSpace(result.Title) == "" {
				result.Title = video.Title
			}
		}
	}

	// 自动打开 B 站页面并播放这条视频；页面不可用时仍把切片理解文本交回月华。
	session := bilibili.Default()
	if err := session.PlayVideo(result.Link, int(result.Segment.Start)); err != nil {
		logger.Warn(Module, "自动打开并播放 B 站页面失败（跳过视频评论）: %v", err)
	} else if result.Aid > 0 {
		queueComment(result.Aid, result.Link, result.Title)
	} else {
		logger.Warn(Module, "缺少视频 aid，跳过视频评论（《%s》）", result.Title)
	}
	return result, nil
}

// watchSearchKeyword 从观影条件里提炼检索词：
// 取第一个分句，去掉「找一段 / 想看 / 帮我」这类指令性前缀。
func watchSearchKeyword(instruction string) string {
	text := strings.TrimSpace(instruction)
	if text == "" {
		return ""
	}
	if i := strings.IndexAny(text, "，,。；;！!？?\n"); i >= 0 {
		text = text[:i]
	}
	// 长前缀排在短前缀前面，避免「找」先把「找一段」吃掉。
	prefixes := []string{
		"帮我", "给我", "麻烦",
		"想看看", "想看", "要看看", "要看",
		"找一段", "找一个", "找一部", "找点", "找",
		"看一段", "看看", "来一段", "来点",
	}
	for _, prefix := range prefixes {
		text = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(text), prefix))
	}
	switch text {
	case "随便", "都行", "随便看看", "随便看看都行":
		return ""
	}
	return text
}

// videoLink 视频固定地址。
func videoLink(bvid string) string {
	return "https://www.bilibili.com/video/" + bvid
}
