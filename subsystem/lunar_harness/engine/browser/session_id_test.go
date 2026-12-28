package browser

// session_id_test.go 并发创建会话时的 ID 唯一性测试。

import (
	"sync"
	"testing"
)

// TestNextSessionIDUniqueConcurrent 并发生成大量 ID 必须严格唯一。
func TestNextSessionIDUniqueConcurrent(t *testing.T) {
	const count = 256
	ids := make(chan string, count)
	var wg sync.WaitGroup
	for i := 0; i < count; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ids <- nextSessionID()
		}()
	}
	wg.Wait()
	close(ids)

	seen := make(map[string]bool, count)
	for id := range ids {
		if seen[id] {
			t.Fatalf("并发创建出现重复会话 ID: %s", id)
		}
		seen[id] = true
	}
	if len(seen) != count {
		t.Fatalf("会话 ID 数量异常: got %d want %d", len(seen), count)
	}
}
