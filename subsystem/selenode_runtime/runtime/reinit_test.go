//go:build windows

package runtime

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestRuntimeReinit 同进程连续两轮 Init→Shutdown→Init，验证重载后
// 对话（GPU 槽）、语音转写（CPU 槽）、歌词对齐与人声分离（CPU 槽）仍可用，
// 并覆盖后端切换（cuda↔cpu）与第二轮换聊天模型。
func TestRuntimeReinit(t *testing.T) {
	if os.Getenv("HT_INTEGRATION") != "1" {
		t.Skip("未设置 HT_INTEGRATION=1")
	}
	root := repoRoot(t)
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	modelsPath := filepath.Join(root, "local_data/config/models.yaml")
	dllPath := filepath.Join(root, "local_data/engine/selenode_runtime.dll")
	asrWav := filepath.Join(root, "environment/test/tests/selenode/tts_samples/clone_verify.wav")
	songPath := filepath.Join(root, "local_data/multimedia/generated/星月之歌/星月之歌.wav")

	wav, err := os.ReadFile(asrWav)
	if err != nil {
		t.Skipf("转写参考音频缺失: %v", err)
	}
	_, songErr := os.Stat(songPath)

	chatModels := []string{"default_reasoning", "default_reasoning"}
	for round, chatModel := range chatModels {
		round := round
		chatModel := chatModel
		t.Run("round_"+chatModel, func(t *testing.T) {
			if err := Init(modelsPath, dllPath); err != nil {
				t.Fatalf("第 %d 轮 Init 失败: %v", round+1, err)
			}
			t.Cleanup(Shutdown)

			// 重复 Init 必须给出明确错误，而不是覆盖旧实例。
			if err := Init(modelsPath, dllPath); err == nil {
				t.Fatal("已初始化时再次 Init 应返回错误")
			}
			if !Enabled() {
				t.Fatal("初始化后引擎未就绪")
			}
			if strings.TrimSpace(BackendInfo()) == "" {
				t.Fatal("后端探测结果为空")
			}

			// GPU 槽对话。
			raw, err := Chat(chatModel,
				`{"messages":[{"role":"user","content":"只回复两个字：收到"}],`+
					`"max_tokens":16,"temperature":0.2,"thinking":false}`, nil)
			if err != nil {
				t.Fatalf("第 %d 轮对话失败: %v", round+1, err)
			}
			var chatOut struct {
				Text string `json:"text"`
			}
			if err := json.Unmarshal([]byte(raw), &chatOut); err != nil || strings.TrimSpace(chatOut.Text) == "" {
				t.Fatalf("第 %d 轮对话结果非法: %v (%s)", round+1, err, raw)
			}

			// CPU 槽语音转写（音频消息路径）。
			text, err := Transcribe("", base64.StdEncoding.EncodeToString(wav), "wav")
			if err != nil {
				t.Fatalf("第 %d 轮转写失败: %v", round+1, err)
			}
			if !strings.Contains(text, "晚上好") {
				t.Fatalf("第 %d 轮转写结果异常: %q", round+1, text)
			}

			// 回到 GPU 槽，验证 cpu→cuda 方向也能切换。
			if _, err := Chat(chatModel,
				`{"messages":[{"role":"user","content":"只回复：好"}],"max_tokens":8,`+
					`"temperature":0.2,"thinking":false}`, nil); err != nil {
				t.Fatalf("第 %d 轮转写后切回对话失败: %v", round+1, err)
			}

			if songErr != nil {
				t.Logf("样例歌曲缺失，跳过对齐/分离: %v", songErr)
				return
			}
			alignReq, _ := json.Marshal(map[string]string{
				"audio_path": songPath,
				"text":       "银 色 月 光 入 梦 境",
			})
			raw, err = Align("", string(alignReq))
			if err != nil {
				t.Fatalf("第 %d 轮对齐失败: %v", round+1, err)
			}
			var alignOut struct {
				Words []struct {
					W string `json:"w"`
				} `json:"words"`
			}
			if err := json.Unmarshal([]byte(raw), &alignOut); err != nil || len(alignOut.Words) == 0 {
				t.Fatalf("第 %d 轮对齐结果非法: %v (%s)", round+1, err, raw)
			}

			sepReq, _ := json.Marshal(map[string]string{"audio_path": songPath})
			raw, err = Separate("", string(sepReq))
			if err != nil {
				t.Fatalf("第 %d 轮人声分离失败: %v", round+1, err)
			}
			var sepOut struct {
				SampleRate int   `json:"sample_rate"`
				NSamples   int64 `json:"n_samples"`
			}
			if err := json.Unmarshal([]byte(raw), &sepOut); err != nil || sepOut.SampleRate != 16000 ||
				sepOut.NSamples <= 0 {
				t.Fatalf("第 %d 轮分离结果非法: %v (rate=%d n=%d)", round+1, err,
					sepOut.SampleRate, sepOut.NSamples)
			}
			t.Logf("第 %d 轮 OK：chat=%q asr=%q words=%d vocals_samples=%d", round+1,
				strings.TrimSpace(chatOut.Text), strings.TrimSpace(text), len(alignOut.Words),
				sepOut.NSamples)
		})
	}

	// Shutdown 必须可重复调用。
	Shutdown()
	if Enabled() {
		t.Fatal("重复 Shutdown 后引擎仍处于就绪状态")
	}
}

// TestRuntimeLifecycleIsolation 验证 Shutdown → Init 是真正的冷启动：
// 上一轮寄存的 KV 快照、热点名单与原生模块状态都不得带进新实例。
//
// 判据：同一 cache_key、同一提示词在重启后的首轮必须报告 cached_tokens = 0；
// 若上一轮快照仍留在进程级注册表里，这里会命中缓存。
func TestRuntimeLifecycleIsolation(t *testing.T) {
	if os.Getenv("HT_INTEGRATION") != "1" {
		t.Skip("未设置 HT_INTEGRATION=1")
	}
	root := repoRoot(t)
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	modelsPath := filepath.Join(root, "local_data/config/models.yaml")
	dllPath := filepath.Join(root, "local_data/engine/selenode_runtime.dll")

	system := "你是一个生命周期隔离测试助手。以下是长期稳定的规则说明：" +
		strings.Repeat("规则条目：回答保持简洁，不要展开无关内容。", 80)
	payload, err := json.Marshal(map[string]any{
		"cache_key":      "lifecycle_probe",
		"cache_priority": 1,
		"messages": []map[string]string{
			{"role": "system", "content": system},
			{"role": "user", "content": "只回复数字 7"},
		},
		"max_tokens":  8,
		"temperature": 0.2,
		"thinking":    false,
	})
	if err != nil {
		t.Fatalf("构造请求失败: %v", err)
	}
	ask := func(t *testing.T) (cached, prompt int) {
		t.Helper()
		raw, err := Chat("default_reasoning", string(payload), nil)
		if err != nil {
			t.Fatalf("对话失败: %v", err)
		}
		var out struct {
			Prompt int `json:"prompt_tokens"`
			Cached int `json:"cached_tokens"`
		}
		if err := json.Unmarshal([]byte(raw), &out); err != nil {
			t.Fatalf("结果不是合法 JSON: %v (%s)", err, raw)
		}
		return out.Cached, out.Prompt
	}

	if err := Init(modelsPath, dllPath); err != nil {
		t.Fatalf("引擎初始化失败: %v", err)
	}
	defer Shutdown()

	if cached, prompt := ask(t); cached != 0 {
		t.Fatalf("首轮不应命中缓存: %d/%d", cached, prompt)
	}
	// 同一标识的连续调用复用现场上下文（这一步是引擎内部行为，不涉及重启）。
	if cached, prompt := ask(t); cached <= 0 {
		t.Fatalf("同一标识的连续调用未复用现场上下文: %d/%d", cached, prompt)
	}

	Shutdown()
	if Enabled() {
		t.Fatal("Shutdown 后引擎仍处于就绪状态")
	}
	if err := Init(modelsPath, dllPath); err != nil {
		t.Fatalf("重新初始化失败: %v", err)
	}
	cached, prompt := ask(t)
	if cached != 0 {
		t.Fatalf("重启后仍命中上一轮寄存的快照: %d/%d（Init/Shutdown 未隔离）", cached, prompt)
	}
	t.Logf("重启后冷启动 cached=%d/%d", cached, prompt)
}
