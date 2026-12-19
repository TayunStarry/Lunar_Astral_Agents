package main

// ==== 模型下载 ====
//
// 逐文件断点续传：先写 <target>.part，按 Range 续传，完成后校验大小与 SHA-256，
// 通过才改名到目标位置。已存在且校验通过的文件直接跳过。

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func downloadModelEntry(ctx context.Context, cfg *ManagerConfig, root string, m *ModelEntry, report func(Progress)) error {
	if report == nil {
		report = func(Progress) {}
	}
	if m == nil || len(m.Files) == 0 {
		return fmt.Errorf("模型条目为空")
	}
	var total int64
	for _, f := range m.Files {
		total += f.Size
	}
	var done int64
	attempts := cfg.DownloadRetries
	if attempts <= 0 {
		attempts = 3
	}

	overall := func(phase, message string, delta int64) {
		p := int64(0)
		if total > 0 {
			p = (done + delta) * 100 / total
		}
		report(Progress{Phase: phase, Percent: int(p), Message: message})
	}

	for i, f := range m.Files {
		abs, err := safeJoin(root, f.Target)
		if err != nil {
			return err
		}
		if err := ensureDir(filepath.Dir(abs)); err != nil {
			return err
		}
		label := fmt.Sprintf("(%d/%d) %s", i+1, len(m.Files), filepath.Base(f.Target))

		if info, err := os.Stat(abs); err == nil && !info.IsDir() && fileMatches(info.Size(), f) {
			if info.Size() != f.Size {
				// 大小仅极小误差的本地重打包文件，或登记过的等价量化版本：
				// 直接沿用，既不覆盖也不拼接远端尾部。
				logf("[INFO] 沿用本地等价模型文件: %s (%d 字节)", abs, info.Size())
				done += f.Size
				overall("download", label+" 已就绪（沿用本地版本）", 0)
				continue
			}
			overall("verify", label+" 校验已有文件", 0)
			sum, err := hashFileSHA256Progress(abs, func(d, t int64) {
				overall("verify", fmt.Sprintf("%s 校验 %s / %s", label, humanBytes(d), humanBytes(t)), d)
			})
			if err == nil && strings.EqualFold(sum, f.SHA256) {
				done += f.Size
				overall("download", label+" 已就绪", 0)
				continue
			}
			logf("[WARN] 模型文件校验失败，重新下载: %s", abs)
			_ = os.Remove(abs)
		}

		part := abs + ".part"
		var lastErr error
		for attempt := 0; attempt < attempts; attempt++ {
			if attempt > 0 {
				logf("[WARN] 模型文件 %s 下载失败，重试第 %d 次", filepath.Base(abs), attempt)
				time.Sleep(time.Duration(attempt) * time.Second)
			}
			lastErr = downloadModelFile(ctx, f, part, label, func(d int64) {
				overall("download", fmt.Sprintf("%s 下载 %s / %s", label, humanBytes(d), humanBytes(f.Size)), d)
			})
			if lastErr == nil {
				break
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
		}
		if lastErr != nil {
			return lastErr
		}

		info, err := os.Stat(part)
		if err != nil || info.Size() != f.Size {
			return fmt.Errorf("%s 下载不完整: %v", filepath.Base(abs), err)
		}
		overall("verify", label+" 校验中", f.Size)
		sum, err := hashFileSHA256Progress(part, func(d, t int64) {
			overall("verify", fmt.Sprintf("%s 校验 %s / %s", label, humanBytes(d), humanBytes(t)), d)
		})
		if err != nil {
			return err
		}
		if !strings.EqualFold(sum, f.SHA256) {
			_ = os.Remove(part)
			return fmt.Errorf("%s 校验失败：期望 %s，实际 %s", filepath.Base(abs), f.SHA256, sum)
		}
		if err := os.Rename(part, abs); err != nil {
			return fmt.Errorf("保存模型文件失败: %w", err)
		}
		done += f.Size
		overall("download", label+" 完成", 0)
	}
	report(Progress{Phase: "done", Percent: 100, Message: "模型下载并校验完成"})
	return nil
}

func downloadModelFile(ctx context.Context, f ModelFile, part, label string, onBytes func(int64)) error {
	var offset int64
	if info, err := os.Stat(part); err == nil {
		offset = info.Size()
	}
	if offset > f.Size {
		_ = os.Remove(part)
		offset = 0
	}
	if offset == f.Size {
		onBytes(offset)
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.URL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "LunarVersionManager/2")
	if offset > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
	}
	resp, err := downloadHTTP.Do(req)
	if err != nil {
		return fmt.Errorf("下载 %s 失败: %w", label, err)
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusOK:
		offset = 0
	case http.StatusPartialContent:
	default:
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return fmt.Errorf("下载 %s 失败: HTTP %d %s", label, resp.StatusCode, truncateText(string(data), 200))
	}

	flags := os.O_CREATE | os.O_WRONLY
	if offset > 0 {
		flags |= os.O_APPEND
	} else {
		flags |= os.O_TRUNC
	}
	out, err := os.OpenFile(part, flags, 0o644)
	if err != nil {
		return err
	}
	defer out.Close()

	buf := make([]byte, 256*1024)
	done := offset
	last := time.Now()
	for {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			if _, err := out.Write(buf[:n]); err != nil {
				return err
			}
			done += int64(n)
			if time.Since(last) > 200*time.Millisecond {
				last = time.Now()
				onBytes(done)
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return fmt.Errorf("下载 %s 中断: %w", label, readErr)
		}
	}
	if err := out.Sync(); err != nil {
		return err
	}
	if done < f.Size {
		return fmt.Errorf("%s 不完整：%d/%d 字节", label, done, f.Size)
	}
	onBytes(done)
	return nil
}

// hashFileSHA256Progress 计算 SHA-256，并按读取字节回报进度。
func hashFileSHA256Progress(path string, progress func(done, total int64)) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	h := sha256.New()
	buf := make([]byte, 1<<20)
	var done int64
	last := time.Now()
	for {
		n, readErr := f.Read(buf)
		if n > 0 {
			h.Write(buf[:n])
			done += int64(n)
			if time.Since(last) > 300*time.Millisecond {
				last = time.Now()
				progress(done, info.Size())
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return "", readErr
		}
	}
	progress(done, info.Size())
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}
