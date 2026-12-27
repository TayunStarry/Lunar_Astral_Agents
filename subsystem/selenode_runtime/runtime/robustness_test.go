//go:build windows

package runtime

// robustness_test.go 并发多请求：同一模型上的并发对话、对话与嵌入跨槽位并发。
//
// 引擎按槽位串行化（同一模型的请求排队而不是报忙），并发下不应出现崩溃、
// 死锁或空结果。需要设置 HT_ROBUST=1（会装载 0.6B 与嵌入模型）。

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// robustChat 发一次短对话，返回正文长度与是否报错。
func robustChat(model, key string) (string, error) {
	payload, err := json.Marshal(map[string]any{
		"cache_key":      key,
		"cache_priority": 0,
		"messages": []map[string]string{
			{"role": "user", "content": "用一个词回答：白天的反义词是什么？"},
		},
		"max_tokens":  8,
		"temperature": 0,
		"thinking":    false,
	})
	if err != nil {
		return "", err
	}
	raw, err := Chat(model, string(payload), nil)
	if err != nil {
		return "", err
	}
	var out struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return "", err
	}
	return out.Text, nil
}

// TestSelenodeConcurrentRequests 并发多请求不崩、不卡、不返回空。
func TestSelenodeConcurrentRequests(t *testing.T) {
	if os.Getenv("HT_ROBUST") != "1" {
		t.Skip("未设置 HT_ROBUST=1")
	}
	root := repoRoot(t)
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	if err := Init(filepath.Join(root, "local_data/config/models.yaml"),
		filepath.Join(root, "local_data/engine/selenode_runtime.dll")); err != nil {
		t.Fatalf("引擎初始化失败: %v", err)
	}
	defer Shutdown()

	const model = "default_reasoning"
	const workers = 4
	const rounds = 2

	var wg sync.WaitGroup
	errs := make(chan error, workers*rounds+workers)
	texts := make(chan string, workers*rounds+workers)

	// 并发对话：同一模型多个 cache_key，槽位串行化后必须全部成功。
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for r := 0; r < rounds; r++ {
				key := "robust_chat_" + string(rune('a'+worker))
				text, err := robustChat(model, key)
				if err != nil {
					errs <- err
					continue
				}
				texts <- text
			}
		}(i)
	}

	// 跨槽位并发：嵌入走 gpu_embed，与对话（gpu_generate）同时进行。
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for r := 0; r < rounds; r++ {
				vec, err := Embedding("", "并发嵌入测试：月亮与潮汐")
				if err != nil {
					errs <- err
					continue
				}
				if len(vec) == 0 {
					errs <- os.ErrInvalid
				}
			}
		}()
	}

	wg.Wait()
	close(errs)
	close(texts)

	for err := range errs {
		t.Errorf("并发请求失败: %v", err)
	}
	got := 0
	for text := range texts {
		if text == "" {
			t.Errorf("并发对话返回空正文")
		}
		got++
	}
	if got != workers*rounds {
		t.Fatalf("成功对话 %d 次，期望 %d 次", got, workers*rounds)
	}
	t.Logf("并发通过：%d 路对话 × %d 轮 + 2 路嵌入 × %d 轮", workers, rounds, rounds)
}
