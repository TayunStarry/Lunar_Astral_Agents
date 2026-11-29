package Watch

// impression.go 指定视频 URL 直驱印象：采集公开元信息与社区互动，写一段观感。
//
// 只聚合公开材料（标题 / UP主 / 时长 / 发布时间 / 标签 / 简介 / 评论 / 弹幕），
// 不下载视频、不切片；结果完整回填给调用方，不做长度裁剪。

import (
	"context"
	"fmt"
	"strings"
	"time"

	"LunarSubsystem/LunarHarness/agents/viewer/ViewerScreening"
	"LunarSubsystem/LunarHarness/engine/bilibili"
	"LunarSubsystem/LunarHarness/engine/console/logger"
	"LunarSubsystem/LunarHarness/protocol/modellease"
)

// Impression 指定视频的直驱印象。
func Impression(rawURL, instruction string) (string, error) {
	bvid := bvFrom(rawURL)
	if bvid == "" {
		return "", fmt.Errorf("不是有效的 B 站视频地址")
	}
	video, err := bilibili.FetchVideo(bvid)
	if err != nil {
		return "", fmt.Errorf("读取视频信息失败: %w", err)
	}
	tags, tagErr := bilibili.FetchTags(bvid)
	if tagErr != nil {
		logger.Warn(Module, "读取标签失败（继续）: %v", tagErr)
	}
	info := videoInfo{
		Title:       video.Title,
		Owner:       video.Owner,
		Duration:    video.Duration,
		PublishTime: video.PublishTime,
		Desc:        video.Desc,
		Aid:         video.Aid,
		Cid:         video.Cid,
	}
	comments := fetchComments(info.Aid, impressionCommentMax)
	danmaku := bilibili.FetchDanmaku(info.Cid, impressionDanmakuMax)
	material := digestMaterial(info, tags, comments, danmaku)

	// 卸主模型 → 轻量模型写印象 → 收尾卸载
	unloadModel(modelPrimary)
	text, modelErr := ViewerScreening.DirectSummary(context.Background(), material, instruction, modelLight)
	unloadModel(modelLight)
	if modelErr != nil {
		logger.Warn(Module, "印象生成失败，改用材料兜底: %v", modelErr)
		return fallbackDigest(info, tags), nil
	}
	if summary := strings.TrimSpace(text); summary != "" {
		return summary, nil
	}
	return fallbackDigest(info, tags), nil
}

// fetchComments 公开评论接口读取高赞评论（按内容去重）；失败返回 nil。
func fetchComments(aid int64, max int) []bilibili.Comment {
	if aid <= 0 || max <= 0 {
		return nil
	}
	out := make([]bilibili.Comment, 0, max)
	seen := make(map[string]bool, max)
	for _, item := range bilibili.HighLikeComments(aid, max) {
		key := commentKey(item.Content)
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, item)
		if len(out) >= max {
			break
		}
	}
	return out
}

// commentKey 评论去重键：折叠空白并忽略大小写。
func commentKey(content string) string {
	return strings.ToLower(strings.Join(strings.Fields(content), " "))
}

// digestMaterial 把采集到的材料排版成模型输入。
func digestMaterial(info videoInfo, tags []string, comments []bilibili.Comment, danmaku []string) string {
	var builder strings.Builder
	builder.WriteString("## 视频元数据\n\n")
	fmt.Fprintf(&builder, "- 标题：《%s》\n", info.Title)
	fmt.Fprintf(&builder, "- UP主：%s\n", info.Owner)
	if info.Duration > 0 {
		fmt.Fprintf(&builder, "- 时长：%d 分 %d 秒\n", info.Duration/60, info.Duration%60)
	}
	if info.PublishTime > 0 {
		fmt.Fprintf(&builder, "- 发布时间：%s\n", time.Unix(info.PublishTime, 0).Format("2006-01-02"))
	}
	if len(tags) > 0 {
		fmt.Fprintf(&builder, "- 标签：%s\n", strings.Join(tags, "、"))
	}
	if desc := strings.TrimSpace(info.Desc); desc != "" {
		fmt.Fprintf(&builder, "- 简介：%s\n", desc)
	}
	if len(comments) > 0 || len(danmaku) > 0 {
		builder.WriteString("\n## 社区互动\n")
	}
	if len(comments) > 0 {
		builder.WriteString("\n### 评论\n\n")
		for _, item := range comments {
			fmt.Fprintf(&builder, "- %s：%s\n", item.User, item.Content)
		}
	}
	if len(danmaku) > 0 {
		builder.WriteString("\n### 弹幕\n\n")
		for _, text := range danmaku {
			fmt.Fprintf(&builder, "- %s\n", text)
		}
	}
	return strings.TrimSpace(builder.String())
}

// fallbackDigest 模型不可用时的材料摘要：标题、UP主、时长、标签与简介。
func fallbackDigest(info videoInfo, tags []string) string {
	parts := make([]string, 0, 4)
	head := fmt.Sprintf("《%s》，UP主 %s", info.Title, info.Owner)
	if info.Duration > 0 {
		head += fmt.Sprintf("，时长 %d 分钟", info.Duration/60)
	}
	parts = append(parts, head)
	if len(tags) > 0 {
		parts = append(parts, "标签："+strings.Join(tags, "、"))
	}
	if desc := strings.TrimSpace(info.Desc); desc != "" {
		parts = append(parts, desc)
	}
	return strings.Join(parts, "；")
}

// unloadModel 主动卸载指定模型释放显存；失败只告警（下次调用会按需重载）。
func unloadModel(model string) {
	if strings.TrimSpace(model) == "" {
		return
	}
	if _, err := modellease.Unload(model); err != nil {
		logger.Warn(Module, "卸载模型[%s]失败（不影响流程）: %v", model, err)
	}
}
