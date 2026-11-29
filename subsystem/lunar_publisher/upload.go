package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

const giteeAPIBase = "https://gitee.com/api/v5"

type GiteeAsset struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	Size int64  `json:"size"`
	URL  string `json:"browser_download_url"`
}

type GiteeRelease struct {
	ID        int64        `json:"id"`
	TagName   string       `json:"tag_name"`
	Name      string       `json:"name"`
	Body      string       `json:"body"`
	CreatedAt string       `json:"created_at"`
	Assets    []GiteeAsset `json:"assets"`
}

type GiteeRepo struct {
	DefaultBranch string `json:"default_branch"`
	Permission    *struct {
		Push  bool `json:"push"`
		Admin bool `json:"admin"`
	} `json:"permission"`
}

var giteeHTTP = &http.Client{Timeout: 60 * time.Second}

func repoLabel(cfg *PublisherConfig) string {
	return cfg.Repo.Owner + "/" + cfg.Repo.Repo
}

func giteeURL(path string, cfg *PublisherConfig) string {
	u := giteeAPIBase + path
	if cfg.Repo.Token != "" {
		u += "?access_token=" + url.QueryEscape(cfg.Repo.Token)
	}
	return u
}

func giteeGet(path string, cfg *PublisherConfig, out any) error {
	resp, err := giteeHTTP.Get(giteeURL(path, cfg))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, truncateText(string(body), 300))
	}
	if out != nil {
		if err := json.Unmarshal(body, out); err != nil {
			return fmt.Errorf("解析响应失败: %w", err)
		}
	}
	return nil
}

func preflightToken(cfg *PublisherConfig) (*GiteeRepo, error) {
	if cfg.Repo.Owner == "" || cfg.Repo.Repo == "" || cfg.Repo.Token == "" {
		return nil, fmt.Errorf("未配置 repo.owner/repo/token")
	}
	var repo GiteeRepo
	if err := giteeGet(fmt.Sprintf("/repos/%s/%s", cfg.Repo.Owner, cfg.Repo.Repo), cfg, &repo); err != nil {
		return nil, fmt.Errorf("令牌预检失败: %w", err)
	}
	if repo.Permission != nil && !repo.Permission.Push && !repo.Permission.Admin {
		return nil, fmt.Errorf("令牌对 %s 没有推送权限", repoLabel(cfg))
	}
	return &repo, nil
}

func listChannelReleases(cfg *PublisherConfig) ([]GiteeRelease, error) {
	re, err := regexp.Compile(cfg.channel().TagRegex)
	if err != nil {
		return nil, fmt.Errorf("tag_regex 无效: %w", err)
	}
	var out []GiteeRelease
	for page := 1; page <= 5; page++ {
		var pageRels []GiteeRelease
		path := fmt.Sprintf("/repos/%s/%s/releases?per_page=100&page=%d", cfg.Repo.Owner, cfg.Repo.Repo, page)
		if err := giteeGet(path, cfg, &pageRels); err != nil {
			return nil, err
		}
		if len(pageRels) == 0 {
			break
		}
		for _, r := range pageRels {
			if re.MatchString(r.TagName) {
				out = append(out, r)
			}
		}
	}
	return out, nil
}

func usedQuotaBytes(cfg *PublisherConfig) (int64, error) {
	rels, err := listAllReleases(cfg)
	if err != nil {
		return 0, err
	}
	var total int64
	for _, r := range rels {
		for _, a := range r.Assets {
			total += a.Size
		}
	}
	return total, nil
}

func listAllReleases(cfg *PublisherConfig) ([]GiteeRelease, error) {
	var out []GiteeRelease
	for page := 1; page <= 5; page++ {
		var pageRels []GiteeRelease
		path := fmt.Sprintf("/repos/%s/%s/releases?per_page=100&page=%d", cfg.Repo.Owner, cfg.Repo.Repo, page)
		if err := giteeGet(path, cfg, &pageRels); err != nil {
			return nil, err
		}
		if len(pageRels) == 0 {
			break
		}
		out = append(out, pageRels...)
	}
	return out, nil
}

func ensureRelease(ctx context.Context, cfg *PublisherConfig, version, body string) (int64, error) {
	var existing GiteeRelease
	err := giteeGet(fmt.Sprintf("/repos/%s/%s/releases/tags/%s", cfg.Repo.Owner, cfg.Repo.Repo, url.PathEscape(version)), cfg, &existing)
	if err == nil && existing.ID > 0 {
		re, _ := regexp.Compile(cfg.channel().TagRegex)
		if re != nil && !re.MatchString(existing.TagName) {
			return 0, fmt.Errorf("tag %s 已被其他通道的发布占用", version)
		}
		logf("[INFO] 复用 Release %s（ID=%d）", version, existing.ID)
		if body != "" && existing.Body != body {
			payload, _ := json.Marshal(map[string]any{"access_token": cfg.Repo.Token, "body": body, "name": "星月智能 " + version})
			if err := giteeSend(ctx, http.MethodPatch, fmt.Sprintf("/repos/%s/%s/releases/%d", cfg.Repo.Owner, cfg.Repo.Repo, existing.ID), payload, nil); err != nil {
				logf("[WARN] 更新发行说明失败: %v", err)
			}
		}
		return existing.ID, nil
	}
	target := strings.TrimSpace(cfg.Repo.Branch)
	if target == "" {
		target = "main"
	}
	payload, _ := json.Marshal(map[string]any{
		"access_token":     cfg.Repo.Token,
		"tag_name":         version,
		"target_commitish": target,
		"name":             "星月智能 " + version,
		"body":             body,
	})
	var created GiteeRelease
	if err := giteeSend(ctx, http.MethodPost, fmt.Sprintf("/repos/%s/%s/releases", cfg.Repo.Owner, cfg.Repo.Repo), payload, &created); err != nil {
		return 0, err
	}
	if created.ID == 0 {
		return 0, fmt.Errorf("Release 创建响应缺少 ID")
	}
	logf("[INFO] 创建 Release %s（ID=%d）", version, created.ID)
	return created.ID, nil
}

func giteeSend(ctx context.Context, method, path string, payload []byte, out any) error {
	req, err := http.NewRequestWithContext(ctx, method, giteeAPIBase+path, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := (&http.Client{Timeout: 60 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusNoContent {
		return fmt.Errorf("Gitee HTTP %d (%s %s): %s", resp.StatusCode, method, path, truncateText(string(body), 500))
	}
	if out != nil && len(body) > 0 {
		if err := json.Unmarshal(body, out); err != nil {
			return fmt.Errorf("解析响应失败: %w", err)
		}
	}
	return nil
}

// uploadPackage 上传一个包到对应 tag 的 Release，并更新 release.json。
func uploadPackage(ctx context.Context, root string, cfg *PublisherConfig, result *BuildResult, body string, report func(Progress)) (*UploadResult, error) {
	if report == nil {
		report = func(Progress) {}
	}
	if _, err := preflightToken(cfg); err != nil {
		return nil, err
	}
	used, err := usedQuotaBytes(cfg)
	if err != nil {
		logf("[WARN] 读取已用配额失败（继续按本地估算）: %v", err)
	}
	newBytes := int64(0)
	for _, v := range result.Volumes {
		newBytes += v.Size
	}
	if cfg.Storage.QuotaMB > 0 && used+newBytes > int64(cfg.Storage.QuotaMB)*1024*1024 {
		return nil, fmt.Errorf("Gitee 附件配额不足：已用 %s，本次 %s，上限 %d MB；请清理旧发布或改为本地交付",
			humanBytes(used), humanBytes(newBytes), cfg.Storage.QuotaMB)
	}
	logf("[INFO] 上传预检通过：%s · 已用 %s · 本次 %s", repoLabel(cfg), humanBytes(used), humanBytes(newBytes))

	releaseID, err := ensureRelease(ctx, cfg, result.Version, body)
	if err != nil {
		return nil, err
	}
	outDir := filepath.Join(root, filepath.FromSlash(result.OutputDir))
	prefix := assetPrefix(result.Kind, result.Version)
	manifestLocal := filepath.Join(root, filepath.FromSlash(result.ManifestPath))

	existing := releaseAssets(cfg, releaseID)
	names := map[string]bool{prefix + ".manifest.json": true}
	for _, v := range result.Volumes {
		names[v.Name] = true
	}
	for _, a := range existing {
		if names[a.Name] {
			if err := deleteAsset(ctx, cfg, releaseID, a.ID); err != nil {
				logf("[WARN] 删除旧附件 %s 失败: %v", a.Name, err)
			}
		}
	}

	totalBytes := newBytes
	var sent int64
	for i, v := range result.Volumes {
		path := filepath.Join(outDir, v.Name)
		report(Progress{Phase: "upload", Item: i, Total: len(result.Volumes), Percent: percent64(sent, totalBytes), Message: v.Name, ItemSize: v.Size})
		if err := uploadAsset(ctx, cfg, releaseID, path, func(done, total int64) {
			report(Progress{Phase: "upload", Item: i, Total: len(result.Volumes), Percent: percent64(sent+done, totalBytes), Message: v.Name, ItemSize: v.Size, Detail: humanBytes(done) + " / " + humanBytes(v.Size)})
		}); err != nil {
			return nil, fmt.Errorf("上传 %s 失败: %w", v.Name, err)
		}
		sent += v.Size
	}
	report(Progress{Phase: "upload", Percent: 100, Message: "上传包清单"})
	if err := uploadAsset(ctx, cfg, releaseID, manifestLocal, nil); err != nil {
		return nil, fmt.Errorf("上传清单失败: %w", err)
	}

	index, err := loadReleaseIndexFromGitee(ctx, cfg, releaseID)
	if err != nil {
		index = &ReleaseIndex{Schema: 2, Channel: result.Channel, Version: result.Version}
	}
	index.Schema = 2
	index.Channel = result.Channel
	index.Version = result.Version
	index.AppVersion = result.AppVersion
	index.PublishedAt = time.Now().Format(time.RFC3339)
	pkg := PackageInfo{
		Kind:               result.Kind,
		Storage:            "gitee",
		DownloadBase:       "",
		AssetPrefix:        prefix,
		ManifestAsset:      prefix + ".manifest.json",
		Volumes:            result.Volumes,
		Bytes:              result.Bytes,
		Files:              result.Files,
		BaseVersion:        result.BaseVersion,
		Scope:              result.Scope,
		RequiresAppVersion: result.AppVersion,
	}
	replaced := false
	for i := range index.Packages {
		if index.Packages[i].Kind == result.Kind {
			index.Packages[i] = pkg
			replaced = true
			break
		}
	}
	if !replaced {
		index.Packages = append(index.Packages, pkg)
	}
	sort.Slice(index.Packages, func(i, j int) bool { return index.Packages[i].Kind < index.Packages[j].Kind })

	localIndex := filepath.Join(outDir, "release.json")
	if err := writeJSONAtomic(localIndex, index); err != nil {
		return nil, err
	}
	for _, a := range releaseAssets(cfg, releaseID) {
		if a.Name == "release.json" {
			_ = deleteAsset(ctx, cfg, releaseID, a.ID)
		}
	}
	if err := uploadAsset(ctx, cfg, releaseID, localIndex, nil); err != nil {
		return nil, fmt.Errorf("上传 release.json 失败: %w", err)
	}

	report(Progress{Phase: "upload", Percent: 100, Message: "上传完成"})
	return &UploadResult{
		ReleaseID:  releaseID,
		ReleaseURL: fmt.Sprintf("https://gitee.com/%s/%s/releases/tag/%s", cfg.Repo.Owner, cfg.Repo.Repo, url.PathEscape(result.Version)),
		Uploaded:   true,
		Bytes:      totalBytes,
	}, nil
}

func releaseAssets(cfg *PublisherConfig, releaseID int64) []GiteeAsset {
	var rel GiteeRelease
	if err := giteeGet(fmt.Sprintf("/repos/%s/%s/releases/%d", cfg.Repo.Owner, cfg.Repo.Repo, releaseID), cfg, &rel); err != nil {
		logf("[WARN] 读取 Release 附件失败: %v", err)
		return nil
	}
	return rel.Assets
}

func deleteAsset(ctx context.Context, cfg *PublisherConfig, releaseID, assetID int64) error {
	path := fmt.Sprintf("/repos/%s/%s/releases/%d/attach_files/%d?access_token=%s",
		cfg.Repo.Owner, cfg.Repo.Repo, releaseID, assetID, url.QueryEscape(cfg.Repo.Token))
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, giteeAPIBase+path, nil)
	if err != nil {
		return err
	}
	resp, err := giteeHTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusOK {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, truncateText(string(data), 200))
	}
	return nil
}

func loadReleaseIndexFromGitee(ctx context.Context, cfg *PublisherConfig, releaseID int64) (*ReleaseIndex, error) {
	for _, a := range releaseAssets(cfg, releaseID) {
		if a.Name != "release.json" {
			continue
		}
		u := a.URL
		if cfg.Repo.Token != "" {
			u += "?access_token=" + url.QueryEscape(cfg.Repo.Token)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return nil, err
		}
		resp, err := giteeHTTP.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
		var idx ReleaseIndex
		if err := json.Unmarshal(body, &idx); err != nil {
			return nil, err
		}
		return &idx, nil
	}
	return nil, fmt.Errorf("release.json 不存在")
}

func uploadAsset(ctx context.Context, cfg *PublisherConfig, releaseID int64, filePath string, onProgress func(done, total int64)) error {
	f, err := os.Open(filePath)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)
	defer pr.Close()
	go func() {
		part, err := mw.CreateFormFile("file", filepath.Base(filePath))
		if err == nil {
			_, err = io.Copy(part, &progressReader{r: f, total: info.Size(), onProgress: onProgress})
		}
		if cerr := mw.Close(); err == nil {
			err = cerr
		}
		pw.CloseWithError(err)
	}()
	u := fmt.Sprintf("%s/repos/%s/%s/releases/%d/attach_files?access_token=%s",
		giteeAPIBase, cfg.Repo.Owner, cfg.Repo.Repo, releaseID, url.QueryEscape(cfg.Repo.Token))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, pr)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Accept", "application/json")
	resp, err := (&http.Client{Timeout: 30 * time.Minute}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		switch resp.StatusCode {
		case http.StatusRequestEntityTooLarge:
			return fmt.Errorf("HTTP 413：附件超过 Gitee 单文件上限（%s）", humanBytes(info.Size()))
		case http.StatusUnauthorized, http.StatusForbidden:
			return fmt.Errorf("HTTP %d：令牌无效或无写权限", resp.StatusCode)
		}
		return fmt.Errorf("HTTP %d：%s", resp.StatusCode, truncateText(string(data), 300))
	}
	return nil
}

type progressReader struct {
	r          io.Reader
	total      int64
	sent       int64
	last       time.Time
	onProgress func(done, total int64)
}

func (p *progressReader) Read(buf []byte) (int, error) {
	n, err := p.r.Read(buf)
	if n > 0 {
		p.sent += int64(n)
		if p.onProgress != nil && time.Since(p.last) > 200*time.Millisecond {
			p.last = time.Now()
			p.onProgress(p.sent, p.total)
		}
	}
	return n, err
}

func joinNames(vols []Volume) string {
	var names []string
	for _, v := range vols {
		names = append(names, v.Name)
	}
	return strings.Join(names, "、")
}
