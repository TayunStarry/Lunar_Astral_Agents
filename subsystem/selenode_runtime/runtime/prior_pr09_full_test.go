package runtime

// prior_pr09_full_test.go PR09（Lunar-UniTool）全能力真实模型验收：
// asr / embed / abstract / spleeter / reverse 五项显式能力，
// 以及 asr 可选 spleeter 前置（vocals_only）。需要 HT_PRIOR_PR09_FULL=1。

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestPriorPR09AllCapabilities(t *testing.T) {
	if os.Getenv("HT_PRIOR_PR09_FULL") != "1" {
		t.Skip("未设置 HT_PRIOR_PR09_FULL=1")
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
	if err := Init(filepath.Join(root, "local_data/config/models.yaml"),
		filepath.Join(root, "local_data/engine/selenode_runtime.dll")); err != nil {
		t.Fatalf("引擎初始化失败: %v", err)
	}
	defer Shutdown()

	call := func(payload map[string]any) map[string]any {
		raw, _ := json.Marshal(payload)
		out, err := PriorInvoke(t.Context(), string(raw))
		if err != nil {
			t.Fatalf("PriorInvoke 错误: %v raw=%s", err, out)
		}
		var env map[string]any
		if err := json.Unmarshal([]byte(out), &env); err != nil {
			t.Fatalf("响应非 JSON: %v raw=%s", err, out)
		}
		return env
	}

	wavAbs, err := filepath.Abs(filepath.Join(root, "local_data/multimedia/tts-104657ad89db9a11708cb8e7c710ad70190a3253de7bc751ace188a899415417.wav"))
	if err != nil {
		t.Fatal(err)
	}

	// 1) asr 直接转写
	envASR := call(map[string]any{"type": "asr", "input": map[string]any{"wav_path": wavAbs}})
	if envASR["ok"] != true {
		t.Fatalf("asr 失败: %v", envASR)
	}
	asrRes := envASR["result"].(map[string]any)
	asrText, _ := asrRes["text"].(string)
	if asrText == "" {
		t.Fatalf("asr 返回空文本: %v", asrRes)
	}
	t.Logf("asr direct text=%q", asrText)

	// 2) spleeter 显式人声提取
	envSep := call(map[string]any{"type": "spleeter", "input": map[string]any{"wav_path": wavAbs}, "params": map[string]any{"stems": "vocals"}})
	if envSep["ok"] != true {
		t.Fatalf("spleeter 失败: %v", envSep)
	}
	sepRes := envSep["result"].(map[string]any)
	vocalsPath, _ := sepRes["vocals_path"].(string)
	if vocalsPath == "" {
		t.Fatalf("spleeter 未返回 vocals_path: %v", sepRes)
	}
	if st, err := os.Stat(vocalsPath); err != nil || st.Size() == 0 {
		t.Fatalf("spleeter 输出文件无效: %s err=%v", vocalsPath, err)
	}
	t.Logf("spleeter vocals_path=%s stems=%v", vocalsPath, sepRes["stems"])

	// 3) asr + 前置 spleeter（vocals_only）
	envVoc := call(map[string]any{"type": "asr", "input": map[string]any{"wav_path": wavAbs}, "params": map[string]any{"vocals_only": true}})
	if envVoc["ok"] != true {
		t.Fatalf("asr vocals_only 失败: %v", envVoc)
	}
	vocRes := envVoc["result"].(map[string]any)
	vocText, _ := vocRes["text"].(string)
	vocPath, _ := vocRes["vocals_path"].(string)
	if vocText == "" || vocPath == "" {
		t.Fatalf("asr vocals_only 结果异常: %v", vocRes)
	}
	t.Logf("asr vocals_only text=%q vocals_path=%s", vocText, vocPath)

	// 4) abstract 长文摘要
	envAbs := call(map[string]any{
		"type":  "abstract",
		"input": map[string]any{"texts": []string{"今天南京天气晴朗，适合出门散步。", "中午在食堂吃了番茄鸡蛋面，味道不错。", "下午整理了一份关于表情包检索的测试记录。", "晚上准备继续调试语音识别链路。"}},
		"params": map[string]any{"query": "调试什么", "top_k": 2},
	})
	if envAbs["ok"] != true {
		t.Fatalf("abstract 失败: %v", envAbs)
	}
	absRes := envAbs["result"].(map[string]any)
	absText, _ := absRes["text"].(string)
	if absText == "" {
		t.Fatalf("abstract 返回空文本: %v", absRes)
	}
	t.Logf("abstract strategy=%v windows=%v selected=%v text=%q", absRes["strategy"], absRes["windows"], absRes["selected"], absText)

	// 5) reverse 对图片嵌入向量给出自然语言印象
	imgBytes, err := os.ReadFile(filepath.Join(root, "local_data/multimedia/memory/9198d839b692d751.webp"))
	if err != nil {
		t.Fatal(err)
	}
	envImg := call(map[string]any{"type": "embed", "input": map[string]any{"image_base64": base64.StdEncoding.EncodeToString(imgBytes), "image_mime": "image/webp"}, "params": map[string]any{"modality": "image"}})
	if envImg["ok"] != true {
		t.Fatalf("embed image 失败: %v", envImg)
	}
	imgVec := envImg["result"].(map[string]any)["embedding"].([]any)
	envRev := call(map[string]any{"type": "reverse", "input": map[string]any{"embeddings": []any{imgVec}}})
	if envRev["ok"] != true {
		t.Fatalf("reverse 失败: %v", envRev)
	}
	revRes := envRev["result"].(map[string]any)
	imp, _ := revRes["impression"].(string)
	if imp == "" {
		t.Fatalf("reverse 返回空印象: %v", revRes)
	}
	t.Logf("reverse image impression=%q modality=%v", imp, revRes["modality"])
}