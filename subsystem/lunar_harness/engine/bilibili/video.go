package bilibili

// video.go 视频信息与播放地址接口。

import (
	"errors"
	"fmt"
	"net/url"
)

// ErrPlayURLUnavailable 表示这条视频拿不到可直接下载的播放地址
// （会员 / 付费 / 地区限制等）。
var ErrPlayURLUnavailable = errors.New("播放地址不可用")

// FetchVideo 读取视频基础信息。
func FetchVideo(bvid string) (Video, error) {
	var resp struct {
		Code int    `json:"code"`
		Msg  string `json:"message"`
		Data struct {
			Aid      int64  `json:"aid"`
			Cid      int64  `json:"cid"`
			Title    string `json:"title"`
			Desc     string `json:"desc"`
			Pic      string `json:"pic"`
			Duration int    `json:"duration"`
			Owner    struct {
				Mid  FlexibleID `json:"mid"`
				Name string     `json:"name"`
			} `json:"owner"`
		} `json:"data"`
	}
	target := viewURL + url.QueryEscape(bvid)
	if err := getJSON(target, &resp); err != nil {
		return Video{}, err
	}
	if resp.Code != 0 {
		return Video{}, fmt.Errorf("view code=%d %s", resp.Code, resp.Msg)
	}
	return Video{
		Bvid:     bvid,
		Aid:      resp.Data.Aid,
		Cid:      resp.Data.Cid,
		Title:    resp.Data.Title,
		Owner:    resp.Data.Owner.Name,
		Duration: resp.Data.Duration,
		URL:      "https://www.bilibili.com/video/" + bvid,
		Desc:     resp.Data.Desc,
		Pic:      resp.Data.Pic,
	}, nil
}

// PlayURL 读取可直接下载的播放地址。
func PlayURL(bvid string, cid int64, qn int) (string, error) {
	var resp struct {
		Code int    `json:"code"`
		Msg  string `json:"message"`
		Data struct {
			Durl []struct {
				URL string `json:"url"`
			} `json:"durl"`
		} `json:"data"`
	}
	target := fmt.Sprintf("%s?bvid=%s&cid=%d&qn=%d&fnval=1&platform=html5&high_quality=1",
		playURL, url.QueryEscape(bvid), cid, qn)
	if err := getJSON(target, &resp); err != nil {
		return "", err
	}
	if resp.Code != 0 {
		return "", fmt.Errorf("%w: code=%d %s", ErrPlayURLUnavailable, resp.Code, resp.Msg)
	}
	if len(resp.Data.Durl) == 0 || resp.Data.Durl[0].URL == "" {
		return "", fmt.Errorf("%w: 没有 durl", ErrPlayURLUnavailable)
	}
	return resp.Data.Durl[0].URL, nil
}
