package webui

// 本轮补测：WebUI 用隔离端口 + YARAFLOW_NO_BROWSER=1 真起 HTTP 服务，确认能起来且鉴权生效。
// 只起 WebUI 本身：不加载扩展、不连 QQ（建 Server 时没有注入任何 Provider/Manager）。

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"testing"
	"time"

	"YaraFlow/internal/logger"

	"go.uber.org/zap"
)

func TestRoundBWebUIStartNoBrowserAuth(t *testing.T) {
	t.Setenv("YARAFLOW_NO_BROWSER", "1")
	logger.Sugar = zap.NewNop().Sugar()

	SetAuthToken("round-b-audit-token")
	defer SetAuthToken("")

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("找空闲端口失败: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	srv := NewServer(port)
	if err := srv.Start(); err != nil {
		t.Fatalf("WebUI 启动失败: %v", err)
	}
	defer srv.Stop()

	base := fmt.Sprintf("http://127.0.0.1:%d", port)
	client := &http.Client{Timeout: 3 * time.Second}

	// 等端口可连（HTTP 服务在独立 goroutine 里 Serve）。
	var resp *http.Response
	for i := 0; i < 60; i++ {
		resp, err = client.Get(base + "/api/status")
		if err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("WebUI 端口一直连不上: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("无令牌访问 /api/status 返回 %d，期望 401", resp.StatusCode)
	}
	t.Logf("[WebUI] 无令牌访问被拒：%d", resp.StatusCode)

	req, _ := http.NewRequest(http.MethodGet, base+"/api/status", nil)
	req.Header.Set("Authorization", "Bearer round-b-audit-token")
	resp2, err := client.Do(req)
	if err != nil {
		t.Fatalf("带令牌请求失败: %v", err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("带令牌访问 /api/status 返回 %d，期望 200", resp2.StatusCode)
	}
	var body map[string]any
	if err := json.NewDecoder(resp2.Body).Decode(&body); err != nil {
		t.Fatalf("响应不是 JSON: %v", err)
	}
	if running, _ := body["running"].(bool); !running {
		t.Fatalf("WebUI 返回 running=false: %v", body)
	}
	t.Logf("[WebUI] 端口=%d 启动成功，鉴权生效（401 → 200），未加载扩展/未连 QQ", port)
}
