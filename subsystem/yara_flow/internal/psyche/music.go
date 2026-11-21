package psyche

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"YaraFlow/internal/logger"
)

const (
	neSearchURL   = "https://music.163.com/api/search/get/web?s=%s&type=1&limit=6"
	neSongURL     = "https://music.163.com/api/song/detail?ids=[%d]"
	neLyricURL    = "https://music.163.com/api/song/lyric?id=%d&lv=-1&kv=-1&tv=-1"
	neCommentsURL = "https://music.163.com/api/v1/resource/comments/R_SO_4_%d?limit=30&offset=0"
	neHotListURL  = "https://music.163.com/api/playlist/detail?id=3778678"
	biliNavURL    = "https://api.bilibili.com/x/web-interface/nav"
	biliSearchURL = "https://api.bilibili.com/x/web-interface/wbi/search/type?"

	// musicDedupWindow 自主听歌同一首歌的重复窗口。
	musicDedupWindow = 8 * time.Hour
)

var (
	songIDInURLRe = regexp.MustCompile(`(?i)music\.163\.com/(?:#/)?song\?id=(\d+)`)
	lrcTagRe      = regexp.MustCompile(`\[\d{1,2}:\d{2}(?:[.:]\d{1,3})?\]`)
)

// MusicClient 只读公开的歌单/搜索/歌词/热评，不需要登录，也不播放音频。
// "听歌"对她来说等于：知道这是哪首、歌词写了什么、别人怎么评价、自己什么感觉。
type MusicClient struct {
	hc *http.Client
}

func NewMusicClient(timeoutSec int) *MusicClient {
	if timeoutSec <= 0 {
		timeoutSec = 15
	}
	return &MusicClient{hc: &http.Client{Timeout: time.Duration(timeoutSec) * time.Second}}
}

type neSongJSON struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Duration int    `json:"duration"`
	Artists  []struct {
		Name string `json:"name"`
	} `json:"artists"`
	Album struct {
		Name string `json:"name"`
	} `json:"album"`
}

func (s neSongJSON) toSong() Song {
	names := make([]string, 0, len(s.Artists))
	for _, a := range s.Artists {
		if n := strings.TrimSpace(a.Name); n != "" {
			names = append(names, n)
		}
		if len(names) >= 3 {
			break
		}
	}
	return Song{
		ID:       s.ID,
		Name:     cleanText(s.Name, 60),
		Artist:   cleanText(strings.Join(names, "/"), 60),
		Album:    cleanText(s.Album.Name, 60),
		Duration: s.Duration,
		URL:      fmt.Sprintf("https://music.163.com/song?id=%d", s.ID),
	}
}

// Search 按关键词搜歌，返回前几条候选。
func (c *MusicClient) Search(ctx context.Context, keyword string) ([]Song, error) {
	keyword = strings.TrimSpace(keyword)
	if keyword == "" {
		return nil, fmt.Errorf("没说要听什么歌")
	}
	var r struct {
		Code   int `json:"code"`
		Result struct {
			Songs []neSongJSON `json:"songs"`
		} `json:"result"`
	}
	if err := c.fetchJSON(ctx, fmt.Sprintf(neSearchURL, url.QueryEscape(keyword)), "https://music.163.com/", &r); err != nil {
		return nil, err
	}
	out := make([]Song, 0, len(r.Result.Songs))
	for _, s := range r.Result.Songs {
		if s.ID > 0 && strings.TrimSpace(s.Name) != "" {
			out = append(out, s.toSong())
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("没搜到这首歌")
	}
	return out, nil
}

// Detail 按歌曲 id 取一首歌的信息（支持直接贴网易云歌曲链接）。
func (c *MusicClient) Detail(ctx context.Context, id int64) (*Song, error) {
	if id <= 0 {
		return nil, fmt.Errorf("歌曲 id 不对")
	}
	var r struct {
		Code  int          `json:"code"`
		Songs []neSongJSON `json:"songs"`
	}
	if err := c.fetchJSON(ctx, fmt.Sprintf(neSongURL, id), "https://music.163.com/", &r); err != nil {
		return nil, err
	}
	if len(r.Songs) == 0 {
		return nil, fmt.Errorf("这首歌取不到信息，可能已下架")
	}
	s := r.Songs[0].toSong()
	return &s, nil
}

// HotSongs 取云音乐热歌榜（歌单 3778678）里的前 N 首，用来"随便听一首"。
func (c *MusicClient) HotSongs(ctx context.Context, limit int) ([]Song, error) {
	if limit <= 0 || limit > 100 {
		limit = 30
	}
	var r struct {
		Code   int `json:"code"`
		Result struct {
			Tracks []neSongJSON `json:"tracks"`
		} `json:"result"`
	}
	if err := c.fetchJSON(ctx, neHotListURL, "https://music.163.com/", &r); err != nil {
		return nil, err
	}
	out := make([]Song, 0, limit)
	for _, s := range r.Result.Tracks {
		if s.ID > 0 && strings.TrimSpace(s.Name) != "" {
			out = append(out, s.toSong())
		}
		if len(out) >= limit {
			break
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("热歌榜暂时取不到")
	}
	return out, nil
}

// Lyrics 取歌词，去掉时间轴和制作人员信息，只留能读的句子。
func (c *MusicClient) Lyrics(ctx context.Context, id int64, maxLines int) ([]string, error) {
	if maxLines <= 0 {
		maxLines = 40
	}
	var r struct {
		Code int `json:"code"`
		Lrc  struct {
			Lyric string `json:"lyric"`
		} `json:"lrc"`
	}
	if err := c.fetchJSON(ctx, fmt.Sprintf(neLyricURL, id), "https://music.163.com/", &r); err != nil {
		return nil, err
	}
	lines := cleanLyrics(r.Lrc.Lyric, maxLines)
	if len(lines) == 0 {
		return nil, fmt.Errorf("这首没有歌词")
	}
	return lines, nil
}

// HotComments 取热门乐评；热评不够时退回最新评论里点赞高的。
func (c *MusicClient) HotComments(ctx context.Context, id int64, limit int) ([]Comment, error) {
	if limit <= 0 {
		limit = 8
	}
	var r struct {
		Code        int             `json:"code"`
		HotComments []neCommentJSON `json:"hotComments"`
		Comments    []neCommentJSON `json:"comments"`
	}
	if err := c.fetchJSON(ctx, fmt.Sprintf(neCommentsURL, id), "https://music.163.com/", &r); err != nil {
		return nil, err
	}
	list := r.HotComments
	if len(list) == 0 {
		list = r.Comments
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].LikedCount > list[j].LikedCount })

	out := make([]Comment, 0, limit)
	for _, item := range list {
		text := cleanText(item.Content, 200)
		if !usefulMusicComment(text) {
			continue
		}
		out = append(out, Comment{
			Author: cleanText(item.User.Nickname, 40),
			Text:   text,
			Like:   item.LikedCount,
		})
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

// SearchBili 用 B 站 WBI 签名搜索找一个和这首歌相关的视频（MV/翻唱/现场）。
// 不登录也能搜，只是必须先取 wbi 密钥签名，否则会 412。
func (c *MusicClient) SearchBili(ctx context.Context, keyword string) (string, error) {
	keyword = strings.TrimSpace(keyword)
	if keyword == "" {
		return "", fmt.Errorf("没有搜索词")
	}
	mixin, err := c.wbiMixinKey(ctx)
	if err != nil {
		return "", err
	}
	signed := wbiSign(mixin, map[string]string{
		"search_type": "video",
		"keyword":     keyword,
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
	if err := c.fetchJSON(ctx, biliSearchURL+signed, "https://www.bilibili.com/", &r); err != nil {
		return "", err
	}
	if r.Code != 0 {
		return "", fmt.Errorf("B 站搜索返回 %d: %s", r.Code, r.Message)
	}
	for _, it := range r.Data.Result {
		if bv := strings.TrimSpace(it.BVID); bv != "" {
			return bv, nil
		}
	}
	return "", fmt.Errorf("B 站没搜到相关视频")
}

// wbiMixinKey 拉 nav 接口里的 wbi_img 密钥并按固定置换表拼出 mixin key。
// nav 未登录会返回 code=-101，但 wbi_img 仍然可用。
func (c *MusicClient) wbiMixinKey(ctx context.Context) (string, error) {
	return wbiMixinKeyFrom(ctx, func(ctx context.Context, u string, dst any) error {
		return c.fetchJSON(ctx, u, "https://www.bilibili.com/", dst)
	})
}

// wbiMixinKeyFrom 两种 B 站客户端共用同一套 WBI 密钥获取逻辑。
func wbiMixinKeyFrom(ctx context.Context, get func(ctx context.Context, u string, dst any) error) (string, error) {
	var nav struct {
		Data struct {
			WbiImg struct {
				ImgURL string `json:"img_url"`
				SubURL string `json:"sub_url"`
			} `json:"wbi_img"`
		} `json:"data"`
	}
	if err := get(ctx, biliNavURL, &nav); err != nil {
		return "", err
	}
	img := wbiKeyFromURL(nav.Data.WbiImg.ImgURL)
	sub := wbiKeyFromURL(nav.Data.WbiImg.SubURL)
	if img == "" || sub == "" {
		return "", fmt.Errorf("没取到 B 站 WBI 密钥")
	}
	raw := img + sub
	var b strings.Builder
	for _, idx := range wbiMixinTab {
		if idx < len(raw) {
			b.WriteByte(raw[idx])
		}
	}
	key := b.String()
	if len(key) < 32 {
		return "", fmt.Errorf("B 站 WBI 密钥长度不对")
	}
	return key[:32], nil
}

var wbiMixinTab = []int{
	46, 47, 18, 2, 53, 8, 23, 32, 15, 50, 10, 31, 58, 3, 45, 35,
	27, 43, 5, 49, 33, 9, 42, 19, 29, 28, 14, 39, 12, 38, 41, 13,
	37, 48, 7, 16, 24, 55, 40, 61, 26, 17, 0, 1, 60, 51, 30, 4,
	22, 25, 54, 21, 56, 59, 6, 63, 57, 62, 11, 36, 20, 34, 44, 52,
}

func wbiKeyFromURL(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Path == "" {
		return ""
	}
	return strings.TrimSuffix(path.Base(u.Path), path.Ext(u.Path))
}

// wbiSign 按 B 站规则把参数排序、url 编码后拼上 wts，再和 mixin key 一起 md5。
func wbiSign(mixin string, params map[string]string) string {
	params["wts"] = strconv.FormatInt(time.Now().Unix(), 10)
	keys := make([]string, 0, len(params))
	for k := range params {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+"="+escapeWBI(params[k]))
	}
	query := strings.Join(parts, "&")
	sum := md5.Sum([]byte(query + mixin))
	return query + "&w_rid=" + hex.EncodeToString(sum[:])
}

// escapeWBI B 站签名用 %20 表示空格，Go 的 QueryEscape 会给 +，需要换掉。
func escapeWBI(s string) string {
	return strings.ReplaceAll(url.QueryEscape(s), "+", "%20")
}

func (c *MusicClient) fetchJSON(ctx context.Context, u, referer string, dst any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", biliUA)
	req.Header.Set("Referer", referer)
	req.Header.Set("Accept", "application/json, text/plain, */*")
	resp, err := c.hc.Do(req)
	if err != nil {
		return fmt.Errorf("请求失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("请求失败: HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	if err := json.Unmarshal(body, dst); err != nil {
		return fmt.Errorf("解析响应失败: %w", err)
	}
	return nil
}

type neCommentJSON struct {
	LikedCount int64  `json:"likedCount"`
	Content    string `json:"content"`
	User       struct {
		Nickname string `json:"nickname"`
	} `json:"user"`
}

// cleanLyrics 去掉 [00:00.000] 时间轴、制作人员信息和空行，只留能当歌词读的内容。
func cleanLyrics(raw string, maxLines int) []string {
	var out []string
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(lrcTagRe.ReplaceAllString(line, ""))
		if line == "" || isLyricMeta(line) {
			continue
		}
		line = truncateRunes(line, 60)
		out = append(out, line)
		if len(out) >= maxLines {
			break
		}
	}
	return out
}

var lyricMetaPrefixes = []string{
	"作词", "作曲", "编曲", "制作人", "混音", "母带", "吉他", "贝斯", "鼓", "和声",
	"录音", "监制", "出品", "监制", "OP", "SP", "词：", "曲：", "编曲：", "制作：",
}

func isLyricMeta(line string) bool {
	low := strings.ToLower(strings.TrimSpace(line))
	for _, p := range lyricMetaPrefixes {
		if strings.HasPrefix(low, strings.ToLower(p)) {
			return true
		}
	}
	return strings.Contains(line, "纯音乐") && strings.Contains(line, "请欣赏")
}

// usefulMusicComment 过滤"求""我我我""滴"这类刷屏，只留能读出情绪的评论。
func usefulMusicComment(text string) bool {
	runes := []rune(strings.TrimSpace(text))
	if len(runes) < 4 {
		return false
	}
	same := true
	for i := 1; i < len(runes); i++ {
		if runes[i] != runes[0] {
			same = false
			break
		}
	}
	return !same
}

// ListenMusic 手动听歌：可以重复听同一首（供 WebUI 验证）。
func (w *Watcher) ListenMusic(ctx context.Context, input string, random bool) (*MusicResult, error) {
	return w.listenMusic(ctx, input, random, false)
}

// ListenMusicAuto 自主听歌：同一首歌 8 小时内不重复。
func (w *Watcher) ListenMusicAuto(ctx context.Context, input string, random bool) (*MusicResult, error) {
	return w.listenMusic(ctx, input, random, true)
}

func (w *Watcher) listenMusic(ctx context.Context, input string, random, dedupe bool) (*MusicResult, error) {
	if !w.Enabled() {
		return nil, ErrDisabled
	}
	if w.music == nil {
		return nil, fmt.Errorf("听歌还没有初始化")
	}

	w.mu.Lock()
	if w.busy {
		w.mu.Unlock()
		return nil, ErrBusy
	}
	w.busy = true
	w.mu.Unlock()
	defer func() {
		w.mu.Lock()
		w.busy = false
		w.mu.Unlock()
	}()

	start := time.Now()
	song, err := w.pickSong(ctx, input, random, dedupe)
	if err != nil && dedupe && !errors.Is(err, ErrAlreadyListened) {
		// 自主听歌时按关键词没搜到（"没搜到这首歌"）：改听热歌榜里的一首，
		// 比连着两次失败、什么都不听更合理（10-30 18:06/18:36 连撞两次）。
		if fallback, ferr := w.pickSong(ctx, "", true, dedupe); ferr == nil {
			logger.Sugar.Infow("[心灵] 想听的歌没搜到，改听热歌榜",
				"input", cleanText(input, 40), "picked", musicTitle(*fallback))
			song, err = fallback, nil
		}
	}
	if err != nil {
		if errors.Is(err, ErrAlreadyListened) {
			return nil, err
		}
		_ = w.store.FailActivity(err.Error())
		_, _ = w.insertAct(Act{
			Activity: "music", Target: input, OK: false,
			Error: err.Error(), DurationMS: time.Since(start).Milliseconds(),
		})
		return nil, err
	}

	title := musicTitle(*song)
	if err := w.store.BeginActivity("music", title, 0); err != nil {
		return nil, err
	}
	w.addThought("activity_start", fmt.Sprintf("听会儿《%s》。", title))

	lyrics, _ := w.music.Lyrics(ctx, song.ID, 40)
	hot, _ := w.music.HotComments(ctx, song.ID, 8)

	var bili *VideoInfo
	var biliComments []Comment
	if bv, berr := w.music.SearchBili(ctx, song.Name+" "+song.Artist); berr == nil {
		if info, verr := w.client.View(ctx, bv); verr == nil {
			bili = info
			biliComments, _ = w.client.Comments(ctx, info.AID, 8)
		}
	}

	sites := []string{"网易云音乐"}
	if bili != nil {
		sites = append(sites, "B 站")
	}

	sum, tokens, sumErr := w.summarizeMusic(ctx, *song, lyrics, hot, bili, biliComments)
	if sum == nil {
		sum = fallbackMusicSummary(*song, lyrics)
	}
	if sumErr != nil {
		logger.Sugar.Warnw("[心灵] 听歌总结失败，使用回退文案", "song", title, "error", sumErr)
	}

	_ = w.store.FinishActivity("music", title, sum.Summary, sum.Feeling)
	w.applyMusicSatisfaction()
	note := strings.TrimSpace(sum.Feeling)
	if note == "" {
		note = cleanText(sum.Summary, 40)
	}
	w.addThought("activity_done", fmt.Sprintf("《%s》听完了，%s", title, note))

	duration := time.Since(start).Milliseconds()
	result := &MusicResult{
		Song:         *song,
		Sites:        sites,
		Lyrics:       lyrics,
		Comments:     hot,
		BiliVideo:    bili,
		BiliComments: biliComments,
		Summary:      *sum,
		Tokens:       tokens,
		DurationMS:   duration,
		FinishedAt:   nowUnix(),
	}
	payload, _ := json.Marshal(map[string]any{
		"title":          title,
		"url":            song.URL,
		"summary":        sum.Summary,
		"key_points":     sum.KeyPoints,
		"feeling":        sum.Feeling,
		"song":           song,
		"sites":          sites,
		"lyrics_excerpt": firstLines(lyrics, 10),
		"bili_url":       biliURL(bili),
	})
	actID, _ := w.insertAct(Act{
		Activity:   "music",
		Target:     fmt.Sprintf("ne:%d", song.ID),
		Title:      title,
		Result:     string(payload),
		Note:       sum.Feeling,
		OK:         sumErr == nil,
		Tokens:     tokens,
		DurationMS: duration,
		Error:      errString(sumErr),
	})
	if sumErr == nil {
		go storeActivityEpisode("music", title, sum.Summary, sum.Feeling, time.Now(), activityRef(actID))
	}
	return result, nil
}

func (w *Watcher) pickSong(ctx context.Context, input string, random, dedupe bool) (*Song, error) {
	input = strings.TrimSpace(input)
	if id, ok := parseSongID(input); ok {
		song, err := w.music.Detail(ctx, id)
		if err != nil {
			return nil, err
		}
		if dedupe && w.listenedRecently(song.ID) {
			return nil, ErrAlreadyListened
		}
		return song, nil
	}

	if random || input == "" {
		songs, err := w.music.HotSongs(ctx, 30)
		if err != nil {
			return nil, err
		}
		cands := make([]Song, 0, len(songs))
		for _, s := range songs {
			if dedupe && w.listenedRecently(s.ID) {
				continue
			}
			cands = append(cands, s)
		}
		if len(cands) == 0 {
			return nil, ErrAlreadyListened
		}
		pick := cands[rand.Intn(len(cands))]
		return &pick, nil
	}

	songs, err := w.music.Search(ctx, input)
	if err != nil {
		return nil, err
	}
	cands := make([]Song, 0, len(songs))
	for _, s := range songs {
		if dedupe && w.listenedRecently(s.ID) {
			continue
		}
		cands = append(cands, s)
	}
	if len(cands) == 0 {
		return nil, ErrAlreadyListened
	}
	if best := pickBestSong(cands, input); best != nil {
		return best, nil
	}
	return nil, fmt.Errorf("没搜到合适的歌")
}

// pickBestSong 在搜索结果里挑更像"用户想听的那首"的：歌名完全匹配优先，
// 歌手出现在关键词里加分，翻唱/伴奏/纯音乐这类版本减分。
func pickBestSong(songs []Song, keyword string) *Song {
	keyword = strings.TrimSpace(keyword)
	if len(songs) == 0 {
		return nil
	}
	lowKeyword := strings.ToLower(keyword)
	normKeyword := normalizeSongName(keyword)
	best, bestScore := -1, -1000
	for i := range songs {
		score := 0
		name := strings.ToLower(strings.TrimSpace(songs[i].Name))
		if name != "" && (name == lowKeyword || normalizeSongName(name) == normKeyword) {
			score += 3
		} else if name != "" && (strings.Contains(lowKeyword, name) || strings.Contains(name, lowKeyword)) {
			score += 1
		}
		artist := strings.ToLower(strings.TrimSpace(songs[i].Artist))
		if artist != "" && strings.Contains(lowKeyword, artist) {
			score += 2
		}
		if isCoverishSongName(name) {
			score -= 2
		}
		if score > bestScore {
			best, bestScore = i, score
		}
	}
	if best < 0 {
		return nil
	}
	return &songs[best]
}

func normalizeSongName(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	return strings.Join(strings.Fields(s), "")
}

func isCoverishSongName(lowName string) bool {
	for _, w := range []string{"版", "翻唱", "cover", "伴奏", "纯音乐", "钢琴曲", "remix"} {
		if strings.Contains(lowName, w) {
			return true
		}
	}
	return false
}

// listenedRecently 这首歌在去重窗口内是否已经听过（成功记录才算）。
func (w *Watcher) listenedRecently(id int64) bool {
	if id <= 0 {
		return false
	}
	n, err := w.store.CountActs("music", fmt.Sprintf("ne:%d", id), time.Now().Add(-musicDedupWindow).Unix())
	return err == nil && n > 0
}

func parseSongID(input string) (int64, bool) {
	input = strings.TrimSpace(input)
	if m := songIDInURLRe.FindStringSubmatch(input); len(m) == 2 {
		var id int64
		if _, err := fmt.Sscanf(m[1], "%d", &id); err == nil && id > 0 {
			return id, true
		}
	}
	// 纯数字也当作歌曲 id，方便手动测试。
	if input != "" && !strings.ContainsAny(input, " \t/") {
		allDigits := true
		for _, r := range input {
			if r < '0' || r > '9' {
				allDigits = false
				break
			}
		}
		if allDigits {
			var id int64
			if _, err := fmt.Sscanf(input, "%d", &id); err == nil && id > 0 {
				return id, true
			}
		}
	}
	return 0, false
}

// neteaseOuterAudioURL 网易云公开外链（不需要登录）。部分版权/会员歌会返回 404，
// 失败时由调用方退回 B 站音频或纯文字总结。
func neteaseOuterAudioURL(id int64) string {
	if id <= 0 {
		return ""
	}
	return fmt.Sprintf("https://music.163.com/song/media/outer/url?id=%d.mp3", id)
}

func musicTitle(s Song) string {
	name := strings.TrimSpace(s.Name)
	if name == "" {
		name = "一首歌"
	}
	if artist := strings.TrimSpace(s.Artist); artist != "" {
		return cleanText(name+" - "+artist, 80)
	}
	return cleanText(name, 80)
}

func firstLines(lines []string, n int) []string {
	if n <= 0 || len(lines) <= n {
		return lines
	}
	return lines[:n]
}

func biliURL(info *VideoInfo) string {
	if info == nil {
		return ""
	}
	return info.URL
}
