package main

// ==== 本地模型文件哈希缓存 ====
//
// 模型文件体积可达数十 GB，不能在每次打开模型库时重复全量哈希。
// 缓存按「相对路径 + 大小 + 修改时间」失效，存放在 .update/cache/model_hashes.json。
// 首次遇到未缓存的大文件时由后台协程计算，模型库页面先显示「校验中」，完成后
// 下一次轮询刷新为「已就绪 / 可升级」。

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type hashCacheEntry struct {
	Size    int64  `json:"size"`
	ModTime int64  `json:"mtime"`
	SHA256  string `json:"sha256"`
}

type hashCacheDoc struct {
	Schema  int                       `json:"schema"`
	Entries map[string]hashCacheEntry `json:"entries"`
}

var (
	hashCacheMu   sync.Mutex
	hashCacheDocs = map[string]*hashCacheDoc{}
	hashInflight  = map[string]bool{}
	hashSem       = make(chan struct{}, 2)
	hashHighSem   = make(chan struct{}, 1)
)

func hashCachePath(root string) string {
	return filepath.Join(updateRoot(root), "cache", "model_hashes.json")
}

func normalizeHashKey(target string) string {
	return filepath.ToSlash(filepath.Clean(filepath.FromSlash(target)))
}

func loadHashCacheLocked(root string) *hashCacheDoc {
	key := filepath.Clean(root)
	if doc, ok := hashCacheDocs[key]; ok {
		return doc
	}
	doc := &hashCacheDoc{Schema: 1, Entries: map[string]hashCacheEntry{}}
	var onDisk hashCacheDoc
	if err := readJSONFile(hashCachePath(root), &onDisk); err == nil {
		if onDisk.Entries != nil {
			doc.Entries = onDisk.Entries
		}
	}
	hashCacheDocs[key] = doc
	return doc
}

func lookupLocalFileHash(root, target string, info os.FileInfo) (string, bool) {
	if info == nil || info.IsDir() {
		return "", false
	}
	key := normalizeHashKey(target)
	hashCacheMu.Lock()
	defer hashCacheMu.Unlock()
	doc := loadHashCacheLocked(root)
	e, ok := doc.Entries[key]
	if !ok || e.Size != info.Size() || e.ModTime != info.ModTime().UnixNano() || len(e.SHA256) != 64 {
		return "", false
	}
	return e.SHA256, true
}

func rememberLocalFileHash(root, target string, info os.FileInfo, sum string) {
	if info == nil || info.IsDir() || len(sum) != 64 {
		return
	}
	key := normalizeHashKey(target)
	hashCacheMu.Lock()
	defer hashCacheMu.Unlock()
	doc := loadHashCacheLocked(root)
	doc.Entries[key] = hashCacheEntry{Size: info.Size(), ModTime: info.ModTime().UnixNano(), SHA256: strings.ToLower(sum)}
	if err := writeJSONAtomic(hashCachePath(root), doc); err != nil {
		logf("[WARN] 写入本地模型哈希缓存失败: %v", err)
	}
}

// localFileHashSync 优先读缓存；未命中时同步计算并写回缓存。
func localFileHashSync(root, target, abs string, info os.FileInfo) (string, error) {
	if info == nil {
		var err error
		info, err = os.Stat(abs)
		if err != nil {
			return "", err
		}
	}
	if sum, ok := lookupLocalFileHash(root, target, info); ok {
		return sum, nil
	}
	sum, err := hashFileSHA256(abs)
	if err != nil {
		return "", err
	}
	after, err := os.Stat(abs)
	if err == nil && !after.IsDir() && after.Size() == info.Size() && after.ModTime().Equal(info.ModTime()) {
		rememberLocalFileHash(root, target, after, sum)
	}
	return sum, nil
}

// startBackgroundHash 为未缓存的本地文件启动一次去重后的后台哈希计算。
func startBackgroundHash(root, target, abs string) {
	startBackgroundHashPrioritized(root, target, abs, false)
}

// engineHashPriority 引擎运行库文件优先完成校验，避免被大模型权重队列阻塞。
func engineHashPriority(target string) bool {
	t := strings.ToLower(filepath.ToSlash(target))
	return strings.HasPrefix(t, "local_data/engine/") || strings.HasSuffix(t, ".dll") || strings.HasSuffix(t, ".exe")
}

func startBackgroundHashPrioritized(root, target, abs string, high bool) {
	rootKey := filepath.Clean(root)
	flightKey := rootKey + "|" + normalizeHashKey(target)
	hashCacheMu.Lock()
	if hashInflight[flightKey] {
		hashCacheMu.Unlock()
		return
	}
	hashInflight[flightKey] = true
	hashCacheMu.Unlock()

	go func() {
		defer func() {
			hashCacheMu.Lock()
			delete(hashInflight, flightKey)
			hashCacheMu.Unlock()
		}()
		info, err := os.Stat(abs)
		if err != nil || info.IsDir() {
			return
		}
		if _, ok := lookupLocalFileHash(root, target, info); ok {
			return
		}
		if high {
			hashHighSem <- struct{}{}
			defer func() { <-hashHighSem }()
		} else {
			hashSem <- struct{}{}
			defer func() { <-hashSem }()
		}
		sum, err := hashFileSHA256(abs)
		if err != nil {
			logf("[WARN] 计算模型文件哈希失败 %s: %v", abs, err)
			return
		}
		after, err := os.Stat(abs)
		if err == nil && !after.IsDir() && after.Size() == info.Size() && after.ModTime().Equal(info.ModTime()) {
			rememberLocalFileHash(root, target, after, sum)
		}
	}()
}

// localFileHashInfo 用于日志与错误提示的简短描述。
func localFileHashInfo(info os.FileInfo) string {
	if info == nil {
		return "0 字节"
	}
	return fmt.Sprintf("%d 字节 / %s", info.Size(), time.Unix(info.ModTime().Unix(), 0).Format("2006-01-02 15:04:05"))
}
