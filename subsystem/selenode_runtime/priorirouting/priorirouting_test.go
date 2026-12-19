package priorirouting

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

type fakeBackend struct {
	embedVec      []float64
	visionVec     []float64
	embedTexts    []string
	transcribe    string
	chatReply     string
	chatCalls     int
	lastChat      ChatRequest
	separateRes   SeparateResult
	separateReq   SeparateRequest
	transcribeReq TranscribeRequest
	failChat      error
}

func (f *fakeBackend) EmbedText(_ context.Context, _ string, text string, _ bool) ([]float64, error) {
	f.embedTexts = append(f.embedTexts, text)
	if f.embedVec != nil {
		return f.embedVec, nil
	}
	// 关键词式向量：命中「天气」第一维，命中「AI」第二维，其余第三维。
	vec := []float64{0, 0, 1}
	if strings.Contains(text, "天气") {
		vec = []float64{1, 0, 0}
	} else if strings.Contains(text, "AI") || strings.Contains(text, "模型") {
		vec = []float64{0, 1, 0}
	}
	return vec, nil
}

func (f *fakeBackend) EmbedVision(_ context.Context, _ string, _ VisionEmbedRequest) ([]float64, error) {
	if f.visionVec != nil {
		return f.visionVec, nil
	}
	return []float64{0.6, 0.8}, nil
}

func (f *fakeBackend) Transcribe(_ context.Context, _ string, req TranscribeRequest) (string, error) {
	f.transcribeReq = req
	if f.transcribe == "" {
		return "转写文本", nil
	}
	return f.transcribe, nil
}

func (f *fakeBackend) Chat(_ context.Context, _ string, req ChatRequest) (ChatResponse, error) {
	f.chatCalls++
	f.lastChat = req
	if f.failChat != nil {
		return ChatResponse{}, f.failChat
	}
	if f.chatReply == "" {
		return ChatResponse{Text: "生成摘要", EngramHits: 2, EngramEntries: 10}, nil
	}
	return ChatResponse{Text: f.chatReply, EngramHits: 2, EngramEntries: 10}, nil
}

func (f *fakeBackend) Separate(_ context.Context, _ string, req SeparateRequest) (SeparateResult, error) {
	f.separateReq = req
	if f.separateRes.VocalsPath == "" {
		return SeparateResult{VocalsPath: "/tmp/vocals.wav"}, nil
	}
	return f.separateRes, nil
}

func newTestService(t *testing.T, backend Backend, loras map[string]string) *Service {
	t.Helper()
	svc, err := New(backend, Config{Loras: loras})
	if err != nil {
		t.Fatal(err)
	}
	return svc
}

func TestPlanCPUOnly(t *testing.T) {
	svc := newTestService(t, &fakeBackend{}, nil)
	_, err := svc.Plan(InvokeRequest{
		Task:    CapTextEmbed,
		Input:   Input{Text: "你好"},
		Options: Options{Backend: "cuda"},
	})
	if !errors.Is(err, ErrCPUOnly) {
		t.Fatalf("非 CPU 请求应返回 ErrCPUOnly，实得 %v", err)
	}
	plan, err := svc.Plan(InvokeRequest{Task: CapTextEmbed, Input: Input{Text: "你好"}})
	if err != nil {
		t.Fatal(err)
	}
	if plan.Backend != "cpu" {
		t.Fatalf("backend = %s, want cpu", plan.Backend)
	}
}

func TestPlanLoRAOnlyWhenCapabilityNeedsIt(t *testing.T) {
	loras := map[string]string{"router": "lunar-router-r16", "tool": "lunar-tool-r16", "search": "lunar-search-r16"}
	svc := newTestService(t, &fakeBackend{}, loras)

	cases := []struct {
		name     string
		task     Capability
		params   any
		options  Options
		wantLoRA string
		adapter  string
		engram   bool
	}{
		{name: "text embed 不挂 LoRA", task: CapTextEmbed, wantLoRA: "", adapter: "text"},
		{name: "vision embed 不挂 LoRA", task: CapVisionEmbed, wantLoRA: "", adapter: "vision"},
		{name: "asr 只挂音频适配器", task: CapASRTranscribe, wantLoRA: "", adapter: "audio"},
		{name: "engram chat 挂 tool LoRA", task: CapEngramChat, wantLoRA: "lunar-tool-r16", adapter: "text", engram: true},
		{name: "engram chat 显式关闭", task: CapEngramChat, options: Options{LoRA: "none"}, wantLoRA: "", adapter: "text", engram: true},
		{
			name:     "人格发起提取式摘要不挂 LoRA",
			task:     CapSearchDigest,
			params:   SearchDigestParams{Strategy: "auto", Origin: "persona"},
			wantLoRA: "",
			adapter:  "text",
		},
		{
			name:     "交互式生成摘要挂 search LoRA",
			task:     CapSearchDigest,
			params:   SearchDigestParams{Strategy: "auto", Origin: "interactive"},
			wantLoRA: "lunar-search-r16",
			adapter:  "text",
		},
		{
			name:     "显式 LoRA 名称",
			task:     CapEngramChat,
			options:  Options{LoRA: "router"},
			wantLoRA: "lunar-router-r16",
			adapter:  "text",
			engram:   true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var params json.RawMessage
			if tc.params != nil {
				params, _ = json.Marshal(tc.params)
			}
			plan, err := svc.Plan(InvokeRequest{Task: tc.task, Params: params, Options: tc.options})
			if err != nil {
				t.Fatalf("Plan 失败: %v", err)
			}
			if plan.LoRA != tc.wantLoRA {
				t.Fatalf("LoRA = %q, want %q", plan.LoRA, tc.wantLoRA)
			}
			if plan.Adapter != tc.adapter {
				t.Fatalf("Adapter = %q, want %q", plan.Adapter, tc.adapter)
			}
			if plan.Engram != tc.engram {
				t.Fatalf("Engram = %v, want %v", plan.Engram, tc.engram)
			}
		})
	}

	if _, err := svc.Plan(InvokeRequest{Task: CapTextEmbed, Options: Options{LoRA: "not-exist"}}); !errors.Is(err, ErrLoRANotAvailable) {
		t.Fatalf("未注册 LoRA 应报错，实得 %v", err)
	}
	if _, err := svc.Plan(InvokeRequest{Task: Capability("unknown_task")}); !errors.Is(err, ErrUnsupportedTask) {
		t.Fatalf("未知任务应返回 ErrUnsupportedTask，实得 %v", err)
	}
}

func TestInvokeTextAndVisionEmbed(t *testing.T) {
	fb := &fakeBackend{visionVec: []float64{1, 0}}
	svc := newTestService(t, fb, nil)

	raw := []byte(`{"task":"text_embed","input":{"text":"测试文本"}}`)
	resp, err := svc.Invoke(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}
	emb, ok := resp.Result.(EmbedResult)
	if !ok || emb.Dim != 3 || len(emb.Embedding) != 3 {
		t.Fatalf("文本嵌入结果异常: %+v", resp.Result)
	}
	if resp.Route.LoRA != "" {
		t.Fatalf("文本嵌入不应挂 LoRA: %+v", resp.Route)
	}

	req := InvokeRequest{
		Task:  CapVisionEmbed,
		Input: Input{ImageBase64: base64.StdEncoding.EncodeToString([]byte("png")), ImageMime: "image/png"},
	}
	raw, _ = json.Marshal(req)
	resp, err = svc.Invoke(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}
	emb = resp.Result.(EmbedResult)
	if emb.Dim != 2 {
		t.Fatalf("视觉嵌入维度 = %d, want 2", emb.Dim)
	}
	if resp.Route.Adapter != "vision" {
		t.Fatalf("视觉嵌入应使用 vision 投影: %+v", resp.Route)
	}
}

func TestInvokeTranscribeVocalsOnly(t *testing.T) {
	fb := &fakeBackend{transcribe: "歌词文本"}
	svc := newTestService(t, fb, nil)
	raw := []byte(`{"task":"asr_transcribe","input":{"wav_path":"/tmp/song.wav"},"params":{"vocals_only":true}}`)
	resp, err := svc.Invoke(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}
	result := resp.Result.(TranscribeResult)
	if result.Text != "歌词文本" || result.VocalsPath != "/tmp/vocals.wav" {
		t.Fatalf("转写结果异常: %+v", result)
	}
	if fb.separateReq.WAVPath != "/tmp/song.wav" || fb.separateReq.Stems != "vocals" {
		t.Fatalf("未先执行人声提取: %+v", fb.separateReq)
	}
	if fb.transcribeReq.WAVPath != "/tmp/vocals.wav" || fb.transcribeReq.AudioBase64 != "" {
		t.Fatalf("转写应直接消费提取后的人声: %+v", fb.transcribeReq)
	}
}

func TestInvokeTranscribeEngramToggle(t *testing.T) {
	fb := &fakeBackend{transcribe: "文本"}
	svc := newTestService(t, fb, nil)
	raw := []byte(`{"task":"asr_transcribe","input":{"audio_base64":"UklGRg==","audio_format":"wav"}}`)
	if _, err := svc.Invoke(context.Background(), raw); err != nil {
		t.Fatal(err)
	}
	if fb.transcribeReq.Engram {
		t.Fatalf("ASR 默认不应启用 Engram: %+v", fb.transcribeReq)
	}
	rawOn := []byte(`{"task":"asr_transcribe","input":{"audio_base64":"UklGRg==","audio_format":"wav"},"options":{"engram":true}}`)
	resp, err := svc.Invoke(context.Background(), rawOn)
	if err != nil {
		t.Fatal(err)
	}
	if !fb.transcribeReq.Engram || !resp.Route.Engram {
		t.Fatalf("显式开启 Engram 未传递到转写请求: req=%+v route=%+v", fb.transcribeReq, resp.Route)
	}
}

func TestInvokeVocalSeparateStandalone(t *testing.T) {
	fb := &fakeBackend{separateRes: SeparateResult{VocalsPath: "/out/v.wav"}}
	svc := newTestService(t, fb, nil)
	raw := []byte(`{"task":"vocal_separate","input":{"wav_path":"/tmp/x.wav"},"params":{"output_dir":"/out"}}`)
	resp, err := svc.Invoke(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}
	res := resp.Result.(SeparateResult)
	if res.VocalsPath != "/out/v.wav" || res.Stems != "vocals" {
		t.Fatalf("人声提取结果异常: %+v", res)
	}
	if resp.Route.Adapter != "spleeter" || resp.Route.Weight != "spleeter" {
		t.Fatalf("人声提取应走 selenode_spleeter: %+v", resp.Route)
	}
}

func TestInvokeVisionChat(t *testing.T) {
	fb := &fakeBackend{chatReply: "图里是一只猫"}
	svc := newTestService(t, fb, nil)
	raw := []byte(`{"task":"vision_chat","input":{"image_base64":"cG5n","image_mime":"image/png","prompt":"图里有什么？"}}`)
	resp, err := svc.Invoke(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}
	result := resp.Result.(ChatResult)
	if result.Text != "图里是一只猫" {
		t.Fatalf("图片指令结果异常: %+v", result)
	}
	if len(fb.lastChat.Messages) != 1 || fb.lastChat.Messages[0].ImageBase64 != "cG5n" {
		t.Fatalf("图片未传入后端: %+v", fb.lastChat.Messages)
	}
	if fb.lastChat.LoRA != "" {
		t.Fatalf("vision_chat 不应挂 LoRA: %+v", resp.Route)
	}
}

func TestInvokeEngramChat(t *testing.T) {
	fb := &fakeBackend{chatReply: "答案"}
	svc := newTestService(t, fb, map[string]string{"tool": "tool-lora"})
	raw := []byte(`{"task":"engram_chat","input":{"text":"解释一下"}}`)
	resp, err := svc.Invoke(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}
	result := resp.Result.(ChatResult)
	if result.Text != "答案" || result.EngramHits != 2 {
		t.Fatalf("Engram 结果异常: %+v", result)
	}
	if !fb.lastChat.Engram || fb.lastChat.LoRA != "tool-lora" {
		t.Fatalf("Engram 请求应启用 engram 与 tool LoRA: %+v", fb.lastChat)
	}
}

func TestClassifySearchIntent(t *testing.T) {
	cases := []struct {
		instruction string
		want        string
		wantCity    string
	}{
		{"北京今天天气怎么样", PipelineWeather, "北京"},
		{"明天会下雨吗 上海", PipelineWeather, "上海"},
		{"帮我查一下杭州明天的气温", PipelineWeather, "杭州"},
		{"天气之子 电影的剧情是什么", PipelineSearch, ""},
		{"为什么下雨会形成彩虹", PipelineSearch, ""},
		{"帮我搜索一下最新的 AI 模型发布", PipelineSearch, ""},
		{"100华氏度是多少摄氏度", PipelineSearch, ""},
		{"推荐几部好看的电影", PipelineSearch, ""},
	}
	for _, tc := range cases {
		got := ClassifySearchIntent(tc.instruction, "")
		if got.Pipeline != tc.want {
			t.Errorf("%q → pipeline=%s, want %s (conf=%.2f)", tc.instruction, got.Pipeline, tc.want, got.Confidence)
		}
		if tc.wantCity != "" && got.City != tc.wantCity {
			t.Errorf("%q → city=%q, want %q", tc.instruction, got.City, tc.wantCity)
		}
	}
}

func TestSearchRouteModelFallbackOnlyWhenLowConfidence(t *testing.T) {
	fb := &fakeBackend{chatReply: `{"pipeline":"weather","query":"南京","city":"南京","confidence":0.8}`}
	svc := newTestService(t, fb, map[string]string{"router": "router-lora"})

	// 规则高置信度不调用模型
	raw := []byte(`{"task":"search_route","input":{"text":"北京今天天气怎么样"},"params":{"use_model":true}}`)
	if _, err := svc.Invoke(context.Background(), raw); err != nil {
		t.Fatal(err)
	}
	if fb.chatCalls != 0 {
		t.Fatalf("高置信度规则命中不应调用模型，实际调用 %d 次", fb.chatCalls)
	}
	// 规则无法判定（弱关键词置信度不足）且显式 use_model 才调用
	raw = []byte(`{"task":"search_route","input":{"text":"今天风大吗"},"params":{"use_model":true}}`)
	resp, err := svc.Invoke(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}
	if fb.chatCalls != 1 {
		t.Fatalf("低置信度应调用模型复核，实际调用 %d 次", fb.chatCalls)
	}
	if resp.Route.LoRA != "router-lora" {
		t.Fatalf("模型复核应挂 router LoRA: %+v", resp.Route)
	}
	res := resp.Result.(SearchRouteResult)
	if res.Source != "model" || res.Pipeline != PipelineWeather || res.City != "南京" {
		t.Fatalf("模型复核结果异常: %+v", res)
	}
}

func TestExtractiveDigestSelectsRelevantSentencesInOrder(t *testing.T) {
	fb := &fakeBackend{}
	svc := newTestService(t, fb, nil)
	docs := []string{
		"今天股市整体平稳。AI 模型领域发布了新的开源工具。午餐推荐番茄炒蛋。人工智能与模型推理成本继续下降。",
		"天气预报显示明天有雨。",
	}
	params, _ := json.Marshal(SearchDigestParams{Query: "AI 模型", Strategy: "extractive", TopK: 2})
	raw, _ := json.Marshal(InvokeRequest{
		Task:    CapSearchDigest,
		Input:   Input{Texts: docs},
		Params:  params,
		Options: Options{LoRA: "none"},
	})
	resp, err := svc.Invoke(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}
	res := resp.Result.(DigestResult)
	if res.Strategy != DigestExtractive {
		t.Fatalf("strategy = %s", res.Strategy)
	}
	if !strings.Contains(res.Text, "AI 模型") || !strings.Contains(res.Text, "模型推理成本") {
		t.Fatalf("未选中高相关片段: %q", res.Text)
	}
	if strings.Contains(res.Text, "番茄炒蛋") || strings.Contains(res.Text, "天气预报") {
		t.Fatalf("选中了不相关片段: %q", res.Text)
	}
	if strings.Index(res.Text, "AI 模型") > strings.Index(res.Text, "模型推理成本") {
		t.Fatalf("片段未按原文顺序输出: %q", res.Text)
	}
	if fb.chatCalls != 0 {
		t.Fatalf("提取式摘要不应调用生成模型，实际 %d 次", fb.chatCalls)
	}
}

func TestDigestAutoStrategyByOrigin(t *testing.T) {
	// persona → 提取式（不调 Chat）
	fb := &fakeBackend{}
	svc := newTestService(t, fb, map[string]string{"search": "search-lora"})
	params, _ := json.Marshal(SearchDigestParams{Query: "模型", Strategy: "auto", Origin: "persona"})
	raw, _ := json.Marshal(InvokeRequest{
		Task:   CapSearchDigest,
		Input:  Input{Texts: []string{"AI 模型发布。其他内容。"}},
		Params: params,
	})
	resp, err := svc.Invoke(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}
	if fb.chatCalls != 0 || resp.Route.LoRA != "" {
		t.Fatalf("人格发起应走提取式且不挂 LoRA: calls=%d route=%+v", fb.chatCalls, resp.Route)
	}

	// interactive → 生成式（挂 search LoRA）
	params, _ = json.Marshal(SearchDigestParams{Query: "模型", Strategy: "auto", Origin: "interactive"})
	raw, _ = json.Marshal(InvokeRequest{
		Task:   CapSearchDigest,
		Input:  Input{Texts: []string{"AI 模型发布。其他内容。"}},
		Params: params,
	})
	resp, err = svc.Invoke(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}
	if fb.chatCalls != 1 || fb.lastChat.LoRA != "search-lora" {
		t.Fatalf("交互式应走生成式并挂 search LoRA: calls=%d lora=%q", fb.chatCalls, fb.lastChat.LoRA)
	}
	if resp.Result.(DigestResult).Strategy != DigestAbstractive {
		t.Fatalf("strategy = %s", resp.Result.(DigestResult).Strategy)
	}
}

func TestAbstractiveDigestFallsBackToExtractive(t *testing.T) {
	fb := &fakeBackend{failChat: errors.New("boom")}
	svc := newTestService(t, fb, nil)
	params, _ := json.Marshal(SearchDigestParams{Query: "天气", Strategy: "abstractive"})
	raw, _ := json.Marshal(InvokeRequest{
		Task:   CapSearchDigest,
		Input:  Input{Texts: []string{"天气预报明天有雨。无关信息。"}},
		Params: params,
	})
	resp, err := svc.Invoke(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}
	res := resp.Result.(DigestResult)
	if !res.Fallback || res.Strategy != DigestExtractive || !strings.Contains(res.Text, "天气预报") {
		t.Fatalf("生成失败应回落提取式: %+v", res)
	}
}

func TestMemoryVectorizerTextAndImage(t *testing.T) {
	fb := &fakeBackend{visionVec: []float64{0.5, 0.5, 0.5, 0.5}}
	svc := newTestService(t, fb, nil)
	mv := &MemoryVectorizer{Service: svc}
	textVec, err := mv.EmbedText(context.Background(), "天气")
	if err != nil {
		t.Fatal(err)
	}
	if len(textVec) != 3 || textVec[0] != 1 {
		t.Fatalf("文本向量异常: %v", textVec)
	}
	imgVec, err := mv.EmbedImage(context.Background(), []byte("image-bytes"), "image/png")
	if err != nil {
		t.Fatal(err)
	}
	if len(imgVec) != 4 || imgVec[0] != 0.5 {
		t.Fatalf("视觉向量异常: %v", imgVec)
	}
}

func TestBuildAudioTokenSequenceIsDirectProjection(t *testing.T) {
	seq, err := BuildAudioTokenSequence(12)
	if err != nil {
		t.Fatal(err)
	}
	if len(seq) != 14 || !IsDirectAudioProjection(seq) {
		t.Fatalf("音频投影序列不符合直接映射约定: %v", seq)
	}
	if _, err := BuildAudioTokenSequence(0); err == nil {
		t.Fatal("0 token 应报错")
	}
}

func TestPlanWatchCapabilities(t *testing.T) {
	loras := map[string]string{"router": "lunar-router-r16", "tool": "lunar-tool-r16", "search": "lunar-search-r16"}
	svc := newTestService(t, &fakeBackend{}, loras)
	cases := []struct {
		task       Capability
		wantLoRA   string
		wantEngram bool
	}{
		{CapWatchImpression, "lunar-tool-r16", true},
		{CapWatchSelect, "", false},
		{CapWatchKeywords, "lunar-tool-r16", false},
	}
	for _, tc := range cases {
		if !tc.task.Valid() {
			t.Fatalf("%s 应为合法能力", tc.task)
		}
		plan, err := svc.Plan(InvokeRequest{Task: tc.task, Input: Input{Text: "猫猫日常"}})
		if err != nil {
			t.Fatalf("%s Plan 失败: %v", tc.task, err)
		}
		if plan.LoRA != tc.wantLoRA || plan.Adapter != "text" || plan.Engram != tc.wantEngram {
			t.Fatalf("%s 计划 = %+v", tc.task, plan)
		}
	}
}

func TestInvokeWatchCapabilitiesUseEngramChat(t *testing.T) {
	backend := &fakeBackend{chatReply: `{"bvid":"BV1aaa","reason":"想看猫"}`}
	svc := newTestService(t, backend, nil)
	for _, task := range []Capability{CapWatchImpression, CapWatchSelect, CapWatchKeywords} {
		raw, _ := json.Marshal(InvokeRequest{Task: task, Input: Input{Text: "候选与条件"}})
		res, err := svc.Invoke(context.Background(), raw)
		if err != nil {
			t.Fatalf("%s Invoke 失败: %v", task, err)
		}
		var result map[string]any
		rawResult, _ := json.Marshal(res.Result)
		if err := json.Unmarshal(rawResult, &result); err != nil || result["text"] != backend.chatReply {
			t.Fatalf("%s 结果文本不符: %s", task, rawResult)
		}
	}
	if backend.chatCalls != 3 {
		t.Fatalf("chat 调用 = %d, want 3", backend.chatCalls)
	}
}
