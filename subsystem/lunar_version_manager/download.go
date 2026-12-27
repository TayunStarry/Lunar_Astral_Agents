package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// downloadHTTP 下载客户端：不设总超时，由 ctx 与读空闲超时控制取消。
var downloadHTTP = newDownloadHTTPClient()

// downloadReleaseAssets 下载并校验全部分卷。
// 已存在且 SHA-256 一致的分卷直接跳过（本地已下载 / 断点重试可复用）；
// 每个分卷先写 .part，校验通过后改名。
func downloadReleaseAssets(ctx context.Context, cfg *ReleaseConfig, rel *UpdateRelease, dir string, report func(TransferProgress)) error {
	if report == nil {
		report = func(TransferProgress) {}
	}
	if !rel.Valid {
		return fmt.Errorf("发布不可安装: %s", rel.Problem)
	}
	if err := ensureDir(dir); err != nil {
		return err
	}
	attempts := cfg.DownloadRetries
	if attempts <= 0 {
		attempts = 3
	}
	for i, asset := range rel.Assets {
		dest := filepath.Join(dir, asset.Name)
		if asset.SHA256 != "" && fileExists(dest) {
			if sum, err := hashFileSHA256(dest); err == nil && strings.EqualFold(sum, asset.SHA256) {
				report(TransferProgress{Asset: asset.Name, Done: asset.Size, Total: asset.Size, Percent: 100, Message: fmt.Sprintf("已存在并校验通过 %s", asset.Name)})
				continue
			}
		}
		part := dest + ".part"
		var lastErr error
		for attempt := 0; attempt < attempts; attempt++ {
			if attempt > 0 {
				logf("[WARN] 分卷 %s 下载/校验失败，重试第 %d 次", asset.Name, attempt)
			}
			report(TransferProgress{Asset: asset.Name, Total: asset.Size, Message: fmt.Sprintf("下载 %d/%d", i+1, len(rel.Assets))})
			if err := downloadOne(ctx, cfg, asset, part, report); err != nil {
				lastErr = err
				if ctx.Err() != nil {
					return ctx.Err()
				}
				continue
			}
			sum, err := hashFileSHA256(part)
			if err != nil {
				lastErr = err
				continue
			}
			if asset.SHA256 != "" && !strings.EqualFold(sum, asset.SHA256) {
				_ = os.Remove(part)
				lastErr = fmt.Errorf("分卷 %s 校验失败：期望 %s，实际 %s", asset.Name, asset.SHA256, sum)
				continue
			}
			if err := os.Rename(part, dest); err != nil {
				return fmt.Errorf("保存分卷 %s 失败: %w", asset.Name, err)
			}
			lastErr = nil
			break
		}
		if lastErr != nil {
			return lastErr
		}
	}
	report(TransferProgress{Done: 1, Total: 1, Percent: 100, Message: "全部分卷下载并校验完成"})
	return nil
}

// downloadOne 下载单个分卷，支持 .part 断点续传。
func downloadOne(ctx context.Context, cfg *ReleaseConfig, asset ReleaseAsset, part string, report func(TransferProgress)) error {
	var offset int64
	if info, err := os.Stat(part); err == nil {
		offset = info.Size()
	}
	if asset.Size > 0 && offset >= asset.Size {
		return nil
	}
	attemptCtx, watch := newStallWatch(ctx, downloadStallTimeout)
	defer watch.stop()
	req, err := http.NewRequestWithContext(attemptCtx, http.MethodGet, withAccessToken(asset.URL, cfg.token()), nil)
	if err != nil {
		return err
	}
	setDownloadHeaders(req)
	if offset > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
	}
	resp, err := downloadHTTP.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if attemptCtx.Err() != nil {
			return fmt.Errorf("下载 %s 超过 %s 无数据（连接卡住），将断点重试", asset.Name, downloadStallTimeout)
		}
		return fmt.Errorf("下载 %s 失败: %w", asset.Name, err)
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusOK:
		offset = 0
	case http.StatusPartialContent:
	case http.StatusRequestedRangeNotSatisfiable:
		_ = os.Remove(part)
		return fmt.Errorf("分卷 %s 的断点已失效，将从头重试", asset.Name)
	default:
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("下载 %s 失败: HTTP %d %s", asset.Name, resp.StatusCode, truncateText(string(data), 256))
	}

	flags := os.O_CREATE | os.O_WRONLY
	if offset > 0 {
		flags |= os.O_APPEND
	} else {
		flags |= os.O_TRUNC
	}
	f, err := os.OpenFile(part, flags, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()

	total := asset.Size
	if total <= 0 {
		total = offset + resp.ContentLength
	}

	buf := make([]byte, 128*1024)
	done := offset
	lastReport := time.Now()
	for {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			watch.touch()
			if _, err := f.Write(buf[:n]); err != nil {
				return err
			}
			done += int64(n)
			if time.Since(lastReport) > 200*time.Millisecond {
				lastReport = time.Now()
				report(TransferProgress{
					Asset:   asset.Name,
					Done:    done,
					Total:   total,
					Percent: percent64(done, total),
					Message: fmt.Sprintf("%s %s / %s", asset.Name, humanBytes(done), humanBytes(total)),
				})
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if attemptCtx.Err() != nil {
				return fmt.Errorf("下载 %s 超过 %s 无数据（连接卡住），将断点重试", asset.Name, downloadStallTimeout)
			}
			return fmt.Errorf("下载 %s 中断: %w", asset.Name, readErr)
		}
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if total > 0 && done < total {
		return fmt.Errorf("分卷 %s 不完整：%d/%d 字节", asset.Name, done, total)
	}
	report(TransferProgress{Asset: asset.Name, Done: done, Total: total, Percent: 100, Message: asset.Name + " 下载完成"})
	return nil
}
