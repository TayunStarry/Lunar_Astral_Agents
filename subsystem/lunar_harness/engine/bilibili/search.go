package bilibili

// search.go 按观影条件检索候选。
//
// 热门列表反映的是平台当下推什么，常与「深海纪录片」这类具体条件无关；
// 只给热门会让选片模型在一堆不相干标题里硬凑理由。这里先按条件检索，
// 让候选本身就来自相关内容；检索不可用时调用方再退回热门。

import (
	"fmt"
	"html"
	"net/url"
	"strconv"
	"strings"
)

// SearchVideos 按关键词检索视频，返回最多 limit 条候选。
func SearchVideos(keyword string, limit int) ([]VideoBrief, error) {
	keyword = strings.TrimSpace(keyword)
	if keyword == "" {
		return nil, fmt.Errorf("检索词为空")
	}
	if limit <= 0 {
		return nil, fmt.Errorf("候选条数必须大于 0")
	}
	var resp struct {
		Code int    `json:"code"`
		Msg  string `json:"message"`
		Data struct {
			Result []struct {
				Type        string `json:"type"`
				Bvid        string `json:"bvid"`
				Title       string `json:"title"`
				Description string `json:"description"`
				Duration    string `json:"duration"`
				Author      string `json:"author"`
			} `json:"result"`
		} `json:"data"`
	}
	target := fmt.Sprintf(searchURL, url.QueryEscape(keyword))
	if err := getJSON(target, &resp); err != nil {
		return nil, err
	}
	if resp.Code != 0 {
		return nil, fmt.Errorf("search code=%d %s", resp.Code, resp.Msg)
	}
	out := make([]VideoBrief, 0, limit)
	seen := make(map[string]bool, limit)
	for _, item := range resp.Data.Result {
		if item.Type != "" && item.Type != "video" {
			continue
		}
		bvid := strings.TrimSpace(item.Bvid)
		if bvid == "" || seen[bvid] {
			continue
		}
		seen[bvid] = true
		out = append(out, VideoBrief{
			Bvid:     bvid,
			Title:    plainSearchText(item.Title),
			Owner:    strings.TrimSpace(item.Author),
			Duration: searchDurationSeconds(item.Duration),
			Desc:     plainSearchText(item.Description),
		})
		if len(out) >= limit {
			break
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("检索没有返回视频")
	}
	return out, nil
}

// plainSearchText 去掉检索结果里的高亮标签并还原 HTML 实体。
func plainSearchText(text string) string {
	var builder strings.Builder
	inTag := false
	for _, r := range text {
		switch {
		case r == '<':
			inTag = true
		case r == '>':
			inTag = false
		case !inTag:
			builder.WriteRune(r)
		}
	}
	return strings.TrimSpace(html.UnescapeString(builder.String()))
}

// searchDurationSeconds 把检索结果里的 "mm:ss" / "h:mm:ss" 转成秒。
func searchDurationSeconds(label string) int {
	total := 0
	for _, part := range strings.Split(strings.TrimSpace(label), ":") {
		value, err := strconv.Atoi(strings.TrimSpace(part))
		if err != nil || value < 0 {
			return 0
		}
		total = total*60 + value
	}
	return total
}
