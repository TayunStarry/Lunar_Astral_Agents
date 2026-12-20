package runtime

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
	"unicode"
)

// TestPriorAllCapabilitiesIntegration 真实模型联测：用默认 models.yaml 的先验路由
// 工具绑定依次验证 PR08v2 五类能力（asr / embed / abstract / spleeter / reverse）、
// auto 三级路由与非目标能力边界，另验证 text_embedding / audio_transcriber 角色已接通。
// 需设置 HT_PRIOR_INTEGRATION=1；可选环境变量：
//
//	HT_PRIOR_AUDIO   转写用 WAV
//	HT_PRIOR_IMAGE   嵌入用图片
//	HT_PRIOR_SONG    人声分离用音频
//	HT_PRIOR_EVIDENCE 结果 JSON 输出路径
func TestPriorAllCapabilitiesIntegration(t *testing.T) {
	if os.Getenv("HT_PRIOR_INTEGRATION") != "1" {
		t.Skip("未设置 HT_PRIOR_INTEGRATION=1")
	}
	root := repoRoot(t)
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	// 原生依赖与新构建 DLL 放在同一输出目录；PATH 只在本测试进程内追加。
	for _, dir := range []string{
		filepath.Join(root, "subsystem/lunar_build/out/next"),
		filepath.Join(root, "subsystem/lunar_build/out/kernel/bin"),
		filepath.Join(root, "local_data/engine"),
	} {
		_ = os.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	}
	if err := Init(envOr("HT_PRIOR_MODELS_YAML", filepath.Join(root, "local_data/config/models.yaml")),
		filepath.Join(root, "local_data/engine/selenode_runtime.dll")); err != nil {
		t.Fatalf("引擎初始化失败: %v", err)
	}
	defer Shutdown()

	if !PriorEnabled() {
		t.Fatal("默认 models.yaml 未启用先验路由工具（PriorEnabled=false）")
	}
	audioPath := envOr("HT_PRIOR_AUDIO", filepath.Join(root, "environment/test/tests/selenode/tts_samples/clone_verify.wav"))
	imagePath := envOr("HT_PRIOR_IMAGE", filepath.Join(root, "local_data/multimedia/generated/20261018_022645.png"))
	songPath := envOr("HT_PRIOR_SONG", filepath.Join(root, "local_data/multimedia/generated/星月守望/星月守望.wav"))
	audioB64, err := fileB64(audioPath)
	if err != nil {
		t.Fatalf("读取音频失败: %v", err)
	}
	imageB64, err := fileB64(imagePath)
	if err != nil {
		t.Fatalf("读取图片失败: %v", err)
	}
	if _, err := os.Stat(songPath); err != nil {
		t.Fatalf("人声分离测试音频缺失: %v", err)
	}

	evidence := map[string]any{}
	var failures []string
	record := func(name string, fn func() (any, error)) {
		start := time.Now()
		res, callErr := fn()
		entry := map[string]any{"elapsed_ms": time.Since(start).Milliseconds()}
		if callErr != nil {
			entry["error"] = callErr.Error()
			evidence[name] = entry
			failures = append(failures, name+": "+callErr.Error())
			t.Errorf("%s 失败: %v", name, callErr)
			return
		}
		entry["result"] = res
		evidence[name] = entry
	}
	invoke := func(payload string) (map[string]any, error) {
		raw, err := PriorInvoke(t.Context(), payload)
		if err != nil {
			return nil, err
		}
		var out map[string]any
		if err := json.Unmarshal([]byte(raw), &out); err != nil {
			return nil, fmt.Errorf("响应不是合法 JSON: %w; raw=%s", err, raw)
		}
		if out["ok"] != true {
			return nil, fmt.Errorf("调用失败: %s", raw)
		}
		return out, nil
	}
	expectError := func(payload, wantCode string) (any, error) {
		raw, err := PriorInvoke(t.Context(), payload)
		if err != nil {
			return nil, fmt.Errorf("业务错误应以 JSON 信封返回而不是调用错误: %v; raw=%s", err, raw)
		}
		var out map[string]any
		if err := json.Unmarshal([]byte(raw), &out); err != nil {
			return nil, fmt.Errorf("错误响应不是合法 JSON: %w; raw=%s", err, raw)
		}
		if out["ok"] != false {
			return nil, fmt.Errorf("期望 ok=false，实得: %s", raw)
		}
		errObj, _ := out["error"].(map[string]any)
		code, _ := errObj["code"].(string)
		if code != wantCode {
			return nil, fmt.Errorf("错误码=%q, want %s; raw=%s", code, wantCode, raw)
		}
		return map[string]any{"code": code, "envelope": out}, nil
	}
	routeObj := func(out map[string]any) map[string]any {
		r, _ := out["route"].(map[string]any)
		return r
	}
	hasModule := func(route map[string]any, want string) bool {
		mods, _ := route["modules"].([]any)
		for _, m := range mods {
			if m == want {
				return true
			}
		}
		return false
	}

	record("text_embed", func() (any, error) {
		out, err := invoke(`{"type":"embed","input":{"text":"南京的秋天很适合散步"}}`)
		if err != nil {
			return nil, err
		}
		res := out["result"].(map[string]any)
		emb, _ := res["embedding"].([]any)
		if len(emb) != 1024 || res["modality"] != "text" {
			return nil, fmt.Errorf("text embed 结果异常: modality=%v dim=%d", res["modality"], len(emb))
		}
		route := routeObj(out)
		if route["ngram"] != false || route["lora"] != nil || !hasModule(route, "core") || hasModule(route, "vision") {
			return nil, fmt.Errorf("text embed 路由异常: %v", route)
		}
		return map[string]any{"dim": len(emb), "route": route}, nil
	})

	record("image_embed", func() (any, error) {
		payload, _ := json.Marshal(map[string]any{
			"type":  "embed",
			"input": map[string]any{"image_base64": imageB64, "image_mime": "image/png"},
		})
		out, err := invoke(string(payload))
		if err != nil {
			return nil, err
		}
		res := out["result"].(map[string]any)
		emb, _ := res["embedding"].([]any)
		if len(emb) != 1024 || res["modality"] != "image" {
			return nil, fmt.Errorf("image embed 结果异常: modality=%v dim=%d", res["modality"], len(emb))
		}
		route := routeObj(out)
		if route["ngram"] != false || route["lora"] != nil || !hasModule(route, "core") || !hasModule(route, "vision") {
			return nil, fmt.Errorf("image embed 路由异常: %v", route)
		}
		pre, _ := route["preprocess"].([]any)
		if len(pre) == 0 || pre[0] != "image_max_edge=768" {
			return nil, fmt.Errorf("image embed 缺少 768 预处理契约: %v", route)
		}
		if _, ok := res["image_preprocess"].(map[string]any); !ok {
			return nil, fmt.Errorf("image embed 缺少 image_preprocess 观测信息: %v", res)
		}
		return map[string]any{"dim": len(emb), "route": route, "image_preprocess": res["image_preprocess"]}, nil
	})

	record("asr", func() (any, error) {
		payload, _ := json.Marshal(map[string]any{
			"type":   "asr",
			"input":  map[string]any{"audio_base64": audioB64, "audio_format": "wav"},
			"params": map[string]any{"language": "zh"},
		})
		out, err := invoke(string(payload))
		if err != nil {
			return nil, err
		}
		res := out["result"].(map[string]any)
		text, _ := res["text"].(string)
		text = strings.TrimSpace(text)
		if text == "" {
			return nil, fmt.Errorf("asr 返回空文本")
		}
		route := routeObj(out)
		if route["ngram"] != false || !hasModule(route, "audio") || !hasModule(route, "adapter.asr") || route["lora"] == nil {
			return nil, fmt.Errorf("asr 路由异常: %v", route)
		}
		return map[string]any{"text": text, "route": route}, nil
	})

	record("spleeter", func() (any, error) {
		outDir := t.TempDir()
		payload, _ := json.Marshal(map[string]any{
			"type":   "spleeter",
			"input":  map[string]any{"wav_path": songPath},
			"params": map[string]any{"output_dir": outDir},
		})
		out, err := invoke(string(payload))
		if err != nil {
			return nil, err
		}
		res := out["result"].(map[string]any)
		path, _ := res["vocals_path"].(string)
		st, statErr := os.Stat(path)
		if statErr != nil || st.Size() <= 44 {
			return nil, fmt.Errorf("vocals_path 无效: %q err=%v", path, statErr)
		}
		route := routeObj(out)
		if route["ngram"] != false || route["lora"] != nil || !hasModule(route, "tool.spleeter") {
			return nil, fmt.Errorf("spleeter 路由异常: %v", route)
		}
		return map[string]any{"vocals_path": path, "bytes": st.Size(), "route": route}, nil
	})

	abstractTexts := []string{
		"南京今天多云转晴，最高气温二十二度，适合户外散步。",
		"地铁一号线运行正常，首班车六点发车。",
		"周末景区人流量较大，建议错峰出行。",
		"玄武湖周末有花展，门票免费。",
	}
	record("abstract", func() (any, error) {
		payload, _ := json.Marshal(map[string]any{
			"type":  "abstract",
			"input": map[string]any{"texts": abstractTexts},
			"params": map[string]any{
				"query":       "南京周末天气与出行",
				"instruction": "整理南京周末出行建议",
				"top_k":       2,
				"max_tokens":  64,
			},
		})
		out, err := invoke(string(payload))
		if err != nil {
			return nil, err
		}
		res := out["result"].(map[string]any)
		text, _ := res["text"].(string)
		if strings.TrimSpace(text) == "" {
			return nil, fmt.Errorf("abstract 返回空结果: %v", res)
		}
		if res["strategy"] != "lossy_window_topk" {
			return nil, fmt.Errorf("abstract 策略异常: %v", res["strategy"])
		}
		if res["windows"].(float64) < 4 || res["selected"].(float64) != 2 {
			return nil, fmt.Errorf("abstract 分窗/TopK 异常: %v", res)
		}
		if res["query_embedded"] != true {
			return nil, fmt.Errorf("abstract 应完成查询嵌入: %v", res)
		}
		route := routeObj(out)
		if route["ngram"] != true || route["lora"] == nil || !hasModule(route, "adapter.abstract") || !hasModule(route, "tool.ngram") {
			return nil, fmt.Errorf("abstract 路由异常: %v", route)
		}
		return map[string]any{"result": res, "route": route}, nil
	})

	record("auto_regex_abstract", func() (any, error) {
		payload, _ := json.Marshal(map[string]any{
			"type":  "auto",
			"input": map[string]any{"texts": abstractTexts},
			"params": map[string]any{
				"route_text": "帮我总结这篇长文",
				"query":      "南京周末天气与出行",
				"top_k":      2,
				"max_tokens": 64,
			},
		})
		out, err := invoke(string(payload))
		if err != nil {
			return nil, err
		}
		if out["type"] != "abstract" || out["requested_type"] != "auto" {
			return nil, fmt.Errorf("auto_regex 类型解析异常: %v / %v", out["type"], out["requested_type"])
		}
		route := routeObj(out)
		if route["tier"] != "regex" || route["matched_rule"] != "abstract_zh" || route["confidence"] != 0.99 || route["ngram"] != true {
			return nil, fmt.Errorf("auto_regex 路由元信息异常: %v", route)
		}
		return map[string]any{"type": out["type"], "route": route}, nil
	})

	record("auto_route_module", func() (any, error) {
		payload, _ := json.Marshal(map[string]any{
			"type":  "auto",
			"input": map[string]any{"texts": abstractTexts},
			"params": map[string]any{
				// 不命中内置正则、但属于 abstract 能力的自然请求：验证二级 route 模块。
				// 天气/常规搜索等非目标意图必须由宿主独立处理，不进入本工具模型。
				"route_text": "给这段长文本写个精炼的概述",
				"query":      "整理核心信息",
				"top_k":      2,
				"max_tokens": 64,
			},
		})
		out, err := invoke(string(payload))
		if err != nil {
			return nil, err
		}
		typ, _ := out["type"].(string)
		switch typ {
		case "asr", "embed", "abstract", "spleeter", "reverse":
		default:
			return nil, fmt.Errorf("route 模块返回了非目标类型: %q", typ)
		}
		route := routeObj(out)
		if route["tier"] != "route_module" || route["threshold"] == nil || route["confidence"] == nil {
			return nil, fmt.Errorf("auto_route_module 路由元信息异常: %v", route)
		}
		return map[string]any{"type": typ, "route": route}, nil
	})

	record("reverse_text", func() (any, error) {
		longText := strings.Join(abstractTexts, "") + "南京博物院周末举办特展，吸引不少市民前往参观。"
		payload, _ := json.Marshal(map[string]any{
			"type":   "reverse",
			"input":  map[string]any{"text": longText},
			"params": map[string]any{"max_tokens": 64},
		})
		out, err := invoke(string(payload))
		if err != nil {
			return nil, err
		}
		res := out["result"].(map[string]any)
		imp, _ := res["impression"].(string)
		if strings.TrimSpace(imp) == "" {
			return nil, fmt.Errorf("reverse_text 返回空印象: %v", res)
		}
		route := routeObj(out)
		if route["ngram"] != false || route["lora"] == nil || !hasModule(route, "adapter.reverse") || !hasModule(route, "adapter.abstract") {
			return nil, fmt.Errorf("reverse_text 路由异常: %v", route)
		}
		if res["ngram_used"] != false || res["soft_tokens"].(float64) <= 0 || res["vector_count"].(float64) < 1 {
			return nil, fmt.Errorf("reverse_text 结果元数据异常: %v", res)
		}
		return map[string]any{"impression": imp, "result": res, "route": route}, nil
	})

	record("reverse_image", func() (any, error) {
		payload, _ := json.Marshal(map[string]any{
			"type":   "reverse",
			"input":  map[string]any{"image_base64": imageB64, "image_mime": "image/png"},
			"params": map[string]any{"max_tokens": 64},
		})
		out, err := invoke(string(payload))
		if err != nil {
			return nil, err
		}
		res := out["result"].(map[string]any)
		imp, _ := res["impression"].(string)
		if strings.TrimSpace(imp) == "" {
			return nil, fmt.Errorf("reverse_image 返回空印象: %v", res)
		}
		route := routeObj(out)
		if route["ngram"] != false || !hasModule(route, "vision") || !hasModule(route, "adapter.reverse") {
			return nil, fmt.Errorf("reverse_image 路由异常: %v", route)
		}
		pre, _ := route["preprocess"].([]any)
		if len(pre) == 0 || pre[0] != "image_max_edge=768" || res["modality"] != "image" || res["aligner_applied"] != true {
			return nil, fmt.Errorf("reverse_image 预处理/对齐器元数据异常: route=%v res=%v", route, res)
		}
		return map[string]any{"impression": imp, "result": res, "route": route}, nil
	})

	record("reverse_explicit_embedding", func() (any, error) {
		embOut, err := invoke(`{"type":"embed","input":{"text":"郑州社区食堂推出助餐服务，方便老年人就近用餐。"}}`)
		if err != nil {
			return nil, err
		}
		emb := embOut["result"].(map[string]any)["embedding"]
		payload, _ := json.Marshal(map[string]any{
			"type":   "reverse",
			"input":  map[string]any{"embedding": emb},
			"params": map[string]any{"max_tokens": 64},
		})
		out, err := invoke(string(payload))
		if err != nil {
			return nil, err
		}
		res := out["result"].(map[string]any)
		imp, _ := res["impression"].(string)
		if strings.TrimSpace(imp) == "" || res["aligner_applied"] != false || res["vector_count"].(float64) != 1 {
			return nil, fmt.Errorf("reverse_explicit_embedding 结果异常: %v", res)
		}
		route := routeObj(out)
		if route["ngram"] != false || hasModule(route, "vision") || !hasModule(route, "adapter.reverse") {
			return nil, fmt.Errorf("reverse_explicit_embedding 路由异常: %v", route)
		}
		return map[string]any{"impression": imp, "result": res, "route": route}, nil
	})

	record("reverse_ngram_isolation", func() (any, error) {
		return expectError(`{"type":"reverse","input":{"text":"测试文本。"},"options":{"ngram":true}}`, "ERR_NGRAM_NOT_APPLICABLE")
	})

	record("asr_ngram_isolation", func() (any, error) {
		payload := `{"type":"asr","input":{"audio_base64":"` + audioB64 + `","audio_format":"wav"},"options":{"ngram":true}}`
		return expectError(payload, "ERR_NGRAM_NOT_APPLICABLE")
	})

	record("embed_modality_ambiguous", func() (any, error) {
		payload, _ := json.Marshal(map[string]any{
			"type":  "embed",
			"input": map[string]any{"text": "x", "image_base64": imageB64, "image_mime": "image/png"},
		})
		return expectError(string(payload), "ERR_MODALITY_AMBIGUOUS")
	})

	record("auto_signal_missing", func() (any, error) {
		return expectError(`{"type":"auto","input":{}}`, "ERR_AUTO_SIGNAL_MISSING")
	})

	record("non_target_capabilities_rejected", func() (any, error) {
		var rejected []string
		for _, typ := range []string{"weather", "search", "route_match", "long_doc_summarize", "short_reply", "watch_impression", "vision_chat"} {
			payload := `{"type":"` + typ + `","input":{"text":"南京今天天气怎么样"}}`
			res, err := expectError(payload, "ERR_UNSUPPORTED_TYPE")
			if err != nil {
				return nil, fmt.Errorf("type=%s: %w", typ, err)
			}
			rejected = append(rejected, typ)
			_ = res
		}
		if _, err := expectError(`{"task":"text_embed","input":{"text":"x"}}`, "ERR_INVALID_REQUEST"); err != nil {
			return nil, fmt.Errorf("旧 task 字段应被拒绝: %w", err)
		}
		return map[string]any{"rejected_types": rejected, "legacy_task_rejected": true}, nil
	})

	// 默认角色绑定：嵌入与转写统一由 priori_routing 工具角色承接。
	record("role_bindings", func() (any, error) {
		vec, err := Embedding("", "角色绑定嵌入检查")
		if err != nil {
			return nil, err
		}
		parts, _ := os.ReadFile(audioPath)
		text, err := Transcribe("", base64.StdEncoding.EncodeToString(parts), "wav")
		if err != nil {
			return nil, err
		}
		if len(vec) != 1024 || strings.TrimSpace(text) == "" {
			return nil, fmt.Errorf("角色绑定结果异常: dim=%d text=%q", len(vec), text)
		}
		return map[string]any{"embed_dim": len(vec), "asr_text": text}, nil
	})

	if out := os.Getenv("HT_PRIOR_EVIDENCE"); out != "" {
		raw, _ := json.MarshalIndent(evidence, "", "  ")
		_ = os.MkdirAll(filepath.Dir(out), 0o755)
		if err := os.WriteFile(out, raw, 0o644); err != nil {
			t.Fatalf("写入联测证据失败: %v", err)
		}
	}
	if len(failures) > 0 {
		t.Fatalf("联测存在失败项: %v", failures)
	}
	t.Logf("prior integration evidence: %v", evidence)
}

// TestPriorASRManifestIntegration 可选：用原生 CPU 工具模型跑清单 evaluated split，
// 统计内容级 CER / exact 以验证量化后实际表现（与 HF 训练评估对照）。
func TestPriorASRManifestIntegration(t *testing.T) {
	manifest := os.Getenv("HT_PRIOR_ASR_MANIFEST")
	if os.Getenv("HT_PRIOR_INTEGRATION") != "1" || manifest == "" {
		t.Skip("未设置 HT_PRIOR_INTEGRATION=1 或 HT_PRIOR_ASR_MANIFEST")
	}
	root := repoRoot(t)
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{
		filepath.Join(root, "subsystem/lunar_build/out/next"),
		filepath.Join(root, "subsystem/lunar_build/out/kernel/bin"),
		filepath.Join(root, "local_data/engine"),
	} {
		_ = os.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	}
	if err := Init(envOr("HT_PRIOR_MODELS_YAML", filepath.Join(root, "local_data/config/models.yaml")),
		filepath.Join(root, "local_data/engine/selenode_runtime.dll")); err != nil {
		t.Fatalf("引擎初始化失败: %v", err)
	}
	defer Shutdown()

	type row struct {
		ID     string `json:"id"`
		Split  string `json:"split"`
		Lang   string `json:"lang"`
		Text   string `json:"text"`
		WAV16K string `json:"wav16k"`
	}
	f, err := os.Open(manifest)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var rows []row
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		if strings.TrimSpace(sc.Text()) == "" {
			continue
		}
		var r row
		if err := json.Unmarshal(sc.Bytes(), &r); err != nil {
			t.Fatal(err)
		}
		if r.Split != "train" {
			rows = append(rows, r)
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].ID < rows[j].ID })
	limit := 0
	_, _ = fmt.Sscanf(os.Getenv("HT_PRIOR_ASR_LIMIT"), "%d", &limit)
	if limit > 0 && limit < len(rows) {
		rows = rows[:limit]
	}
	type agg struct {
		Samples int     `json:"samples"`
		Exact   int     `json:"exact"`
		Edit    int     `json:"edit"`
		Ref     int     `json:"ref"`
		CER     float64 `json:"cer"`
	}
	byLang := map[string]*agg{}
	preds := make([]map[string]any, 0, len(rows))
	start := time.Now()
	for _, r := range rows {
		raw, err := os.ReadFile(r.WAV16K)
		if err != nil {
			t.Fatalf("读取 %s 失败: %v", r.WAV16K, err)
		}
		text, err := Transcribe("", base64.StdEncoding.EncodeToString(raw), "wav")
		if err != nil {
			t.Fatalf("转写 %s 失败: %v", r.ID, err)
		}
		ref := normalizeASRText(r.Text)
		pred := normalizeASRText(text)
		lang := r.Lang
		if lang == "" {
			lang = "zh"
		}
		a := byLang[lang]
		if a == nil {
			a = &agg{}
			byLang[lang] = a
		}
		ed := editDistanceRunes([]rune(ref), []rune(pred))
		a.Samples++
		a.Edit += ed
		a.Ref += max(len([]rune(ref)), 1)
		if ref == pred {
			a.Exact++
		}
		preds = append(preds, map[string]any{"id": r.ID, "lang": lang, "ref": r.Text, "pred": text, "edit": ed})
	}
	for _, a := range byLang {
		a.CER = float64(a.Edit) / float64(max(a.Ref, 1))
	}
	total := &agg{}
	for _, a := range byLang {
		total.Samples += a.Samples
		total.Exact += a.Exact
		total.Edit += a.Edit
		total.Ref += a.Ref
	}
	total.CER = float64(total.Edit) / float64(max(total.Ref, 1))
	summary := map[string]any{"samples": total.Samples, "exact": total.Exact, "cer": total.CER,
		"by_lang": byLang, "elapsed_ms": time.Since(start).Milliseconds(), "predictions": preds}
	raw, _ := json.MarshalIndent(summary, "", "  ")
	if out := os.Getenv("HT_PRIOR_ASR_EVIDENCE"); out != "" {
		_ = os.MkdirAll(filepath.Dir(out), 0o755)
		if err := os.WriteFile(out, raw, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	langLine := map[string]float64{}
	for k, v := range byLang {
		langLine[k] = v.CER
	}
	t.Logf("native ASR samples=%d exact=%d/%d cer=%.4f by_lang=%v elapsed=%.1fs",
		total.Samples, total.Exact, total.Samples, total.CER, langLine, time.Since(start).Seconds())
}

func envOr(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func fileB64(path string) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(raw), nil
}

func normalizeASRText(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func editDistanceRunes(a, b []rune) int {
	if len(a) == 0 {
		return len(b)
	}
	prev := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur := make([]int, len(b)+1)
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev = cur
	}
	return prev[len(b)]
}
