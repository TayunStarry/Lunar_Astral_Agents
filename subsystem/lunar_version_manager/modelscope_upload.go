package main

// ==== ModelScope 上传（推理引擎运行库） ====
//
// 认证方式：ModelScope 个人访问令牌（https://modelscope.cn/my/myaccesstoken），
// 不走账号密码登录。令牌从 local_data/config/version_manager.yaml 的
// modelscope.token，或环境变量 LUNAR_MODELSCOPE_TOKEN / MODELSCOPE_API_TOKEN 读取。
//
// 上传流程与官方 SDK 保持一致：
//  1. POST /api/v1/repos/models/{repo}/info/lfs/objects/batch 获取预签名上传地址
//  2. PUT 预签名地址上传文件内容（大于 64 KiB 或 LFS 后缀走 LFS）
//  3. POST /api/v1/repos/models/{repo}/commit/{revision} 提交文件操作
//
// 仓库路径保持 engine/...，与模型目录中的运行库下载地址一致。

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	modelscopeDefaultBaseURL = "https://www.modelscope.cn"
	modelscopeLFSThreshold   = 64 * 1024
)

var modelscopeLFSMetadataNames = map[string]bool{
	"readme.md":          true,
	".gitattributes":     true,
	".gitignore":         true,
	"configuration.json": true,
	"configuration.yaml": true,
	"configuration.yml":  true,
	"config.json":        true,
}

var modelscopeLFSSuffixes = map[string]bool{
	".7z": true, ".arrow": true, ".bin": true, ".bz2": true, ".ckpt": true,
	".ftz": true, ".gz": true, ".h5": true, ".joblib": true, ".mlmodel": true,
	".model": true, ".msgpack": true, ".npy": true, ".npz": true, ".onnx": true,
	".ot": true, ".parquet": true, ".pb": true, ".pickle": true, ".pkl": true,
	".pt": true, ".pth": true, ".rar": true, ".safetensors": true, ".tar": true,
	".tflite": true, ".tgz": true, ".wasm": true, ".xz": true, ".zip": true,
	".zst": true,
}

type modelscopeClient struct {
	baseURL  string
	token    string
	repo     string
	revision string
	http     *http.Client
}

func newModelScopeClient(token string) *modelscopeClient {
	return &modelscopeClient{
		baseURL:  modelscopeDefaultBaseURL,
		token:    strings.TrimSpace(token),
		repo:     runtimeModelRepo,
		revision: runtimeModelRevision,
		http:     &http.Client{},
	}
}

type modelscopeHTTPError struct {
	Status  int
	Message string
}

func (e *modelscopeHTTPError) Error() string {
	return fmt.Sprintf("ModelScope HTTP %d: %s", e.Status, e.Message)
}

func (c *modelscopeClient) authHeaders() map[string]string {
	return map[string]string{
		"Authorization": "Bearer " + c.token,
		"Cookie":        "m_session_id=" + c.token + "; modelscope_session=" + c.token,
		"User-Agent":    "LunarVersionManager/3",
		"X-Request-ID":  randomToken(),
	}
}

func (c *modelscopeClient) endpoint(path string) string {
	if strings.HasPrefix(path, "http://") || strings.HasPrefix(path, "https://") {
		return path
	}
	return strings.TrimRight(c.baseURL, "/") + "/" + strings.TrimLeft(path, "/")
}

func unwrapModelScopeData(raw []byte) []byte {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil {
		return raw
	}
	for _, key := range []string{"Data", "data"} {
		if v, ok := doc[key]; ok && len(v) > 0 && string(v) != "null" {
			return v
		}
	}
	return raw
}

func modelscopeEnvelopeError(raw []byte) error {
	var doc struct {
		Success    *bool           `json:"Success"`
		SuccessLow *bool           `json:"success"`
		Code       json.RawMessage `json:"Code"`
		CodeLow    json.RawMessage `json:"code"`
		Message    string          `json:"Message"`
		MessageLow string          `json:"message"`
		RequestID  string          `json:"RequestId"`
		RequestID2 string          `json:"request_id"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil
	}
	failed := (doc.Success != nil && !*doc.Success) || (doc.SuccessLow != nil && !*doc.SuccessLow)
	code := ""
	if len(doc.Code) > 0 {
		code = strings.Trim(string(doc.Code), `"`)
	} else if len(doc.CodeLow) > 0 {
		code = strings.Trim(string(doc.CodeLow), `"`)
	}
	if n, err := strconv.Atoi(code); err == nil && n >= 400 {
		failed = true
	}
	if !failed {
		return nil
	}
	msg := doc.Message
	if msg == "" {
		msg = doc.MessageLow
	}
	if msg == "" {
		msg = strings.TrimSpace(string(raw))
	}
	req := doc.RequestID
	if req == "" {
		req = doc.RequestID2
	}
	if req != "" {
		return fmt.Errorf("%s（request_id: %s）", msg, req)
	}
	return errors.New(msg)
}

func (c *modelscopeClient) doJSON(ctx context.Context, method, path string, payload any, out any) ([]byte, error) {
	var body io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.endpoint(path), body)
	if err != nil {
		return nil, err
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range c.authHeaders() {
		req.Header.Set(k, v)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := strings.TrimSpace(string(data))
		if envErr := modelscopeEnvelopeError(data); envErr != nil {
			msg = envErr.Error()
		}
		if msg == "" {
			msg = resp.Status
		}
		return data, &modelscopeHTTPError{Status: resp.StatusCode, Message: msg}
	}
	if err := modelscopeEnvelopeError(data); err != nil {
		return data, err
	}
	if out != nil {
		unwrapped := unwrapModelScopeData(data)
		if err := json.Unmarshal(unwrapped, out); err != nil {
			return data, fmt.Errorf("解析 ModelScope 响应失败: %w", err)
		}
	}
	return data, nil
}

func retryableModelScopeError(err error) bool {
	if err == nil {
		return false
	}
	var httpErr *modelscopeHTTPError
	if errors.As(err, &httpErr) {
		return httpErr.Status == http.StatusTooManyRequests || httpErr.Status >= 500
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	return true
}

func waitRetry(ctx context.Context, attempt int) error {
	delay := time.Duration(attempt) * time.Second
	if delay > 5*time.Second {
		delay = 5 * time.Second
	}
	t := time.NewTimer(delay)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func firstStringField(doc map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := doc[k]; ok {
			if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
	}
	return ""
}

// preflight 校验访问令牌与目标仓库可访问性，返回登录账号名（若可解析）。
func (c *modelscopeClient) preflight(ctx context.Context) (string, error) {
	if c.token == "" {
		return "", fmt.Errorf("未配置 ModelScope 访问令牌（local_data/config/version_manager.yaml 的 modelscope.token，或环境变量 LUNAR_MODELSCOPE_TOKEN / MODELSCOPE_API_TOKEN；令牌在 https://modelscope.cn/my/myaccesstoken 获取）")
	}
	var user map[string]any
	if _, err := c.doJSON(ctx, http.MethodGet, "/openapi/v1/users/me", nil, &user); err != nil {
		return "", fmt.Errorf("ModelScope 令牌校验失败: %w", err)
	}
	username := firstStringField(user, "Username", "username", "name", "preferred_username")
	if _, err := c.doJSON(ctx, http.MethodGet, "/api/v1/models/"+c.repo, nil, nil); err != nil {
		return "", fmt.Errorf("读取 ModelScope 仓库 %s 失败: %w", c.repo, err)
	}
	return username, nil
}

func (c *modelscopeClient) listRepoFiles(ctx context.Context) (map[string]remoteFileMeta, error) {
	q := url.Values{}
	q.Set("Revision", c.revision)
	q.Set("Recursive", "true")
	var doc struct {
		Files []struct {
			Path   string `json:"Path"`
			Type   string `json:"Type"`
			Size   int64  `json:"Size"`
			Sha256 string `json:"Sha256"`
		} `json:"Files"`
	}
	path := fmt.Sprintf("/api/v1/models/%s/repo/files?%s", c.repo, q.Encode())
	if _, err := c.doJSON(ctx, http.MethodGet, path, nil, &doc); err != nil {
		return nil, err
	}
	out := map[string]remoteFileMeta{}
	for _, f := range doc.Files {
		if f.Type != "blob" {
			continue
		}
		out[f.Path] = remoteFileMeta{Size: f.Size, SHA256: strings.ToLower(f.Sha256)}
	}
	return out, nil
}

type modelscopeLFSBatchResponse struct {
	Objects []struct {
		Oid     string `json:"oid"`
		Size    int64  `json:"size"`
		Actions struct {
			Upload struct {
				Href   string            `json:"href"`
				Header map[string]string `json:"header"`
			} `json:"upload"`
		} `json:"actions"`
		Error *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	} `json:"objects"`
}

func (c *modelscopeClient) lfsBatch(ctx context.Context, oid string, size int64) (string, map[string]string, error) {
	payload := map[string]any{
		"operation": "upload",
		"objects":   []map[string]any{{"oid": oid, "size": size}},
	}
	path := fmt.Sprintf("/api/v1/repos/models/%s/info/lfs/objects/batch", c.repo)
	var resp modelscopeLFSBatchResponse
	if _, err := c.doJSON(ctx, http.MethodPost, path, payload, &resp); err != nil {
		return "", nil, err
	}
	for _, obj := range resp.Objects {
		if obj.Oid != "" && obj.Oid != oid {
			continue
		}
		if obj.Error != nil && obj.Error.Message != "" {
			return "", nil, fmt.Errorf("ModelScope LFS 校验失败: %s", obj.Error.Message)
		}
		if obj.Actions.Upload.Href == "" {
			return "", nil, nil
		}
		return obj.Actions.Upload.Href, obj.Actions.Upload.Header, nil
	}
	return "", nil, nil
}

type modelscopeProgressReader struct {
	r      io.Reader
	onRead func(int64)
	read   int64
}

func (p *modelscopeProgressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	if n > 0 {
		p.read += int64(n)
		if p.onRead != nil {
			p.onRead(p.read)
		}
	}
	return n, err
}

func (c *modelscopeClient) putBlob(ctx context.Context, href string, localPath string, size int64, extraHeaders map[string]string, onBytes func(int64)) error {
	target := c.endpoint(href)
	var lastErr error
	for attempt := 1; attempt <= 3; attempt++ {
		f, err := os.Open(localPath)
		if err != nil {
			return err
		}
		pr := &modelscopeProgressReader{r: f, onRead: onBytes}
		req, err := http.NewRequestWithContext(ctx, http.MethodPut, target, pr)
		if err != nil {
			f.Close()
			return err
		}
		req.ContentLength = size
		headers := c.authHeaders()
		for k, v := range extraHeaders {
			headers[k] = v
		}
		if strings.TrimSpace(headers["Content-Type"]) == "" {
			headers["Content-Type"] = "application/octet-stream"
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, err := c.http.Do(req)
		if err == nil {
			data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
			resp.Body.Close()
			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				f.Close()
				return nil
			}
			msg := strings.TrimSpace(string(data))
			if envErr := modelscopeEnvelopeError(data); envErr != nil {
				msg = envErr.Error()
			}
			if msg == "" {
				msg = resp.Status
			}
			lastErr = &modelscopeHTTPError{Status: resp.StatusCode, Message: msg}
		} else {
			lastErr = err
		}
		f.Close()
		if !retryableModelScopeError(lastErr) || attempt == 3 {
			return fmt.Errorf("上传 %s 到 ModelScope 失败: %w", filepath.Base(localPath), lastErr)
		}
		if err := waitRetry(ctx, attempt); err != nil {
			return err
		}
	}
	return lastErr
}

type modelscopeCommitAction struct {
	Action   string `json:"action"`
	Path     string `json:"path"`
	Type     string `json:"type"`
	Size     int64  `json:"size"`
	SHA256   string `json:"sha256"`
	Content  string `json:"content"`
	Encoding string `json:"encoding"`
}

func (c *modelscopeClient) commit(ctx context.Context, message string, actions []modelscopeCommitAction) error {
	payload := map[string]any{
		"commit_message": message,
		"actions":        actions,
	}
	path := fmt.Sprintf("/api/v1/repos/models/%s/commit/%s", c.repo, c.revision)
	var lastErr error
	for attempt := 1; attempt <= 3; attempt++ {
		if _, err := c.doJSON(ctx, http.MethodPost, path, payload, nil); err == nil {
			return nil
		} else {
			lastErr = err
		}
		if !retryableModelScopeError(lastErr) || attempt == 3 {
			return fmt.Errorf("提交 ModelScope 文件变更失败: %w", lastErr)
		}
		if err := waitRetry(ctx, attempt); err != nil {
			return err
		}
	}
	return lastErr
}

func isModelScopeLFS(repoPath string, size int64) bool {
	if modelscopeLFSMetadataNames[strings.ToLower(filepath.Base(repoPath))] {
		return false
	}
	if size > modelscopeLFSThreshold {
		return true
	}
	return modelscopeLFSSuffixes[strings.ToLower(filepath.Ext(repoPath))]
}

type engineUploadFile struct {
	abs      string
	repoPath string
	name     string
	size     int64
	sha256   string
}

func collectEngineFiles(root, engineDir string) ([]engineUploadFile, error) {
	abs := strings.TrimSpace(engineDir)
	if abs == "" {
		abs = "local_data/engine"
	}
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(root, filepath.FromSlash(strings.TrimPrefix(strings.ReplaceAll(abs, `\`, "/"), "./")))
	}
	info, err := os.Stat(abs)
	if err != nil || !info.IsDir() {
		return nil, fmt.Errorf("推理引擎目录不可用: %s", abs)
	}
	var out []engineUploadFile
	err = filepath.WalkDir(abs, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		name := d.Name()
		if strings.HasPrefix(name, ".") {
			return nil
		}
		rel, err := filepath.Rel(abs, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if strings.HasPrefix(rel, "../") {
			return nil
		}
		info, err := d.Info()
		if err != nil || !info.Mode().IsRegular() {
			return nil
		}
		out = append(out, engineUploadFile{
			abs:      p,
			repoPath: "engine/" + rel,
			name:     rel,
			size:     info.Size(),
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool { return out[i].repoPath < out[j].repoPath })
	return out, nil
}

// RuntimeUploadResult 一次 ModelScope 引擎运行库上传的摘要。
type RuntimeUploadResult struct {
	Total    int    `json:"total"`
	Uploaded int    `json:"uploaded"`
	Skipped  int    `json:"skipped"`
	Bytes    int64  `json:"bytes"`
	Repo     string `json:"repo"`
	Homepage string `json:"homepage"`
}

func uploadEngineToModelScope(ctx context.Context, c *modelscopeClient, root, engineDir, version string, report func(Progress)) (*RuntimeUploadResult, error) {
	if report == nil {
		report = func(Progress) {}
	}
	if c == nil || c.token == "" {
		return nil, fmt.Errorf("未配置 ModelScope 访问令牌")
	}
	files, err := collectEngineFiles(root, engineDir)
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("推理引擎目录中没有可上传的运行库文件")
	}
	report(Progress{Phase: "runtime", Percent: 0, Message: "读取 ModelScope 仓库文件清单"})
	remote, err := c.listRepoFiles(ctx)
	if err != nil {
		return nil, fmt.Errorf("读取 ModelScope 仓库 %s 文件清单失败: %w", c.repo, err)
	}
	result := &RuntimeUploadResult{
		Total:    len(files),
		Repo:     c.repo,
		Homepage: runtimeModelHomepage,
	}
	var changed []engineUploadFile
	var totalBytes int64
	for i := range files {
		f := &files[i]
		report(Progress{Phase: "runtime", Percent: 0, Message: fmt.Sprintf("校验引擎运行库 %d/%d %s", i+1, len(files), f.name)})
		sum, err := hashFileSHA256(f.abs)
		if err != nil {
			return nil, fmt.Errorf("计算引擎文件哈希失败 %s: %w", f.name, err)
		}
		f.sha256 = strings.ToLower(sum)
		if meta, ok := remote[f.repoPath]; ok && meta.Size == f.size && strings.EqualFold(meta.SHA256, f.sha256) {
			result.Skipped++
			continue
		}
		changed = append(changed, *f)
		totalBytes += f.size
	}
	if len(changed) == 0 {
		report(Progress{Phase: "runtime", Percent: 100, Message: fmt.Sprintf("引擎运行库已是最新（%d 个文件未变化）", result.Skipped)})
		logf("[INFO] ModelScope 引擎运行库已是最新：%s · %d 个文件未变化", c.repo, result.Skipped)
		return result, nil
	}

	var actions []modelscopeCommitAction
	var uploadedBytes int64
	lastReport := time.Time{}
	for i, f := range changed {
		action := "create"
		if _, ok := remote[f.repoPath]; ok {
			action = "update"
		}
		report(Progress{Phase: "runtime", Percent: percent64(uploadedBytes, totalBytes), Message: fmt.Sprintf("上传引擎运行库 %d/%d %s", i+1, len(changed), f.name)})
		if isModelScopeLFS(f.repoPath, f.size) {
			href, headers, err := c.lfsBatch(ctx, f.sha256, f.size)
			if err != nil {
				return nil, err
			}
			if href != "" {
				baseSent := uploadedBytes
				err = c.putBlob(ctx, href, f.abs, f.size, headers, func(sent int64) {
					now := time.Now()
					if now.Sub(lastReport) < 250*time.Millisecond && sent < f.size {
						return
					}
					lastReport = now
					report(Progress{Phase: "runtime", Percent: percent64(baseSent+sent, totalBytes), Message: fmt.Sprintf("上传引擎运行库 %s %s / %s", f.name, humanBytes(baseSent+sent), humanBytes(totalBytes))})
				})
				if err != nil {
					return nil, err
				}
			}
			actions = append(actions, modelscopeCommitAction{
				Action: action, Path: f.repoPath, Type: "lfs",
				Size: f.size, SHA256: f.sha256, Content: "", Encoding: "",
			})
		} else {
			data, err := os.ReadFile(f.abs)
			if err != nil {
				return nil, fmt.Errorf("读取引擎文件失败 %s: %w", f.name, err)
			}
			actions = append(actions, modelscopeCommitAction{
				Action: action, Path: f.repoPath, Type: "normal",
				Size: f.size, SHA256: "", Content: base64.StdEncoding.EncodeToString(data), Encoding: "base64",
			})
		}
		uploadedBytes += f.size
		result.Uploaded++
		result.Bytes += f.size
		report(Progress{Phase: "runtime", Percent: percent64(uploadedBytes, totalBytes), Message: fmt.Sprintf("已上传 %d/%d 个引擎文件", i+1, len(changed))})
	}
	report(Progress{Phase: "runtime", Percent: 98, Message: fmt.Sprintf("提交 ModelScope 变更（%d 个文件）", len(actions))})
	message := fmt.Sprintf("更新推理引擎运行库 %s", version)
	if strings.TrimSpace(version) == "" {
		message = "更新推理引擎运行库"
	}
	if err := c.commit(ctx, message, actions); err != nil {
		return nil, err
	}
	report(Progress{Phase: "runtime", Percent: 100, Message: fmt.Sprintf("引擎运行库已上传（%d 个文件，%s）", result.Uploaded, humanBytes(result.Bytes))})
	logf("[INFO] ModelScope 引擎运行库已更新：%s · 上传 %d 个文件（%s）· 跳过 %d 个未变化文件", c.repo, result.Uploaded, humanBytes(result.Bytes), result.Skipped)
	return result, nil
}
