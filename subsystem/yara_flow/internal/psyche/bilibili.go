package psyche

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"math/rand"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"YaraFlow/internal/config"

	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/transform"
)

const biliUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 " +
	"(KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"

var (
	bvRe  = regexp.MustCompile(`(?i)BV[0-9A-Za-z]{10}`)
	b23Re = regexp.MustCompile(`(?i)https?://b23\.tv/[A-Za-z0-9]+`)
)

// BiliClient 只做公开信息的读取：视频信息、弹幕、评论、排行榜、封面。
// 不登录、不评论、不 @，MVP 阶段不碰任何写操作。
type BiliClient struct {
	hc *http.Client
	// jar 会连同服务端下发的访客指纹一起保存（b_nut、b_lsid、buvid 等），
	// 后续请求自动带上，避免只靠 SESSDATA 被识别成脚本。
	jar http.CookieJar

	// buvid3/buvid4 是 B 站风控要求的基础指纹；没有它排行榜会直接返回 -352。
	mu     sync.Mutex
	buvid3 string
	buvid4 string

	// 账号凭证：登录后才有通知（@/回复）和写操作。只放本机配置，日志里不打印。
	sessdata   string
	biliJct    string
	dedeUserID string
}

// SetAccount 注入她自己的 B 站账号；空凭证表示继续用匿名模式。
// Cookie 是一整段浏览器 Cookie 请求头，优先于单项字段。
func (c *BiliClient) SetAccount(cfg config.PsycheBilibiliAccountConfig) {
	cookies := parseCookieHeader(cfg.Cookie)
	pick := func(name, fallback string) string {
		if v := strings.TrimSpace(cookies[name]); v != "" {
			return v
		}
		return strings.TrimSpace(fallback)
	}

	c.mu.Lock()
	c.sessdata = pick("SESSDATA", cfg.SESSData)
	c.biliJct = pick("bili_jct", cfg.BiliJct)
	c.dedeUserID = pick("DedeUserID", cfg.DedeUserID)
	if b3 := pick("buvid3", cfg.Buvid3); b3 != "" {
		c.buvid3 = b3
	}
	if b4 := pick("buvid4", ""); b4 != "" {
		c.buvid4 = b4
	}
	b3, b4 := c.buvid3, c.buvid4
	sess, jct, mid := c.sessdata, c.biliJct, c.dedeUserID
	c.mu.Unlock()

	for name, value := range cookies {
		c.putCookie(name, value)
	}
	c.putCookie("SESSDATA", sess)
	c.putCookie("bili_jct", jct)
	c.putCookie("DedeUserID", mid)
	c.putCookie("buvid3", b3)
	c.putCookie("buvid4", b4)
}

// parseCookieHeader 把 "a=1; b=2" 解析成 map；单项值里的 '=' 保留。
func parseCookieHeader(raw string) map[string]string {
	out := make(map[string]string)
	for _, part := range strings.Split(raw, ";") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		i := strings.Index(part, "=")
		if i <= 0 {
			continue
		}
		name := strings.TrimSpace(part[:i])
		value := strings.TrimSpace(part[i+1:])
		if name != "" && value != "" {
			out[name] = value
		}
	}
	return out
}

// putCookie 把账号/指纹 cookie 放进 .bilibili.com，api 与 www 子域都会带上。
func (c *BiliClient) putCookie(name, value string) {
	value = strings.TrimSpace(value)
	if c.jar == nil || value == "" {
		return
	}
	u, err := url.Parse("https://www.bilibili.com")
	if err != nil {
		return
	}
	c.jar.SetCookies(u, []*http.Cookie{{
		Name: name, Value: value, Domain: ".bilibili.com", Path: "/",
	}})
}

// HasAccount 是否配置了登录凭证。
func (c *BiliClient) HasAccount() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sessdata != ""
}

// Nav 查当前登录状态；未登录时 isLogin=false，但接口不会报错。
func (c *BiliClient) Nav(ctx context.Context) (*BiliAccountInfo, error) {
	var r struct {
		Code int    `json:"code"`
		Msg  string `json:"message"`
		Data struct {
			IsLogin bool   `json:"isLogin"`
			Mid     int64  `json:"mid"`
			Uname   string `json:"uname"`
		} `json:"data"`
	}
	if err := c.getJSON(ctx, "https://api.bilibili.com/x/web-interface/nav", &r); err != nil {
		return nil, err
	}
	if r.Code != 0 {
		return nil, fmt.Errorf("B 站账号检查返回 %d: %s", r.Code, r.Msg)
	}
	return &BiliAccountInfo{IsLogin: r.Data.IsLogin, Mid: r.Data.Mid, Name: r.Data.Uname}, nil
}

// BiliQRLogin 扫码登录第一步返回的二维码信息。
type BiliQRLogin struct {
	URL string `json:"url"`
	Key string `json:"qrcode_key"`
}

// QRLoginGenerate 生成 B 站扫码登录二维码。
func (c *BiliClient) QRLoginGenerate(ctx context.Context) (*BiliQRLogin, error) {
	var r struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Data    struct {
			URL string `json:"url"`
			Key string `json:"qrcode_key"`
		} `json:"data"`
	}
	if err := c.getJSON(ctx, "https://passport.bilibili.com/x/passport-login/web/qrcode/generate", &r); err != nil {
		return nil, err
	}
	if r.Code != 0 || r.Data.URL == "" || r.Data.Key == "" {
		return nil, fmt.Errorf("生成二维码失败: %s", r.Message)
	}
	return &BiliQRLogin{URL: r.Data.URL, Key: r.Data.Key}, nil
}

// QRLoginPoll 轮询扫码状态：waiting / scanned / expired / success。
// success 时把服务端下发的登录 cookie 读出来。
func (c *BiliClient) QRLoginPoll(ctx context.Context, key string) (string, map[string]string, error) {
	key = strings.TrimSpace(key)
	if key == "" {
		return "", nil, fmt.Errorf("二维码已失效")
	}
	var r struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Data    struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"data"`
	}
	u := "https://passport.bilibili.com/x/passport-login/web/qrcode/poll?qrcode_key=" + url.QueryEscape(key)
	if err := c.getJSON(ctx, u, &r); err != nil {
		return "", nil, err
	}
	if r.Code != 0 {
		return "", nil, fmt.Errorf("扫码状态查询失败: %s", r.Message)
	}
	switch r.Data.Code {
	case 86101:
		return "waiting", nil, nil
	case 86090:
		return "scanned", nil, nil
	case 86038:
		return "expired", nil, nil
	case 0:
		// 服务端下发的 Set-Cookie 已经进 jar，这里按名字取出来。
		u2, _ := url.Parse("https://www.bilibili.com")
		cookies := make(map[string]string)
		for _, ck := range c.jar.Cookies(u2) {
			if ck.Name != "" && ck.Value != "" {
				cookies[ck.Name] = ck.Value
			}
		}
		return "success", cookies, nil
	default:
		return "", nil, fmt.Errorf("未识别的扫码状态: %d", r.Data.Code)
	}
}

// CookieHeader 把当前 jar 里的 cookie 拼回请求头格式，用于写回配置。
func (c *BiliClient) CookieHeader() string {
	if c.jar == nil {
		return ""
	}
	u, _ := url.Parse("https://www.bilibili.com")
	list := c.jar.Cookies(u)
	sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })
	parts := make([]string, 0, len(list))
	for _, ck := range list {
		if ck.Name != "" && ck.Value != "" {
			parts = append(parts, ck.Name+"="+ck.Value)
		}
	}
	return strings.Join(parts, "; ")
}

func NewBiliClient(timeoutSec int) *BiliClient {
	if timeoutSec <= 0 {
		timeoutSec = 15
	}
	jar, _ := cookiejar.New(nil)
	return &BiliClient{
		hc:  &http.Client{Timeout: time.Duration(timeoutSec) * time.Second, Jar: jar},
		jar: jar,
	}
}

// ensureBuvid 取一次匿名指纹并缓存。失败不影响调用方，下一次会再试。
func (c *BiliClient) ensureBuvid(ctx context.Context) {
	c.mu.Lock()
	if c.buvid3 != "" {
		c.mu.Unlock()
		return
	}
	c.mu.Unlock()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		"https://api.bilibili.com/x/frontend/finger/spi", nil)
	if err != nil {
		return
	}
	c.setHeaders(req)
	resp, err := c.hc.Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return
	}
	var r struct {
		Data struct {
			B3 string `json:"b_3"`
			B4 string `json:"b_4"`
		} `json:"data"`
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return
	}
	if err := json.Unmarshal(body, &r); err != nil {
		return
	}
	if r.Data.B3 == "" {
		return
	}
	c.mu.Lock()
	c.buvid3 = r.Data.B3
	c.buvid4 = r.Data.B4
	c.mu.Unlock()

	c.putCookie("buvid3", r.Data.B3)
	c.putCookie("buvid4", r.Data.B4)
}

// VisitVideoPage 在评论前真正打开一次视频页：让服务端下发 b_nut/b_lsid 等
// 访客指纹，并形成从视频页到评论接口的正常访问路径。
func (c *BiliClient) VisitVideoPage(ctx context.Context, bvid string) error {
	bvid = strings.TrimSpace(bvid)
	if bvid == "" {
		return fmt.Errorf("没有 BV 号")
	}
	pageURL := "https://www.bilibili.com/video/" + bvid
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, pageURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", biliUA)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,image/avif,image/webp,*/*;q=0.8")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9")
	req.Header.Set("Referer", "https://www.bilibili.com/")
	resp, err := c.hc.Do(req)
	if err != nil {
		return fmt.Errorf("打开视频页失败: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 2<<20))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("打开视频页失败: HTTP %d", resp.StatusCode)
	}
	return nil
}

// ReportWatch 上报观看进度，让这次观看真的留下历史记录。
// 不做这一步，B 站只看到一个从 API 直接发评论的脚本。
func (c *BiliClient) ReportWatch(ctx context.Context, bvid string, aid, cid int64, progressSec int) error {
	if aid <= 0 || cid <= 0 || bvid == "" {
		return fmt.Errorf("观看信息不完整")
	}
	if progressSec <= 0 {
		progressSec = 1
	}
	jct, _ := c.csrfAndSession()
	form := url.Values{}
	form.Set("aid", strconv.FormatInt(aid, 10))
	form.Set("bvid", bvid)
	form.Set("cid", strconv.FormatInt(cid, 10))
	form.Set("played_time", strconv.Itoa(progressSec))
	form.Set("realtime", strconv.Itoa(progressSec))
	form.Set("start_ts", strconv.FormatInt(time.Now().Unix(), 10))
	form.Set("type", "3")
	form.Set("sub_type", "0")
	form.Set("dt", "2")
	form.Set("play_type", "0")
	form.Set("csrf", jct)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		"https://api.bilibili.com/x/click-interface/web/heartbeat", strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	c.setHeaders(req)
	req.Header.Set("Origin", "https://www.bilibili.com")
	req.Header.Set("Referer", "https://www.bilibili.com/video/"+bvid)
	resp, err := c.hc.Do(req)
	if err != nil {
		return fmt.Errorf("上报观看进度失败: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	var r struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(body, &r); err != nil {
		return fmt.Errorf("解析观看上报响应失败: %w", err)
	}
	if r.Code != 0 {
		return fmt.Errorf("观看上报接口返回 %d: %s", r.Code, r.Message)
	}
	return nil
}

// ParseBVID 从裸 BV 号或 B 站链接里提取 BV 号。
func ParseBVID(input string) (string, bool) {
	m := bvRe.FindString(strings.TrimSpace(input))
	if m == "" {
		return "", false
	}
	// BV 号大小写敏感，不能整体转大写/小写，原样返回。
	return m, true
}

// ResolveBVID 解析输入，必要时展开 b23 短链。只接受 B 站域名。
func (c *BiliClient) ResolveBVID(ctx context.Context, input string) (string, error) {
	input = strings.TrimSpace(input)
	if input == "" {
		return "", fmt.Errorf("没给视频链接或 BV 号")
	}
	if bv, ok := ParseBVID(input); ok {
		return bv, nil
	}
	if !b23Re.MatchString(input) {
		return "", fmt.Errorf("只支持 BV 号或 b23.tv / bilibili.com 视频链接")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, input, nil)
	if err != nil {
		return "", err
	}
	c.setHeaders(req)
	resp, err := c.hc.Do(req)
	if err != nil {
		return "", fmt.Errorf("展开短链失败: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))

	final := ""
	if resp.Request != nil && resp.Request.URL != nil {
		final = resp.Request.URL.String()
	}
	if bv, ok := ParseBVID(final); ok {
		return bv, nil
	}
	return "", fmt.Errorf("短链里没找到 BV 号")
}

type biliViewResp struct {
	Code int    `json:"code"`
	Msg  string `json:"message"`
	Data struct {
		BVID     string `json:"bvid"`
		AID      int64  `json:"aid"`
		CID      int64  `json:"cid"`
		Title    string `json:"title"`
		Desc     string `json:"desc"`
		Duration int    `json:"duration"`
		Pic      string `json:"pic"`
		TName    string `json:"tname"`
		Owner    struct {
			MID  int64  `json:"mid"`
			Name string `json:"name"`
		} `json:"owner"`
		Stat struct {
			View    int64 `json:"view"`
			Danmaku int64 `json:"danmaku"`
			Reply   int64 `json:"reply"`
		} `json:"stat"`
	} `json:"data"`
}

// View 获取视频基础信息。
func (c *BiliClient) View(ctx context.Context, bvid string) (*VideoInfo, error) {
	return c.view(ctx, "bvid="+strings.TrimSpace(bvid))
}

// ViewByAID 用 aid 取视频信息；消息中心的通知里通常只给 aid。
func (c *BiliClient) ViewByAID(ctx context.Context, aid int64) (*VideoInfo, error) {
	if aid <= 0 {
		return nil, fmt.Errorf("aid 无效")
	}
	return c.view(ctx, "aid="+strconv.FormatInt(aid, 10))
}

func (c *BiliClient) view(ctx context.Context, query string) (*VideoInfo, error) {
	u := "https://api.bilibili.com/x/web-interface/view?" + query
	var r biliViewResp
	if err := c.getJSON(ctx, u, &r); err != nil {
		return nil, err
	}
	if r.Code != 0 {
		return nil, fmt.Errorf("B 站接口返回 %d: %s", r.Code, r.Msg)
	}
	if r.Data.BVID == "" || r.Data.CID == 0 {
		return nil, fmt.Errorf("视频信息为空（可能已失效）")
	}
	return &VideoInfo{
		BVID:      r.Data.BVID,
		AID:       r.Data.AID,
		CID:       r.Data.CID,
		Title:     strings.TrimSpace(r.Data.Title),
		Desc:      strings.TrimSpace(r.Data.Desc),
		Duration:  r.Data.Duration,
		CoverURL:  normalizeURL(r.Data.Pic),
		OwnerName: strings.TrimSpace(r.Data.Owner.Name),
		OwnerMID:  r.Data.Owner.MID,
		View:      r.Data.Stat.View,
		Danmaku:   r.Data.Stat.Danmaku,
		Reply:     r.Data.Stat.Reply,
		TName:     r.Data.TName,
		URL:       "https://www.bilibili.com/video/" + r.Data.BVID,
	}, nil
}

// PlayStream 一条可下载的 DASH 流（视频或音频）。
type PlayStream struct {
	BaseURL   string `json:"base_url"`
	Bandwidth int64  `json:"bandwidth"`
	Codecs    string `json:"codecs"`
	Width     int    `json:"width"`
	Height    int    `json:"height"`
}

// PlayInfo 一个视频可用的 DASH 视频/音频流。
type PlayInfo struct {
	Videos []PlayStream
	Audios []PlayStream
}

// PreferredVideo 选清晰度最低的 avc 流：够用、下载快、也更省模型上下文。
func (p *PlayInfo) PreferredVideo() *PlayStream {
	if p == nil || len(p.Videos) == 0 {
		return nil
	}
	best := -1
	for i := range p.Videos {
		v := &p.Videos[i]
		if v.BaseURL == "" || !strings.HasPrefix(strings.ToLower(v.Codecs), "avc") {
			continue
		}
		if best < 0 || v.Bandwidth < p.Videos[best].Bandwidth {
			best = i
		}
	}
	if best < 0 {
		return nil
	}
	return &p.Videos[best]
}

// PreferredAudio 选码率最低的音频流。
func (p *PlayInfo) PreferredAudio() *PlayStream {
	if p == nil || len(p.Audios) == 0 {
		return nil
	}
	best := -1
	for i := range p.Audios {
		if p.Audios[i].BaseURL == "" {
			continue
		}
		if best < 0 || p.Audios[i].Bandwidth < p.Audios[best].Bandwidth {
			best = i
		}
	}
	if best < 0 {
		return nil
	}
	return &p.Audios[best]
}

// PlayURL 取视频的真实 DASH 流地址（匿名可用，最低 360P）。
// 只用于把一小段画面/声音交给全模态模型，不下载整片、不落长期文件。
func (c *BiliClient) PlayURL(ctx context.Context, bvid string, cid int64) (*PlayInfo, error) {
	if cid <= 0 {
		return nil, fmt.Errorf("缺少 cid，没法取播放地址")
	}
	u := fmt.Sprintf("https://api.bilibili.com/x/player/playurl?bvid=%s&cid=%d&qn=16&fnval=16&fourk=0", bvid, cid)
	var r struct {
		Code int    `json:"code"`
		Msg  string `json:"message"`
		Data struct {
			Dash struct {
				Video []struct {
					ID        int    `json:"id"`
					BaseURL   string `json:"baseUrl"`
					BaseURL2  string `json:"base_url"`
					Bandwidth int64  `json:"bandwidth"`
					Codecs    string `json:"codecs"`
					Width     int    `json:"width"`
					Height    int    `json:"height"`
				} `json:"video"`
				Audio []struct {
					ID        int    `json:"id"`
					BaseURL   string `json:"baseUrl"`
					BaseURL2  string `json:"base_url"`
					Bandwidth int64  `json:"bandwidth"`
					Codecs    string `json:"codecs"`
				} `json:"audio"`
			} `json:"dash"`
		} `json:"data"`
	}
	if err := c.getJSON(ctx, u, &r); err != nil {
		return nil, err
	}
	if r.Code != 0 {
		return nil, fmt.Errorf("播放地址接口返回 %d: %s", r.Code, r.Msg)
	}

	out := &PlayInfo{}
	for _, v := range r.Data.Dash.Video {
		url := firstNonEmpty(v.BaseURL, v.BaseURL2)
		if url == "" {
			continue
		}
		out.Videos = append(out.Videos, PlayStream{
			BaseURL: url, Bandwidth: v.Bandwidth, Codecs: v.Codecs, Width: v.Width, Height: v.Height,
		})
	}
	for _, a := range r.Data.Dash.Audio {
		url := firstNonEmpty(a.BaseURL, a.BaseURL2)
		if url == "" {
			continue
		}
		out.Audios = append(out.Audios, PlayStream{
			BaseURL: url, Bandwidth: a.Bandwidth, Codecs: a.Codecs,
		})
	}
	if len(out.Videos) == 0 && len(out.Audios) == 0 {
		return nil, fmt.Errorf("没有拿到可用的播放流")
	}
	return out, nil
}

// RankingPick 从排行榜安全分区里挑一个 1-30 分钟的视频。
// interests 非空时优先挑标题/分区/简介命中兴趣关键词的片子，命中不了再退回随机。
func (c *BiliClient) RankingPick(ctx context.Context, interests []string) (*VideoInfo, error) {
	// 排行榜对匿名请求风控最严：先补 buvid 指纹，再按 WBI 规则签名。
	c.ensureBuvid(ctx)
	u := "https://api.bilibili.com/x/web-interface/ranking/v2"
	if mixin, err := c.wbiMixinKey(ctx); err == nil {
		u += "?" + wbiSign(mixin, map[string]string{"rid": "0", "type": "all"})
	} else {
		u += "?rid=0&type=all"
	}
	var r struct {
		Code int    `json:"code"`
		Msg  string `json:"message"`
		Data struct {
			List []struct {
				BVID     string `json:"bvid"`
				AID      int64  `json:"aid"`
				CID      int64  `json:"cid"`
				Title    string `json:"title"`
				Desc     string `json:"desc"`
				Duration int    `json:"duration"`
				Pic      string `json:"pic"`
				TName    string `json:"tname"`
				Owner    struct {
					MID  int64  `json:"mid"`
					Name string `json:"name"`
				} `json:"owner"`
				Stat struct {
					View    int64 `json:"view"`
					Danmaku int64 `json:"danmaku"`
					Reply   int64 `json:"reply"`
				} `json:"stat"`
			} `json:"list"`
		} `json:"data"`
	}
	if err := c.getJSON(ctx, u, &r); err != nil {
		return nil, err
	}
	if r.Code != 0 {
		return nil, fmt.Errorf("排行榜接口返回 %d: %s", r.Code, r.Msg)
	}

	cands := make([]VideoInfo, 0, 30)
	for _, v := range r.Data.List {
		if v.Duration < 60 || v.Duration > 1800 {
			continue
		}
		if !safeCategory(v.TName) {
			continue
		}
		cands = append(cands, VideoInfo{
			BVID:      v.BVID,
			AID:       v.AID,
			CID:       v.CID,
			Title:     strings.TrimSpace(v.Title),
			Desc:      strings.TrimSpace(v.Desc),
			Duration:  v.Duration,
			CoverURL:  normalizeURL(v.Pic),
			OwnerName: strings.TrimSpace(v.Owner.Name),
			OwnerMID:  v.Owner.MID,
			View:      v.Stat.View,
			Danmaku:   v.Stat.Danmaku,
			Reply:     v.Stat.Reply,
			TName:     v.TName,
			URL:       "https://www.bilibili.com/video/" + v.BVID,
		})
	}
	if len(cands) == 0 {
		return nil, fmt.Errorf("排行榜里没有符合安全分区和时长的视频")
	}

	pick := pickScoredVideo(cands, interests)
	if pick == nil {
		return nil, fmt.Errorf("排行榜里没有可选的视频")
	}
	if pick.CID == 0 {
		if full, err := c.View(ctx, pick.BVID); err == nil {
			return full, nil
		}
	}
	return pick, nil
}

// PopularPick 从 B 站热门里挑一个 1-30 分钟的视频，作为排行榜被风控时的第二来源。
func (c *BiliClient) PopularPick(ctx context.Context, interests []string) (*VideoInfo, error) {
	c.ensureBuvid(ctx)
	u := "https://api.bilibili.com/x/web-interface/popular?pn=1&ps=30"
	var r struct {
		Code int    `json:"code"`
		Msg  string `json:"message"`
		Data struct {
			List []struct {
				BVID     string `json:"bvid"`
				AID      int64  `json:"aid"`
				CID      int64  `json:"cid"`
				Title    string `json:"title"`
				Desc     string `json:"desc"`
				Duration int    `json:"duration"`
				Pic      string `json:"pic"`
				TName    string `json:"tname"`
				Owner    struct {
					MID  int64  `json:"mid"`
					Name string `json:"name"`
				} `json:"owner"`
				Stat struct {
					View    int64 `json:"view"`
					Danmaku int64 `json:"danmaku"`
					Reply   int64 `json:"reply"`
				} `json:"stat"`
			} `json:"list"`
		} `json:"data"`
	}
	if err := c.getJSON(ctx, u, &r); err != nil {
		return nil, err
	}
	if r.Code != 0 {
		return nil, fmt.Errorf("热门接口返回 %d: %s", r.Code, r.Msg)
	}
	cands := make([]VideoInfo, 0, 30)
	for _, v := range r.Data.List {
		if v.Duration < 60 || v.Duration > 1800 || !safeCategory(v.TName) {
			continue
		}
		cands = append(cands, VideoInfo{
			BVID:      v.BVID,
			AID:       v.AID,
			CID:       v.CID,
			Title:     strings.TrimSpace(v.Title),
			Desc:      strings.TrimSpace(v.Desc),
			Duration:  v.Duration,
			CoverURL:  normalizeURL(v.Pic),
			OwnerName: strings.TrimSpace(v.Owner.Name),
			OwnerMID:  v.Owner.MID,
			View:      v.Stat.View,
			Danmaku:   v.Stat.Danmaku,
			Reply:     v.Stat.Reply,
			TName:     v.TName,
			URL:       "https://www.bilibili.com/video/" + v.BVID,
		})
	}
	if len(cands) == 0 {
		return nil, fmt.Errorf("热门里没有符合安全分区和时长的视频")
	}
	pick := pickScoredVideo(cands, interests)
	if pick == nil {
		return nil, fmt.Errorf("热门里没有可选的视频")
	}
	// 热门列表不保证带 CID，补一次详情，后面的弹幕/播放流才有完整信息。
	if full, err := c.View(ctx, pick.BVID); err == nil {
		return full, nil
	}
	return pick, nil
}

// pickScoredVideo 按"兴趣命中 + 弹幕密度"排序后，在前几名里随机，
// 既不会永远推同一个，也不会只按播放量偏向大 UP 的爆款。
func pickScoredVideo(cands []VideoInfo, interests []string) *VideoInfo {
	if len(cands) == 0 {
		return nil
	}
	type scored struct {
		v     VideoInfo
		score float64
		hits  int
	}
	items := make([]scored, 0, len(cands))
	for _, c := range cands {
		hits := videoInterestHits(c, interests)
		// 播放<300 且弹幕<3 基本是没人看的碎屑；除非命中两个以上兴趣点。
		if c.View < 300 && c.Danmaku < 3 && hits < 2 {
			continue
		}
		density := 0.0
		if c.Duration > 0 {
			density = math.Log10(1 + float64(c.Danmaku)/math.Max(30, float64(c.Duration)))
		}
		items = append(items, scored{v: c, score: density*3 + float64(hits)*4, hits: hits})
	}
	if len(items) == 0 {
		// 全被判成碎屑时退回原始候选，别让自主观看卡死。
		items = append(items, scored{v: cands[rand.Intn(len(cands))]})
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].score > items[j].score })
	top := items
	if len(top) > 3 {
		top = top[:3]
	}
	pick := top[rand.Intn(len(top))].v
	return &pick
}

// videoInterestHits 计算标题/分区/简介命中了几个兴趣点；长关键词也按双字兜底。
func videoInterestHits(v VideoInfo, interests []string) int {
	hits := 0
	for _, raw := range interests {
		kw := strings.TrimSpace(raw)
		if kw == "" {
			continue
		}
		if strings.Contains(v.Title, kw) || strings.Contains(v.TName, kw) || strings.Contains(v.Desc, kw) {
			hits++
			continue
		}
		r := []rune(kw)
		for i := 0; i+1 < len(r); i++ {
			if strings.Contains(v.Title, string(r[i:i+2])) {
				hits++
				break
			}
		}
	}
	return hits
}

func (c *BiliClient) wbiMixinKey(ctx context.Context) (string, error) {
	return wbiMixinKeyFrom(ctx, c.getJSON)
}

// SearchBVIDs 用 WBI 签名做原生视频搜索，不依赖网页搜索开关。
// 返回按相关度排的 BV 号，由调用方再取详情做时长/分区过滤。
func (c *BiliClient) SearchBVIDs(ctx context.Context, keyword string) ([]string, error) {
	keyword = strings.TrimSpace(keyword)
	if keyword == "" {
		return nil, fmt.Errorf("没有搜索词")
	}
	c.ensureBuvid(ctx)
	mixin, err := c.wbiMixinKey(ctx)
	if err != nil {
		return nil, err
	}
	signed := wbiSign(mixin, map[string]string{
		"search_type": "video",
		"keyword":     keyword,
		"page":        "1",
	})
	var r struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Data    struct {
			Result []struct {
				BVID  string `json:"bvid"`
				Title string `json:"title"`
			} `json:"result"`
		} `json:"data"`
	}
	u := "https://api.bilibili.com/x/web-interface/wbi/search/type?" + signed
	if err := c.getJSON(ctx, u, &r); err != nil {
		return nil, err
	}
	if r.Code != 0 {
		return nil, fmt.Errorf("B 站搜索返回 %d: %s", r.Code, r.Message)
	}
	out := make([]string, 0, len(r.Data.Result))
	for _, it := range r.Data.Result {
		if bv := strings.TrimSpace(it.BVID); bv != "" {
			out = append(out, bv)
			if len(out) >= 10 {
				break
			}
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("B 站没搜到相关视频")
	}
	return out, nil
}

// BiliPostResult 发表评论成功后的返回。
type BiliPostResult struct {
	Rpid int64 `json:"rpid"`
	Root int64 `json:"root"`
}

func (c *BiliClient) csrfAndSession() (string, string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return strings.TrimSpace(c.biliJct), strings.TrimSpace(c.sessdata)
}

// BiliAPIError 表示 B 站接口返回了非 0 的业务错误码。
type BiliAPIError struct {
	Op   string
	Code int
	Msg  string
}

func (e *BiliAPIError) Error() string {
	return fmt.Sprintf("B 站%s接口返回 %d: %s", e.Op, e.Code, e.Msg)
}

// biliCommentPermanent 判断评论失败是否属于"再试也没用"：
// 评论区被关、稿件不可见/审核中/已删除，这些等多久都不会成功。
func biliCommentPermanent(err error) bool {
	var ae *BiliAPIError
	if !errors.As(err, &ae) {
		return false
	}
	switch ae.Code {
	case -404, 12002, 62002, 62004:
		return true
	}
	for _, kw := range []string{"评论功能已关闭", "评论区已关闭", "稿件不可见", "稿件审核中", "视频不存在", "已被删除"} {
		if strings.Contains(ae.Msg, kw) {
			return true
		}
	}
	return false
}

// PostComment 发一条评论/回复。root/parent 都为 0 时是视频下的新评论。
// atNameToMid 是正文里 @ 的昵称到 uid 的映射：只有带上它，B 站才会真正发出 @ 通知。
func (c *BiliClient) PostComment(ctx context.Context, bvid string, aid, root, parent int64, message string, atNameToMid map[string]int64) (*BiliPostResult, error) {
	message = strings.TrimSpace(message)
	if aid <= 0 || message == "" {
		return nil, fmt.Errorf("评论内容不完整")
	}
	if len([]rune(message)) > 1000 {
		message = string([]rune(message)[:1000])
	}
	jct, sess := c.csrfAndSession()
	if sess == "" || jct == "" {
		return nil, fmt.Errorf("B 站账号未登录或缺少 bili_jct，不能发评论")
	}

	form := url.Values{}
	form.Set("oid", strconv.FormatInt(aid, 10))
	form.Set("type", "1")
	form.Set("message", message)
	form.Set("plat", "1")
	form.Set("csrf", jct)
	if root > 0 {
		form.Set("root", strconv.FormatInt(root, 10))
	}
	if parent > 0 {
		form.Set("parent", strconv.FormatInt(parent, 10))
	}
	if len(atNameToMid) > 0 {
		if raw, err := json.Marshal(atNameToMid); err == nil {
			form.Set("at_name_to_mid", string(raw))
		}
	}

	// 把表单参数做 WBI 签名后拼到 URL 上。
	// 签名失败就退回未签名请求，不因为拿不到密钥把评论卡死。
	postURL := "https://api.bilibili.com/x/v2/reply/add"
	params := make(map[string]string, len(form))
	for k, v := range form {
		if len(v) > 0 {
			params[k] = v[0]
		}
	}
	if mixin, merr := c.wbiMixinKey(ctx); merr == nil {
		postURL += "?" + wbiSign(mixin, params)
	}

	bvid = strings.TrimSpace(bvid)
	body := form.Encode()
	var lastErr error
	// B 站偶尔会直接回 HTTP 429 / code=-509；等 30~60 秒再试一次，别连打。
	for attempt := 0; attempt < 2; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost,
			postURL, strings.NewReader(body))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		c.setHeaders(req)
		req.Header.Set("Origin", "https://www.bilibili.com")
		if bvid != "" {
			req.Header.Set("Referer", "https://www.bilibili.com/video/"+bvid)
		}
		resp, err := c.hc.Do(req)
		if err != nil {
			return nil, fmt.Errorf("发送评论失败: %w", err)
		}
		respBody, rerr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		if rerr != nil {
			return nil, rerr
		}
		if resp.StatusCode == http.StatusTooManyRequests {
			lastErr = fmt.Errorf("B 站限流（HTTP 429）")
			if attempt == 0 {
				time.Sleep(time.Duration(30+rand.Intn(31)) * time.Second)
				continue
			}
			return nil, lastErr
		}
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("B 站评论接口 HTTP %d", resp.StatusCode)
		}
		var r struct {
			Code    int            `json:"code"`
			Message string         `json:"message"`
			Data    BiliPostResult `json:"data"`
		}
		if err := json.Unmarshal(respBody, &r); err != nil {
			return nil, fmt.Errorf("解析评论响应失败: %w", err)
		}
		if r.Code == -509 {
			lastErr = &BiliAPIError{Op: "评论", Code: r.Code, Msg: r.Message}
			if attempt == 0 {
				time.Sleep(time.Duration(30+rand.Intn(31)) * time.Second)
				continue
			}
			return nil, lastErr
		}
		if r.Code != 0 {
			return nil, &BiliAPIError{Op: "评论", Code: r.Code, Msg: r.Message}
		}
		if r.Data.Rpid == 0 {
			return nil, fmt.Errorf("评论发出去了但没拿到评论 ID")
		}
		return &r.Data, nil
	}
	return nil, lastErr
}

// biliHiddenAttr 是 B 站风控（阿瓦隆）给"仅自己可见"评论打的属性位。
// 实测：正常评论 attr=0；被隐藏的评论 state 仍为 0，但 attr 带上 1<<38。
const biliHiddenAttr = int64(1) << 38

// CommentRestricted 用自己的登录态查这条评论的状态，判断是否"仅自己可见"。
// B 站只给未登录的人看极少量评论，所以不能再用匿名列表判断可见性。
// 返回 restricted（是否只有自己可见）、state、attr。
func (c *BiliClient) CommentRestricted(ctx context.Context, aid, root, rpid int64) (bool, int, int64, error) {
	if aid <= 0 || rpid <= 0 {
		return false, 0, 0, fmt.Errorf("评论信息不完整")
	}
	if root <= 0 {
		root = rpid // 顶层评论：root 就是自己
	}
	for pn := 1; pn <= 3; pn++ {
		u := fmt.Sprintf("https://api.bilibili.com/x/v2/reply/reply?type=1&oid=%d&root=%d&ps=20&pn=%d", aid, root, pn)
		var r struct {
			Code int    `json:"code"`
			Msg  string `json:"message"`
			Data struct {
				Root struct {
					Rpid  int64 `json:"rpid"`
					State int   `json:"state"`
					Attr  int64 `json:"attr"`
				} `json:"root"`
				Replies []struct {
					Rpid  int64 `json:"rpid"`
					State int   `json:"state"`
					Attr  int64 `json:"attr"`
				} `json:"replies"`
			} `json:"data"`
		}
		if err := c.getJSON(ctx, u, &r); err != nil {
			return false, 0, 0, err
		}
		if r.Code != 0 {
			return false, 0, 0, fmt.Errorf("评论详情返回 %d: %s", r.Code, r.Msg)
		}
		if root == rpid && r.Data.Root.Rpid == rpid {
			return commentHidden(r.Data.Root.State, r.Data.Root.Attr), r.Data.Root.State, r.Data.Root.Attr, nil
		}
		for _, it := range r.Data.Replies {
			if it.Rpid == rpid {
				return commentHidden(it.State, it.Attr), it.State, it.Attr, nil
			}
		}
		if len(r.Data.Replies) == 0 {
			break
		}
	}
	return false, 0, 0, fmt.Errorf("评论详情里没找到这条评论")
}

// commentHidden 只认 B 站明确给出的隐藏信号：state=17（阿瓦隆仅自己可见）
// 或 attr 带上隐藏位。state=0 且 attr 干净才算公开。
func commentHidden(state int, attr int64) bool {
	return state == 17 || attr&biliHiddenAttr != 0
}

// DeleteComment 删除她自己发过的评论（测试期清理用）。
func (c *BiliClient) DeleteComment(ctx context.Context, aid, rpid int64) error {
	jct, sess := c.csrfAndSession()
	if sess == "" || jct == "" {
		return fmt.Errorf("B 站账号未登录")
	}
	if aid <= 0 || rpid <= 0 {
		return fmt.Errorf("评论 ID 不完整")
	}
	form := url.Values{}
	form.Set("oid", strconv.FormatInt(aid, 10))
	form.Set("type", "1")
	form.Set("rpid", strconv.FormatInt(rpid, 10))
	form.Set("csrf", jct)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		"https://api.bilibili.com/x/v2/reply/del", strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	c.setHeaders(req)
	resp, err := c.hc.Do(req)
	if err != nil {
		return fmt.Errorf("删除评论失败: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	var r struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(body, &r); err != nil {
		return fmt.Errorf("解析删除响应失败: %w", err)
	}
	if r.Code != 0 {
		return fmt.Errorf("B 站删除接口返回 %d: %s", r.Code, r.Message)
	}
	return nil
}

// Danmaku 拉取弹幕 XML，返回最多 limit 条文本（保留旧签名；需要时间轴时用 DanmakuTimed）。
func (c *BiliClient) Danmaku(ctx context.Context, cid int64, limit int) ([]string, error) {
	items, err := c.DanmakuTimed(ctx, cid, limit)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(items))
	for _, it := range items {
		out = append(out, it.Text)
	}
	return out, nil
}

// DanmakuTimed 拉取弹幕 XML，返回带时间轴的弹幕。
// B 站 XML 的 p 属性第一段是出现时间（秒），有了它才能把弹幕和字幕/画面段对齐。
func (c *BiliClient) DanmakuTimed(ctx context.Context, cid int64, limit int) ([]DanmakuItem, error) {
	if limit <= 0 {
		limit = 200
	}
	u := fmt.Sprintf("https://api.bilibili.com/x/v1/dm/list.so?oid=%d", cid)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	c.setHeaders(req)
	resp, err := c.hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("拉取弹幕失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("拉取弹幕失败: HTTP %d", resp.StatusCode)
	}

	body, err := readResponseBody(resp)
	if err != nil {
		return nil, fmt.Errorf("读取弹幕失败: %w", err)
	}
	// 部分弹幕接口返回 GBK/GB18030 编码，先统一转成 UTF-8，否则 XML 解析会报 invalid UTF-8。
	if !utf8.Valid(body) {
		if decoded, _, derr := transform.Bytes(simplifiedchinese.GB18030.NewDecoder(), body); derr == nil {
			body = decoded
		}
	}
	// 弹幕里偶尔夹带 XML 不允许的控制字符（如 U+0014），先清掉再解析。
	body = bytes.Map(func(r rune) rune {
		if r == '\t' || r == '\n' || r == '\r' || r >= 0x20 {
			return r
		}
		return -1
	}, body)

	var doc struct {
		Items []struct {
			P    string `xml:"p,attr"`
			Text string `xml:",chardata"`
		} `xml:"d"`
	}
	if err := xml.Unmarshal(body, &doc); err != nil {
		return nil, fmt.Errorf("解析弹幕失败: %w", err)
	}
	out := make([]DanmakuItem, 0, 5000)
	for _, it := range doc.Items {
		t := strings.TrimSpace(it.Text)
		if t == "" {
			continue
		}
		at := 0.0
		if p := it.P; p != "" {
			if i := strings.IndexByte(p, ','); i > 0 {
				p = p[:i]
			}
			if v, err := strconv.ParseFloat(strings.TrimSpace(p), 64); err == nil {
				at = v
			}
		}
		out = append(out, DanmakuItem{TimeSec: at, Text: t})
		// 硬上限只防异常大响应；真正的 limit 在下面按时间均匀抽样，
		// 否则只取 XML 前 N 条会全落在视频开头，后面的名场面永远看不到。
		if len(out) >= 5000 {
			break
		}
	}
	if limit > 0 && len(out) > limit {
		out = sampleDanmakuAcrossTimeline(out, limit)
	}
	return out, nil
}

// sampleDanmakuAcrossTimeline 在整段弹幕里按位置均匀抽样，保留全片分布。
func sampleDanmakuAcrossTimeline(items []DanmakuItem, limit int) []DanmakuItem {
	if limit <= 0 || len(items) <= limit {
		return items
	}
	out := make([]DanmakuItem, 0, limit)
	step := float64(len(items)) / float64(limit)
	for i := 0; i < limit; i++ {
		idx := int(float64(i) * step)
		if i == limit-1 || idx >= len(items) {
			idx = len(items) - 1
		}
		out = append(out, items[idx])
	}
	return out
}

// Comments 拉取热评。
func (c *BiliClient) Comments(ctx context.Context, aid int64, limit int) ([]Comment, error) {
	if limit <= 0 {
		limit = 20
	}
	u := fmt.Sprintf("https://api.bilibili.com/x/v2/reply?type=1&oid=%d&sort=2&ps=%d&pn=1", aid, limit)
	type commentItem struct {
		Rpid    int64 `json:"rpid"`
		Like    int64 `json:"like"`
		Content struct {
			Message string `json:"message"`
		} `json:"content"`
		Member struct {
			UName string `json:"uname"`
		} `json:"member"`
	}
	var r struct {
		Code int    `json:"code"`
		Msg  string `json:"message"`
		Data struct {
			Top     []commentItem `json:"top"`
			Replies []commentItem `json:"replies"`
			Upper   struct {
				Top *commentItem `json:"top"`
			} `json:"upper"`
		} `json:"data"`
	}
	if err := c.getJSON(ctx, u, &r); err != nil {
		return nil, err
	}
	if r.Code != 0 {
		return nil, fmt.Errorf("评论接口返回 %d: %s", r.Code, r.Msg)
	}
	// 置顶评论也要给模型看到，否则会漏掉 UP 主/热评里最重要的信息。
	items := make([]commentItem, 0, len(r.Data.Top)+len(r.Data.Replies)+1)
	seen := make(map[int64]bool)
	add := func(it commentItem) {
		if it.Rpid != 0 {
			if seen[it.Rpid] {
				return
			}
			seen[it.Rpid] = true
		}
		if strings.TrimSpace(it.Content.Message) == "" {
			return
		}
		items = append(items, it)
	}
	for _, it := range r.Data.Top {
		add(it)
	}
	if r.Data.Upper.Top != nil {
		add(*r.Data.Upper.Top)
	}
	for _, it := range r.Data.Replies {
		add(it)
	}
	out := make([]Comment, 0, len(items))
	for _, it := range items {
		out = append(out, Comment{
			Author: strings.TrimSpace(it.Member.UName),
			Text:   strings.TrimSpace(it.Content.Message),
			Like:   it.Like,
		})
	}
	return out, nil
}

// DownloadCover 下载封面，限制 5MB。
func (c *BiliClient) DownloadCover(ctx context.Context, u string) ([]byte, error) {
	if u == "" {
		return nil, fmt.Errorf("没有封面地址")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	c.setHeaders(req)
	resp, err := c.hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("下载封面失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("下载封面失败: HTTP %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 5<<20))
}

func (c *BiliClient) getJSON(ctx context.Context, u string, dst any) error {
	return c.getJSONReferer(ctx, u, "https://www.bilibili.com/", dst)
}

func (c *BiliClient) getJSONReferer(ctx context.Context, u, referer string, dst any) error {
	var lastErr error
	// 普通读接口遇到 429 也等一下再试一次，避免整轮看片因为一次限流直接失败。
	for attempt := 0; attempt < 2; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return err
		}
		c.setHeaders(req)
		if strings.TrimSpace(referer) != "" {
			req.Header.Set("Referer", referer)
		}
		resp, err := c.hc.Do(req)
		if err != nil {
			return fmt.Errorf("请求 B 站失败: %w", err)
		}
		if resp.StatusCode == http.StatusTooManyRequests {
			resp.Body.Close()
			lastErr = fmt.Errorf("请求 B 站失败: HTTP 429")
			if attempt == 0 {
				select {
				case <-time.After(time.Duration(5+rand.Intn(6)) * time.Second):
				case <-ctx.Done():
					return ctx.Err()
				}
				continue
			}
			return lastErr
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			return fmt.Errorf("请求 B 站失败: HTTP %d", resp.StatusCode)
		}
		body, rerr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		resp.Body.Close()
		if rerr != nil {
			return rerr
		}
		if err := json.Unmarshal(body, dst); err != nil {
			return fmt.Errorf("解析 B 站响应失败: %w", err)
		}
		return nil
	}
	return lastErr
}

// readResponseBody 读取响应体，兼容服务端主动返回的 deflate/gzip。
// Go 的 http.Transport 只会自动解 gzip，弹幕接口有时返回 deflate。
func readResponseBody(resp *http.Response) ([]byte, error) {
	var reader io.Reader = io.LimitReader(resp.Body, 8<<20)
	switch strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Encoding"))) {
	case "deflate":
		fr := flate.NewReader(resp.Body)
		defer fr.Close()
		reader = io.LimitReader(fr, 8<<20)
	case "gzip":
		gr, err := gzip.NewReader(resp.Body)
		if err != nil {
			return nil, err
		}
		defer gr.Close()
		reader = io.LimitReader(gr, 8<<20)
	}
	return io.ReadAll(reader)
}

func (c *BiliClient) setHeaders(req *http.Request) {
	req.Header.Set("User-Agent", biliUA)
	req.Header.Set("Referer", "https://www.bilibili.com/")
	req.Header.Set("Accept", "application/json, text/plain, */*")
	// Cookie 由 jar 统一带上，包含服务端下发的访客指纹。
}

func normalizeURL(u string) string {
	u = strings.TrimSpace(u)
	if strings.HasPrefix(u, "//") {
		return "https:" + u
	}
	if strings.HasPrefix(u, "http://") {
		return "https://" + strings.TrimPrefix(u, "http://")
	}
	return u
}

func safeCategory(tname string) bool {
	if tname == "" {
		return false
	}
	safe := []string{
		"动画", "音乐", "游戏", "知识", "生活", "美食", "科技", "数码", "科学",
		"纪录片", "影视", "动物", "绘画", "手工", "健身", "旅行", "摄影", "舞蹈",
	}
	for _, s := range safe {
		if strings.Contains(tname, s) {
			return true
		}
	}
	return false
}
