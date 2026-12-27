package main

// ==== 云端模型文件元数据 ====
//
// 模型库链接表是内嵌离线基线；运行时会向 ModelScope / HF 镜像查询当前文件
// 列表，用云端最新的大小与 SHA-256 覆盖基线。状态判定统一以「本地哈希 ==
// 云端哈希」为准：相同即已就绪，不同即标记为可升级；下载时也允许远端文件
// 相对内嵌链接表已更新，不再因大小不一致而阻断下载。

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

type remoteFileMeta struct {
	Size   int64
	SHA256 string
}

type repoSourceKey struct {
	Host     string
	Repo     string
	Revision string
}

var cloudMetaHTTP = &http.Client{Timeout: 10 * time.Second}

func parseRepoFileURL(raw string) (repoSourceKey, string, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return repoSourceKey{}, "", false
	}
	host := strings.ToLower(u.Host)
	var rest string
	if strings.Contains(host, "modelscope.cn") {
		rest = strings.TrimPrefix(u.Path, "/models/")
	} else if strings.Contains(host, "hf-mirror.com") || strings.Contains(host, "huggingface.co") {
		rest = strings.TrimPrefix(u.Path, "/")
	} else {
		return repoSourceKey{}, "", false
	}
	parts := strings.SplitN(rest, "/resolve/", 2)
	if len(parts) != 2 || parts[0] == "" {
		return repoSourceKey{}, "", false
	}
	repo := parts[0]
	tail := parts[1]
	cut := strings.Index(tail, "/")
	if cut <= 0 || cut == len(tail)-1 {
		return repoSourceKey{}, "", false
	}
	revision := tail[:cut]
	remotePath := tail[cut+1:]
	host = u.Host
	return repoSourceKey{Host: host, Repo: repo, Revision: revision}, remotePath, true
}

func fetchRepoFiles(ctx context.Context, key repoSourceKey) (map[string]remoteFileMeta, error) {
	hostLower := strings.ToLower(key.Host)
	reqURL := ""
	if strings.Contains(hostLower, "modelscope.cn") {
		q := url.Values{}
		q.Set("Revision", key.Revision)
		q.Set("Recursive", "true")
		reqURL = fmt.Sprintf("https://%s/api/v1/models/%s/repo/files?%s", key.Host, key.Repo, q.Encode())
	} else {
		ref := key.Revision
		if ref == "" {
			ref = "main"
		}
		// HF 接口路径按仓库、分支查询；文件路径与列表中的 rfilename 对应。
		reqURL = fmt.Sprintf("https://%s/api/models/%s/revision/%s?blobs=true", key.Host, key.Repo, url.PathEscape(ref))
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "LunarVersionManager/2")
	resp, err := cloudMetaHTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("HTTP %d %s", resp.StatusCode, truncateText(string(body), 120))
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return nil, err
	}
	out := map[string]remoteFileMeta{}
	if strings.Contains(hostLower, "modelscope.cn") {
		var doc struct {
			Data struct {
				Files []struct {
					Path   string `json:"Path"`
					Type   string `json:"Type"`
					Size   int64  `json:"Size"`
					Sha256 string `json:"Sha256"`
				} `json:"Files"`
			} `json:"Data"`
		}
		if err := json.Unmarshal(body, &doc); err != nil {
			return nil, err
		}
		for _, f := range doc.Data.Files {
			if f.Type != "blob" || f.Sha256 == "" {
				continue
			}
			out[f.Path] = remoteFileMeta{Size: f.Size, SHA256: strings.ToLower(f.Sha256)}
		}
		return out, nil
	}
	var doc struct {
		Siblings []struct {
			Rfilename string `json:"rfilename"`
			Size      int64  `json:"size"`
			LFS       *struct {
				SHA256 string `json:"sha256"`
				Size   int64  `json:"size"`
			} `json:"lfs"`
		} `json:"siblings"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil, err
	}
	for _, f := range doc.Siblings {
		if f.LFS == nil || f.LFS.SHA256 == "" {
			continue
		}
		size := f.LFS.Size
		if size <= 0 {
			size = f.Size
		}
		out[f.Rfilename] = remoteFileMeta{Size: size, SHA256: strings.ToLower(f.LFS.SHA256)}
	}
	return out, nil
}

// fetchCloudMetaForURLs 查询一组下载地址对应的云端元数据，返回 URL → 元数据。
// 任一仓库查询失败只跳过该仓库，调用方回落到内嵌链接表。
func fetchCloudMetaForURLs(ctx context.Context, urls []string) map[string]remoteFileMeta {
	type ref struct {
		url  string
		key  repoSourceKey
		path string
	}
	refs := make([]ref, 0, len(urls))
	groups := map[repoSourceKey][]ref{}
	for _, raw := range urls {
		key, remotePath, ok := parseRepoFileURL(raw)
		if !ok {
			continue
		}
		r := ref{url: raw, key: key, path: remotePath}
		refs = append(refs, r)
		groups[key] = append(groups[key], r)
	}
	if len(groups) == 0 {
		return nil
	}
	type repoResult struct {
		key   repoSourceKey
		files map[string]remoteFileMeta
		err   error
	}
	results := make(chan repoResult, len(groups))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 6)
	for key, list := range groups {
		wg.Add(1)
		go func(key repoSourceKey, list []ref) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			files, err := fetchRepoFiles(ctx, key)
			results <- repoResult{key: key, files: files, err: err}
		}(key, list)
	}
	wg.Wait()
	close(results)

	byRepo := map[repoSourceKey]map[string]remoteFileMeta{}
	for res := range results {
		if res.err != nil {
			logf("[WARN] 获取云端文件清单失败 %s@%s: %v", res.key.Repo, res.key.Revision, res.err)
			continue
		}
		byRepo[res.key] = res.files
	}
	out := map[string]remoteFileMeta{}
	for _, r := range refs {
		files := byRepo[r.key]
		if m, ok := files[r.path]; ok && m.Size > 0 && len(m.SHA256) == 64 {
			out[r.url] = m
		}
	}
	return out
}

// refreshCloudMeta 刷新 App 的云端元数据缓存。force=false 时三分钟内复用结果。
func (a *App) refreshCloudMeta(ctx context.Context, force bool) {
	if a == nil || a.catalog == nil {
		return
	}
	a.cloudMu.Lock()
	if !force && len(a.cloudMeta) > 0 && time.Since(a.cloudAt) < 3*time.Minute {
		a.cloudMu.Unlock()
		return
	}
	a.cloudMu.Unlock()

	a.cloudFetchMu.Lock()
	defer a.cloudFetchMu.Unlock()
	a.cloudMu.Lock()
	if !force && len(a.cloudMeta) > 0 && time.Since(a.cloudAt) < 3*time.Minute {
		a.cloudMu.Unlock()
		return
	}
	a.cloudMu.Unlock()

	urls := make([]string, 0)
	seen := map[string]bool{}
	for _, m := range a.catalog.Models {
		for _, f := range m.Files {
			if f.URL != "" && !seen[f.URL] {
				seen[f.URL] = true
				urls = append(urls, f.URL)
			}
		}
	}
	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
	}
	meta := fetchCloudMetaForURLs(ctx, urls)
	if len(meta) == 0 {
		return
	}
	a.cloudMu.Lock()
	if a.cloudMeta == nil {
		a.cloudMeta = map[string]remoteFileMeta{}
	}
	maps.Copy(a.cloudMeta, meta)
	a.cloudAt = time.Now()
	a.cloudMu.Unlock()
}

// effectiveModelFile 用云端最新元数据覆盖链接表基线（离线时保持链接表值）。
func (a *App) effectiveModelFile(f ModelFile) ModelFile {
	if a == nil {
		return f
	}
	a.cloudMu.Lock()
	meta, ok := a.cloudMeta[f.URL]
	a.cloudMu.Unlock()
	if ok && meta.Size > 0 && len(meta.SHA256) == 64 {
		f.Size = meta.Size
		f.SHA256 = meta.SHA256
		f.CloudVerified = true
	}
	return f
}

func applyCloudMetaToEntry(entry *ModelEntry, meta map[string]remoteFileMeta) {
	if entry == nil || len(meta) == 0 {
		return
	}
	for i := range entry.Files {
		if m, ok := meta[entry.Files[i].URL]; ok && m.Size > 0 && len(m.SHA256) == 64 {
			entry.Files[i].Size = m.Size
			entry.Files[i].SHA256 = m.SHA256
			entry.Files[i].CloudVerified = true
		}
	}
}
