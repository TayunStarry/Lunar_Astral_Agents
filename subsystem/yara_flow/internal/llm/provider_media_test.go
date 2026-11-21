package llm

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestChatMessagePartsMarshal(t *testing.T) {
	msg := ChatMessage{
		Role:    "user",
		Content: "看看这段",
		Parts:   []ContentPart{VideoPart("file://psyche/a.mp4")},
	}
	data, err := json.Marshal(msg)
	if err != nil {
		t.Fatal(err)
	}
	s := string(data)
	for _, want := range []string{
		`"content":[`,
		`{"type":"text","text":"看看这段"}`,
		`{"type":"input_video","input_video":{"url":"file://psyche/a.mp4"}}`,
	} {
		if !strings.Contains(s, want) {
			t.Fatalf("多模态消息缺少 %q:\n%s", want, s)
		}
	}
}

func TestChatMessagePlainStaysString(t *testing.T) {
	msg := ChatMessage{Role: "user", Content: "你好"}
	data, err := json.Marshal(msg)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(data); !strings.Contains(got, `"content":"你好"`) {
		t.Fatalf("纯文本消息应保持字符串 content，实际: %s", got)
	}
}

func TestAudioAndImageParts(t *testing.T) {
	if p := AudioPart("file://psyche/a.wav"); p.Type != "input_audio" || p.InputAudio == nil {
		t.Fatalf("音频段不正确: %+v", p)
	}
	if p := ImagePart("file://psyche/a.jpg"); p.Type != "image_url" || p.ImageURL == nil {
		t.Fatalf("图片段不正确: %+v", p)
	}
}

// 媒体请求只发给显式声明多模态能力的模型：
// 池里有明确的多模态模型时，不拿文本模型去撞 1210。
func TestRandomProviderMediaRequestSkipsTextOnlyModel(t *testing.T) {
	old := GlobalLLMConfig
	defer func() { GlobalLLMConfig = old }()

	var textCalls, mediaCalls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.Model == "text-model" {
			atomic.AddInt32(&textCalls, 1)
		} else {
			atomic.AddInt32(&mediaCalls, 1)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"ok"}}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`)
	}))
	defer srv.Close()

	GlobalLLMConfig = LLMConfig{YaraFlow: YaraFlowConfig{
		APIProviders: []APIProvider{{
			Name: "test", BaseURL: srv.URL, ClientType: "openai",
			MaxRetry: 0, Timeout: 5, RetryInterval: 1,
		}},
		Models: map[string]any{
			"text-model": map[string]any{
				"api_provider": "test", "model_identifier": "text-model", "name": "text-model",
			},
			"media-model": map[string]any{
				"api_provider": "test", "model_identifier": "media-model", "name": "media-model",
				"model_type": "multimodal",
			},
		},
		ModelTaskConfig: ModelTaskConfig{Replyer: TaskConfig{
			ModelList:         []string{"text-model", "media-model"},
			SelectionStrategy: "first",
		}},
	}}

	p := NewRandomModelProvider("replyer")
	if _, err := p.ChatEx([]ChatMessage{{Role: "user", Content: "纯文字"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.ChatEx([]ChatMessage{{
		Role: "user", Content: "看图", Parts: []ContentPart{ImagePart("https://example.com/a.jpg")},
	}}); err != nil {
		t.Fatal(err)
	}
	if got := atomic.LoadInt32(&textCalls); got != 1 {
		t.Fatalf("纯文字请求应只走文本模型，实际请求 %d 次", got)
	}
	if got := atomic.LoadInt32(&mediaCalls); got != 1 {
		t.Fatalf("媒体请求应只走多模态模型，实际请求 %d 次", got)
	}
}

func TestIsRequestFormatError(t *testing.T) {
	cases := []struct {
		msg  string
		want bool
	}{
		{"API error: messages[1].content[1].input_audio格式错误 (type: , code: 1214)", true},
		{"API error: 图片输入格式/解析错误 (type: , code: 1210)", true},
		{"API error: API 调用参数有误，请检查文档。 (type: , code: 1210)", true},
		{"API error: bad request (type: invalid_request_error, code: 400)", true},
		{"API error: this model does not support audio input", true},
		{"API error: 模型访问量过大 (type: , code: 1305)", false},
		{"API error: rate limit exceeded (type: , code: 429)", false},
		{"dial tcp: connection refused", false},
	}
	for _, c := range cases {
		if got := isRequestFormatError(fmt.Errorf("%s", c.msg)); got != c.want {
			t.Errorf("%q: isRequestFormatError=%v, 期望 %v", c.msg, got, c.want)
		}
	}
}

// withTempMediaRoot 把媒体根指到临时目录，返回恢复函数。
func withTempMediaRoot(t *testing.T) (string, func()) {
	t.Helper()
	dir := t.TempDir()
	old := localMediaRootDir
	localMediaRootDir = dir
	return dir, func() { localMediaRootDir = old }
}

func writeTempMedia(t *testing.T, root, rel string, data []byte) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestAdaptMessagesForLocalProviderKeepsFileURL(t *testing.T) {
	p := NewOpenAIProvider(ProviderConfig{Model: "local-demo", IsLocal: true})
	msgs := []ChatMessage{{Role: "user", Parts: []ContentPart{AudioPart("file://psyche/a.wav")}}}
	got, err := p.adaptMessagesForProvider(msgs)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(got[0])
	if !strings.Contains(string(data), "file://psyche/a.wav") {
		t.Fatalf("本地 provider 应保留 file://，实际: %s", data)
	}
}

func TestAdaptMessagesForCloudProviderInlinesMedia(t *testing.T) {
	root, restore := withTempMediaRoot(t)
	defer restore()
	writeTempMedia(t, root, "psyche/a.wav", []byte("RIFFfake-wave"))
	writeTempMedia(t, root, "psyche/a.jpg", []byte{0xFF, 0xD8, 0xFF})

	p := NewOpenAIProvider(ProviderConfig{Model: "cloud-demo"})
	msgs := []ChatMessage{{
		Role:    "user",
		Content: "听听这段音频，再看看画面",
		Parts:   []ContentPart{AudioPart("file://psyche/a.wav"), ImagePart("file://psyche/a.jpg")},
	}}
	got, err := p.adaptMessagesForProvider(msgs)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(got[0])
	s := string(data)
	if strings.Contains(s, "file://") {
		t.Fatalf("云端 provider 不应再发送本地路径: %s", s)
	}
	for _, want := range []string{`"data":"`, `"format":"wav"`, `"url":"data:image/jpeg;base64,`} {
		if !strings.Contains(s, want) {
			t.Fatalf("云端媒体应内联为 base64，缺少 %q: %s", want, s)
		}
	}
}

func TestAdaptMessagesForCloudProviderMissingMedia(t *testing.T) {
	root, restore := withTempMediaRoot(t)
	defer restore()
	_ = root
	p := NewOpenAIProvider(ProviderConfig{Model: "cloud-demo"})
	msgs := []ChatMessage{{Role: "user", Parts: []ContentPart{AudioPart("file://psyche/missing.wav")}}}
	if _, err := p.adaptMessagesForProvider(msgs); err == nil {
		t.Fatal("媒体文件不存在时应返回错误，而不是静默丢掉这一段")
	}
}

func TestChatExSendsInlinedMediaForCloudProvider(t *testing.T) {
	root, restore := withTempMediaRoot(t)
	defer restore()
	writeTempMedia(t, root, "psyche/a.wav", []byte("RIFFfake-wave"))

	var mu sync.Mutex
	var body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		body = string(b)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"ok"}}]}`)
	}))
	defer srv.Close()

	p := NewOpenAIProvider(ProviderConfig{
		BaseURL:       srv.URL,
		Model:         "cloud-demo",
		ModelName:     "cloud-demo",
		ProviderName:  "test",
		MaxRetries:    0,
		RetryInterval: 1,
		Timeout:       5,
	})
	_, err := p.ChatEx([]ChatMessage{{
		Role:    "user",
		Content: "听听",
		Parts:   []ContentPart{AudioPart("file://psyche/a.wav")},
	}})
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	reqBody := body
	mu.Unlock()
	if strings.Contains(reqBody, "file://") {
		t.Fatalf("云端请求不应包含本地路径: %s", reqBody)
	}
	if !strings.Contains(reqBody, `"format":"wav"`) || !strings.Contains(reqBody, `"data":"`) {
		t.Fatalf("云端请求应携带 base64 音频: %s", reqBody)
	}
}

func TestIsRetryableErrorRecognizesChineseRateLimit(t *testing.T) {
	if !IsRetryableError(fmt.Errorf("API error: 您的账户已达到速率限制，请您控制请求频率 (type: , code: 1302)")) {
		t.Fatal("中文速率限制错误应视为可重试，不计入熔断失败")
	}
	if IsRetryableError(fmt.Errorf("API error: invalid request")) {
		t.Fatal("请求格式错误不应视为可重试")
	}
}

// 内容安全拦截是确定性的：同一提示重试基本无效，应立即换模型，
// 而不是空等 RetryInterval×MaxRetries（线上 glm-z1-flash 曾为此空耗 40.5 秒）。
func TestChatExDoesNotRetryContentSafetyErrors(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"error":{"message":"系统检测到输入或生成内容可能包含不安全或敏感内容，请您避免处理此类内容","type":"","code":1301}}`)
	}))
	defer srv.Close()

	p := NewOpenAIProvider(ProviderConfig{
		BaseURL:       srv.URL,
		Model:         "demo",
		ModelName:     "demo",
		ProviderName:  "test",
		MaxRetries:    3,
		RetryInterval: 1,
		Timeout:       5,
	})
	start := time.Now()
	_, err := p.ChatEx([]ChatMessage{{Role: "user", Content: "一句会被拦截的话"}})
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("应返回内容安全错误")
	}
	if n := atomic.LoadInt32(&calls); n != 1 {
		t.Fatalf("内容安全错误不应重试，实际请求了 %d 次", n)
	}
	if elapsed > 500*time.Millisecond {
		t.Fatalf("内容安全错误应跳过退避立即返回，实际耗时 %s", elapsed)
	}
}

// HTTP 400 + 敏感内容关键字（无 1301 错误码）也要识别，同样只请求一次。
func TestChatExDoesNotRetryContentSafety400Keyword(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"error":{"message":"内容安全拦截：输入包含不安全或敏感内容","type":"invalid_request_error","code":400}}`)
	}))
	defer srv.Close()

	p := NewOpenAIProvider(ProviderConfig{
		BaseURL:       srv.URL,
		Model:         "demo",
		ModelName:     "demo",
		ProviderName:  "test",
		MaxRetries:    3,
		RetryInterval: 1,
		Timeout:       5,
	})
	if _, err := p.ChatEx([]ChatMessage{{Role: "user", Content: "一句会被拦截的话"}}); err == nil {
		t.Fatal("应返回内容安全错误")
	}
	if n := atomic.LoadInt32(&calls); n != 1 {
		t.Fatalf("HTTP 400 + 敏感内容关键字不应重试，实际请求了 %d 次", n)
	}
}

// 普通 400（参数错误）不含敏感内容关键字，必须仍按 MaxRetries 重试，不能被误伤。
func TestChatExStillRetriesOrdinary400(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"error":{"message":"参数 temperature 超出允许范围","type":"","code":400}}`)
	}))
	defer srv.Close()

	p := NewOpenAIProvider(ProviderConfig{
		BaseURL:       srv.URL,
		Model:         "demo",
		ModelName:     "demo",
		ProviderName:  "test",
		MaxRetries:    1,
		RetryInterval: 1,
		Timeout:       5,
	})
	if _, err := p.ChatEx([]ChatMessage{{Role: "user", Content: "你好"}}); err == nil {
		t.Fatal("应返回参数错误")
	}
	if n := atomic.LoadInt32(&calls); n != 2 {
		t.Fatalf("普通 400 应按 MaxRetries 重试（共 2 次），实际请求了 %d 次", n)
	}
}

// 工具调用路径（planner 实际使用）同样不应为 1301 重试。
func TestChatWithToolsDoesNotRetryContentSafetyErrors(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"error":{"message":"系统检测到输入或生成内容可能包含不安全或敏感内容","type":"","code":1301}}`)
	}))
	defer srv.Close()

	p := NewOpenAIProvider(ProviderConfig{
		BaseURL:       srv.URL,
		Model:         "demo",
		ModelName:     "demo",
		ProviderName:  "test",
		MaxRetries:    3,
		RetryInterval: 1,
		Timeout:       5,
	})
	start := time.Now()
	_, err := p.ChatWithTools([]ChatMessage{{Role: "user", Content: "一句会被拦截的话"}}, nil)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("应返回内容安全错误")
	}
	if n := atomic.LoadInt32(&calls); n != 1 {
		t.Fatalf("工具调用路径的内容安全错误不应重试，实际请求了 %d 次", n)
	}
	if elapsed > 500*time.Millisecond {
		t.Fatalf("工具调用路径应跳过退避立即返回，实际耗时 %s", elapsed)
	}
}

func TestIsContentSafetyError(t *testing.T) {
	cases := []struct {
		msg  string
		want bool
	}{
		{"API error: 系统检测到输入或生成内容可能包含不安全或敏感内容 (type: , code: 1301)", true},
		{"API error: 内容不合规 (type: , code=1301)", true},
		{"API error: 输入包含不安全或敏感内容 (type: invalid_request_error, code: 400)", true},
		{"API error: blocked by content policy (type: invalid_request_error)", true},
		{"API error: 参数 temperature 超出允许范围 (type: , code: 400)", false},
		{"API error: messages[1].content[1].input_audio格式错误 (type: , code: 1214)", false},
		{"API error: 模型访问量过大 (type: , code: 1305)", false},
		{"API error: rate limit exceeded (type: , code: 429)", false},
		{"dial tcp: connection refused", false},
	}
	for _, c := range cases {
		if got := isContentSafetyError(fmt.Errorf("%s", c.msg)); got != c.want {
			t.Errorf("%q: isContentSafetyError=%v, 期望 %v", c.msg, got, c.want)
		}
	}
}

func TestChatExDoesNotRetryRequestFormatErrors(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"error":{"message":"messages[1].content[1].input_audio格式错误","type":"","code":1214}}`)
	}))
	defer srv.Close()

	p := NewOpenAIProvider(ProviderConfig{
		BaseURL:       srv.URL,
		Model:         "demo",
		ModelName:     "demo",
		ProviderName:  "test",
		MaxRetries:    3,
		RetryInterval: 1,
		Timeout:       5,
	})
	start := time.Now()
	_, err := p.ChatEx([]ChatMessage{{Role: "user", Content: "听听这段音频"}})
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("应返回请求格式错误")
	}
	if n := atomic.LoadInt32(&calls); n != 1 {
		t.Fatalf("请求格式错误不应重试，实际请求了 %d 次", n)
	}
	if elapsed > 500*time.Millisecond {
		t.Fatalf("请求格式错误应立即返回，实际耗时 %s", elapsed)
	}
}
