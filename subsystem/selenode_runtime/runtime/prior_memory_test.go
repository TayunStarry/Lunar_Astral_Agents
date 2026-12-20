//go:build windows

package runtime

// prior_memory_test.go 测量先验路由工具与独立模型组合的进程内存占用。
//
// 需要真实权重与 Windows 环境：HT_PRIOR_MEMBENCH=1，并用
// HT_PRIOR_MEM_SCENARIO 指定场景：
//   - tool_only      默认 models.yaml：加载 priori-routing-tool，并执行 ASR / 视觉嵌入 / 文本嵌入
//   - tool_all       默认 models.yaml：tool_only + 同一工具模型句柄内的人声分离
//   - baseline_all   HT_PRIOR_MODELS_YAML 指向独立模型配置：qwen-asr-3 + qwen-embedding-3 + selenode-spleeter
//   - qwen_asr       仅 qwen-asr-3
//   - qwen_embed     仅 qwen-embedding-3
//   - spleeter       仅 selenode-spleeter（显式模型键）
//
// 每个场景在独立测试进程中运行；结果写 HT_PRIOR_MEM_EVIDENCE。
// 工作集（WorkingSet）接近任务管理器「内存（专用工作集）」/ RSS 口径，
// 私有字节（PrivateUsage）接近进程提交内存口径。

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	stdruntime "runtime"
	"strings"
	"testing"
	"time"
)

type memSample struct {
	WorkingSetMiB int64 `json:"working_set_mib"`
	PrivateMiB    int64 `json:"private_mib"`
}

func TestPriorMemoryMeasurement(t *testing.T) {
	scenario := strings.TrimSpace(os.Getenv("HT_PRIOR_MEM_SCENARIO"))
	if os.Getenv("HT_PRIOR_MEMBENCH") != "1" || scenario == "" {
		t.Skip("未设置 HT_PRIOR_MEMBENCH=1 或 HT_PRIOR_MEM_SCENARIO")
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
	probeAudio := envOr("HT_PRIOR_AUDIO", filepath.Join(root, "environment/test/tests/selenode/tts_samples/clone_verify.wav"))
	imagePath := envOr("HT_PRIOR_IMAGE", filepath.Join(root, "local_data/multimedia/generated/20261018_022645.png"))
	songPath := envOr("HT_PRIOR_SONG", filepath.Join(root, "local_data/multimedia/generated/星月守望/星月守望.wav"))
	audioB64, err := fileB64(probeAudio)
	if err != nil {
		t.Fatalf("读取音频失败: %v", err)
	}
	imageB64, err := fileB64(imagePath)
	if err != nil {
		t.Fatalf("读取图片失败: %v", err)
	}
	imageRaw, err := base64.StdEncoding.DecodeString(imageB64)
	if err != nil {
		t.Fatal(err)
	}

	evidence := map[string]any{"scenario": scenario}
	samples := map[string]memSample{}
	settle := func() {
		stdruntime.GC()
		time.Sleep(500 * time.Millisecond)
		stdruntime.GC()
		time.Sleep(200 * time.Millisecond)
	}
	sample := func(name string) memSample {
		settle()
		ws, priv := processMemory()
		s := memSample{WorkingSetMiB: ws, PrivateMiB: priv}
		samples[name] = s
		t.Logf("[%s] %-22s working_set=%d MiB private=%d MiB", scenario, name, ws, priv)
		return s
	}
	recordErr := func(step string, callErr error) {
		if callErr != nil {
			evidence["error"] = step + ": " + callErr.Error()
			t.Fatalf("%s 失败: %v", step, callErr)
		}
	}
	runASR := func() {
		// 空 modelID 走用途键（audio_transcriber），由当前配置映射到对应模型。
		text, callErr := Transcribe("", audioB64, "wav")
		recordErr("transcribe", callErr)
		if strings.TrimSpace(text) == "" {
			t.Fatalf("transcribe 返回空文本")
		}
	}
	runEmbed := func() {
		vec, callErr := Embedding("", "南京的秋天很适合散步")
		recordErr("embedding", callErr)
		if len(vec) == 0 {
			t.Fatalf("embedding 返回空向量")
		}
	}
	runSeparate := func(modelID string) {
		req, _ := json.Marshal(map[string]any{"audio_path": songPath})
		raw, callErr := Separate(modelID, string(req))
		recordErr("separate", callErr)
		if !strings.Contains(raw, "samples_b64") {
			t.Fatalf("separate 响应异常")
		}
	}

	sample("start")
	if err := Init(envOr("HT_PRIOR_MODELS_YAML", filepath.Join(root, "local_data/config/models.yaml")),
		filepath.Join(root, "local_data/engine/selenode_runtime.dll")); err != nil {
		t.Fatalf("引擎初始化失败: %v", err)
	}
	defer Shutdown()
	base := sample("after_init")
	stepPeaks := map[string]memSample{}
	runStep := func(name string, fn func()) {
		sp := startResPeak()
		fn()
		ws, priv := sp.finish()
		stepPeaks[name] = memSample{WorkingSetMiB: ws, PrivateMiB: priv}
		t.Logf("[%s] step_peak %-18s working_set=%d MiB private=%d MiB", scenario, name, ws, priv)
	}

	switch scenario {
	case "tool_only", "tool_all":
		runStep("asr", runASR)
		sample("after_tool_asr")
		runStep("vision_embed", func() {
			payload, _ := json.Marshal(map[string]any{
				"type": "embed",
				"input": map[string]any{
					"image_base64": base64.StdEncoding.EncodeToString(imageRaw),
					"image_mime":   "image/png",
				},
				"params": map[string]any{"modality": "image"},
			})
			if _, callErr := PriorInvoke(context.Background(), string(payload)); callErr != nil {
				recordErr("vision_embed", callErr)
			}
		})
		sample("after_vision_embed")
		runStep("text_embed", func() {
			if _, callErr := PriorInvoke(context.Background(), `{"type":"embed","input":{"text":"南京的秋天很适合散步"}}`); callErr != nil {
				recordErr("prior text_embed", callErr)
			}
		})
		sample("after_text_embed")
		if scenario == "tool_all" {
			runStep("spleeter", func() { runSeparate("") })
			sample("after_spleeter")
			sample("steady_all")
		}
	case "baseline_all":
		runStep("qwen_asr", runASR)
		sample("after_qwen_asr")
		runStep("qwen_embed", runEmbed)
		sample("after_qwen_embed")
		runStep("spleeter", func() { runSeparate("vocal_separator") })
		sample("after_spleeter")
		sample("steady_all")
	case "qwen_asr":
		runStep("qwen_asr", runASR)
		sample("after_load")
	case "qwen_embed":
		runStep("qwen_embed", runEmbed)
		sample("after_load")
	case "spleeter":
		runStep("spleeter", func() { runSeparate("vocal_separator") })
		sample("after_load")
	default:
		t.Fatalf("未知场景: %s", scenario)
	}
	evidence["samples"] = samples
	evidence["baseline"] = base
	evidence["step_peaks"] = stepPeaks

	if out := strings.TrimSpace(os.Getenv("HT_PRIOR_MEM_EVIDENCE")); out != "" {
		_ = os.MkdirAll(filepath.Dir(out), 0o755)
		raw, _ := json.MarshalIndent(evidence, "", "  ")
		if err := os.WriteFile(out, raw, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}
