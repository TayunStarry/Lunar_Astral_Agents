package main

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"
)

// buildOne 构建一个包并记录本地账本；不决定是否上传。
func buildOne(root string, cfg *PublisherConfig, kind, version, base string, report func(Progress)) (*BuildResult, error) {
	result, err := buildPackage(root, cfg, kind, version, base, report)
	if err != nil {
		return nil, err
	}
	if err := recordBuild(root, result); err != nil {
		logf("[WARN] 记录构建账本失败: %v", err)
	}
	storage := "local"
	result.Storage = storage
	return result, nil
}

func tokenPresent(cfg *PublisherConfig) bool {
	return cfg.Repo != nil && strings.TrimSpace(cfg.Repo.Token) != ""
}

// uploadOne 生成发行说明并上传；text 为构建前的正文（可含人工补充）。
func uploadOne(ctx context.Context, root string, cfg *PublisherConfig, result *BuildResult, report func(Progress)) (*UploadResult, error) {
	if !tokenPresent(cfg) {
		return nil, fmt.Errorf("未配置发布令牌")
	}
	lastTag := latestChannelTag(root, cfg, result.Version)
	body := releaseNotes(root, cfg, []*BuildResult{result}, lastTag)
	if err := writeFileAtomic(filepath.Join(root, "local_data", "logs", "publisher", "release-"+result.Version+".md"), []byte(body), 0o644); err != nil {
		logf("[WARN] 保存发行说明快照失败: %v", err)
	}
	up, err := uploadPackage(ctx, root, cfg, result, body, report)
	if err != nil {
		return nil, err
	}
	result.Storage = "gitee"
	updateBuildStorage(root, result, "gitee")
	return up, nil
}

// shouldAutoUpload 只有更新包在令牌有效时自动上传；其余包交给调用方询问。
func shouldAutoUpload(cfg *PublisherConfig, kind string) bool {
	return kind == "update" && cfg.Online.UpdateAutoUpload
}

func isLargePackage(cfg *PublisherConfig, r *BuildResult) bool {
	if cfg.Online.LocalOnlyOverMB <= 0 {
		return false
	}
	return r.Bytes > int64(cfg.Online.LocalOnlyOverMB)*1024*1024
}

func localOnlyReason(cfg *PublisherConfig, r *BuildResult) string {
	if cfg.isLocalOnly(r.Kind) {
		return kindLabel(r.Kind) + "按策略仅本地交付（请上传网盘）"
	}
	if r.Kind == "diff" && isLargePackage(cfg, r) {
		return fmt.Sprintf("差分包体积 %s 超过在线分发阈值 %d MB，仅本地交付", humanBytes(r.Bytes), cfg.Online.LocalOnlyOverMB)
	}
	return ""
}

func uploadTimeout() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 3*time.Hour)
}
