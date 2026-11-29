package bilibili

// popular.go 热门候选：读 B 站公开的热门列表，只做接口与字段映射。
//
// 选哪一条、为什么选它属于业务判断，留在调用方（agents/Watch）。

import (
	"fmt"
	"strings"
)

// Popular 读取热门列表里的候选视频（最多 limit 条）。
func Popular(limit int) ([]VideoBrief, error) {
	if limit <= 0 {
		return nil, fmt.Errorf("候选条数必须大于 0")
	}
	var resp struct {
		Code int    `json:"code"`
		Msg  string `json:"message"`
		Data struct {
			List []struct {
				Bvid     string `json:"bvid"`
				Title    string `json:"title"`
				Desc     string `json:"desc"`
				Duration int    `json:"duration"`
				Owner    struct {
					Name string `json:"name"`
				} `json:"owner"`
			} `json:"list"`
		} `json:"data"`
	}
	target := fmt.Sprintf(popularURL, limit)
	if err := getJSON(target, &resp); err != nil {
		return nil, err
	}
	if resp.Code != 0 {
		return nil, fmt.Errorf("popular code=%d %s", resp.Code, resp.Msg)
	}
	out := make([]VideoBrief, 0, limit)
	seen := make(map[string]bool, limit)
	for _, item := range resp.Data.List {
		bvid := strings.TrimSpace(item.Bvid)
		if bvid == "" || seen[bvid] {
			continue
		}
		seen[bvid] = true
		out = append(out, VideoBrief{
			Bvid:     bvid,
			Title:    strings.TrimSpace(item.Title),
			Owner:    strings.TrimSpace(item.Owner.Name),
			Duration: item.Duration,
			Desc:     strings.TrimSpace(item.Desc),
		})
		if len(out) >= limit {
			break
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("热门接口没有返回候选视频")
	}
	return out, nil
}
