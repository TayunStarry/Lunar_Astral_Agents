package psyche

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"time"

	"YaraFlow/internal/logger"
)

// 官方字幕是"看懂视频"最省、最准的一条腿：
// 有字幕就等于拿到了整片台词，再配合画面/弹幕/热评补语义；
// 没有字幕轨时才退回只靠画面和评论。
//
// 两个坑：
//  1. 必须走 WBI 签名的 /x/player/wbi/v2；旧接口拿到的 subtitle_url 可能缺 auth_key，CDN 会 403。
//  2. auth_key 只有分钟级有效期，拿到 subtitle_url 后要马上下载，且 URL 不能截断。
//  3. 匿名通常拿不到 AI 字幕，所以带登录 cookie 的成功率更高（没有账号时仍会尝试公开字幕）。

type biliSubtitleItem struct {
	LAN         string `json:"lan"`
	LANDoc      string `json:"lan_doc"`
	SubtitleURL string `json:"subtitle_url"`
}

type biliSubtitleResp struct {
	Code int `json:"code"`
	Data struct {
		Subtitle struct {
			Subtitles []biliSubtitleItem `json:"subtitles"`
			AIStatus  int                `json:"ai_status"`
		} `json:"subtitle"`
	} `json:"data"`
}

type biliSubtitleBody struct {
	Body []struct {
		From    float64 `json:"from"`
		To      float64 `json:"to"`
		Content string  `json:"content"`
	} `json:"body"`
}

// Subtitles 拉取一条视频的官方字幕（优先 AI 中文轨）。
// 没有字幕轨时返回普通 error，调用方按"没有字幕"处理，不影响看片。
func (c *BiliClient) Subtitles(ctx context.Context, bvid string, aid, cid int64) (*SubtitleTrack, error) {
	bvid = strings.TrimSpace(bvid)
	if bvid == "" || cid <= 0 {
		return nil, fmt.Errorf("缺少视频信息")
	}
	c.ensureBuvid(ctx)

	mixin, err := c.wbiMixinKey(ctx)
	if err != nil {
		return nil, err
	}
	signed := wbiSign(mixin, map[string]string{
		"bvid": bvid,
		"cid":  fmt.Sprintf("%d", cid),
	})
	referer := "https://www.bilibili.com/video/" + bvid

	var player biliSubtitleResp
	u := "https://api.bilibili.com/x/player/wbi/v2?" + signed
	if err := c.getJSONReferer(ctx, u, referer, &player); err != nil {
		return nil, err
	}

	items := player.Data.Subtitle.Subtitles
	// 兜底：播放器实际调用的那个端点（同样需要 cookie）。
	if len(items) == 0 && aid > 0 {
		ext := url.QueryEscape(`{"video_type":1}`)
		u2 := fmt.Sprintf("https://api.bilibili.com/x/v2/subtitle/web/view?oid=%d&pid=%d&context_ext=%s&type=1&cur_production_type=0&preferred_language=ai-zh&playlist_switch=0",
			aid, aid, ext)
		var fallback biliSubtitleResp
		if err := c.getJSONReferer(ctx, u2, referer, &fallback); err == nil {
			items = fallback.Data.Subtitle.Subtitles
		}
	}
	if len(items) == 0 {
		return nil, fmt.Errorf("这个视频没有官方字幕")
	}

	pick := pickSubtitle(items)
	if pick == nil {
		return nil, fmt.Errorf("没有可下载的字幕轨道")
	}
	subURL := normalizeURL(pick.SubtitleURL)
	if subURL == "" {
		return nil, fmt.Errorf("字幕地址为空")
	}

	var body biliSubtitleBody
	if err := c.getJSONReferer(ctx, subURL, referer, &body); err != nil {
		return nil, fmt.Errorf("下载字幕失败: %w", err)
	}
	lines := make([]SubtitleLine, 0, len(body.Body))
	for _, l := range body.Body {
		text := strings.TrimSpace(l.Content)
		if text == "" {
			continue
		}
		lines = append(lines, SubtitleLine{From: l.From, To: l.To, Text: text})
	}
	if len(lines) == 0 {
		return nil, fmt.Errorf("字幕内容是空的")
	}
	logger.Sugar.Infow("[心灵] 已读到官方字幕",
		"bvid", bvid, "lan", pick.LAN, "lines", len(lines), "duration_sec", subtitleCoverSeconds(lines))
	return &SubtitleTrack{
		LAN:     pick.LAN,
		LANDoc:  pick.LANDoc,
		Lines:   lines,
		Fetched: time.Now().Unix(),
	}, nil
}

// pickSubtitle 优先中文 AI 字幕，其次人工中文轨，最后才用第一条。
func pickSubtitle(items []biliSubtitleItem) *biliSubtitleItem {
	if len(items) == 0 {
		return nil
	}
	try := func(match func(biliSubtitleItem) bool) *biliSubtitleItem {
		for i := range items {
			if match(items[i]) {
				return &items[i]
			}
		}
		return nil
	}
	if p := try(func(it biliSubtitleItem) bool { return strings.EqualFold(it.LAN, "ai-zh") }); p != nil {
		return p
	}
	if p := try(func(it biliSubtitleItem) bool { return strings.EqualFold(it.LAN, "zh-CN") }); p != nil {
		return p
	}
	if p := try(func(it biliSubtitleItem) bool { return strings.HasPrefix(strings.ToLower(it.LAN), "zh") }); p != nil {
		return p
	}
	return &items[0]
}

// subtitleCoverSeconds 字幕最后一条的结束时间（用于日志/判断是否覆盖全片）。
func subtitleCoverSeconds(lines []SubtitleLine) int {
	if len(lines) == 0 {
		return 0
	}
	last := lines[len(lines)-1]
	if last.To > 0 {
		return int(last.To)
	}
	return int(last.From)
}

// subtitleAt 取时间点 t 对应的字幕文本；没有精确命中时取最近的前一条。
func subtitleAt(track *SubtitleTrack, t float64) string {
	if track == nil || len(track.Lines) == 0 {
		return ""
	}
	best := ""
	bestFrom := -1.0
	for _, l := range track.Lines {
		if l.From > t {
			break
		}
		if l.To > 0 && t <= l.To {
			return l.Text
		}
		if l.From > bestFrom {
			bestFrom = l.From
			best = l.Text
		}
	}
	return best
}

// subtitleTimeline 把字幕压成带 [mm:ss] 的文本；太长时均匀抽样，保证开头/中段/结尾都看得到。
func subtitleTimeline(track *SubtitleTrack, maxRunes int) string {
	if track == nil || len(track.Lines) == 0 || maxRunes <= 0 {
		return ""
	}
	lines := track.Lines
	if n := len(lines); n > 0 && estimateRunes(lines, maxRunes) > maxRunes {
		// 按时间均匀取，而不是只截取前 N 条：长视频的开头往往只是寒暄。
		maxLines := maxRunes / 24
		if maxLines < 8 {
			maxLines = 8
		}
		if maxLines > n {
			maxLines = n
		}
		step := float64(n) / float64(maxLines)
		sampled := make([]SubtitleLine, 0, maxLines)
		for i := 0; i < maxLines; i++ {
			idx := int(float64(i) * step)
			if i == maxLines-1 || idx >= n {
				idx = n - 1
			}
			sampled = append(sampled, lines[idx])
		}
		lines = sampled
	}
	var b strings.Builder
	for _, l := range lines {
		fmt.Fprintf(&b, "[%s] %s\n", mmss(l.From), cleanText(l.Text, 160))
	}
	out := strings.TrimSpace(b.String())
	r := []rune(out)
	if len(r) > maxRunes {
		out = string(r[:maxRunes]) + "…"
	}
	return out
}

func estimateRunes(lines []SubtitleLine, maxRunes int) int {
	total := 0
	for _, l := range lines {
		total += len([]rune(l.Text)) + 10
		if total > maxRunes {
			return total
		}
	}
	return total
}

func mmss(sec float64) string {
	if sec < 0 {
		sec = 0
	}
	s := int(sec)
	return fmt.Sprintf("%02d:%02d", s/60, s%60)
}
