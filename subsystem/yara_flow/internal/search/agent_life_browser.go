package websearch

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"YaraFlow/internal/browser"
)

// lifeBrowserAttachTimeout 接入右面板真浏览器前，等待其页面 target 出现的上限。
// 右面板懒加载后首次接入需要等页面起步；页面早已加载好的话首查即中，不会白等。
const lifeBrowserAttachTimeout = 5 * time.Second

// lifeBrowserPort 双面板模式下右侧"真浏览器"的 CDP 调试端口。
// 由 webui 在打开双面板窗口成功后写入（SetAgentLifeBrowserCDP）。
// 智能体的 browser_operate 优先连接这台用户能看到的真浏览器，而不再另起独立常驻 Chrome。
var lifeBrowserPort atomic.Int32

// SetAgentLifeBrowserCDP 注册右面板真浏览器的 CDP 端口（0 表示不使用，回退常驻 Chrome）
func SetAgentLifeBrowserCDP(port int) {
	lifeBrowserPort.Store(int32(port))
}

// agentLifeBrowserCDP 当前生效的右面板 CDP 端口
func agentLifeBrowserCDP() int {
	return int(lifeBrowserPort.Load())
}

// isPanelURL 判断是否为控制台(SPA)面板的 URL —— 连接真浏览器时要排除它，避免连到控制台页
func isPanelURL(u string) bool {
	u = strings.ToLower(u)
	return strings.Contains(u, "localhost:8088") || strings.Contains(u, "127.0.0.1:8088")
}

// findLifeBrowserTargetID 在 CDP 的 /json 列表里找到"右侧真浏览器"的那个页面 target：
// 控件台面板(SPA)会被排除，剩下的 page 类型且地址非空的就是用户能看到的真浏览器页面。
// 返回该 target 的 ID，供 chromedp 用 WithTargetID 直接挂到同一实例上。
func findLifeBrowserTargetID(port int) (string, error) {
	resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/json", port))
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	var targets []struct {
		ID   string `json:"id"`
		Type string `json:"type"`
		URL  string `json:"url"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&targets); err != nil {
		return "", err
	}
	for _, t := range targets {
		if t.Type != "page" || t.ID == "" {
			continue
		}
		u := strings.TrimSpace(t.URL)
		if u == "" || strings.EqualFold(u, "about:blank") {
			continue
		}
		if isPanelURL(u) {
			continue
		}
		return t.ID, nil
	}
	return "", fmt.Errorf("未在右面板真浏览器中找到可操作的页面 target")
}

// waitLifeBrowserTargetID 轮询等待右面板真浏览器出现可操作的页面 target。
// 右面板是懒加载的：首次被智能体接入时页面才开始加载，需要一个短暂的等待窗口；
// 若用户此前打开过代理页、页面早已加载好，第一次查询就能命中，不引入额外延迟。
func waitLifeBrowserTargetID(port int, timeout time.Duration) (string, error) {
	deadline := time.Now().Add(timeout)
	var lastErr error
	for {
		id, err := findLifeBrowserTargetID(port)
		if err == nil && id != "" {
			return id, nil
		}
		lastErr = err
		if time.Now().After(deadline) {
			if lastErr == nil {
				lastErr = fmt.Errorf("等待右面板真浏览器页面超时")
			}
			return "", lastErr
		}
		time.Sleep(250 * time.Millisecond)
	}
}

// attachLifeBrowser 接入右面板真浏览器：先通知宿主唤醒并（首次）加载默认页，
// 再等它的页面 target 出现。宿主侧平时是"懒加载 + 隐藏即挂起"状态，
// 不通知唤醒的话右面板可能停在 about:blank 或被挂起，CDP 根本找不到可操作的 target。
// 返回 targetID 供 chromedp 挂到同一实例上；失败时立刻交还宿主（让它能回到挂起状态）。
func attachLifeBrowser(port int) (string, error) {
	browser.SetDuoAgentActive(true)
	targetID, err := waitLifeBrowserTargetID(port, lifeBrowserAttachTimeout)
	if err != nil {
		browser.SetDuoAgentActive(false)
		return "", err
	}
	return targetID, nil
}

// releaseLifeBrowser 智能体用完后交还宿主：用户没在看右面板时会重新挂起它，
// 避免真浏览器在后台空转累积内存。
func releaseLifeBrowser() {
	browser.SetDuoAgentActive(false)
}
