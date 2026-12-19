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
// 工具绑定依次验证 8 项能力，另验证 text_embedding / audio_transcriber 角色已接通。
// 需设置 HT_PRIOR_INTEGRATION=1；可选环境变量：
//
//	HT_PRIOR_AUDIO   转写用 WAV
//	HT_PRIOR_IMAGE   视觉能力用图片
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
	audioPath := envOr("HT_PRIOR_AUDIO", filepath.Join(root, ".scratch/tests/selenode/tts_samples/clone_verify.wav"))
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
		return out, nil
	}

	record("text_embed", func() (any, error) {
		out, err := invoke(`{"task":"text_embed","input":{"text":"南京的秋天很适合散步"}}`)
		if err != nil {
			return nil, err
		}
		res := out["result"].(map[string]any)
		emb, _ := res["embedding"].([]any)
		if len(emb) != 1024 {
			return nil, fmt.Errorf("text_embed 维度=%d, want 1024", len(emb))
		}
		return map[string]any{"dim": len(emb)}, nil
	})

	record("vision_embed", func() (any, error) {
		payload, _ := json.Marshal(map[string]any{
			"task":  "vision_embed",
			"input": map[string]any{"image_base64": imageB64, "image_mime": "image/png", "prompt": "描述这张图片"},
		})
		out, err := invoke(string(payload))
		if err != nil {
			return nil, err
		}
		res := out["result"].(map[string]any)
		emb, _ := res["embedding"].([]any)
		if len(emb) != 1024 {
			return nil, fmt.Errorf("vision_embed 维度=%d, want 1024", len(emb))
		}
		return map[string]any{"dim": len(emb)}, nil
	})

	record("asr_transcribe", func() (any, error) {
		payload, _ := json.Marshal(map[string]any{
			"task":   "asr_transcribe",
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
			return nil, fmt.Errorf("asr_transcribe 返回空文本")
		}
		return map[string]any{"text": text}, nil
	})

	record("vision_chat", func() (any, error) {
		payload, _ := json.Marshal(map[string]any{
			"task":   "vision_chat",
			"input":  map[string]any{"image_base64": imageB64, "image_mime": "image/png", "prompt": "请用一句中文描述这张图片。"},
			"params": map[string]any{"max_tokens": 64},
		})
		out, err := invoke(string(payload))
		if err != nil {
			return nil, err
		}
		res := out["result"].(map[string]any)
		text, _ := res["text"].(string)
		text = strings.TrimSpace(text)
		if text == "" {
			return nil, fmt.Errorf("vision_chat 返回空文本")
		}
		return map[string]any{"text": text}, nil
	})

	record("engram_chat", func() (any, error) {
		payload, _ := json.Marshal(map[string]any{
			"task":   "engram_chat",
			"input":  map[string]any{"text": "请用一句话说明南京现在的季节特点。"},
			"params": map[string]any{"max_tokens": 64},
		})
		out, err := invoke(string(payload))
		if err != nil {
			return nil, err
		}
		res := out["result"].(map[string]any)
		text, _ := res["text"].(string)
		text = strings.TrimSpace(text)
		if text == "" {
			return nil, fmt.Errorf("engram_chat 返回空文本")
		}
		return map[string]any{
			"text": text, "engram_hits": res["engram_hits"], "engram_entries": res["engram_entries"],
		}, nil
	})

	record("vocal_separate", func() (any, error) {
		outDir := t.TempDir()
		payload, _ := json.Marshal(map[string]any{
			"task":   "vocal_separate",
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
		return map[string]any{"vocals_path": path, "bytes": st.Size()}, nil
	})

	record("search_route", func() (any, error) {
		out, err := invoke(`{"task":"search_route","input":{"text":"南京今天天气怎么样"},"params":{"use_model":true}}`)
		if err != nil {
			return nil, err
		}
		res := out["result"].(map[string]any)
		if res["pipeline"] != "weather" {
			return nil, fmt.Errorf("search_route 判定异常: %v", res)
		}
		web, err := invoke(`{"task":"search_route","input":{"text":"请介绍一下人工智能的发展历史"},"params":{"use_model":true}}`)
		if err != nil {
			return nil, err
		}
		webRes := web["result"].(map[string]any)
		if webRes["pipeline"] == "weather" {
			return nil, fmt.Errorf("search_route 非天气查询误判为天气: %v", webRes)
		}
		return map[string]any{"weather": res, "web": webRes, "route": out["route"]}, nil
	})

	record("search_digest", func() (any, error) {
		extractive, err := invoke(`{"task":"search_digest","input":{"texts":["南京今天多云转晴，最高气温二十二度，适合户外散步。","地铁一号线运行正常，首班车六点发车。","周末景区人流量较大，建议错峰出行。"]},"params":{"query":"南京天气 出行","strategy":"extractive"}}`)
		if err != nil {
			return nil, err
		}
		abstractive, err := invoke(`{"task":"search_digest","input":{"texts":["南京今天多云转晴，最高气温二十二度，适合户外散步。地铁一号线运行正常。周末景区人流量较大，建议错峰出行。"]},"params":{"query":"南京周末出行","strategy":"abstractive","max_tokens":64}}`)
		if err != nil {
			return nil, err
		}
		extRes := extractive["result"].(map[string]any)
		absRes := abstractive["result"].(map[string]any)
		if len(extRes) == 0 || len(absRes) == 0 {
			return nil, fmt.Errorf("search_digest 返回空结果")
		}
		return map[string]any{"extractive": extRes, "abstractive": absRes,
			"route_extractive": extractive["route"], "route_abstractive": abstractive["route"]}, nil
	})

	record("watch_tasks", func() (any, error) {
		impression, err := invoke(`{"task":"watch_impression","input":{"text":"标题：猫猫的一天 简介：橘猫早上晒太阳，中午偷吃小鱼干，晚上霸占键盘。"},"params":{"system":"用第一人称写一句简短的观影印象。","temperature":0.2},"options":{"max_tokens":48}}`)
		if err != nil {
			return nil, err
		}
		selectRes, err := invoke(`{"task":"watch_select","input":{"text":"条件：想看猫\n候选：\n- BV1cat 《猫猫的一天》 UP主：某UP 时长：1 分 0 秒"},"params":{"system":"从候选里挑一条视频，输出 JSON，包含 bvid 字段和 reason 字段。reason 用第一人称写为什么想看这条视频。例如 {\"bvid\":\"BV1cat\",\"reason\":\"橘猫晒太阳太可爱了，想看看它一天都在干什么\"}","temperature":0},"options":{"max_tokens":128}}`)
		if err != nil {
			return nil, err
		}
		keywords, err := invoke(`{"task":"watch_keywords","input":{"text":"标题：猫猫的一天 简介：橘猫的日常。"},"params":{"system":"给出三个选片关键词，用顿号分隔。","temperature":0.2},"options":{"max_tokens":32}}`)
		if err != nil {
			return nil, err
		}
		impRes := impression["result"].(map[string]any)
		selRes := selectRes["result"].(map[string]any)
		kwRes := keywords["result"].(map[string]any)
		if strings.TrimSpace(impRes["text"].(string)) == "" || strings.TrimSpace(kwRes["text"].(string)) == "" {
			return nil, fmt.Errorf("watch 任务返回空文本: %v / %v", impRes, kwRes)
		}
		selText := selRes["text"].(string)
		if !strings.Contains(selText, "bvid") || !strings.Contains(selText, "reason") || strings.Contains(selText, "tool_call") {
			return nil, fmt.Errorf("watch_select 未返回合法选片 JSON: %s", selText)
		}
		return map[string]any{"impression": impRes, "select": selRes, "keywords": kwRes,
			"route": impression["route"]}, nil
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
