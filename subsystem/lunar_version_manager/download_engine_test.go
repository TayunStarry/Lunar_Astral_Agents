package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"testing"
	"time"
)

func sha256Bytes(b []byte) [32]byte { return sha256.Sum256(b) }

func TestDownloadModelSegmentedRangeAndStallRecovery(t *testing.T) {
	oldStall, oldThreshold, oldCount, oldMin := downloadStallTimeout, downloadSegmentThreshold, downloadSegmentCount, downloadSegmentMinSize
	downloadStallTimeout = 180 * time.Millisecond
	downloadSegmentThreshold = 1
	downloadSegmentCount = 4
	downloadSegmentMinSize = 1
	defer func() {
		downloadStallTimeout, downloadSegmentThreshold, downloadSegmentCount, downloadSegmentMinSize = oldStall, oldThreshold, oldCount, oldMin
	}()

	body := make([]byte, 1<<20)
	for i := range body {
		body[i] = byte((i*31 + i/253) & 0xff)
	}
	total := int64(len(body))
	var stalled atomic.Bool
	stallCanceled := make(chan bool, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rangeHdr := r.Header.Get("Range")
		if rangeHdr == "" {
			http.Error(w, "range required", http.StatusBadRequest)
			return
		}
		var s, e int64
		if _, err := fmt.Sscanf(rangeHdr, "bytes=%d-%d", &s, &e); err != nil {
			http.Error(w, "bad range", http.StatusBadRequest)
			return
		}
		if s == 0 && e == 0 {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-0/%d", total))
			w.Header().Set("Content-Length", "1")
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(body[:1])
			return
		}
		if e < 0 || e >= total {
			e = total - 1
		}
		if s >= total || e < s {
			http.Error(w, "bad range", http.StatusRequestedRangeNotSatisfiable)
			return
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", s, e, total))
		w.Header().Set("Content-Length", strconv.FormatInt(e-s+1, 10))
		w.WriteHeader(http.StatusPartialContent)
		section := body[s : e+1]
		if s == total/4 && !stalled.Swap(true) {
			half := len(section) / 2
			_, _ = w.Write(section[:half])
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			select {
			case <-r.Context().Done():
				stallCanceled <- true
			case <-time.After(3 * time.Second):
				stallCanceled <- false
			}
			return
		}
		_, _ = w.Write(section)
	}))
	defer srv.Close()

	root := t.TempDir()
	target := "local_data/models/big.bin"
	entry := &ModelEntry{ID: "big", Name: "Big", Files: []ModelFile{{
		Role: "model", URL: srv.URL + "/big.bin", Target: target,
		Size: total, SHA256: fmt.Sprintf("%x", sha256Bytes(body)), CloudVerified: true,
	}}}
	if err := downloadModelEntry(context.Background(), &ManagerConfig{DownloadRetries: 3}, root, entry, nil); err != nil {
		t.Fatalf("分段下载应完成: %v", err)
	}
	select {
	case canceled := <-stallCanceled:
		if !canceled {
			t.Fatal("读空闲超时未触发连接取消")
		}
	default:
		t.Fatal("测试服务器未进入模拟卡住分支")
	}
	abs := filepath.Join(root, filepath.FromSlash(target))
	got, err := os.ReadFile(abs)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(body) {
		t.Fatalf("分段下载内容错误: got %d bytes want %d", len(got), len(body))
	}
	if matches, _ := filepath.Glob(abs + ".part*"); len(matches) > 0 {
		t.Fatalf("下载完成后不应残留临时文件: %v", matches)
	}
}

func TestDownloadModelParallelFiles(t *testing.T) {
	bodies := map[string][]byte{
		"a.bin": []byte("parallel-file-a"),
		"b.bin": []byte("parallel-file-b"),
	}
	var active, maxActive int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cur := atomic.AddInt32(&active, 1)
		for {
			prev := atomic.LoadInt32(&maxActive)
			if cur <= prev || atomic.CompareAndSwapInt32(&maxActive, prev, cur) {
				break
			}
		}
		defer atomic.AddInt32(&active, -1)
		time.Sleep(220 * time.Millisecond)
		data, ok := bodies[filepath.Base(r.URL.Path)]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(data)
	}))
	defer srv.Close()
	root := t.TempDir()
	var files []ModelFile
	for name, data := range bodies {
		files = append(files, ModelFile{
			Role: "model", URL: srv.URL + "/" + name, Target: "local_data/models/" + name,
			Size: int64(len(data)), SHA256: fmt.Sprintf("%x", sha256Bytes(data)), CloudVerified: true,
		})
	}
	entry := &ModelEntry{ID: "parallel", Name: "Parallel", Files: files}
	if err := downloadModelEntry(context.Background(), &ManagerConfig{DownloadRetries: 2}, root, entry, nil); err != nil {
		t.Fatalf("并行下载失败: %v", err)
	}
	if atomic.LoadInt32(&maxActive) < 2 {
		t.Fatalf("多文件应并行下载，实际最大并发=%d", maxActive)
	}
	for name, data := range bodies {
		got, err := os.ReadFile(filepath.Join(root, "local_data", "models", name))
		if err != nil || string(got) != string(data) {
			t.Fatalf("文件 %s 内容错误: %v %q", name, err, string(got))
		}
	}
}
