package runtime

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	hconfig "LunarSubsystem/LunarHarness/engine/selenode/config"
)

func spkSynth(t *testing.T, modelID, refB64, text string) (wallMs, audioSec, embMs float64, hit bool) {
	t.Helper()
	req, err := json.Marshal(map[string]any{
		"text": text, "lang": "zh", "ref_wav_b64": refB64,
	})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	raw, err := SpeechSynthesize(modelID, string(req))
	wallMs = float64(time.Since(start).Microseconds()) / 1000
	if err != nil {
		t.Fatalf("合成失败: %v", err)
	}
	var out struct {
		NSamples   int     `json:"n_samples"`
		SampleRate int     `json:"sample_rate"`
		Hit        bool    `json:"speaker_cache_hit"`
		Embedding  float64 `json:"embedding_ms"`
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatalf("结果解析失败: %v", err)
	}
	if out.NSamples <= 0 || out.SampleRate <= 0 {
		t.Fatalf("音频为空: %d @ %d", out.NSamples, out.SampleRate)
	}
	return wallMs, float64(out.NSamples) / float64(out.SampleRate), out.Embedding, out.Hit
}

// TestSpeakerCacheAcrossUnload 验证 speaker embedding 缓存在模型卸载后仍然保留。
func TestSpeakerCacheAcrossUnload(t *testing.T) {
	if os.Getenv("HT_SPK") != "1" {
		t.Skip("未设置 HT_SPK=1")
	}
	root, err := filepath.Abs("../../../../..")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	if err := Init(filepath.Join(root, "local_data/config/models.yaml"),
		filepath.Join(root, "local_data/engine/selenode_runtime_1.dll")); err != nil {
		t.Fatalf("引擎初始化失败: %v", err)
	}
	defer Shutdown()

	refWAV, _, err := pickRefWAV(root)
	if err != nil {
		t.Fatalf("参考音频不可用: %v", err)
	}
	refB64 := base64.StdEncoding.EncodeToString(refWAV)
	text := "月光穿过云层落在海面上，远处的灯塔缓慢旋转。"

	// 第一次：冷合成，建立缓存。
	w1, dur1, emb1, hit1 := spkSynth(t, "tts_qwen_clone", refB64, text)
	t.Logf("首轮: %.2f ms（音频 %.2fs，RTF %.2f），embedding %.1f ms，缓存命中=%v",
		w1, dur1, w1/1000/dur1, emb1, hit1)
	if hit1 {
		t.Fatalf("首轮不应命中缓存")
	}

	// 卸载模型，缓存必须留在进程里。
	if _, err := Scheduler().Unload("tts_qwen_clone"); err != nil {
		t.Fatalf("卸载失败: %v", err)
	}
	time.Sleep(200 * time.Millisecond)

	// 第二次：重新装载后同句合成，应当直接命中。
	w2, dur2, emb2, hit2 := spkSynth(t, "tts_qwen_clone", refB64, text)
	t.Logf("卸载后重载: %.2f ms（音频 %.2fs，RTF %.2f），embedding %.1f ms，缓存命中=%v",
		w2, dur2, w2/1000/dur2, emb2, hit2)
	if !hit2 {
		t.Errorf("卸载后重载未命中 speaker 缓存")
	}
	if emb2 != 0 {
		t.Errorf("命中缓存时 embedding_ms 应为 0，实际 %.1f", emb2)
	}
	t.Logf("省下编码时间: %.1f ms（%.1f%%）", w1-w2, (w1-w2)/w1*100)
}

// TestGPTSoVITSCudaProbe 探测 GPT-SoVITS 在当前构建下能否走 CUDA EP。
func TestGPTSoVITSCudaProbe(t *testing.T) {
	if os.Getenv("HT_SPK") != "1" {
		t.Skip("未设置 HT_SPK=1")
	}
	root, err := filepath.Abs("../../../../..")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}

	raw, err := os.ReadFile(filepath.Join(root, "local_data/config/models.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var f hconfig.File
	if err := yaml.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	for i := range f.Models {
		if f.Models[i].ID == "tts_gpt_sovits" {
			f.Models[i].Backend = hconfig.BackendCUDA
		}
	}
	out, err := yaml.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	tmpYAML := filepath.Join(root, "local_data/bench/models_gpt_cuda.yaml")
	if err := os.WriteFile(tmpYAML, out, 0o644); err != nil {
		t.Fatal(err)
	}

	if err := Init(tmpYAML, filepath.Join(root, "local_data/engine/selenode_runtime_1.dll")); err != nil {
		t.Fatalf("引擎初始化失败: %v", err)
	}
	defer Shutdown()

	start := time.Now()
	_, release, err := Scheduler().Acquire("tts_gpt_sovits")
	loadMs := float64(time.Since(start).Microseconds()) / 1000
	if err != nil {
		t.Logf("CUDA 装载失败（%.0f ms）: %v", loadMs, err)
		t.Skipf("当前构建的 ONNX Runtime 无法使用 CUDA EP，维持 CPU 后端")
	}
	release()
	vram := vramUsedMiB()
	t.Logf("CUDA 装载成功: %.0f ms，显存 %d MiB", loadMs, vram)

	refWAV, _, err := pickRefWAV(root)
	if err != nil {
		t.Fatalf("参考音频不可用: %v", err)
	}
	refB64 := base64.StdEncoding.EncodeToString(refWAV)
	// GPT-SoVITS 还需要参考文本描述参考音频说了什么。
	req, err := json.Marshal(map[string]any{
		"text": "测试一下图形处理器合成的速度。", "lang": "zh",
		"ref_wav_b64": refB64,
		"ref_text":    "晚上好，今天的月色真不错，要不要一起出去走走？",
	})
	if err != nil {
		t.Fatal(err)
	}
	start = time.Now()
	rawResp, err := SpeechSynthesize("tts_gpt_sovits", string(req))
	wall := float64(time.Since(start).Microseconds()) / 1000
	if err != nil {
		t.Fatalf("CUDA 合成失败: %v", err)
	}
	var res struct {
		NSamples   int `json:"n_samples"`
		SampleRate int `json:"sample_rate"`
	}
	_ = json.Unmarshal([]byte(rawResp), &res)
	dur := float64(res.NSamples) / float64(res.SampleRate)
	t.Logf("CUDA 合成: %.2f s（音频 %.2fs，RTF %.2f）", wall/1000, dur, wall/1000/dur)
	t.Logf("对照：旧 CPU 实测 45 字 22.15 s（RTF 2.31）")
}
