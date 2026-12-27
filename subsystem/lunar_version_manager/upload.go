package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ==== 上传发布：配额预检 → 创建复用 Release → 分卷 → 清单 → release.json 最后 ====

type giteeRepoInfo struct {
	FullName   string `json:"full_name"`
	Permission struct {
		Admin bool `json:"admin"`
		Push  bool `json:"push"`
		Pull  bool `json:"pull"`
	} `json:"permission"`
}

type giteeAsset struct {
	ID                 int64  `json:"id"`
	Name               string `json:"name"`
	Size               int64  `json:"size"`
	URL                string `json:"url"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

func giteeRequest(ctx context.Context, method, endpoint string, body io.Reader, contentType string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return nil, err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	req.Header.Set("User-Agent", "LunarVersionManager")
	resp, err := apiHTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return data, fmt.Errorf("HTTP %d: %s", resp.StatusCode, truncateText(string(data), 400))
	}
	return data, nil
}

func withTokenParam(endpoint, token string) string {
	if token == "" {
		return endpoint
	}
	sep := "?"
	if strings.Contains(endpoint, "?") {
		sep = "&"
	}
	return endpoint + sep + "access_token=" + url.QueryEscape(token)
}

// preflightToken 校验令牌与仓库推送权限。
func preflightToken(ctx context.Context, cfg *ReleaseConfig) (*giteeRepoInfo, error) {
	token := cfg.token()
	if token == "" {
		return nil, fmt.Errorf("未配置发布令牌（local_data/config/version_manager.yaml 的 repo.token，或环境变量 LUNAR_GITEE_TOKEN）")
	}
	endpoint := withTokenParam(apiBase(cfg), token)
	data, err := giteeRequest(ctx, http.MethodGet, endpoint, nil, "")
	if err != nil {
		return nil, fmt.Errorf("校验仓库权限失败: %w", err)
	}
	var info giteeRepoInfo
	if err := json.Unmarshal(data, &info); err != nil {
		return nil, fmt.Errorf("解析仓库信息失败: %w", err)
	}
	if !info.Permission.Push && !info.Permission.Admin {
		return nil, fmt.Errorf("令牌对 %s/%s 没有推送权限", cfg.Repo.Owner, cfg.Repo.Repo)
	}
	return &info, nil
}

type giteeReleaseLite struct {
	ID     int64        `json:"id"`
	Tag    string       `json:"tag_name"`
	Name   string       `json:"name"`
	Assets []giteeAsset `json:"assets"`
}

// fetchReleaseAttachments 读取 Release 的附件元数据。
// 注意：`GET /releases` 与 `GET /releases/{id}` 返回的 assets 只有 name 与
// browser_download_url，没有附件 id 与 size；删除附件、容量统计必须走本接口。
func fetchReleaseAttachments(ctx context.Context, cfg *ReleaseConfig, releaseID int64) ([]giteeAsset, error) {
	var all []giteeAsset
	for page := 1; page <= 10; page++ {
		endpoint := withTokenParam(fmt.Sprintf("%s/releases/%d/attach_files?per_page=100&page=%d",
			apiBase(cfg), releaseID, page), cfg.token())
		data, err := giteeRequest(ctx, http.MethodGet, endpoint, nil, "")
		if err != nil {
			return nil, err
		}
		var items []giteeAsset
		if err := json.Unmarshal(data, &items); err != nil {
			return nil, fmt.Errorf("解析 Release %d 附件列表失败: %w", releaseID, err)
		}
		all = append(all, items...)
		if len(items) < 100 {
			break
		}
	}
	return all, nil
}

func listAllReleases(ctx context.Context, cfg *ReleaseConfig) ([]giteeReleaseLite, error) {
	token := cfg.token()
	var all []giteeReleaseLite
	for page := 1; page <= 10; page++ {
		endpoint := withTokenParam(fmt.Sprintf("%s/releases?per_page=100&page=%d", apiBase(cfg), page), token)
		data, err := giteeRequest(ctx, http.MethodGet, endpoint, nil, "")
		if err != nil {
			return nil, fmt.Errorf("读取发布列表失败: %w", err)
		}
		var pageItems []giteeReleaseLite
		if err := json.Unmarshal(data, &pageItems); err != nil {
			return nil, fmt.Errorf("解析发布列表失败: %w", err)
		}
		for i := range pageItems {
			assets, err := fetchReleaseAttachments(ctx, cfg, pageItems[i].ID)
			if err != nil {
				return nil, fmt.Errorf("读取发布 %s 的附件列表失败: %w", pageItems[i].Tag, err)
			}
			pageItems[i].Assets = assets
		}
		all = append(all, pageItems...)
		if len(pageItems) < 100 {
			break
		}
	}
	return all, nil
}

// giteeQuotaUsedBytes 已用附件配额（全部发布附件大小之和）。
func giteeQuotaUsedBytes(ctx context.Context, cfg *ReleaseConfig) (int64, error) {
	all, err := listAllReleases(ctx, cfg)
	if err != nil {
		return 0, err
	}
	var used int64
	for _, r := range all {
		for _, a := range r.Assets {
			used += a.Size
		}
	}
	return used, nil
}

func ensureRelease(ctx context.Context, cfg *ReleaseConfig, b *BuildResult, body string) (int64, error) {
	token := cfg.token()
	all, err := listAllReleases(ctx, cfg)
	if err != nil {
		return 0, err
	}
	for _, r := range all {
		if r.Tag == b.Version {
			if len(r.Assets) > 0 {
				logf("[WARN] 复用已有 release %s（当前 %d 个附件）", r.Tag, len(r.Assets))
			}
			return r.ID, nil
		}
	}
	payload := map[string]any{
		"tag_name":         b.Version,
		"name":             "星月智能 " + b.Version,
		"body":             body,
		"prerelease":       cfg.effectiveChannel().Prerelease,
		"target_commitish": cfg.Repo.Branch,
	}
	raw, _ := json.Marshal(payload)
	endpoint := withTokenParam(apiBase(cfg)+"/releases", token)
	data, err := giteeRequest(ctx, http.MethodPost, endpoint, bytes.NewReader(raw), "application/json")
	if err != nil {
		return 0, fmt.Errorf("创建 release %s 失败: %w", b.Version, err)
	}
	var created struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(data, &created); err != nil || created.ID == 0 {
		return 0, fmt.Errorf("创建 release %s 返回异常: %s", b.Version, truncateText(string(data), 300))
	}
	return created.ID, nil
}

func releaseAssetsRemote(ctx context.Context, cfg *ReleaseConfig, releaseID int64) ([]giteeAsset, error) {
	return fetchReleaseAttachments(ctx, cfg, releaseID)
}

func deleteAssetIfExists(ctx context.Context, cfg *ReleaseConfig, releaseID int64, name string) error {
	assets, err := releaseAssetsRemote(ctx, cfg, releaseID)
	if err != nil {
		return err
	}
	for _, a := range assets {
		if !strings.EqualFold(a.Name, name) || a.ID == 0 {
			continue
		}
		endpoint := withTokenParam(fmt.Sprintf("%s/releases/%d/attach_files/%d", apiBase(cfg), releaseID, a.ID), cfg.token())
		if _, err := giteeRequest(ctx, http.MethodDelete, endpoint, nil, ""); err != nil {
			return fmt.Errorf("删除旧附件 %s 失败: %w", name, err)
		}
	}
	return nil
}

// uploadAttachFile 上传单个附件（multipart，按 1 MiB 分块读取避免整卷进内存）。
func uploadAttachFile(ctx context.Context, cfg *ReleaseConfig, releaseID int64, path, name string, report func(Progress)) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if err := deleteAssetIfExists(ctx, cfg, releaseID, name); err != nil {
		return err
	}
	pr, pw := io.Pipe()
	boundary := "----LunarVersionManager" + time.Now().Format("150405000000")
	go func() {
		defer pw.Close()
		header := fmt.Sprintf("--%s\r\nContent-Disposition: form-data; name=\"file\"; filename=\"%s\"\r\nContent-Type: application/octet-stream\r\n\r\n", boundary, name)
		if _, werr := io.WriteString(pw, header); werr != nil {
			return
		}
		buf := make([]byte, 1024*1024)
		var sent int64
		last := time.Now()
		for {
			n, rerr := f.Read(buf)
			if n > 0 {
				if _, werr := pw.Write(buf[:n]); werr != nil {
					return
				}
				sent += int64(n)
				if report != nil && time.Since(last) > 250*time.Millisecond {
					last = time.Now()
					report(Progress{Phase: "upload", Percent: percent64(sent, info.Size()), Message: fmt.Sprintf("%s %s / %s", name, humanBytes(sent), humanBytes(info.Size()))})
				}
			}
			if rerr == io.EOF {
				break
			}
			if rerr != nil {
				_ = pw.CloseWithError(rerr)
				return
			}
		}
		_, _ = io.WriteString(pw, fmt.Sprintf("\r\n--%s--\r\n", boundary))
	}()

	endpoint := withTokenParam(fmt.Sprintf("%s/releases/%d/attach_files", apiBase(cfg), releaseID), cfg.token())
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, pr)
	if err != nil {
		return err
	}
	req.ContentLength = info.Size() + int64(len(fmt.Sprintf("--%s\r\nContent-Disposition: form-data; name=\"file\"; filename=\"%s\"\r\nContent-Type: application/octet-stream\r\n\r\n", boundary, name))) + int64(len(fmt.Sprintf("\r\n--%s--\r\n", boundary)))
	req.Header.Set("Content-Type", "multipart/form-data; boundary="+boundary)
	req.Header.Set("User-Agent", "LunarVersionManager")
	resp, err := (&http.Client{}).Do(req)
	if err != nil {
		return fmt.Errorf("上传 %s 失败: %w", name, err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("上传 %s 失败: HTTP %d %s", name, resp.StatusCode, truncateText(string(data), 300))
	}
	return nil
}

// uploadBuild 上传一次本地构建产物到通道对应的 Release。
func uploadBuild(ctx context.Context, cfg *ReleaseConfig, root string, b *BuildResult, report func(Progress)) (*UploadResult, error) {
	if report == nil {
		report = func(Progress) {}
	}
	if reason := cfg.uploadBlockReason(b); reason != "" {
		return &UploadResult{Uploaded: false, Reason: reason}, fmt.Errorf("%s", reason)
	}
	if cfg.token() == "" {
		reason := "未配置发布令牌（repo.token 或环境变量 LUNAR_GITEE_TOKEN）"
		return &UploadResult{Uploaded: false, Reason: reason}, fmt.Errorf("%s", reason)
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Hour)
	defer cancel()

	report(Progress{Phase: "preflight", Percent: 1, Message: "校验令牌与仓库权限"})
	if _, err := preflightToken(ctx, cfg); err != nil {
		return &UploadResult{Uploaded: false, Reason: err.Error()}, err
	}

	// 安装包发布：可执行文件走 Gitee，推理引擎运行库同步上传到 ModelScope。
	var runtimeRes *RuntimeUploadResult
	if b.Kind == "install" {
		msToken := cfg.modelscopeToken()
		if msToken == "" {
			err := fmt.Errorf("未配置 ModelScope 访问令牌（local_data/config/version_manager.yaml 的 modelscope.token，或环境变量 LUNAR_MODELSCOPE_TOKEN / MODELSCOPE_API_TOKEN；令牌在 https://modelscope.cn/my/myaccesstoken 获取）")
			return &UploadResult{Uploaded: false, Reason: err.Error()}, err
		}
		msClient := newModelScopeClient(msToken)
		report(Progress{Phase: "runtime", Percent: 2, Message: "校验 ModelScope 访问令牌"})
		msUser, err := msClient.preflight(ctx)
		if err != nil {
			return &UploadResult{Uploaded: false, Reason: err.Error()}, err
		}
		if msUser != "" {
			logf("[INFO] ModelScope 已登录账号：%s", msUser)
		}
		report(Progress{Phase: "runtime", Percent: 2, Message: "同步推理引擎运行库到 ModelScope"})
		runtimeRes, err = uploadEngineToModelScope(ctx, msClient, root, cfg.Paths.EngineDir, b.Version, func(p Progress) {
			report(Progress{Phase: "runtime", Percent: 2 + p.Percent*26/100, Message: p.Message})
		})
		if err != nil {
			return &UploadResult{Uploaded: false, Reason: err.Error()}, err
		}
	}

	outDir := b.OutputDir
	if !filepath.IsAbs(outDir) {
		outDir = filepath.Join(root, filepath.FromSlash(outDir))
	}
	manifestPath := filepath.Join(outDir, assetPrefix(b.Kind, b.Version)+".manifest.json")
	var totalUpload int64
	for _, v := range b.Volumes {
		totalUpload += v.Size
	}
	totalUpload += fileSize(manifestPath)
	uploadBytes := totalUpload
	// release.json 预留少量空间
	totalUpload += 16 * 1024
	limit := int64(cfg.Storage.QuotaMB) * 1024 * 1024

	// 发布前自动清理：先删除旧 schema / 超保留窗口 / 不兼容更新序列与引擎包，
	// 并在超出配额时从最旧保留版本继续清理，确保 Gitee 占用严格受控。
	report(Progress{Phase: "cleanup", Percent: 29, Message: "检查仓库容量并清理旧版本"})
	all, err := listAllReleases(ctx, cfg)
	if err != nil {
		return &UploadResult{Uploaded: false, Reason: err.Error()}, fmt.Errorf("读取仓库发布列表失败: %w", err)
	}
	remoteReleases := loadCleanupReleases(ctx, cfg, all)
	plan, err := planReleaseCleanup(cleanupInput{
		Releases:      remoteReleases,
		Channels:      cfg.Channels,
		TargetChannel: cfg.effectiveChannel().ID,
		TargetVersion: b.Version,
		IncomingKind:  b.Kind,
		IncomingBase:  b.BaseVersion,
		KeepVersions:  cfg.Storage.KeepVersions,
		QuotaBytes:    limit,
		IncomingBytes: totalUpload,
	})
	if err != nil {
		return &UploadResult{Uploaded: false, Reason: err.Error()}, err
	}
	report(Progress{Phase: "cleanup", Percent: 30, Message: fmt.Sprintf("清理旧版本 %d 个 · 清理不兼容包 %d 个 · 释放 %s",
		len(plan.DeleteReleaseIDs), len(plan.RemovedPackages), humanBytes(plan.FreedBytes))})
	if err := executeCleanupPlan(ctx, cfg, plan); err != nil {
		return &UploadResult{Uploaded: false, Reason: err.Error()}, fmt.Errorf("自动清理旧版本失败: %w", err)
	}
	cleanup := &CleanupReport{
		RemovedReleases: plan.DeleteReleases,
		RemovedPackages: plan.RemovedPackages,
		KeptReleases:    plan.KeptReleases,
		FreedBytes:      plan.FreedBytes,
		UsedBytes:       plan.ProjectedBytes,
		QuotaBytes:      limit,
		KeepVersions:    cfg.Storage.KeepVersions,
	}
	report(Progress{Phase: "preflight", Percent: 31, Message: fmt.Sprintf("清理后占用 %s / %d MB", humanBytes(plan.ProjectedBytes), cfg.Storage.QuotaMB)})

	body := generateReleaseNotes(cfg, root, b)
	report(Progress{Phase: "release", Percent: 32, Message: "创建/复用 Release " + b.Version})
	releaseID, err := ensureRelease(ctx, cfg, b, body)
	if err != nil {
		return &UploadResult{Uploaded: false, Reason: err.Error(), Cleanup: cleanup}, err
	}

	// 1) 分卷
	for i, v := range b.Volumes {
		report(Progress{Phase: "upload", Percent: 32 + percent(i, len(b.Volumes))*58/100, Message: fmt.Sprintf("上传分卷 %d/%d %s", i+1, len(b.Volumes), v.Name)})
		if err := uploadAttachFile(ctx, cfg, releaseID, filepath.Join(outDir, v.Name), v.Name, func(p Progress) {
			report(Progress{Phase: "upload", Percent: 32 + percent(i, len(b.Volumes))*58/100 + p.Percent*58/(100*maxInt(1, len(b.Volumes))), Message: p.Message})
		}); err != nil {
			return &UploadResult{Uploaded: false, Reason: err.Error(), Cleanup: cleanup}, err
		}
	}

	// 2) 清单
	manifestAsset := assetPrefix(b.Kind, b.Version) + ".manifest.json"
	report(Progress{Phase: "upload", Percent: 92, Message: "上传清单 " + manifestAsset})
	if err := uploadAttachFile(ctx, cfg, releaseID, manifestPath, manifestAsset, nil); err != nil {
		return &UploadResult{Uploaded: false, Reason: err.Error(), Cleanup: cleanup}, err
	}

	// 3) release.json 最后上传（单资产原子切换）
	report(Progress{Phase: "upload", Percent: 96, Message: "更新 release.json"})
	idx, err := loadRemoteReleaseIndex(ctx, cfg, releaseID, b.Channel)
	if err != nil {
		return &UploadResult{Uploaded: false, Reason: err.Error(), Cleanup: cleanup}, err
	}
	now := time.Now().Format(time.RFC3339)
	idx.Schema = updateSchema
	idx.Channel = b.Channel
	idx.Version = b.Version
	idx.AppVersion = b.AppVersion
	idx.PublishedAt = now
	idx.Runtime = defaultRuntimeRef()
	pkgInfo := PackageInfo{
		Kind:               b.Kind,
		Storage:            "gitee",
		DownloadBase:       fmt.Sprintf("https://gitee.com/%s/%s/releases/download/%s", cfg.Repo.Owner, cfg.Repo.Repo, b.Version),
		AssetPrefix:        assetPrefix(b.Kind, b.Version),
		ManifestAsset:      manifestAsset,
		Volumes:            b.Volumes,
		Bytes:              b.Bytes,
		Files:              b.Files,
		BaseVersion:        b.BaseVersion,
		Scope:              b.Scope,
		RequiresAppVersion: b.BaseVersion,
	}
	replaced := false
	for i := range idx.Packages {
		if idx.Packages[i].Kind == b.Kind {
			idx.Packages[i] = pkgInfo
			replaced = true
			break
		}
	}
	if !replaced {
		idx.Packages = append(idx.Packages, pkgInfo)
	}
	localIndex := filepath.Join(outDir, "release.json")
	if err := writeJSONAtomic(localIndex, idx); err != nil {
		return &UploadResult{Uploaded: false, Reason: err.Error(), Cleanup: cleanup}, err
	}
	if err := uploadAttachFile(ctx, cfg, releaseID, localIndex, "release.json", nil); err != nil {
		return &UploadResult{Uploaded: false, Reason: err.Error(), Cleanup: cleanup}, err
	}

	updateBuildStorage(root, b, "gitee")
	b.Storage = "gitee"
	report(Progress{Phase: "done", Percent: 100, Message: "上传完成"})
	url := fmt.Sprintf("https://gitee.com/%s/%s/releases/tag/%s", cfg.Repo.Owner, cfg.Repo.Repo, b.Version)
	res := &UploadResult{ReleaseID: releaseID, ReleaseURL: url, Uploaded: true, Bytes: uploadBytes, Cleanup: cleanup}
	if runtimeRes != nil {
		res.RuntimeUploaded = runtimeRes.Uploaded
		res.RuntimeSkipped = runtimeRes.Skipped
		res.RuntimeBytes = runtimeRes.Bytes
		res.RuntimeURL = runtimeRes.Homepage
		res.Runtime = runtimeRes
	}
	if runtimeRes != nil {
		logf("[INFO] 上传完成：%s %s · %d 卷 · %s → %s · 引擎运行库上传 %d 个 / 跳过 %d 个（清理旧版本 %d 个，释放 %s）", b.Kind, b.Version, len(b.Volumes), humanBytes(uploadBytes), url, runtimeRes.Uploaded, runtimeRes.Skipped, len(plan.DeleteReleaseIDs), humanBytes(plan.FreedBytes))
	} else {
		logf("[INFO] 上传完成：%s %s · %d 卷 · %s → %s（清理旧版本 %d 个，释放 %s）", b.Kind, b.Version, len(b.Volumes), humanBytes(uploadBytes), url, len(plan.DeleteReleaseIDs), humanBytes(plan.FreedBytes))
	}
	return res, nil
}

func loadRemoteReleaseIndex(ctx context.Context, cfg *ReleaseConfig, releaseID int64, channel string) (*ReleaseIndex, error) {
	assets, err := releaseAssetsRemote(ctx, cfg, releaseID)
	if err != nil {
		return nil, err
	}
	a := findGiteeAsset(assets, "release.json")
	if a == nil {
		return &ReleaseIndex{Schema: updateSchema, Channel: channel}, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, withAccessToken(a.BrowserDownloadURL, cfg.token()), nil)
	if err != nil {
		return nil, err
	}
	resp, err := apiHTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("读取旧 release.json 失败: HTTP %d", resp.StatusCode)
	}
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	var idx ReleaseIndex
	if err := json.Unmarshal(data, &idx); err != nil {
		return &ReleaseIndex{Schema: updateSchema, Channel: channel}, nil
	}
	if idx.Schema != updateSchema || (idx.Channel != "" && idx.Channel != channel) {
		return &ReleaseIndex{Schema: updateSchema, Channel: channel}, nil
	}
	return &idx, nil
}

func findGiteeAsset(assets []giteeAsset, name string) *giteeAsset {
	for i := range assets {
		if strings.EqualFold(assets[i].Name, name) {
			return &assets[i]
		}
	}
	return nil
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
