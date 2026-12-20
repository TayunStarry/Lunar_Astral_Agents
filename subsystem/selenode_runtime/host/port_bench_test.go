package host

// port_bench_test.go 端口层开销基准。
//
// 迁移把运行时原本直调宿主包（日志 / 进度 / 句柄登记 / 直驱）的地方换成了本包的
// 端口函数（一次 RWMutex 读 + 一次接口调用）。这里量化这次间接的绝对开销，
// 用来回答「迁移是否在热路径上引入可测量的损耗」：单次调用应在几十纳秒量级，
// 相对一次 token 解码（几十毫秒）可以忽略。

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// nopLogger 最简日志接收端（不落任何输出）。
type nopLogger struct{}

func (nopLogger) Info(string, string, ...any)            {}
func (nopLogger) SubInfo(string, string, string, ...any) {}
func (nopLogger) Warn(string, string, ...any)            {}
func (nopLogger) Error(string, string, ...any)           {}

// discardProgress 最简进度接收端。
type discardProgress struct{}

// Fail implements [TaskProgress].
func (d discardProgress) Fail(key string, reason string) {
	panic("unimplemented")
}

func (discardProgress) Begin(string, string)            {}
func (discardProgress) Report(string, string, int, int) {}
func (discardProgress) End(string)                      {}

// BenchmarkHostInfo 端口日志转发开销（已注入接收端）。
func BenchmarkHostInfo(b *testing.B) {
	SetLogger(nopLogger{})

	for i := 0; b.Loop(); i++ {
		Info("bench", "token %d", i)
	}
}

// BenchmarkHostTaskProgress 端口进度上报开销（已注入接收端）。
func BenchmarkHostTaskProgress(b *testing.B) {
	SetTaskProgress(discardProgress{})
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ReportTask("bench", "stage", i, b.N)
	}
}

// BenchmarkHostLocalDir 数据根目录读取开销（读取函数注入的代价）。
func BenchmarkHostLocalDir(b *testing.B) {
	restore := SwapLocalDir(filepath.Join(os.TempDir(), "bench"))
	defer restore()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if LocalDir() == "" {
			b.Fatal("空目录")
		}
	}
}

// BenchmarkHostDirectChat 直驱端口分发开销（一次空实现往返）。
func BenchmarkHostDirectChat(b *testing.B) {
	SetDirectChat(func(context.Context, DirectRequest) (DirectResult, error) {
		return DirectResult{Content: "ok", FinishReason: "stop"}, nil
	})
	req := DirectRequest{Messages: json.RawMessage(`[{"role":"user","content":"hi"}]`)}
	ctx := context.Background()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := DirectChat(ctx, req); err != nil {
			b.Fatal(err)
		}
	}
}
