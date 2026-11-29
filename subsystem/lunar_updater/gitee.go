package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

var apiHTTP = &http.Client{Timeout: 60 * time.Second}

type giteeRelease struct {
	ID        int64  `json:"id"`
	TagName   string `json:"tag_name"`
	Name      string `json:"name"`
	Body      string `json:"body"`
	CreatedAt string `json:"created_at"`
	Assets    []struct {
		Name               string `json:"name"`
		BrowserDownloadURL string `json:"browser_download_url"`
		Size               int64  `json:"size"`
	} `json:"assets"`
}

type releaseCache struct {
	Channel   string           `json:"channel"`
	FetchedAt string           `json:"fetched_at"`
	Releases  []*UpdateRelease `json:"releases"`
}

func withAccessToken(raw, token string) string {
	if token == "" || raw == "" {
		return raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	q := u.Query()
	if q.Get("access_token") == "" {
		q.Set("access_token", token)
		u.RawQuery = q.Encode()
	}
	return u.String()
}

func apiBase(cfg *ReleaseConfig) string {
	return "https://gitee.com/api/v5/repos/" + url.PathEscape(cfg.GiteeOwner) + "/" + url.PathEscape(cfg.GiteeRepo)
}

func fetchReleases(ctx context.Context, cfg *ReleaseConfig, ch *ChannelConfig) ([]*UpdateRelease, error) {
	if cfg.GiteeOwner == "" || cfg.GiteeRepo == "" {
		return nil, fmt.Errorf("未配置 Gitee 仓库 owner/repo")
	}
	re, err := regexp.Compile(ch.TagRegex)
	if err != nil {
		return nil, fmt.Errorf("通道 %s 的 tag_regex 无效: %w", ch.ID, err)
	}
	var out []*UpdateRelease
	for page := 1; page <= 5; page++ {
		endpoint := fmt.Sprintf("%s/releases?per_page=100&page=%d", apiBase(cfg), page)
		if cfg.GiteeToken != "" {
			endpoint += "&access_token=" + url.QueryEscape(cfg.GiteeToken)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return nil, err
		}
		resp, err := apiHTTP.Do(req)
		if err != nil {
			return nil, fmt.Errorf("读取发布列表失败: %w", err)
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("读取发布列表失败: HTTP %d %s", resp.StatusCode, truncateText(string(body), 300))
		}
		var pageReleases []giteeRelease
		if err := json.Unmarshal(body, &pageReleases); err != nil {
			return nil, fmt.Errorf("解析发布列表失败: %w", err)
		}
		if len(pageReleases) == 0 {
			break
		}
		for _, gr := range pageReleases {
			if !re.MatchString(gr.TagName) {
				continue
			}
			rel := &UpdateRelease{ID: gr.ID, Tag: gr.TagName, Name: gr.Name, Body: gr.Body, CreatedAt: parseTime(gr.CreatedAt)}
			for _, a := range gr.Assets {
				rel.Assets = append(rel.Assets, ReleaseAsset{Name: a.Name, Size: a.Size, URL: a.BrowserDownloadURL})
			}
			out = append(out, rel)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return CompareTagNatural(out[i].Tag, out[j].Tag) > 0 })
	if len(out) > 30 {
		out = out[:30]
	}
	for _, rel := range out {
		if err := loadReleaseIndex(ctx, cfg, rel); err != nil {
			rel.Valid = false
			rel.Problem = err.Error()
			logf("[WARN] 发布 %s 索引不可用: %v", rel.Tag, err)
			continue
		}
		rel.Valid = true
	}
	return out, nil
}

func loadReleaseIndex(ctx context.Context, cfg *ReleaseConfig, rel *UpdateRelease) error {
	asset := findAsset(rel.Assets, "release.json")
	if asset == nil {
		return fmt.Errorf("缺少 release.json（发布可能未完成）")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, withAccessToken(asset.URL, cfg.GiteeToken), nil)
	if err != nil {
		return err
	}
	resp, err := apiHTTP.Do(req)
	if err != nil {
		return fmt.Errorf("读取 release.json 失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("读取 release.json 失败: HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return err
	}
	var idx ReleaseIndex
	if err := json.Unmarshal(body, &idx); err != nil {
		return fmt.Errorf("解析 release.json 失败: %w", err)
	}
	if idx.Schema != 2 {
		return fmt.Errorf("不支持的 release.json schema: %d", idx.Schema)
	}
	if idx.Channel != "" && cfg.effectiveChannel() != nil && idx.Channel != cfg.effectiveChannel().ID {
		return fmt.Errorf("发布通道 %s 与当前通道 %s 不一致", idx.Channel, cfg.effectiveChannel().ID)
	}
	rel.Index = &idx
	return nil
}

func findAsset(assets []ReleaseAsset, name string) *ReleaseAsset {
	for i := range assets {
		if strings.EqualFold(assets[i].Name, name) {
			return &assets[i]
		}
	}
	return nil
}

func parseTime(s string) time.Time {
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05+08:00", "2006-01-02 15:04:05"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t
		}
	}
	return time.Time{}
}

func cachePath(root, channel string) string {
	return filepath.Join(updateRoot(root), "cache", "releases", channel+".json")
}

func saveReleaseCache(root, channel string, releases []*UpdateRelease) {
	c := releaseCache{Channel: channel, FetchedAt: time.Now().Format(time.RFC3339), Releases: releases}
	if err := writeJSONAtomic(cachePath(root, channel), c); err != nil {
		logf("[WARN] 写入发布缓存失败: %v", err)
	}
}

func loadReleaseCache(root, channel string) ([]*UpdateRelease, time.Time, error) {
	var c releaseCache
	if err := readJSONFile(cachePath(root, channel), &c); err != nil {
		return nil, time.Time{}, err
	}
	return c.Releases, parseTime(c.FetchedAt), nil
}

func releaseURL(cfg *ReleaseConfig) string {
	return fmt.Sprintf("https://gitee.com/%s/%s/releases/download", cfg.GiteeOwner, cfg.GiteeRepo) + "/%s"
}

func ensureCacheDir(root, channel string) error {
	return os.MkdirAll(filepath.Dir(cachePath(root, channel)), 0o755)
}
