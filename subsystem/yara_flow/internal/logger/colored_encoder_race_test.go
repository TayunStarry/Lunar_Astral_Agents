package logger

import (
	"sync"
	"testing"
	"time"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

// TestColoredEncoderConcurrentEncode 验证 coloredEncoder 并发调用安全性。
// 修复前多个 goroutine 共享同一个 strings.Builder，会出现数据竞争并最终 panic。
func TestColoredEncoderConcurrentEncode(t *testing.T) {
	enc := newColoredEncoder().(*coloredEncoder)

	var wg sync.WaitGroup
	for g := 0; g < 32; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 500; i++ {
				ent := zapcore.Entry{
					Level:   zapcore.DebugLevel,
					Time:    time.Now(),
					Message: "[工具] web_search",
				}
				buf, err := enc.EncodeEntry(ent, []zapcore.Field{
					zap.String("url", "https://example.com"),
					zap.Int("idx", i),
				})
				if err != nil {
					t.Errorf("EncodeEntry error: %v", err)
					return
				}
				if buf.Len() == 0 {
					t.Errorf("empty buffer")
					return
				}
				buf.Free()
			}
		}(g)
	}
	wg.Wait()
}
