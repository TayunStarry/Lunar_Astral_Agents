package priorirouting

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

type fakeBackend struct {
	embedVec       []float64
	visionVec      []float64
	embedTexts     []string
	embedErr       error
	visionErr      error
	transcribe     string
	transcribeErr  error
	chatReply      string
	chatErr        error
	chatRequests   []ChatRequest
	lastVision     VisionEmbedRequest
	separateRes    SeparateResult
	separateErr    error
	separateReqs   []SeparateRequest
	transcribeReq  TranscribeRequest
	transcribeCnt  int
	imagePrepared  []ImagePrepareRequest
	prepareErr     error
	resizePrepared bool
}

func (f *fakeBackend) EmbedText(_ context.Context, _ string, text string, _ bool) ([]float64, error) {
	f.embedTexts = append(f.embedTexts, text)
	if f.embedErr != nil {
		return nil, f.embedErr
	}
	if f.embedVec != nil {
		return f.embedVec, nil
	}
	vec := []float64{0, 0, 1}
	if strings.Contains(text, "天气") {
		vec = []float64{1, 0, 0}
	} else if strings.Contains(text, "AI") || strings.Contains(text, "模型") {
		vec = []float64{0, 1, 0}
	}
	return vec, nil
}

func (f *fakeBackend) EmbedVision(_ context.Context, _ string, req VisionEmbedRequest) ([]float64, error) {
	f.lastVision = req
	if f.visionErr != nil {
		return nil, f.visionErr
	}
	if f.visionVec != nil {
		return f.visionVec, nil
	}
	return []float64{0.6, 0.8}, nil
}

func (f *fakeBackend) Transcribe(_ context.Context, _ string, req TranscribeRequest) (string, error) {
	f.transcribeCnt++
	f.transcribeReq = req
	if f.transcribeErr != nil {
		return "", f.transcribeErr
	}
	if f.transcribe == "" {
		return "转写文本", nil
	}
	return f.transcribe, nil
}

func (f *fakeBackend) Chat(_ context.Context, _ string, req ChatRequest) (ChatResponse, error) {
	f.chatRequests = append(f.chatRequests, req)
	if f.chatErr != nil {
		return ChatResponse{}, f.chatErr
	}
	if f.chatReply == "" {
		resp := ChatResponse{Text: "生成摘要", NgramHits: 2, NgramEntries: 10}
		if req.Reverse != nil {
			resp = ChatResponse{Text: "这是一篇关于社区食堂的报道", ReverseUsed: true,
				ReverseSoftTokens: req.Reverse.Count * 8, ReverseModality: req.Reverse.Modality}
		}
		return resp, nil
	}
	resp := ChatResponse{Text: f.chatReply, NgramHits: 2, NgramEntries: 10}
	if req.Reverse != nil {
		resp.ReverseUsed = true
		resp.ReverseSoftTokens = req.Reverse.Count * 8
		resp.ReverseModality = req.Reverse.Modality
	}
	return resp, nil
}

func (f *fakeBackend) Separate(_ context.Context, _ string, req SeparateRequest) (SeparateResult, error) {
	f.separateReqs = append(f.separateReqs, req)
	if f.separateErr != nil {
		return SeparateResult{}, f.separateErr
	}
	if f.separateRes.VocalsPath == "" {
		return SeparateResult{VocalsPath: "/tmp/vocals.wav"}, nil
	}
	return f.separateRes, nil
}

func (f *fakeBackend) PrepareImage(_ context.Context, _ string, req ImagePrepareRequest) (PreparedImage, error) {
	f.imagePrepared = append(f.imagePrepared, req)
	if f.prepareErr != nil {
		return PreparedImage{}, f.prepareErr
	}
	if !f.resizePrepared {
		return PreparedImage{
			ImageBase64: req.ImageBase64,
			ImageMime:   req.ImageMime,
			Info:        ImagePreprocessInfo{OriginalWidth: 640, OriginalHeight: 480, Width: 640, Height: 480, MaxEdge: req.MaxEdge},
		}, nil
	}
	return PreparedImage{
		ImageBase64: "UFJFUDo=" + req.ImageBase64,
		ImageMime:   "image/png",
		Info:        ImagePreprocessInfo{OriginalWidth: 1600, OriginalHeight: 1200, Width: 768, Height: 576, MaxEdge: req.MaxEdge, Resized: true},
	}, nil
}

func newTestService(t *testing.T, backend Backend, loras map[string]string) *Service {
	t.Helper()
	svc, err := New(backend, Config{Loras: loras})
	if err != nil {
		t.Fatal(err)
	}
	return svc
}

func defaultTestLoras() map[string]string {
	return map[string]string{
		"asr":      "pr08v2-asr-r16",
		"abstract": "pr08v2-abstract-r16",
		"route":    "pr08v2-route-r16",
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func invokeMap(t *testing.T, svc *Service, raw string) (Response, map[string]any, error) {
	t.Helper()
	resp, err := svc.Invoke(context.Background(), []byte(raw))
	out, mErr := json.Marshal(resp)
	if mErr != nil {
		t.Fatalf("响应无法编码为 JSON: %v", mErr)
	}
	var decoded map[string]any
	if uErr := json.Unmarshal(out, &decoded); uErr != nil {
		t.Fatalf("响应不是合法 JSON: %v / %s", uErr, out)
	}
	return resp, decoded, err
}

func TestStandardModulesAndCapabilityCatalog(t *testing.T) {
	wantModules := []string{
		"core", "vision", "audio", "bridge.audio",
		"adapter.asr", "adapter.abstract", "adapter.route", "adapter.reverse",
		"tool.spleeter", "tool.ngram",
	}
	gotModules := StandardModuleIDs()
	if len(gotModules) != len(wantModules) {
		t.Fatalf("标准模块数量 = %d, want %d: %v", len(gotModules), len(wantModules), gotModules)
	}
	for i, want := range wantModules {
		if string(gotModules[i]) != want {
			t.Fatalf("标准模块[%d] = %s, want %s", i, gotModules[i], want)
		}
	}
	for _, removed := range []ModuleID{"adapter.tool", "adapter.summary", "search.route", "engram.chat"} {
		if _, ok := StandardModule(removed); ok {
			t.Fatalf("已移除模块 %s 不应出现在标准模块表中", removed)
		}
	}
	wantCaps := []Capability{CapASR, CapEmbed, CapAbstract, CapSpleeter, CapReverse}
	gotCaps := Capabilities()
	if len(gotCaps) != len(wantCaps) || len(capabilitySpecs) != len(wantCaps) {
		t.Fatalf("能力目录应严格为五项: %v (specs=%d)", gotCaps, len(capabilitySpecs))
	}
	for i, want := range wantCaps {
		if gotCaps[i] != want {
			t.Fatalf("能力[%d] = %s, want %s", i, gotCaps[i], want)
		}
	}
	for _, removed := range []Capability{"route_match", "long_doc_summarize", "short_reply", "watch_impression", "watch_select", "watch_keywords", "weather", "search", "vocal_separate", "text_embed", "vision_embed", "asr_transcribe"} {
		if removed.Valid() {
			t.Fatalf("非目标能力 %s 不应再出现在能力目录中", removed)
		}
	}
	if len(LoRARoles) != 3 || LoRARoles[0] != "asr" || LoRARoles[1] != "abstract" || LoRARoles[2] != "route" {
		t.Fatalf("LoRA 角色应仅为 asr/abstract/route: %v", LoRARoles)
	}
	for _, cap := range Capabilities() {
		spec, _ := CapabilitySpecOf(cap)
		if len(spec.Modules) == 0 {
			t.Fatalf("能力 %s 未声明模块", cap)
		}
		for _, mod := range spec.Modules {
			if _, ok := StandardModule(mod); !ok {
				t.Fatalf("能力 %s 引用了未注册模块 %s", cap, mod)
			}
		}
		if spec.Layer != "model" {
			t.Fatalf("能力 %s layer = %q, want model", cap, spec.Layer)
		}
	}
	asrSpec, _ := CapabilitySpecOf(CapASR)
	if asrSpec.Ngram != NgramForbidden || asrSpec.LoRAKey != "asr" || !asrSpec.RequireLoRA {
		t.Fatalf("asr 能力约束异常: %+v", asrSpec)
	}
	embedSpec, _ := CapabilitySpecOf(CapEmbed)
	if embedSpec.Ngram != NgramForbidden || embedSpec.LoRAKey != "" {
		t.Fatalf("embed 能力约束异常: %+v", embedSpec)
	}
	abstractSpec, _ := CapabilitySpecOf(CapAbstract)
	if abstractSpec.Ngram != NgramAllowed || !abstractSpec.DefaultNgram || abstractSpec.LoRAKey != "abstract" || !abstractSpec.RequireLoRA {
		t.Fatalf("abstract 能力约束异常: %+v", abstractSpec)
	}
	spleeterSpec, _ := CapabilitySpecOf(CapSpleeter)
	if spleeterSpec.Ngram != NgramForbidden || len(spleeterSpec.Modules) != 1 || spleeterSpec.Modules[0] != ModuleToolSpleeter {
		t.Fatalf("spleeter 能力约束异常: %+v", spleeterSpec)
	}
	reverseSpec, _ := CapabilitySpecOf(CapReverse)
	if reverseSpec.Ngram != NgramForbidden || reverseSpec.LoRAKey != "abstract" || !reverseSpec.RequireLoRA {
		t.Fatalf("reverse 能力约束异常: %+v", reverseSpec)
	}
	for _, mod := range reverseSpec.Modules {
		if mod == ModuleToolNgram {
			t.Fatalf("reverse 能力不得依赖 tool.ngram: %+v", reverseSpec)
		}
	}
}

func TestRegexTableAndPriority(t *testing.T) {
	if len(RegexTable()) != 11 {
		t.Fatalf("内置正则表应为 11 条，实得 %d", len(RegexTable()))
	}
	if RegexTableVersion == "" {
		t.Fatal("正则表版本号不能为空")
	}
	cases := []struct {
		text string
		want Capability
		rule string
	}{
		{"帮我把这段音频里的人声提取出来", CapSpleeter, "spleeter_zh_extract"},
		{"separate the vocals from this track", CapSpleeter, "spleeter_en"},
		{"提取人声并转写为文字", CapSpleeter, "spleeter_zh_extract"},
		{"把这段录音转写成文字", CapASR, "asr_zh"},
		{"transcribe this meeting audio", CapASR, "asr_en"},
		{"把音频转写并生成摘要", CapASR, "asr_zh"},
		{"把这句话计算为向量", CapEmbed, "embed_zh_action"},
		{"请计算这句话的语义向量", CapEmbed, "embed_zh_obj"},
		{"把下面这段文本向量化", CapEmbed, "embed_zh_obj"},
		{"generate text embedding", CapEmbed, "embed_en"},
		{"帮我总结这篇长文", CapAbstract, "abstract_zh"},
		{"summarize this article", CapAbstract, "abstract_en"},
		{"根据这段嵌入向量生成整体印象", CapReverse, "reverse_zh"},
		{"反向理解这个向量对应的主题", CapReverse, "reverse_zh"},
		{"reverse impression from this embedding", CapReverse, "reverse_en"},
	}
	for _, tc := range cases {
		rule, ok := MatchRegexRule(tc.text)
		if !ok {
			t.Fatalf("%q 应命中正则表", tc.text)
		}
		if rule.Capability != tc.want || rule.ID != tc.rule {
			t.Fatalf("%q 命中 %s/%s, want %s/%s", tc.text, rule.ID, rule.Capability, tc.rule, tc.want)
		}
	}
	for _, text := range []string{
		"今天北京天气怎么样", "帮我搜索量子计算最新进展", "南京明天会下雨吗",
		"讲个笑话", "你好", "   ",
	} {
		if rule, ok := MatchRegexRule(text); ok {
			t.Fatalf("非模型能力文本 %q 不应命中正则表，实得 %s/%s", text, rule.ID, rule.Capability)
		}
	}
}

func TestExtractRouteJSON(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{`{"type":"asr","confidence":0.9,"reason":"含 } 的字符串"}`, `{"type":"asr","confidence":0.9,"reason":"含 } 的字符串"}`},
		{"分析如下：```json\n{\"type\":\"embed\",\"confidence\":0.8}\n``` 谢谢", `{"type":"embed","confidence":0.8}`},
		{"前缀 {\"type\":\"unknown\",\"confidence\":0,\"reason\":\"x\"} 后缀", `{"type":"unknown","confidence":0,"reason":"x"}`},
		{"没有 JSON", "没有 JSON"},
	}
	for _, tc := range cases {
		if got := ExtractRouteJSON(tc.in); got != tc.want {
			t.Fatalf("ExtractRouteJSON(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestPlanCPUOnlyAndLoRAGates(t *testing.T) {
	svc := newTestService(t, &fakeBackend{}, defaultTestLoras())
	off := false
	on := true
	temperature := 0.1
	_ = temperature

	if _, err := svc.Plan(InvokeRequest{Type: TypeEmbed, Input: Input{Text: "你好"}, Options: Options{Backend: "cuda"}}); !errors.Is(err, ErrCPUOnly) {
		t.Fatalf("非 CPU 后端应返回 ErrCPUOnly，实得: %v", err)
	}
	if _, err := svc.Plan(InvokeRequest{Type: "weather"}); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("非法 type 应返回 ErrInvalidRequest，实得: %v", err)
	}
	if _, err := svc.Plan(InvokeRequest{Type: TypeAuto}); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("auto 不能直接规划，实得: %v", err)
	}

	// asr：必须挂 adapter.asr，拒绝 none 与跨能力 LoRA，拒绝 n-gram。
	if _, err := svc.Plan(InvokeRequest{Type: TypeASR, Options: Options{LoRA: "none"}}); !errors.Is(err, ErrLoRANotAvailable) {
		t.Fatalf("asr 不允许 lora=none: %v", err)
	}
	if _, err := svc.Plan(InvokeRequest{Type: TypeASR, Options: Options{LoRA: "abstract"}}); !errors.Is(err, ErrLoRANotAvailable) {
		t.Fatalf("asr 不允许跨能力 LoRA: %v", err)
	}
	plan, err := svc.Plan(InvokeRequest{Type: TypeASR, Options: Options{LoRA: "asr"}})
	if err != nil {
		t.Fatalf("asr 显式角色应通过: %v", err)
	}
	if plan.LoRA != "pr08v2-asr-r16" || plan.Ngram || plan.Tier != "explicit" {
		t.Fatalf("asr plan 异常: %+v", plan)
	}
	if _, err := svc.Plan(InvokeRequest{Type: TypeASR, Options: Options{Ngram: &on}}); !errors.Is(err, ErrNgramNotApplicable) {
		t.Fatalf("asr 开启 ngram 应拒绝: %v", err)
	}

	// abstract：必须挂 adapter.abstract；默认 ngram=true，可显式关闭。
	if _, err := svc.Plan(InvokeRequest{Type: TypeAbstract, Options: Options{LoRA: "none"}}); !errors.Is(err, ErrLoRANotAvailable) {
		t.Fatalf("abstract 不允许 lora=none: %v", err)
	}
	if _, err := newTestService(t, &fakeBackend{}, map[string]string{}).Plan(InvokeRequest{Type: TypeAbstract}); !errors.Is(err, ErrLoRANotAvailable) {
		t.Fatalf("缺少 abstract 适配器应报错: %v", err)
	}
	plan, err = svc.Plan(InvokeRequest{Type: TypeAbstract})
	if err != nil {
		t.Fatalf("abstract plan: %v", err)
	}
	if plan.LoRA != "pr08v2-abstract-r16" || !plan.Ngram || strings.Join(plan.Modules, ",") != "core,adapter.abstract,tool.ngram" {
		t.Fatalf("abstract 默认 plan 异常: %+v", plan)
	}
	plan, err = svc.Plan(InvokeRequest{Type: TypeAbstract, Options: Options{Ngram: &off}})
	if err != nil || plan.Ngram {
		t.Fatalf("abstract 显式关闭 ngram 失败: %+v / %v", plan, err)
	}

	// embed：不挂适配器，拒绝显式 lora 与 ngram；图片挂 vision 与预处理标签。
	for _, options := range []Options{{LoRA: "asr"}, {LoRA: "abstract"}, {Ngram: &on}} {
		if _, err := svc.Plan(InvokeRequest{Type: TypeEmbed, Input: Input{Text: "x"}, Options: options}); err == nil {
			t.Fatalf("embed 应拒绝 options=%+v", options)
		}
	}
	plan, err = svc.Plan(InvokeRequest{Type: TypeEmbed, Input: Input{Text: "文本"}})
	if err != nil {
		t.Fatalf("embed text plan: %v", err)
	}
	if strings.Join(plan.Modules, ",") != "core" || len(plan.Preprocess) != 0 || plan.LoRA != "" || plan.Ngram {
		t.Fatalf("embed text plan 异常: %+v", plan)
	}
	plan, err = svc.Plan(InvokeRequest{Type: TypeEmbed, Input: Input{ImageBase64: "aGVsbG8="}})
	if err != nil {
		t.Fatalf("embed image plan: %v", err)
	}
	if strings.Join(plan.Modules, ",") != "core,vision" || len(plan.Preprocess) != 1 || plan.Preprocess[0] != PreprocessImageMaxEdgeTag {
		t.Fatalf("embed image plan 异常: %+v", plan)
	}
	// spleeter：不挂适配器、无 n-gram、仅 tool.spleeter。
	plan, err = svc.Plan(InvokeRequest{Type: TypeSpleeter})
	if err != nil {
		t.Fatalf("spleeter plan: %v", err)
	}
	if strings.Join(plan.Modules, ",") != "tool.spleeter" || plan.LoRA != "" || plan.Ngram {
		t.Fatalf("spleeter plan 异常: %+v", plan)
	}
	if _, err := svc.Plan(InvokeRequest{Type: TypeSpleeter, Options: Options{LoRA: "abstract"}}); !errors.Is(err, ErrLoRANotAvailable) {
		t.Fatalf("spleeter 不应接受 LoRA: %v", err)
	}
}

func TestInvokeUnifiedProtocolAndErrors(t *testing.T) {
	svc := newTestService(t, &fakeBackend{}, defaultTestLoras())

	// 旧 task 字段必须被 DisallowUnknownFields 拒绝。
	_, decoded, err := invokeMap(t, svc, `{"task":"long_doc_summarize","input":{"text":"x"}}`)
	if !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("旧 task 协议应返回 ErrInvalidRequest: %v", err)
	}
	if decoded["ok"] != false || !strings.Contains(decoded["error"].(map[string]any)["code"].(string), "ERR_INVALID_REQUEST") {
		t.Fatalf("旧协议错误信封异常: %v", decoded)
	}
	// 非法 JSON。
	_, decoded, err = invokeMap(t, svc, `{`)
	if !errors.Is(err, ErrInvalidJSON) || decoded["error"].(map[string]any)["code"] != ErrorCodeInvalidJSON {
		t.Fatalf("非法 JSON 应返回 ERR_INVALID_JSON: %v / %v", err, decoded)
	}
	// 非目标能力（天气/搜索等一律 unsupported）。
	for _, typ := range []string{"weather", "search", "route_match", "long_doc_summarize", "short_reply", "watch_impression", "vocal_separate", "text_embed", "vision_embed"} {
		raw := `{"type":"` + typ + `","input":{"text":"x"}}`
		resp, decoded, err := invokeMap(t, svc, raw)
		if !errors.Is(err, ErrUnsupportedType) {
			t.Fatalf("type=%s 应返回 ErrUnsupportedType: %v", typ, err)
		}
		if resp.OK || resp.RequestedType != RequestType(typ) || resp.Type != typ {
			t.Fatalf("type=%s 错误信封异常: %+v", typ, resp)
		}
		if decoded["error"].(map[string]any)["code"] != ErrorCodeUnsupportedType {
			t.Fatalf("type=%s error.code 异常: %v", typ, decoded)
		}
	}
	// 缺 type。
	if _, err := svc.Invoke(context.Background(), []byte(`{"input":{"text":"x"}}`)); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("缺 type 应返回 ErrInvalidRequest: %v", err)
	}
	// 未知 options 字段与未知 params 字段都应被拒绝。
	if _, err := svc.Invoke(context.Background(), []byte(`{"type":"embed","input":{"text":"x"},"options":{"foo":1}}`)); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("未知 options 字段应被拒绝: %v", err)
	}
	if _, err := svc.Invoke(context.Background(), []byte(`{"type":"embed","input":{"text":"x"},"params":{"foo":1}}`)); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("未知 params 字段应被拒绝: %v", err)
	}
	// InvokeJSON 在业务错误时返回合法信封且 error 为 nil。
	out, jErr := svc.InvokeJSON(context.Background(), []byte(`{"type":"weather"}`))
	if jErr != nil || !strings.Contains(out, `"ok":false`) || !strings.Contains(out, ErrorCodeUnsupportedType) {
		t.Fatalf("InvokeJSON 错误信封异常: out=%s err=%v", out, jErr)
	}
	if types := ValidTypes(); strings.Join(types, ",") != "asr,embed,abstract,spleeter,reverse,auto" {
		t.Fatalf("type 允许值异常: %v", types)
	}
}

func TestInvokeEmbedTextAndImage(t *testing.T) {
	backend := &fakeBackend{}
	svc := newTestService(t, backend, defaultTestLoras())

	resp, decoded, err := invokeMap(t, svc, `{"type":"embed","input":{"text":"人工智能"}}`)
	if err != nil || !resp.OK {
		t.Fatalf("embed text 失败: %v / %+v", err, resp)
	}
	if resp.Type != "embed" || resp.RequestedType != TypeEmbed || resp.Route.Tier != "explicit" || resp.Route.Confidence != 1 {
		t.Fatalf("embed text 信封异常: %+v", resp)
	}
	if strings.Join(resp.Route.Modules, ",") != "core" || resp.Route.LoRA != "" || resp.Route.Ngram {
		t.Fatalf("embed text 路由异常: %+v", resp.Route)
	}
	result := decoded["result"].(map[string]any)
	if result["modality"] != "text" || result["dim"].(float64) != 3 || result["normalized"] != true {
		t.Fatalf("embed text 结果异常: %v", result)
	}
	if len(backend.embedTexts) != 1 || backend.embedTexts[0] != "人工智能" {
		t.Fatalf("embed text 调用异常: %v", backend.embedTexts)
	}

	// 图片：>768 由引擎层预处理后交给 vision，响应带预处理观测信息。
	backend.resizePrepared = true
	resp, decoded, err = invokeMap(t, svc, `{"type":"embed","input":{"image_base64":"aGVsbG8=","image_mime":"image/jpeg"}}`)
	if err != nil || !resp.OK {
		t.Fatalf("embed image 失败: %v / %+v", err, resp)
	}
	if len(backend.imagePrepared) != 1 || backend.imagePrepared[0].MaxEdge != 768 {
		t.Fatalf("图片预处理应以 max_edge=768 调用引擎: %+v", backend.imagePrepared)
	}
	if strings.Join(resp.Route.Modules, ",") != "core,vision" || len(resp.Route.Preprocess) != 1 || resp.Route.Preprocess[0] != "image_max_edge=768" {
		t.Fatalf("embed image 路由异常: %+v", resp.Route)
	}
	if backend.lastVision.ImageBase64 == "aGVsbG8=" || !strings.HasPrefix(backend.lastVision.ImageBase64, "UFJFUDo=") || backend.lastVision.Preprocess == nil || !backend.lastVision.Preprocess.Resized {
		t.Fatalf("vision 应收到预处理后的图片: %+v", backend.lastVision)
	}
	result = decoded["result"].(map[string]any)
	if result["modality"] != "image" {
		t.Fatalf("embed image 结果异常: %v", result)
	}
	info := result["image_preprocess"].(map[string]any)
	if info["resized"] != true || info["width"].(float64) != 768 || info["height"].(float64) != 576 || info["max_edge"].(float64) != 768 {
		t.Fatalf("image_preprocess 异常: %v", info)
	}

	// 同时给文本与图片：模态不明确。
	_, _, err = invokeMap(t, svc, `{"type":"embed","input":{"text":"x","image_base64":"aGVsbG8="}}`)
	if !errors.Is(err, ErrModalityAmbiguous) {
		t.Fatalf("双模态输入应返回 ERR_MODALITY_AMBIGUOUS: %v", err)
	}
	// 图片预处理失败。
	backend.prepareErr = errors.New("ffmpeg failed")
	_, _, err = invokeMap(t, svc, `{"type":"embed","input":{"image_base64":"aGVsbG8="}}`)
	if !errors.Is(err, ErrImagePreprocess) {
		t.Fatalf("预处理失败应返回 ERR_IMAGE_PREPROCESS: %v", err)
	}
	backend.prepareErr = nil
	// modality 显式 text 但缺 text。
	_, _, err = invokeMap(t, svc, `{"type":"embed","input":{"image_base64":"aGVsbG8="},"params":{"modality":"text"}}`)
	if !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("modality=text 缺文本应报 ErrInvalidRequest: %v", err)
	}
	// 文本嵌入后端失败。
	backend.embedErr = errors.New("oom")
	_, _, err = invokeMap(t, svc, `{"type":"embed","input":{"text":"x"}}`)
	if !errors.Is(err, ErrEmbedFailed) {
		t.Fatalf("文本嵌入后端失败应返回 ERR_EMBED_FAILED: %v", err)
	}
}

func TestInvokeASRAndSpleeter(t *testing.T) {
	backend := &fakeBackend{transcribe: "大家好，今天讨论模型架构。"}
	svc := newTestService(t, backend, defaultTestLoras())

	resp, decoded, err := invokeMap(t, svc, `{"type":"asr","input":{"audio_base64":"QUJD","audio_format":"mp3"},"params":{"language":"zh","prompt":"术语提醒"}}`)
	if err != nil || !resp.OK {
		t.Fatalf("asr 失败: %v / %+v", err, resp)
	}
	if resp.Type != "asr" || strings.Join(resp.Route.Modules, ",") != "core,audio,bridge.audio,adapter.asr" || resp.Route.LoRA != "pr08v2-asr-r16" || resp.Route.Ngram {
		t.Fatalf("asr 路由异常: %+v", resp.Route)
	}
	if backend.transcribeReq.AudioBase64 != "QUJD" || backend.transcribeReq.AudioFormat != "mp3" || backend.transcribeReq.Language != "zh" || backend.transcribeReq.Prompt != "术语提醒" || backend.transcribeReq.LoRA != "pr08v2-asr-r16" {
		t.Fatalf("asr 后端请求异常: %+v", backend.transcribeReq)
	}
	if decoded["result"].(map[string]any)["text"] != "大家好，今天讨论模型架构。" {
		t.Fatalf("asr 结果异常: %v", decoded["result"])
	}

	// asr 要求适配器；缺配置即失败且不调用后端。
	noLoraSvc := newTestService(t, backend, map[string]string{})
	if _, err := noLoraSvc.Invoke(context.Background(), []byte(`{"type":"asr","input":{"wav_path":"/tmp/a.wav"}}`)); !errors.Is(err, ErrLoRANotAvailable) {
		t.Fatalf("asr 缺 LoRA 应失败: %v", err)
	}
	// asr 请求无法携带 n-gram；options.ngram=true 直接拒绝。
	if _, err := svc.Invoke(context.Background(), []byte(`{"type":"asr","input":{"wav_path":"/tmp/a.wav"},"options":{"ngram":true}}`)); !errors.Is(err, ErrNgramNotApplicable) {
		t.Fatalf("asr 开启 ngram 应被拒绝: %v", err)
	}
	// asr 缺音频。
	if _, err := svc.Invoke(context.Background(), []byte(`{"type":"asr","input":{}}`)); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("asr 缺音频应报 InvalidRequest: %v", err)
	}
	// vocals_only：先 spleeter 再转写，转写请求不带任何 ngram 字段。
	before := len(backend.chatRequests)
	backend.transcribeCnt = 0
	resp, _, err = invokeMap(t, svc, `{"type":"asr","input":{"wav_path":"/tmp/song.wav"},"params":{"vocals_only":true}}`)
	if err != nil || !resp.OK {
		t.Fatalf("asr vocals_only 失败: %v / %+v", err, resp)
	}
	if len(backend.separateReqs) != 1 || backend.separateReqs[0].Stems != "vocals" || backend.separateReqs[0].WAVPath != "/tmp/song.wav" {
		t.Fatalf("asr 前置 spleeter 请求异常: %+v", backend.separateReqs)
	}
	if backend.transcribeReq.WAVPath != "/tmp/vocals.wav" || backend.transcribeReq.AudioBase64 != "" {
		t.Fatalf("asr 应转写人声文件: %+v", backend.transcribeReq)
	}
	if len(backend.chatRequests) != before {
		t.Fatalf("asr 流程不应调用任何文本生成/路由模型")
	}

	// spleeter 直接调用。
	backend.separateReqs = nil
	resp, decoded, err = invokeMap(t, svc, `{"type":"spleeter","input":{"wav_path":"/tmp/song.wav"},"params":{"output_dir":"/tmp/out","stems":"vocals"}}`)
	if err != nil || !resp.OK {
		t.Fatalf("spleeter 失败: %v / %+v", err, resp)
	}
	if strings.Join(resp.Route.Modules, ",") != "tool.spleeter" || resp.Route.LoRA != "" || resp.Route.Ngram {
		t.Fatalf("spleeter 路由异常: %+v", resp.Route)
	}
	if len(backend.separateReqs) != 1 || backend.separateReqs[0].OutputDir != "/tmp/out" || backend.separateReqs[0].Stems != "vocals" {
		t.Fatalf("spleeter 请求异常: %+v", backend.separateReqs)
	}
	if decoded["result"].(map[string]any)["vocals_path"] != "/tmp/vocals.wav" {
		t.Fatalf("spleeter 结果异常: %v", decoded["result"])
	}
	if _, err := svc.Invoke(context.Background(), []byte(`{"type":"spleeter","input":{"wav_path":"/tmp/a.wav"},"params":{"stems":"drums"}}`)); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("未知 stems 应报 InvalidRequest: %v", err)
	}
	if _, err := svc.Invoke(context.Background(), []byte(`{"type":"spleeter","input":{}}`)); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("spleeter 缺 wav_path 应报 InvalidRequest: %v", err)
	}
}

func TestInvokeAbstractLossyWindowTopK(t *testing.T) {
	backend := &fakeBackend{}
	svc := newTestService(t, backend, defaultTestLoras())
	raw := `{"type":"abstract","input":{"texts":["今天天气晴朗适合出门。AI 模型迎来架构升级。周末适合爬山。新的 AI 推理引擎性能提升。"]},"params":{"query":"AI 模型最近进展","top_k":2,"instruction":"整理重点","max_tokens":123}}`
	resp, decoded, err := invokeMap(t, svc, raw)
	if err != nil || !resp.OK {
		t.Fatalf("abstract 失败: %v / %+v", err, resp)
	}
	if strings.Join(resp.Route.Modules, ",") != "core,adapter.abstract,tool.ngram" || resp.Route.LoRA != "pr08v2-abstract-r16" || !resp.Route.Ngram {
		t.Fatalf("abstract 路由异常: %+v", resp.Route)
	}
	result := decoded["result"].(map[string]any)
	if result["strategy"] != "lossy_window_topk" || result["windows"].(float64) != 4 || result["selected"].(float64) != 2 || result["dropped"].(float64) != 2 {
		t.Fatalf("abstract 分窗/TopK 异常: %v", result)
	}
	if result["query_embedded"] != true || result["ngram_used"] != true || result["text"] != "生成摘要" {
		t.Fatalf("abstract 结果异常: %v", result)
	}
	selected := result["selected_windows"].([]any)
	if len(selected) != 2 || selected[0].(float64) != 2 || selected[1].(float64) != 4 {
		t.Fatalf("TopK 应选中 AI 相关的第 2、4 窗: %v", selected)
	}
	if len(backend.chatRequests) != 1 {
		t.Fatalf("abstract 应调用一次 Chat，实得 %d", len(backend.chatRequests))
	}
	chat := backend.chatRequests[0]
	if chat.LoRA != "pr08v2-abstract-r16" || !chat.Ngram || chat.MaxTokens != 123 || chat.Temperature != 0.2 {
		t.Fatalf("abstract Chat 参数异常: %+v", chat)
	}
	if len(chat.Messages) != 2 || chat.Messages[0].Role != "system" || !strings.Contains(chat.Messages[1].Content, "【窗口 2】") || !strings.Contains(chat.Messages[1].Content, "【窗口 4】") || strings.Contains(chat.Messages[1].Content, "【窗口 1】") || strings.Contains(chat.Messages[1].Content, "【窗口 3】") {
		t.Fatalf("abstract 送入 LLM 的窗口异常: %+v", chat.Messages)
	}
	if len(backend.embedTexts) != 5 {
		t.Fatalf("应嵌入 4 个窗口 + 1 个查询，实得 %d", len(backend.embedTexts))
	}

	// 显式关闭 ngram：Chat.Ngram=false，结果 NgramUsed=false。
	backend.chatRequests = nil
	_, decoded, err = invokeMap(t, svc, `{"type":"abstract","input":{"text":"AI 模型值得关注。其他内容。"},"params":{"query":"AI"},"options":{"ngram":false}}`)
	if err != nil {
		t.Fatalf("abstract ngram=false 失败: %v", err)
	}
	if len(backend.chatRequests) != 1 || backend.chatRequests[0].Ngram || decoded["result"].(map[string]any)["ngram_used"] != false {
		t.Fatalf("abstract 显式关闭 ngram 异常: %+v / %v", backend.chatRequests, decoded["result"])
	}

	// 生成失败回落为选中窗口拼接，且不宣称使用 ngram。
	backend.chatErr = errors.New("chat failed")
	resp, decoded, err = invokeMap(t, svc, raw)
	if err != nil || !resp.OK {
		t.Fatalf("abstract 生成失败应回落而非报错: %v / %+v", err, resp)
	}
	result = decoded["result"].(map[string]any)
	if result["fallback"] != true || result["ngram_used"] != false || result["text"] == "" {
		t.Fatalf("abstract 回落结果异常: %v", result)
	}

	if _, err := svc.Invoke(context.Background(), []byte(`{"type":"abstract","input":{}}`)); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("abstract 缺来源文本应报 InvalidRequest: %v", err)
	}
}

func TestAutoRegexTier(t *testing.T) {
	backend := &fakeBackend{}
	svc := newTestService(t, backend, defaultTestLoras())

	backend.chatReply = `{"type":"embed","confidence":0.88,"reason":"未命中正则但语义为向量化"}`
	resp, decoded, err := invokeMap(t, svc, `{"type":"auto","input":{"text":"人工智能"},"params":{"route_text":"把这段内容处理成可用的语义表示"}}`)
	if err != nil || !resp.OK {
		t.Fatalf("auto route_module 失败: %v / %+v", err, resp)
	}
	if resp.Type != "embed" || resp.RequestedType != TypeAuto || resp.Route.Tier != "route_module" || resp.Route.Confidence != 0.88 {
		t.Fatalf("auto route_module 信封异常: %+v", resp)
	}
	if resp.Route.Threshold != DefaultRouteConfidenceThreshold || resp.Route.MatchedRule != "" {
		t.Fatalf("auto route_module 阈值/规则异常: %+v", resp.Route)
	}
	if len(backend.chatRequests) != 1 {
		t.Fatalf("route Chat 次数 = %d, want 1", len(backend.chatRequests))
	}
	routeChat := backend.chatRequests[0]
	if routeChat.LoRA != "pr08v2-route-r16" || !routeChat.Ngram || routeChat.MaxTokens != 96 || routeChat.Temperature != 0 || routeChat.Thinking {
		t.Fatalf("route Chat 参数异常: %+v", routeChat)
	}
	if len(routeChat.Messages) != 2 || routeChat.Messages[0].Content != capabilityRouteSystemPrompt || !strings.Contains(routeChat.Messages[1].Content, "把这段内容处理成可用的语义表示") {
		t.Fatalf("route Chat 消息异常: %+v", routeChat.Messages)
	}
	result := decoded["result"].(map[string]any)
	if result["modality"] != "text" || decoded["type"] != "embed" {
		t.Fatalf("auto 路由后应执行 embed: %v", decoded)
	}

	// 一级正则命中：正确选择 embed 且不调用 route Chat。
	backend.chatRequests = nil
	resp, decoded, err = invokeMap(t, svc, `{"type":"auto","input":{"text":"人工智能"},"params":{"route_text":"把这段内容计算为向量"}}`)
	if err != nil || !resp.OK {
		t.Fatalf("auto regex 失败: %v / %+v", err, resp)
	}
	if resp.Type != "embed" || resp.Route.Tier != "regex" || resp.Route.Confidence != 0.99 || resp.Route.MatchedRule != "embed_zh_action" {
		t.Fatalf("auto regex 路由异常: %+v", resp.Route)
	}
	if len(backend.chatRequests) != 0 {
		t.Fatalf("正则命中不应调用 route Chat")
	}
	if !strings.Contains(decoded["route"].(map[string]any)["reason"].(string), "auto(regex)") {
		t.Fatalf("auto reason 应记录判定层级: %v", decoded["route"])
	}

	// params.route_text 优先于 input.text：input.text 含“总结”但 route_text 指人声提取。
	backend.separateReqs = nil
	resp, _, err = invokeMap(t, svc, `{"type":"auto","input":{"text":"请总结这段内容","wav_path":"/tmp/a.wav"},"params":{"route_text":"提取这段音频里的人声"}}`)
	if err != nil || !resp.OK || resp.Type != "spleeter" || resp.Route.MatchedRule != "spleeter_zh_extract" {
		t.Fatalf("route_text 应优先于 input.text: %+v / %v", resp, err)
	}

	// 缺少路由文本。
	_, _, err = invokeMap(t, svc, `{"type":"auto","input":{}}`)
	if !errors.Is(err, ErrAutoSignalMissing) {
		t.Fatalf("auto 缺文本应返回 ERR_AUTO_SIGNAL_MISSING: %v", err)
	}

	// auto 下 options.ngram=true 若最终为 embed 应在 plan 阶段被拒绝。
	if _, err := svc.Invoke(context.Background(), []byte(`{"type":"auto","input":{"text":"人工智能"},"params":{"route_text":"请向量化"},"options":{"ngram":true}}`)); !errors.Is(err, ErrNgramNotApplicable) {
		t.Fatalf("auto 解析为 embed 且 ngram=true 应拒绝: %v", err)
	}
}

func TestAutoRouteModuleErrors(t *testing.T) {
	baseLoras := defaultTestLoras()
	text := "帮我处理一下这段素材"

	cases := []struct {
		name     string
		backend  *fakeBackend
		loras    map[string]string
		options  string
		wantErr  error
		wantCode string
	}{
		{
			name:     "输出非 JSON",
			backend:  &fakeBackend{chatReply: "我觉得是摘要"},
			wantErr:  ErrRouteOutputInvalid,
			wantCode: ErrorCodeRouteOutputInvalid,
		},
		{
			name:     "置信度越界",
			backend:  &fakeBackend{chatReply: `{"type":"abstract","confidence":1.5,"reason":"x"}`},
			wantErr:  ErrRouteOutputInvalid,
			wantCode: ErrorCodeRouteOutputInvalid,
		},
		{
			name:     "unknown 能力",
			backend:  &fakeBackend{chatReply: `{"type":"unknown","confidence":0,"reason":"无法判断"}`},
			wantErr:  ErrRouteUnrecognized,
			wantCode: ErrorCodeRouteUnrecognized,
		},
		{
			name:     "非目标能力",
			backend:  &fakeBackend{chatReply: `{"type":"weather","confidence":0.9,"reason":"天气"}`},
			wantErr:  ErrRouteUnrecognized,
			wantCode: ErrorCodeRouteUnrecognized,
		},
		{
			name:     "低于阈值",
			backend:  &fakeBackend{chatReply: `{"type":"abstract","confidence":0.5,"reason":"可能摘要"}`},
			wantErr:  ErrRouteLowConfidence,
			wantCode: ErrorCodeRouteLowConfidence,
		},
		{
			name:     "后端失败",
			backend:  &fakeBackend{chatErr: errors.New("cpu backend down")},
			wantErr:  ErrRouteBackend,
			wantCode: ErrorCodeRouteBackend,
		},
		{
			name:     "缺少 route 适配器",
			backend:  &fakeBackend{chatReply: `{"type":"abstract","confidence":0.9,"reason":"摘要"}`},
			loras:    map[string]string{"asr": "a", "abstract": "b"},
			wantErr:  ErrLoRANotAvailable,
			wantCode: ErrorCodeLoRANotAvailable,
		},
		{
			name:     "auto 不接受显式 lora",
			backend:  &fakeBackend{chatReply: `{"type":"abstract","confidence":0.9,"reason":"摘要"}`},
			options:  `,"options":{"lora":"route"}`,
			wantErr:  ErrLoRANotAvailable,
			wantCode: ErrorCodeLoRANotAvailable,
		},
		{
			name:     "阈值非法",
			backend:  &fakeBackend{chatReply: `{"type":"abstract","confidence":0.9,"reason":"摘要"}`},
			options:  `,"options":{"route_threshold":1.2}`,
			wantErr:  ErrInvalidRequest,
			wantCode: ErrorCodeInvalidRequest,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			loras := tc.loras
			if loras == nil {
				loras = baseLoras
			}
			svc := newTestService(t, tc.backend, loras)
			raw := `{"type":"auto","input":{"texts":["第一句。第二句。"]},"params":{"route_text":"` + text + `"}` + tc.options + `}`
			resp, decoded, err := invokeMap(t, svc, raw)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			}
			if resp.OK || resp.Error == nil || resp.Error.Code != tc.wantCode {
				t.Fatalf("错误信封异常: %+v", resp)
			}
			if decoded["ok"] != false || decoded["error"].(map[string]any)["code"] != tc.wantCode {
				t.Fatalf("JSON 错误信封异常: %v", decoded)
			}
			if resp.RequestedType != TypeAuto || resp.Type != "auto" {
				t.Fatalf("auto 错误响应应保留 requested_type/type=auto: %+v", resp)
			}
			if tc.wantErr == ErrRouteLowConfidence {
				if resp.Route.Tier != "route_module" || resp.Route.Threshold != 0.70 || resp.Route.Confidence != 0.5 {
					t.Fatalf("低置信度路由元信息异常: %+v", resp.Route)
				}
				if !strings.Contains(decoded["error"].(map[string]any)["details"].(map[string]any)["reason"].(string), "可能摘要") {
					t.Fatalf("低置信度错误应带 reason: %v", decoded["error"])
				}
			}
		})
	}

	// 自定义阈值：0.5 置信度在 0.4 阈值下应通过，并返回 route_module。
	backend := &fakeBackend{chatReply: `{"type":"abstract","confidence":0.5,"reason":"摘要"}`}
	svc := newTestService(t, backend, baseLoras)
	resp, _, err := invokeMap(t, svc, `{"type":"auto","input":{"texts":["第一句。第二句。"]},"params":{"route_text":"`+text+`"},"options":{"route_threshold":0.4}}`)
	if err != nil || !resp.OK || resp.Type != "abstract" || resp.Route.Tier != "route_module" || resp.Route.Threshold != 0.4 {
		t.Fatalf("自定义阈值路由失败: %+v / %v", resp, err)
	}
	if len(backend.chatRequests) != 2 {
		t.Fatalf("route + abstract 应各调用一次 Chat，实得 %d", len(backend.chatRequests))
	}
	if backend.chatRequests[0].LoRA != "pr08v2-route-r16" || backend.chatRequests[1].LoRA != "pr08v2-abstract-r16" {
		t.Fatalf("route/abstract Chat LoRA 异常: %+v", backend.chatRequests)
	}
}

func TestAutoRouteModuleToSpleeterAndASR(t *testing.T) {
	// auto 解析为 spleeter：无需文本生成，只需要 route 模块一次 Chat。
	backend := &fakeBackend{chatReply: `{"type":"spleeter","confidence":0.93,"reason":"伴奏分离"}`}
	svc := newTestService(t, backend, defaultTestLoras())
	resp, _, err := invokeMap(t, svc, `{"type":"auto","input":{"wav_path":"/tmp/a.wav"},"params":{"route_text":"处理一下这个音频轨道"}}`)
	if err != nil || !resp.OK || resp.Type != "spleeter" || resp.Route.Tier != "route_module" {
		t.Fatalf("auto→spleeter 失败: %+v / %v", resp, err)
	}
	if strings.Join(resp.Route.Modules, ",") != "tool.spleeter" || len(backend.chatRequests) != 1 {
		t.Fatalf("auto→spleeter 路由异常: %+v chats=%d", resp.Route, len(backend.chatRequests))
	}

	// auto 解析为 asr：options.ngram 未传 => route Chat 默认启用 ngram，asr 自身不启用。
	backend = &fakeBackend{chatReply: `{"type":"asr","confidence":0.91,"reason":"音频转文字"}`}
	svc = newTestService(t, backend, defaultTestLoras())
	resp, _, err = invokeMap(t, svc, `{"type":"auto","input":{"audio_base64":"QUJD"},"params":{"route_text":"处理一下这段素材"}}`)
	if err != nil || !resp.OK || resp.Type != "asr" {
		t.Fatalf("auto→asr 失败: %+v / %v", resp, err)
	}
	if resp.Route.Ngram || len(backend.chatRequests) != 1 || !backend.chatRequests[0].Ngram {
		t.Fatalf("auto→asr 的 route 可用 ngram 但最终能力不得启用: %+v chats=%+v", resp.Route, backend.chatRequests)
	}
	if backend.transcribeReq.LoRA != "pr08v2-asr-r16" {
		t.Fatalf("asr 应挂载 asr LoRA: %+v", backend.transcribeReq)
	}
}

func TestInvokeReverseCapability(t *testing.T) {
	backend := &fakeBackend{}
	svc := newTestService(t, backend, defaultTestLoras())
	on := true

	// 1. 显式 type=reverse + 文本分窗：全窗口嵌入并走统一 Chat 前缀注入；n-gram 恒关闭。
	resp, decoded, err := invokeMap(t, svc,
		`{"type":"reverse","input":{"text":"郑州社区食堂推出助餐服务。老年人可以就近用餐。"}}`)
	if err != nil || !resp.OK || resp.Type != "reverse" || resp.Route.Tier != "explicit" {
		t.Fatalf("reverse text 失败: %+v / %v", resp, err)
	}
	if strings.Join(resp.Route.Modules, ",") != "core,adapter.abstract,adapter.reverse" ||
		resp.Route.LoRA != "pr08v2-abstract-r16" || resp.Route.Ngram {
		t.Fatalf("reverse 文本路由异常: %+v", resp.Route)
	}
	if len(backend.chatRequests) != 1 || backend.chatRequests[0].Reverse == nil ||
		backend.chatRequests[0].Ngram || backend.chatRequests[0].Reverse.Count < 1 ||
		len(backend.chatRequests[0].Reverse.Vectors)%backend.chatRequests[0].Reverse.Count != 0 {
		t.Fatalf("reverse Chat 请求异常: %+v", backend.chatRequests)
	}
	result := decoded["result"].(map[string]any)
	if result["impression"] == "" || result["modality"] != "text" || result["ngram_used"] != false ||
		result["soft_tokens"].(float64) <= 0 || result["vector_count"].(float64) < 1 {
		t.Fatalf("reverse 文本结果异常: %v", result)
	}

	// 2. 显式 embedding 输入（image 模态）：不应再调用 EmbedVision，但走维数校验并注入。
	backend = &fakeBackend{}
	svc = newTestService(t, backend, defaultTestLoras())
	resp, decoded, err = invokeMap(t, svc,
		`{"type":"reverse","input":{"embeddings":[[0.1,0.2,0.3],[0.4,0.5,0.6]]},"params":{"modality":"image"}}`)
	if err != nil || !resp.OK {
		t.Fatalf("reverse embeddings 失败: %+v / %v", resp, err)
	}
	if len(backend.chatRequests) != 1 || backend.chatRequests[0].Reverse == nil ||
		backend.chatRequests[0].Reverse.Count != 2 || backend.chatRequests[0].Reverse.Modality != "image" {
		t.Fatalf("reverse embeddings 前缀请求异常: %+v", backend.chatRequests)
	}
	if len(backend.imagePrepared) != 0 {
		t.Fatalf("显式 embeddings 不应触发图片预处理: %d", len(backend.imagePrepared))
	}
	result = decoded["result"].(map[string]any)
	if result["aligner_applied"] != true || result["soft_tokens"].(float64) != 16 {
		t.Fatalf("reverse embeddings 结果异常: %v", result)
	}

	// 3. 图片输入：先引擎预处理（768 上限）再视觉嵌入，再 reverse 前缀生成。
	backend = &fakeBackend{resizePrepared: true, visionVec: []float64{0.6, 0.8, 0.1}}
	svc = newTestService(t, backend, defaultTestLoras())
	resp, _, err = invokeMap(t, svc,
		`{"type":"reverse","input":{"image_base64":"aGVsbG8=","image_mime":"image/png"}}`)
	if err != nil || !resp.OK || resp.Type != "reverse" {
		t.Fatalf("reverse image 失败: %+v / %v", resp, err)
	}
	if strings.Join(resp.Route.Modules, ",") != "core,vision,adapter.abstract,adapter.reverse" ||
		len(resp.Route.Preprocess) != 1 || resp.Route.Preprocess[0] != PreprocessImageMaxEdgeTag {
		t.Fatalf("reverse 图片路由异常: %+v", resp.Route)
	}
	if len(backend.imagePrepared) != 1 || len(backend.chatRequests) != 1 ||
		backend.chatRequests[0].Reverse == nil || backend.chatRequests[0].Reverse.Modality != "image" {
		t.Fatalf("reverse 图片链路异常: prepared=%d chats=%+v", len(backend.imagePrepared), backend.chatRequests)
	}

	// 4. reverse 拒绝 options.ngram=true 与 options.lora=none / 跨能力。
	if _, err := svc.Plan(InvokeRequest{Type: TypeReverse, Options: Options{Ngram: &on}}); !errors.Is(err, ErrNgramNotApplicable) {
		t.Fatalf("reverse 开启 ngram 应返回 ERR_NGRAM_NOT_APPLICABLE: %v", err)
	}
	if _, err := svc.Plan(InvokeRequest{Type: TypeReverse, Options: Options{LoRA: "none"}}); !errors.Is(err, ErrLoRANotAvailable) {
		t.Fatalf("reverse 不允许 lora=none: %v", err)
	}
	if _, err := svc.Plan(InvokeRequest{Type: TypeReverse, Options: Options{LoRA: "asr"}}); !errors.Is(err, ErrLoRANotAvailable) {
		t.Fatalf("reverse 不允许跨能力 LoRA: %v", err)
	}

	// 5. 输入来源互斥 / 缺失返回统一错误信封。
	_, decoded, err = invokeMap(t, svc, `{"type":"reverse","input":{"text":"x","embeddings":[[0.1,0.2]]}}`)
	if !errors.Is(err, ErrInvalidRequest) || decoded["error"].(map[string]any)["code"] != ErrorCodeInvalidRequest {
		t.Fatalf("reverse 互斥输入应返回 ERR_INVALID_REQUEST: %v / %v", err, decoded)
	}
	_, decoded, err = invokeMap(t, svc, `{"type":"reverse","input":{"embeddings":[[0.1,0.2],[0.3]]}}`)
	if !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("reverse 维数不一致应返回 ERR_INVALID_REQUEST: %v / %v", err, decoded)
	}

	// 6. auto 一级正则可将反向理解请求路由到 reverse，且最终 Ngram=false。
	backend = &fakeBackend{}
	svc = newTestService(t, backend, defaultTestLoras())
	resp, _, err = invokeMap(t, svc,
		`{"type":"auto","input":{"embedding":[0.1,0.2,0.3]},"params":{"route_text":"根据这段嵌入向量生成整体印象"}}`)
	if err != nil || !resp.OK || resp.Type != "reverse" || resp.Route.Tier != "regex" ||
		resp.Route.MatchedRule != "reverse_zh" || resp.Route.Ngram {
		t.Fatalf("auto→reverse 正则路由失败: %+v / %v", resp, err)
	}
	if len(backend.chatRequests) != 1 || backend.chatRequests[0].Reverse == nil || backend.chatRequests[0].Ngram {
		t.Fatalf("auto→reverse Chat 异常: %+v", backend.chatRequests)
	}
}
