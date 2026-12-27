package main

// ==== 下载引擎 ====
//
// 统一提供低层下载能力：
//   - 调优后的 HTTP Transport（HTTP/2、连接复用、禁用透明压缩避免 Range 被 gzip 干扰）
//   - 读空闲超时：连接长时间无数据时主动取消并按 .part / 分段断点续传，不再无限卡死
//   - 大文件 Range 多段并行下载，每段独立续传与重试
//   - 单连接流式下载回退（服务端不支持 Range 或已有旧版 .part 时继续续传）

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	downloadReadBuffer = 1 << 20
	downloadConnLimit  = 10
)

// 阈值与超时保留为变量，便于单元测试缩短等待时间；生产默认值见下。
var (
	downloadStallTimeout     = 25 * time.Second
	downloadSegmentThreshold = int64(64 << 20) // ≥64 MiB 优先尝试 Range 分段并行
	downloadSegmentCount     = 4
	downloadSegmentMinSize   = int64(16 << 20)
)

var (
	errRangeUnsupported = errors.New("服务端不支持 Range 分段下载")
	downloadConnSem     = make(chan struct{}, downloadConnLimit)
)

func newDownloadHTTPClient() *http.Client {
	tr := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   15 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          64,
		MaxIdleConnsPerHost:   16,
		MaxConnsPerHost:       16,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		// 禁用透明 gzip 协商，否则 Range 的字节偏移会被透明解压破坏。
		DisableCompression: true,
		ReadBufferSize:     256 << 10,
		WriteBufferSize:    64 << 10,
	}
	return &http.Client{Transport: tr}
}

type stallWatch struct {
	timer  *time.Timer
	cancel context.CancelFunc
	done   chan struct{}
}

func newStallWatch(parent context.Context, idle time.Duration) (context.Context, *stallWatch) {
	ctx, cancel := context.WithCancel(parent)
	w := &stallWatch{cancel: cancel, done: make(chan struct{})}
	w.timer = time.AfterFunc(idle, func() {
		select {
		case <-w.done:
		default:
			cancel()
		}
	})
	return ctx, w
}

func (w *stallWatch) touch() {
	select {
	case <-w.done:
		return
	default:
		w.timer.Reset(downloadStallTimeout)
	}
}

func (w *stallWatch) stop() {
	close(w.done)
	w.timer.Stop()
	w.cancel()
}

func acquireDownloadConn(ctx context.Context) error {
	select {
	case downloadConnSem <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func releaseDownloadConn() {
	select {
	case <-downloadConnSem:
	default:
	}
}

func setDownloadHeaders(req *http.Request) {
	req.Header.Set("User-Agent", "LunarVersionManager/2")
	req.Header.Set("Accept-Encoding", "identity")
}

func parseContentRange(v string) (start, end, total int64, ok bool) {
	// bytes 0-0/12345
	v = strings.TrimSpace(v)
	if !strings.HasPrefix(strings.ToLower(v), "bytes ") {
		return 0, 0, 0, false
	}
	rest := strings.TrimSpace(v[len("bytes "):])
	slash := strings.LastIndex(rest, "/")
	if slash < 0 || slash == len(rest)-1 {
		return 0, 0, 0, false
	}
	span, totalText := rest[:slash], rest[slash+1:]
	if totalText == "*" {
		return 0, 0, 0, false
	}
	total, err := strconv.ParseInt(totalText, 10, 64)
	if err != nil || total <= 0 {
		return 0, 0, 0, false
	}
	dash := strings.Index(span, "-")
	if dash <= 0 || dash == len(span)-1 {
		return 0, 0, 0, false
	}
	start, err1 := strconv.ParseInt(span[:dash], 10, 64)
	end, err2 := strconv.ParseInt(span[dash+1:], 10, 64)
	if err1 != nil || err2 != nil || start < 0 || end < start {
		return 0, 0, 0, false
	}
	return start, end, total, true
}

// probeRangeSupport 用一个 1 字节的 Range 请求判断远端是否支持分段下载。
func probeRangeSupport(ctx context.Context, rawURL string) (int64, bool) {
	if err := acquireDownloadConn(ctx); err != nil {
		return 0, false
	}
	defer releaseDownloadConn()
	probeCtx, watch := newStallWatch(ctx, 12*time.Second)
	defer watch.stop()
	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, rawURL, nil)
	if err != nil {
		return 0, false
	}
	setDownloadHeaders(req)
	req.Header.Set("Range", "bytes=0-0")
	resp, err := downloadHTTP.Do(req)
	if err != nil {
		return 0, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusPartialContent {
		return 0, false
	}
	_, _, total, ok := parseContentRange(resp.Header.Get("Content-Range"))
	if !ok || total <= 0 {
		return 0, false
	}
	return total, true
}

// downloadSingleAttempt 执行一次流式下载（自动从 .part 断点续传），带读空闲超时。
func downloadSingleAttempt(ctx context.Context, rawURL, part, label string, onProgress func(done int64)) error {
	var offset int64
	if info, err := os.Stat(part); err == nil && !info.IsDir() {
		offset = info.Size()
	}
	if err := acquireDownloadConn(ctx); err != nil {
		return err
	}
	defer releaseDownloadConn()

	attemptCtx, watch := newStallWatch(ctx, downloadStallTimeout)
	defer watch.stop()
	req, err := http.NewRequestWithContext(attemptCtx, http.MethodGet, rawURL, nil)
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
		if strings.Contains(err.Error(), "context canceled") {
			return fmt.Errorf("下载 %s 超时无数据（连接卡住），将断点重试", label)
		}
		return fmt.Errorf("下载 %s 失败: %w", label, err)
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusOK:
		offset = 0
	case http.StatusPartialContent:
		if start, _, total, ok := parseContentRange(resp.Header.Get("Content-Range")); ok {
			if start != offset && offset > 0 {
				// 服务端返回的起点与本地断点不一致，保守从该起点重写会导致文件空洞；
				// 删除旧分片后交给下一次重试从头下载。
				_ = os.Remove(part)
				return fmt.Errorf("下载 %s 的断点偏移不匹配（本地 %d，远端 %d），将重新下载", label, offset, start)
			}
			_ = total
		}
	case http.StatusRequestedRangeNotSatisfiable:
		_ = os.Remove(part)
		return fmt.Errorf("下载 %s 的断点已失效，将从头重试", label)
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

	buf := make([]byte, downloadReadBuffer)
	done := offset
	var written int64
	lastProgress := time.Now()
	for {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			watch.touch()
			if _, err := out.Write(buf[:n]); err != nil {
				return err
			}
			done += int64(n)
			written += int64(n)
			if time.Since(lastProgress) > 120*time.Millisecond {
				lastProgress = time.Now()
				if onProgress != nil {
					onProgress(done)
				}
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
				return fmt.Errorf("下载 %s 超过 %s 无数据（连接卡住），将断点重试", label, downloadStallTimeout)
			}
			return fmt.Errorf("下载 %s 中断: %w", label, readErr)
		}
	}
	if err := out.Sync(); err != nil {
		return err
	}
	if resp.ContentLength >= 0 && written != resp.ContentLength {
		return fmt.Errorf("下载 %s 不完整：本次收到 %d / %d 字节", label, written, resp.ContentLength)
	}
	if onProgress != nil {
		onProgress(done)
	}
	return nil
}

func segmentPath(part string, idx int) string {
	return fmt.Sprintf("%s.seg%d", part, idx)
}

func downloadSegmentOnce(ctx context.Context, rawURL, path string, start, end int64, label string, onDelta func(int64)) error {
	expected := end - start + 1
	var local int64
	if info, err := os.Stat(path); err == nil && !info.IsDir() {
		local = info.Size()
	}
	if local > expected {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
		local = 0
	}
	if local == expected {
		return nil
	}
	reqStart := start + local
	if err := acquireDownloadConn(ctx); err != nil {
		return err
	}
	defer releaseDownloadConn()

	attemptCtx, watch := newStallWatch(ctx, downloadStallTimeout)
	defer watch.stop()
	req, err := http.NewRequestWithContext(attemptCtx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	setDownloadHeaders(req)
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", reqStart, end))
	resp, err := downloadHTTP.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if attemptCtx.Err() != nil {
			return fmt.Errorf("下载 %s 分段超时无数据（连接卡住），将断点重试", label)
		}
		return fmt.Errorf("下载 %s 分段失败: %w", label, err)
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusPartialContent:
		s, _, _, ok := parseContentRange(resp.Header.Get("Content-Range"))
		if !ok || s != reqStart {
			return fmt.Errorf("下载 %s 分段响应范围异常: %s", label, resp.Header.Get("Content-Range"))
		}
	case http.StatusOK:
		return errRangeUnsupported
	case http.StatusRequestedRangeNotSatisfiable:
		_ = os.Remove(path)
		return fmt.Errorf("下载 %s 的分段断点已失效，将重新开始该分段", label)
	default:
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return fmt.Errorf("下载 %s 分段失败: HTTP %d %s", label, resp.StatusCode, truncateText(string(data), 160))
	}

	flags := os.O_CREATE | os.O_WRONLY
	if local > 0 {
		flags |= os.O_APPEND
	} else {
		flags |= os.O_TRUNC
	}
	out, err := os.OpenFile(path, flags, 0o644)
	if err != nil {
		return err
	}
	defer out.Close()

	buf := make([]byte, downloadReadBuffer)
	var written int64
	var pending int64
	lastProgress := time.Now()
	for {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			watch.touch()
			if _, err := out.Write(buf[:n]); err != nil {
				return err
			}
			written += int64(n)
			pending += int64(n)
			if time.Since(lastProgress) > 120*time.Millisecond {
				lastProgress = time.Now()
				if onDelta != nil && pending > 0 {
					onDelta(pending)
					pending = 0
				}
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
				return fmt.Errorf("下载 %s 分段超过 %s 无数据（连接卡住），将断点重试", label, downloadStallTimeout)
			}
			return fmt.Errorf("下载 %s 分段中断: %w", label, readErr)
		}
	}
	if err := out.Sync(); err != nil {
		return err
	}
	if resp.ContentLength >= 0 && written != resp.ContentLength {
		return fmt.Errorf("下载 %s 分段不完整：本次收到 %d / %d 字节", label, written, resp.ContentLength)
	}
	if onDelta != nil && pending > 0 {
		onDelta(pending)
	}
	return nil
}

func downloadSegmentWithRetry(ctx context.Context, rawURL, path string, start, end int64, label string, attempts int, onDelta func(int64)) error {
	var lastErr error
	for attempt := 1; attempt <= attempts; attempt++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		lastErr = downloadSegmentOnce(ctx, rawURL, path, start, end, label, onDelta)
		if lastErr == nil || errors.Is(lastErr, errRangeUnsupported) || ctx.Err() != nil {
			return lastErr
		}
		if attempt < attempts {
			logf("[WARN] %s 分段重试 %d/%d: %v", label, attempt, attempts-1, lastErr)
			select {
			case <-time.After(time.Duration(attempt) * time.Second):
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}
	return lastErr
}

func segmentArtifacts(part string) []string {
	matches, _ := filepath.Glob(part + ".seg*")
	return matches
}

func removePartArtifacts(part string) {
	_ = os.Remove(part)
	for _, p := range segmentArtifacts(part) {
		_ = os.Remove(p)
	}
}

func segmentBytesOnDisk(part string) int64 {
	var n int64
	for _, p := range segmentArtifacts(part) {
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			n += info.Size()
		}
	}
	return n
}

// downloadSegmentedFile 按 Range 并行下载多个分段，全部完成后按顺序合并为 part。
func downloadSegmentedFile(ctx context.Context, rawURL, part, label string, total int64, attempts int, onProgress func(done int64)) error {
	if total <= 0 {
		return errRangeUnsupported
	}
	segCount := downloadSegmentCount
	for segCount > 1 && total/int64(segCount) < downloadSegmentMinSize {
		segCount--
	}
	if segCount <= 1 {
		return errRangeUnsupported
	}
	segSize := (total + int64(segCount) - 1) / int64(segCount)

	type segRange struct {
		idx        int
		start, end int64
	}
	ranges := make([]segRange, 0, segCount)
	for i := 0; i < segCount; i++ {
		start := int64(i) * segSize
		if start >= total {
			break
		}
		end := start + segSize - 1
		if end >= total {
			end = total - 1
		}
		ranges = append(ranges, segRange{idx: i, start: start, end: end})
	}

	doneMu := sync.Mutex{}
	var doneSum int64
	for _, r := range ranges {
		if info, err := os.Stat(segmentPath(part, r.idx)); err == nil && !info.IsDir() {
			expected := r.end - r.start + 1
			sz := info.Size()
			if sz > expected {
				_ = os.Remove(segmentPath(part, r.idx))
				sz = 0
			}
			doneSum += sz
		}
	}
	if onProgress != nil && doneSum > 0 {
		onProgress(doneSum)
	}

	segCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var wg sync.WaitGroup
	errCh := make(chan error, len(ranges))
	for _, r := range ranges {
		wg.Add(1)
		go func(r segRange) {
			defer wg.Done()
			segLabel := fmt.Sprintf("%s [%d/%d]", label, r.idx+1, len(ranges))
			err := downloadSegmentWithRetry(segCtx, rawURL, segmentPath(part, r.idx), r.start, r.end, segLabel, attempts, func(delta int64) {
				if delta <= 0 {
					return
				}
				doneMu.Lock()
				doneSum += delta
				nowDone := doneSum
				doneMu.Unlock()
				if onProgress != nil {
					onProgress(nowDone)
				}
			})
			if err != nil {
				errCh <- err
				cancel()
			}
		}(r)
	}
	wg.Wait()
	close(errCh)
	var firstErr error
	for err := range errCh {
		if firstErr == nil {
			firstErr = err
		}
	}
	if firstErr != nil {
		if errors.Is(firstErr, errRangeUnsupported) {
			removePartArtifacts(part)
		}
		return firstErr
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}

	// 合并分片到 part。
	out, err := os.OpenFile(part, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	ok := false
	defer func() {
		_ = out.Close()
		if !ok {
			_ = os.Remove(part)
		}
	}()
	buf := make([]byte, downloadReadBuffer)
	var merged int64
	for _, r := range ranges {
		p := segmentPath(part, r.idx)
		info, err := os.Stat(p)
		expected := r.end - r.start + 1
		if err != nil {
			return fmt.Errorf("缺少分段文件 %s: %w", p, err)
		}
		if info.Size() != expected {
			return fmt.Errorf("分段 %s 不完整：%d / %d 字节", p, info.Size(), expected)
		}
		in, err := os.Open(p)
		if err != nil {
			return err
		}
		n, copyErr := io.CopyBuffer(out, in, buf)
		_ = in.Close()
		if copyErr != nil {
			return copyErr
		}
		merged += n
	}
	if err := out.Sync(); err != nil {
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	if merged != total {
		return fmt.Errorf("分段合并大小不一致：%d / %d", merged, total)
	}
	ok = true
	for _, r := range ranges {
		_ = os.Remove(segmentPath(part, r.idx))
	}
	if onProgress != nil {
		onProgress(total)
	}
	return nil
}

func humanRate(bytesPerSecond float64) string {
	if bytesPerSecond <= 1 {
		return "—"
	}
	return humanBytes(int64(bytesPerSecond)) + "/s"
}

func humanETA(seconds float64) string {
	if seconds <= 0 || seconds > 86400*7 {
		return "—"
	}
	if seconds < 60 {
		return fmt.Sprintf("%d 秒", int(seconds+0.5))
	}
	m := int(seconds / 60)
	if m < 60 {
		s := int(seconds) % 60
		if s > 0 {
			return fmt.Sprintf("%d 分 %d 秒", m, s)
		}
		return fmt.Sprintf("%d 分钟", m)
	}
	h := m / 60
	m = m % 60
	if m > 0 {
		return fmt.Sprintf("%d 小时 %d 分", h, m)
	}
	return fmt.Sprintf("%d 小时", h)
}
