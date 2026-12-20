package proxy

import "testing"

// TestHandleActiveConnections 连接计数从 0 起算，增减后可归零。
func TestHandleActiveConnections(t *testing.T) {
	h := &Handle{}
	if got := h.ActiveConnections(); got != 0 {
		t.Fatalf("初始连接数 = %d，期望 0", got)
	}
	h.conns.Add(2)
	if got := h.ActiveConnections(); got != 2 {
		t.Fatalf("连接数 = %d，期望 2", got)
	}
	h.conns.Add(-2)
	if got := h.ActiveConnections(); got != 0 {
		t.Fatalf("回收后连接数 = %d，期望 0", got)
	}
}
