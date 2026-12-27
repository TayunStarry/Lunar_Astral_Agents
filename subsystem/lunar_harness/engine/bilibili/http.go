package bilibili

// http.go 本包统一使用的 HTTP 请求构造与响应读取。
//
// 客户端的反风控策略（按成本从低到高）：
//  1. 首次请求前从 finger/spi 取 buvid3/buvid4 作为 Cookie，并补齐浏览器请求头；
//  2. 遇到 412 / 429 / 5xx 或 HTML 错误页时刷新指纹 Cookie、退避重试；
//  3. 直连仍被拦截时回退到常驻 B 站页面的上下文发起请求（复用页面 Cookie 与登录态）。
// 页面通道只作为兜底，正常情况下不会打开浏览器窗口。

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"LunarSubsystem/LunarHarness/engine/logger"
	"LunarSubsystem/LunarHarness/engine/netsource"
)

const (
	// fingerURL B 站浏览器指纹接口（返回 buvid3/buvid4）。
	fingerURL = "https://api.bilibili.com/x/frontend/finger/spi"
	// fingerCookieTTL 指纹 Cookie 内存缓存时长。
	fingerCookieTTL = 30 * time.Minute
	// maxErrorSnippet 错误信息中最多保留的响应片段长度（字符）。
	maxErrorSnippet = 120
)

var (
	fingerMu      sync.Mutex
	fingerCookie  string
	fingerExpires time.Time
)

// newRequest 构造带 B 站浏览器头与指纹 Cookie 的请求。
func newRequest(method, target string, body io.Reader) (*http.Request, error) {
	req, err := http.NewRequest(method, target, body)
	if err != nil {
		return nil, err
	}
	applyBiliHeaders(req, target)
	if cookie := biliCookieHeader(); cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	return req, nil
}

// applyBiliHeaders 补齐 B 站接口校验的浏览器请求头。
func applyBiliHeaders(req *http.Request, target string) {
	req.Header.Set("User-Agent", UserAgent)
	req.Header.Set("Referer", refererFor(target))
	req.Header.Set("Accept", "application/json, text/plain, */*")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9")
	req.Header.Set("Sec-Fetch-Dest", "empty")
	req.Header.Set("Sec-Fetch-Mode", "cors")
	req.Header.Set("Sec-Fetch-Site", "same-site")
}

func refererFor(target string) string {
	if strings.Contains(target, "search.bilibili.com") || strings.Contains(target, "/search/type") || strings.Contains(target, "/search/all") {
		return "https://search.bilibili.com/"
	}
	return Referer
}

// biliCookieHeader 返回缓存的 buvid 指纹 Cookie；缓存为空或过期时向 spi 接口取一次。
func biliCookieHeader() string {
	fingerMu.Lock()
	if fingerCookie != "" && time.Now().Before(fingerExpires) {
		cookie := fingerCookie
		fingerMu.Unlock()
		return cookie
	}
	fingerMu.Unlock()

	cookie := fetchFingerCookie()
	if cookie == "" {
		return ""
	}
	fingerMu.Lock()
	fingerCookie = cookie
	fingerExpires = time.Now().Add(fingerCookieTTL)
	fingerMu.Unlock()
	return cookie
}

func invalidateFingerCookie() {
	fingerMu.Lock()
	fingerCookie = ""
	fingerExpires = time.Time{}
	fingerMu.Unlock()
}

// fetchFingerCookie 调 finger/spi 生成新的 buvid 指纹；失败时返回空串（不阻断请求）。
func fetchFingerCookie() string {
	req, err := http.NewRequest(http.MethodGet, fingerURL, nil)
	if err != nil {
		return ""
	}
	applyBiliHeaders(req, fingerURL)
	resp, err := apiClient.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ""
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return ""
	}
	var out struct {
		Code int `json:"code"`
		Data struct {
			B3 string `json:"b_3"`
			B4 string `json:"b_4"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &out); err != nil || out.Code != 0 {
		return ""
	}
	parts := make([]string, 0, 3)
	if b3 := strings.TrimSpace(out.Data.B3); b3 != "" {
		parts = append(parts, "buvid3="+b3)
	}
	if b4 := strings.TrimSpace(out.Data.B4); b4 != "" {
		parts = append(parts, "buvid4="+b4)
	}
	if len(parts) == 0 {
		return ""
	}
	parts = append(parts, fmt.Sprintf("b_nut=%d", time.Now().Unix()))
	return strings.Join(parts, "; ")
}

// getJSON 发起 GET 并解包 JSON。
//
// 直连遇到风控时刷新 Cookie 退避重试，仍失败则改走 B 站页面上下文请求。
func getJSON(target string, out any) error {
	var lastErr error
	attempts := []time.Duration{0, 700 * time.Millisecond, 1600 * time.Millisecond}
	for index, wait := range attempts {
		if wait > 0 {
			time.Sleep(wait)
		}
		if index > 0 {
			invalidateFingerCookie()
		}
		body, status, err := doGetOnce(target)
		if err != nil {
			lastErr = err
			continue
		}
		if status == http.StatusOK && !looksLikeRiskResponse(status, body) {
			if err := json.Unmarshal(body, out); err == nil {
				return nil
			} else {
				lastErr = err
				continue
			}
		}
		lastErr = biliResponseError(status, body)
		if !looksLikeRiskResponse(status, body) {
			// 非风控类业务错误无需重试，直接交给上层按 code/message 处理。
			return lastErr
		}
	}

	// 页面上下文兜底：复用常驻 B 站页面的 Cookie 与登录态。
	if raw, err := fetchTextInPage(target); err == nil && !looksLikeRiskResponse(http.StatusOK, []byte(raw)) {
		if err := json.Unmarshal([]byte(raw), out); err == nil {
			logger.Info(sessionModule, "B 站接口直连受限，已通过页面上下文完成请求")
			return nil
		}
	} else if err != nil {
		logger.Warn(sessionModule, "B 站接口直连受限，页面上下文兜底也失败: %v", err)
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("B 站接口请求失败")
	}
	return lastErr
}

func doGetOnce(target string) ([]byte, int, error) {
	req, err := newRequest(http.MethodGet, target, nil)
	if err != nil {
		return nil, 0, err
	}
	resp, err := apiClient.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxJSONBytes))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	return body, resp.StatusCode, nil
}

func fetchTextInPage(target string) (string, error) {
	return Default().FetchText(http.MethodGet, target, "", "", apiTimeout)
}

// looksLikeRiskResponse 识别 B 站风控响应（HTTP 412/429、HTML 出错页或 JSON 风控码）。
func looksLikeRiskResponse(status int, body []byte) bool {
	if status == http.StatusPreconditionFailed || status == http.StatusTooManyRequests || status >= 500 {
		return true
	}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) > 0 && trimmed[0] == '<' {
		return true
	}
	if _, ok := riskCodeOf(body); ok {
		return true
	}
	return false
}

// riskCodeOf 读取 JSON 响应里的风控业务码（-412 请求被拦截 / -352 风控校验失败 / -509 请求过频）。
func riskCodeOf(body []byte) (int, bool) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return 0, false
	}
	var envelope struct {
		Code int `json:"code"`
	}
	if err := json.Unmarshal(trimmed, &envelope); err != nil {
		return 0, false
	}
	switch envelope.Code {
	case -412, -352, -509:
		return envelope.Code, true
	}
	return 0, false
}

// biliResponseError 生成简短可读的响应错误，不把整页 HTML 塞进工具结果。
func biliResponseError(status int, body []byte) error {
	if code, ok := riskCodeOf(body); ok {
		return fmt.Errorf("B 站风控拦截（code=%d）", code)
	}
	if status == http.StatusPreconditionFailed || status == http.StatusTooManyRequests {
		return fmt.Errorf("B 站风控拦截（HTTP %d）", status)
	}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) > 0 && trimmed[0] == '<' {
		if status != http.StatusOK {
			return fmt.Errorf("B 站接口返回错误页面（HTTP %d）", status)
		}
		return fmt.Errorf("B 站接口返回错误页面")
	}
	snippet := strings.Join(strings.Fields(string(trimmed)), " ")
	if runes := []rune(snippet); len(runes) > maxErrorSnippet {
		snippet = string(runes[:maxErrorSnippet]) + "…"
	}
	if status != http.StatusOK {
		return fmt.Errorf("HTTP %d: %s", status, snippet)
	}
	return fmt.Errorf("B 站接口响应解析失败: %s", snippet)
}

// newBiliClient 在 netsource 客户端基础上恢复原生 http.Client 的重定向行为：
// 不自定义 CheckRedirect，超限错误文案保持 Go 默认（stopped after 10 redirects）。
func newBiliClient(transport *http.Transport, timeout time.Duration) *http.Client {
	client := netsource.NewHTTPClientOnTransport(transport, timeout)
	client.CheckRedirect = nil
	return client
}