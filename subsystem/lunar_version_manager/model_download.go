package main

// ==== 模型下载 ====
//
// 并行多文件 + 大文件 Range 分段下载：
//   - 同一模型的多个文件最多 4 个并发；
//   - ≥64 MiB 的单文件自动探测 Range 支持并拆成 4 段并行下载，每段独立续传与重试；
//   - 每个连接带 25 秒读空闲超时，连接卡住会主动断开并从断点继续，不会停在某个百分比；
//   - 已有旧版单文件 .part 时继续单连接断点续传，不丢弃已下载进度；
//   - 下载完成后按云端 SHA-256 校验；本地哈希与云端不同表示有更新，不跳过也不阻断。

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const modelDownloadFileWorkers = 4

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
	attempts := max(cfg.DownloadRetries, 3)
	segAttempts := min(attempts, 2)

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	var mu sync.Mutex
	active := map[int]int64{}
	var completed int64
	var speed float64
	lastSpeedTime := time.Now()
	lastBytes := int64(0)
	var lastDownloadReport time.Time
	var lastErrMsg string

	percentLocked := func() int64 {
		sum := completed
		for _, v := range active {
			if v > 0 {
				sum += v
			}
		}
		p := int64(0)
		if total > 0 {
			p = sum * 100 / total
		}
		if p < 0 {
			p = 0
		}
		if p > 100 {
			p = 100
		}
		return p
	}

	reportDownload := func(force bool) {
		mu.Lock()
		now := time.Now()
		sum := completed
		for _, v := range active {
			if v > 0 {
				sum += v
			}
		}
		if elapsed := now.Sub(lastSpeedTime).Seconds(); elapsed >= 0.4 {
			inst := float64(sum-lastBytes) / elapsed
			if inst < 0 {
				inst = 0
			}
			if speed <= 0 {
				speed = inst
			} else {
				speed = speed*0.65 + inst*0.35
			}
			lastSpeedTime = now
			lastBytes = sum
		}
		if !force && now.Sub(lastDownloadReport) < 180*time.Millisecond {
			mu.Unlock()
			return
		}
		lastDownloadReport = now
		p := percentLocked()
		curSpeed := speed
		msg := fmt.Sprintf("下载 %s / %s · %s", humanBytes(sum), humanBytes(total), humanRate(curSpeed))
		if curSpeed > 1 && total > sum {
			msg += " · 剩余 " + humanETA(float64(total-sum)/curSpeed)
		}
		if msg != lastErrMsg {
			lastErrMsg = msg
		}
		mu.Unlock()
		report(Progress{Phase: "download", Percent: int(p), Message: msg})
	}

	setActive := func(idx int, done int64) {
		mu.Lock()
		active[idx] = done
		mu.Unlock()
		reportDownload(false)
	}
	finishFile := func(idx int, size int64) {
		mu.Lock()
		delete(active, idx)
		completed += size
		mu.Unlock()
		reportDownload(true)
	}

	var errMu sync.Mutex
	var firstErr error
	setErr := func(err error) {
		if err == nil {
			return
		}
		errMu.Lock()
		if firstErr == nil {
			firstErr = err
		}
		errMu.Unlock()
		cancel()
	}

	downloadOneFile := func(idx int) error {
		f := m.Files[idx]
		abs, err := safeJoin(root, f.Target)
		if err != nil {
			return err
		}
		if err := ensureDir(filepath.Dir(abs)); err != nil {
			return err
		}
		base := filepath.Base(f.Target)
		label := fmt.Sprintf("(%d/%d) %s", idx+1, len(m.Files), base)
		part := abs + ".part"

		if info, err := os.Stat(abs); err == nil && !info.IsDir() {
			report(Progress{Phase: "verify", Percent: int(percentLockedSnapshot(&mu, completed, active, total)), Message: base + " 比对本地与云端哈希"})
			sum, herr := localFileHashSync(root, f.Target, abs, info)
			if herr == nil && f.SHA256 != "" && strings.EqualFold(sum, f.SHA256) {
				finishFile(idx, f.Size)
				return nil
			}
			if herr != nil {
				logf("[WARN] 读取本地文件哈希失败，准备重新下载: %s: %v", abs, herr)
			} else {
				logf("[INFO] 本地文件与云端哈希存在差异，准备更新: %s（本地 %s）", abs, sum)
			}
			// 保留旧版本文件直到新文件校验通过并替换；清掉旧 .part/.seg 残留。
			removePartArtifacts(part)
		}

		existingSegs := segmentArtifacts(part)
		existingPartInfo, _ := os.Stat(part)
		// 旧版单连接留下的 .part 继续单连接续传；否则大文件尝试 Range 分段并行。
		hasOldSinglePart := len(existingSegs) == 0 && existingPartInfo != nil && existingPartInfo.Size() > 0
		needSegProbe := !hasOldSinglePart && (len(existingSegs) > 0 || f.Size >= downloadSegmentThreshold)
		useSeg := false
		segTotal := int64(0)
		probeDone := !needSegProbe

		var lastErr error
		for attempt := 0; attempt < attempts; attempt++ {
			if runCtx.Err() != nil {
				return runCtx.Err()
			}
			if attempt > 0 {
				logf("[WARN] 模型文件 %s 下载失败，重试第 %d 次: %v", base, attempt, lastErr)
				select {
				case <-time.After(time.Duration(attempt) * time.Second):
				case <-runCtx.Done():
					return runCtx.Err()
				}
			}
			if !probeDone {
				if t, ok := probeRangeSupport(runCtx, f.URL); ok && t >= downloadSegmentThreshold {
					useSeg, segTotal, probeDone = true, t, true
					logf("[INFO] 启用 %d 段并行下载: %s（%s）", downloadSegmentCount, base, humanBytes(t))
				} else if len(segmentArtifacts(part)) > 0 {
					lastErr = fmt.Errorf("暂时无法获取 %s 的分段信息", base)
					continue
				} else {
					probeDone = true
					useSeg = false
				}
			}

			var dlErr error
			if useSeg {
				dlErr = downloadSegmentedFile(runCtx, f.URL, part, base, segTotal, segAttempts, func(done int64) {
					setActive(idx, done)
				})
				if errors.Is(dlErr, errRangeUnsupported) {
					logf("[WARN] 服务端不支持 Range，回退单连接下载: %s", base)
					useSeg = false
					probeDone = true
					dlErr = downloadSingleAttempt(runCtx, f.URL, part, label, func(done int64) {
						setActive(idx, done)
					})
				} else if dlErr != nil && segmentBytesOnDisk(part) == 0 && runCtx.Err() == nil {
					// 服务端可能拒绝并发 Range（公司代理 / CDN 限流），无已下数据时回退单连接。
					logf("[WARN] 分段下载失败，回退单连接重试: %s: %v", base, dlErr)
					useSeg = false
					probeDone = true
				}
			} else {
				dlErr = downloadSingleAttempt(runCtx, f.URL, part, label, func(done int64) {
					setActive(idx, done)
				})
			}
			if dlErr != nil {
				if runCtx.Err() != nil {
					return runCtx.Err()
				}
				lastErr = dlErr
				continue
			}

			info, err := os.Stat(part)
			if err != nil {
				lastErr = fmt.Errorf("%s 下载不完整: %v", base, err)
				continue
			}
			setActive(idx, f.Size)
			report(Progress{Phase: "verify", Percent: int(percentLockedSnapshot(&mu, completed, active, total)), Message: fmt.Sprintf("%s 校验云端哈希", base)})

			var lastHashReport time.Time
			sum, err := hashFileSHA256Progress(part, func(d, t int64) {
				if time.Since(lastHashReport) < 250*time.Millisecond && d < t {
					return
				}
				lastHashReport = time.Now()
				report(Progress{
					Phase:   "verify",
					Percent: int(percentLockedSnapshot(&mu, completed, active, total)),
					Message: fmt.Sprintf("%s 校验云端哈希 %s / %s", base, humanBytes(d), humanBytes(t)),
				})
			})
			if err != nil {
				lastErr = err
				removePartArtifacts(part)
				setActive(idx, 0)
				continue
			}
			hashDiff := f.SHA256 != "" && !strings.EqualFold(sum, f.SHA256)
			sizeDiff := f.Size > 0 && info.Size() != f.Size
			if hashDiff || sizeDiff {
				if !f.CloudVerified {
					// 内嵌链接表已过期而未能取得云端最新哈希：远端有差异即视为新版本，
					// 接收下载结果并记录新哈希，绝不因链接表大小/哈希过期阻断下载。
					logf("[WARN] 远端文件已更新，按云端最新文件写入: %s（实际 %d 字节，链接表 %d 字节；本地 SHA-256 %s，链接表 %s）",
						base, info.Size(), f.Size, sum, f.SHA256)
				} else {
					removePartArtifacts(part)
					setActive(idx, 0)
					lastErr = fmt.Errorf("%s 与云端哈希不一致：期望 %s，实际 %s", base, f.SHA256, sum)
					continue
				}
			}
			renameErr := os.Rename(part, abs)
			if renameErr != nil {
				// Windows 上个别情况下不能直接覆盖既有文件，此时再移除旧文件后重试；
				// 旧文件此前一直保留，只有新文件已校验通过才会走到这里。
				if rmErr := os.Remove(abs); rmErr == nil {
					renameErr = os.Rename(part, abs)
				}
			}
			if renameErr != nil {
				lastErr = fmt.Errorf("保存模型文件失败: %w", renameErr)
				removePartArtifacts(part)
				setActive(idx, 0)
				continue
			}
			if finfo, err := os.Stat(abs); err == nil {
				rememberLocalFileHash(root, f.Target, finfo, sum)
			}
			logf("[INFO] 模型文件校验通过并写入: %s（%s，本地哈希 %s）", abs, humanBytes(info.Size()), sum)
			finishFile(idx, f.Size)
			return nil
		}
		if lastErr == nil {
			lastErr = fmt.Errorf("%s 下载失败", base)
		}
		return lastErr
	}

	workers := max(min(modelDownloadFileWorkers, len(m.Files)), 1)
	jobs := make(chan int, len(m.Files))
	for i := range m.Files {
		jobs <- i
	}
	close(jobs)
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			for idx := range jobs {
				if runCtx.Err() != nil {
					return
				}
				if err := downloadOneFile(idx); err != nil {
					if runCtx.Err() != nil || ctx.Err() != nil {
						return
					}
					setErr(err)
					return
				}
			}
		})
	}
	wg.Wait()
	errMu.Lock()
	errFinal := firstErr
	errMu.Unlock()
	if errFinal != nil {
		return errFinal
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	report(Progress{Phase: "done", Percent: 100, Message: "模型下载与云端哈希校验完成"})
	return nil
}

// percentLockedSnapshot 在不持有外部锁的情况下计算当前总进度。
func percentLockedSnapshot(mu *sync.Mutex, completed int64, active map[int]int64, total int64) int64 {
	mu.Lock()
	defer mu.Unlock()
	sum := completed
	for _, v := range active {
		if v > 0 {
			sum += v
		}
	}
	if total <= 0 {
		return 0
	}
	p := sum * 100 / total
	if p < 0 {
		return 0
	}
	if p > 100 {
		return 100
	}
	return p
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
