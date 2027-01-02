package main

// upstream.go：Lunar_Harness 存活探测与模型 HTTP API 转发。
//
// 本应用只依赖外部已运行的 Lunar_Harness 进程：启动与调用方均只做健康检查，
// 不会主动拉起、重启或关闭宿主。宿主未运行时应由用户先启动 Lunar_Harness。

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

type Upstream struct {
	baseURL string
	client  *http.Client

	ensureMu sync.Mutex
	mu       sync.Mutex
	ready    bool
	lastErr  string
}

type LiveModels struct {
	Data    []map[string]any
	Slots   []map[string]any
	Enabled bool
}

func NewUpstream(app *App) *Upstream {
	base := app.HarnessURL
	if base == "" {
		base = fmt.Sprintf("http://127.0.0.1:%d", app.HarnessPort)
	}
	return &Upstream{
		baseURL: strings.TrimRight(base, "/"),
		client:  &http.Client{Timeout: 2 * time.Second},
	}
}

func (u *Upstream) BaseURL() string { return u.baseURL }

func (u *Upstream) Snapshot() map[string]any {
	u.mu.Lock()
	defer u.mu.Unlock()
	return map[string]any{
		"url":   u.baseURL,
		"ready": u.ready,
		"error": u.lastErr,
	}
}

func (u *Upstream) SnapshotReady(ready bool) map[string]any {
	s := u.Snapshot()
	s["ready"] = ready
	return s
}

func (u *Upstream) setState(ready bool, errText string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.ready = ready
	if errText != "" || ready {
		u.lastErr = errText
	}
}

func (u *Upstream) QuickStatus(ctx context.Context) (bool, error) {
	ok, err := u.checkReady(ctx)
	if ok {
		u.setState(true, "")
		return true, nil
	}
	msg := upstreamUnavailableMessage(u.baseURL, err)
	u.setState(false, msg)
	return false, errors.New(msg)
}

func (u *Upstream) checkReady(ctx context.Context) (bool, error) {
	cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodGet, u.baseURL+"/agent/models", nil)
	if err != nil {
		return false, err
	}
	resp, err := u.client.Do(req)
	if err != nil {
		return false, fmt.Errorf("无法连接 %s", u.baseURL)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false, fmt.Errorf("健康检查失败（HTTP %d）", resp.StatusCode)
	}
	var data struct {
		Data []map[string]any `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&data); err != nil {
		return false, fmt.Errorf("模型清单无法解析")
	}
	return true, nil
}

func upstreamUnavailableMessage(baseURL string, err error) string {
	reason := ""
	if err != nil {
		reason = strings.TrimSpace(err.Error())
	}
	if reason == "" {
		reason = "未检测到 Lunar_Harness"
	}
	return fmt.Sprintf("Lunar_Harness 未运行（%s，%s）：请先启动 Lunar_Harness 进程后重试", baseURL, reason)
}

// Ensure 仅确认 Lunar_Harness 正在运行并可供模型接口使用；不会拉起宿主进程。
func (u *Upstream) Ensure(ctx context.Context) error {
	u.ensureMu.Lock()
	defer u.ensureMu.Unlock()
	ok, err := u.checkReady(ctx)
	if ok {
		u.setState(true, "")
		return nil
	}
	msg := upstreamUnavailableMessage(u.baseURL, err)
	u.setState(false, msg)
	return errors.New(msg)
}

func (u *Upstream) LiveModels(ctx context.Context) *LiveModels {
	cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodGet, u.baseURL+"/agent/models", nil)
	if err != nil {
		return nil
	}
	resp, err := u.client.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	var raw struct {
		Data    []map[string]any `json:"data"`
		Slots   []map[string]any `json:"slots"`
		Enabled *bool            `json:"enabled"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&raw) != nil {
		return nil
	}
	live := &LiveModels{Data: raw.Data, Slots: raw.Slots, Enabled: true}
	if raw.Enabled != nil {
		live.Enabled = *raw.Enabled
	}
	return live
}

// BroadcasterSlot 查询宿主 TTS 引擎槽位（单载，任一时刻至多一个引擎在位）。
// 返回 nil 表示宿主尚未启动、旧版无此端点或请求失败。
func (u *Upstream) BroadcasterSlot(ctx context.Context) map[string]any {
	cctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodGet, u.baseURL+"/broadcaster/status", nil)
	if err != nil {
		return nil
	}
	resp, err := u.client.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	var raw struct {
		Slot map[string]any `json:"slot"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&raw) != nil {
		return nil
	}
	return raw.Slot
}

func (u *Upstream) GetJSON(ctx context.Context, endpoint string) ([]byte, int, error) {
	if u == nil {
		return nil, 0, fmt.Errorf("Lunar_Harness 未连接")
	}
	url := u.baseURL + endpoint
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, 0, err
	}
	client := &http.Client{Timeout: 8 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("调用 Lunar_Harness 接口失败：%w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, resp.StatusCode, fmt.Errorf("读取 Lunar_Harness 接口响应失败：%w", err)
	}
	return body, resp.StatusCode, nil
}

func (u *Upstream) PostJSON(ctx context.Context, endpoint string, payload any) ([]byte, int, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, 0, fmt.Errorf("请求序列化失败: %w", err)
	}
	url := u.baseURL + endpoint
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(raw))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{}
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("调用 Lunar_Harness 模型接口失败：%w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 128<<20))
	if err != nil {
		return nil, resp.StatusCode, fmt.Errorf("读取模型接口响应失败：%w", err)
	}
	return body, resp.StatusCode, nil
}

func (u *Upstream) GetTask(ctx context.Context, taskID string) (map[string]any, bool) {
	cctx, cancel := context.WithTimeout(ctx, 900*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodGet, u.baseURL+"/art/api/tasks?key=art:"+taskID, nil)
	if err != nil {
		return nil, false
	}
	client := &http.Client{}
	resp, err := client.Do(req)
	if err != nil {
		return nil, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, false
	}
	var data struct {
		Tasks []map[string]any `json:"tasks"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&data) != nil {
		return nil, false
	}
	for _, task := range data.Tasks {
		if stringField(task, "key") == "art:"+taskID {
			return task, true
		}
	}
	return nil, false
}

// ==== JSON / 请求辅助 ====

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeRawJSON(w http.ResponseWriter, status int, raw []byte) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if len(raw) == 0 {
		_, _ = w.Write([]byte(`{}`))
		return
	}
	_, _ = w.Write(raw)
}

func writeJSONError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]any{"error": message})
}

func decodeJSONBody(r *http.Request, dest any) error {
	dec := json.NewDecoder(io.LimitReader(r.Body, 160<<20))
	if err := dec.Decode(dest); err != nil {
		return fmt.Errorf("请求体不是有效 JSON：%w", err)
	}
	return nil
}

func contextWithTimeout(r *http.Request, d time.Duration) (context.Context, context.CancelFunc) {
	// 生成任务不随页面刷新或代理断连被取消，统一使用独立后台超时上下文。
	return context.WithTimeout(context.Background(), d)
}

func extractAPIError(body []byte, fallback string) string {
	if len(body) > 0 {
		var data map[string]any
		if json.Unmarshal(body, &data) == nil {
			if e, ok := data["error"]; ok {
				switch v := e.(type) {
				case string:
					if strings.TrimSpace(v) != "" {
						return strings.TrimSpace(v)
					}
				case map[string]any:
					if msg, ok := v["message"].(string); ok && strings.TrimSpace(msg) != "" {
						return strings.TrimSpace(msg)
					}
				}
			}
			for _, key := range []string{"message", "error_msg"} {
				if msg, ok := data[key].(string); ok && strings.TrimSpace(msg) != "" {
					return strings.TrimSpace(msg)
				}
			}
		}
		if len(body) < 400 && !bytes.HasPrefix(bytes.TrimSpace(body), []byte("<")) {
			if text := strings.TrimSpace(string(body)); text != "" {
				return text
			}
		}
	}
	return fallback
}

func stringField(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	if v, ok := m[key]; ok && v != nil {
		if s, ok := v.(string); ok {
			return s
		}
		return fmt.Sprintf("%v", v)
	}
	return ""
}

func numberField(m map[string]any, key string) float64 {
	if m == nil {
		return 0
	}
	switch v := m[key].(type) {
	case float64:
		return v
	case int:
		return float64(v)
	case int64:
		return float64(v)
	case json.Number:
		f, _ := v.Float64()
		return f
	default:
		return 0
	}
}

func boolField(m map[string]any, key string) bool {
	if m == nil {
		return false
	}
	b, _ := m[key].(bool)
	return b
}
