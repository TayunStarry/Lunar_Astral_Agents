package httpapi

// 真实模型的可选 HTTP 音频直驱验收。默认跳过；显式设置
// HT_AUDIO_HTTP_INTEGRATION=1 以及 HT_AUDIO_DLL / HT_AUDIO_MODEL /
// HT_AUDIO_MMPROJ / HT_AUDIO_WAV 后运行。
//
// 临时 models.yaml 把同一个具备 Qwen3VL 音频实现的权重声明为 vlm，仅用于
// 让对话 HTTP 白名单接受该实验模型；不修改正式模型清单或产品模型类型。

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"LunarSubsystem/SelenodeRuntime/host"
	"LunarSubsystem/SelenodeRuntime/runtime"
)

type audioHTTPEvidence struct {
	Mode       string  `json:"mode"`
	StatusCode int     `json:"status_code"`
	ElapsedMS  float64 `json:"elapsed_ms"`
	Response   string  `json:"response"`
	Error      string  `json:"error,omitempty"`
}

func TestAudioHTTPRealModelIntegration(t *testing.T) {
	if os.Getenv("HT_AUDIO_HTTP_INTEGRATION") != "1" {
		t.Skip("未设置 HT_AUDIO_HTTP_INTEGRATION=1")
	}
	dll := requiredAudioEnv(t, "HT_AUDIO_DLL")
	model := requiredAudioEnv(t, "HT_AUDIO_MODEL")
	mmproj := requiredAudioEnv(t, "HT_AUDIO_MMPROJ")
	wavPath := requiredAudioEnv(t, "HT_AUDIO_WAV")
	wav, err := os.ReadFile(wavPath)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	modelsYAML := fmt.Sprintf(`models:
  - id: pet-audio-vlm
    kind: vlm
    model: %s
    mmproj: %s
    ctx: 1024
    ngl: 0
    threads: 8
mapping:
  primary_reasoning: pet-audio-vlm
`, yamlPath(model), yamlPath(mmproj))
	configPath := filepath.Join(root, "models.yaml")
	if err := os.WriteFile(configPath, []byte(modelsYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	oldWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(oldWD) }()
	// native 依赖与新构建 DLL 放在同一输出目录；PATH 只在本测试进程内追加。
	if binDir := os.Getenv("HT_AUDIO_NATIVE_BIN"); binDir != "" {
		t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	}
	if err := runtime.Init(configPath, dll); err != nil {
		t.Fatalf("runtime.Init: %v", err)
	}
	defer runtime.Shutdown()
	host.SetDirectChat(nil)
	host.SetDirectStream(nil)

	server := httptest.NewServer(http.HandlerFunc(ChatHandler))
	defer server.Close()
	audio := map[string]any{
		"type": "input_audio",
		"input_audio": map[string]any{
			"data":   base64.StdEncoding.EncodeToString(wav),
			"format": "wav",
		},
	}
	badAudio := map[string]any{
		"type": "input_audio",
		"input_audio": map[string]any{
			"data":   "!!!not-base64!!!",
			"format": "wav",
		},
	}
	cases := []struct {
		name    string
		content any
		wantOK  bool
	}{
		{name: "text", content: "只回复两个字：收到", wantOK: true},
		{name: "audio", content: []any{audio}, wantOK: true},
		{name: "audio_text", content: []any{
			map[string]any{"type": "text", "text": "请回应这段声音。"}, audio,
		}, wantOK: true},
		{name: "bad_base64", content: []any{badAudio}, wantOK: false},
	}
	var evidence []audioHTTPEvidence
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body, err := json.Marshal(map[string]any{
				"model":       "primary_reasoning",
				"messages":    []any{map[string]any{"role": "user", "content": tc.content}},
				"max_tokens":  8,
				"temperature": 0,
				"top_k":       1,
				"thinking":    false,
				"stream":      false,
			})
			if err != nil {
				t.Fatal(err)
			}
			start := time.Now()
			resp, err := http.Post(server.URL+"/agent/chat/completions", "application/json",
				bytes.NewReader(body))
			elapsed := time.Since(start)
			if err != nil {
				t.Fatalf("POST: %v", err)
			}
			defer resp.Body.Close()
			var raw bytes.Buffer
			if _, err := raw.ReadFrom(resp.Body); err != nil {
				t.Fatal(err)
			}
			entry := audioHTTPEvidence{
				Mode: tc.name, StatusCode: resp.StatusCode,
				ElapsedMS: float64(elapsed.Microseconds()) / 1000,
				Response:  raw.String(),
			}
			evidence = append(evidence, entry)
			t.Logf("%s status=%d elapsed=%.1fms body=%s", tc.name, resp.StatusCode,
				entry.ElapsedMS, raw.String())
			if tc.wantOK {
				if resp.StatusCode != http.StatusOK {
					t.Fatalf("期望成功，实际 %d: %s", resp.StatusCode, raw.String())
				}
				var decoded struct {
					Choices []struct {
						Message struct {
							Content string `json:"content"`
						} `json:"message"`
					} `json:"choices"`
					Error any `json:"error"`
				}
				if err := json.Unmarshal(raw.Bytes(), &decoded); err != nil {
					t.Fatalf("响应不是 JSON: %v", err)
				}
				if len(decoded.Choices) != 1 ||
					strings.TrimSpace(decoded.Choices[0].Message.Content) == "" {
					t.Fatalf("响应缺少完整正文: %s", raw.String())
				}
			} else if resp.StatusCode == http.StatusOK {
				t.Fatalf("坏 base64 不得静默成功: %s", raw.String())
			}
		})
	}
	if dir := os.Getenv("HT_AUDIO_HTTP_EVIDENCE"); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		encoded, err := json.MarshalIndent(evidence, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "http-three-modes.json"), encoded, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func requiredAudioEnv(t *testing.T, key string) string {
	t.Helper()
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		t.Fatalf("缺少环境变量 %s", key)
	}
	abs, err := filepath.Abs(value)
	if err != nil {
		t.Fatal(err)
	}
	return abs
}

func yamlPath(path string) string {
	return strings.ReplaceAll(filepath.ToSlash(path), `"`, `\"`)
}
