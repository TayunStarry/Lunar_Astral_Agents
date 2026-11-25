//go:build windows

package runtime

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestTTSPreview 用同一段参考音频把同一句话交给四个 TTS 引擎，产出可试听的 WAV，
// 并验证 Qwen3-TTS 的 speaker embedding 缓存在命中时与重新提取完全等价。
func TestTTSPreview(t *testing.T) {
	if os.Getenv("HT_PREVIEW") != "1" {
		t.Skip("未设置 HT_PREVIEW=1")
	}
	root, _ := filepath.Abs("../../../../..")
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	outDir := filepath.Join(root, "local_data/bench/tts_preview")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := Init(filepath.Join(root, "local_data/config/models.yaml"),
		filepath.Join(root, "local_data/engine/selenode_runtime_1.dll")); err != nil {
		t.Fatal(err)
	}
	defer Shutdown()

	benchLogf = t.Logf

	refWAV, err := os.ReadFile(filepath.Join(root, "local_data/tts_samples/clone_verify.wav"))
	if err != nil {
		t.Fatal(err)
	}
	refSamples, refRate, err := wavPCM16ToFloat(refWAV)
	if err != nil {
		t.Fatalf("解析参考音频失败: %v", err)
	}
	t.Logf("参考音频 %.2fs @ %dHz，%d 采样点", float64(len(refSamples))/float64(refRate), refRate, len(refSamples))

	// 参考文本：GPT-SoVITS 与 OmniVoice 的克隆都需要。
	refText := ""
	func() {
		if _, rel, err := Scheduler().Acquire("audio_transcriber"); err != nil {
			return
		} else {
			rel()
		}
		b64 := base64.StdEncoding.EncodeToString(refWAV)
		if txt, err := Transcribe("", b64, "wav"); err == nil {
			refText = strings.TrimSpace(txt)
		}
	}()
	if refText == "" {
		t.Fatal("参考音频转写为空")
	}
	t.Logf("参考文本: %q", refText)
	_ = refRate

	refB64 := base64.StdEncoding.EncodeToString(refWAV)
	// OmniVoice 接口吃 float32 PCM base64。
	pcm := make([]byte, len(refSamples)*4)
	for i, v := range refSamples {
		binary.LittleEndian.PutUint32(pcm[i*4:], math.Float32bits(v))
	}
	refPCMB64 := base64.StdEncoding.EncodeToString(pcm)

	text := "月光落在海面上，远处的灯塔缓缓旋转，潮水在礁石之间来回涌动。"

	synth := func(modelID string, req map[string]any, outName string) ([]float32, int, map[string]any) {
		t.Helper()
		b, _ := json.Marshal(req)
		start := time.Now()
		raw, err := SpeechSynthesize(modelID, string(b))
		el := float64(time.Since(start).Microseconds()) / 1000
		if err != nil {
			t.Fatalf("%s 合成失败: %v", modelID, err)
		}
		var out struct {
			SamplesB64 string  `json:"samples_b64"`
			NSamples   int     `json:"n_samples"`
			SampleRate int     `json:"sample_rate"`
			CacheHit   bool    `json:"speaker_cache_hit"`
			EmbedMS    float64 `json:"embedding_ms"`
		}
		if err := json.Unmarshal([]byte(raw), &out); err != nil || out.NSamples <= 0 {
			t.Fatalf("%s 结果非法: %v", modelID, err)
		}
		pcmBytes, err := base64.StdEncoding.DecodeString(out.SamplesB64)
		if err != nil || len(pcmBytes)%4 != 0 {
			t.Fatalf("%s PCM 解码失败: %v", modelID, err)
		}
		samples := make([]float32, len(pcmBytes)/4)
		for i := range samples {
			samples[i] = math.Float32frombits(binary.LittleEndian.Uint32(pcmBytes[i*4:]))
		}
		if outName != "" {
			path := filepath.Join(outDir, outName)
			if err := writeWavPCM16(path, samples, out.SampleRate); err != nil {
				t.Fatalf("写入 %s 失败: %v", path, err)
			}
		}
		dur := float64(len(samples)) / float64(out.SampleRate)
		multi := map[string]any{
			"elapsed_ms": el, "audio_sec": dur, "rtf": el / 1000 / dur,
			"cache_hit": out.CacheHit, "embed_ms": out.EmbedMS,
		}
		t.Logf("%-18s %.0fms  音频 %.2fs  RTF %.2f  缓存命中=%v  embedding=%.0fms",
			outName, el, dur, el/1000/dur, out.CacheHit, out.EmbedMS)
		return samples, out.SampleRate, multi
	}

	// 1) Qwen3-TTS 0.6B 音色克隆：greedy 两次，验证缓存与重新提取完全等价。
	reqClone := map[string]any{"text": text, "lang": "zh", "ref_wav_b64": refB64, "temperature": 0.0}
	a, rate, m1 := synth("tts_qwen_clone", reqClone, "1_qwen_clone.wav")
	b, _, m2 := synth("tts_qwen_clone", reqClone, "")
	if rate != 24000 || len(a) != len(b) {
		t.Fatalf("两次克隆结果不一致: rate=%d len=%d/%d", rate, len(a), len(b))
	}
	var maxDiff float64
	for i := range a {
		d := math.Abs(float64(a[i] - b[i]))
		if d > maxDiff {
			maxDiff = d
		}
	}
	t.Logf("缓存等价性：两次最大采样差 = %.6f；首次 embed %.0fms（hit=%v），二次 embed %.0fms（hit=%v）",
		maxDiff, m1["embed_ms"], m1["cache_hit"], m2["embed_ms"], m2["cache_hit"])
	if maxDiff > 1e-6 {
		t.Errorf("缓存 embedding 与重新提取不等价：maxDiff=%g", maxDiff)
	}
	if m2["cache_hit"] != true || m2["embed_ms"].(float64) != 0 {
		t.Errorf("第二次未命中 speaker 缓存: hit=%v embed=%.2f", m2["cache_hit"], m2["embed_ms"])
	}

	// 2) Qwen3-TTS 1.7B VoiceDesign（instruct 描述音色，不使用参考音频）
	synth("tts_qwen_design", map[string]any{
		"text": text, "lang": "zh", "temperature": 0.0,
		"instruct": "A gentle young woman with a soft, warm voice, speaking slowly and clearly.",
	}, "2_qwen_design.wav")

	// 3) OmniVoice（参考音频克隆）
	synth("tts_omnivoice", map[string]any{
		"text": text, "lang": "zh", "temperature": 0.0,
		"ref_pcm_b64": refPCMB64, "ref_text": refText,
	}, "3_omnivoice.wav")

	// 4) GPT-SoVITS（参考音频克隆）
	synth("tts_gpt_sovits", map[string]any{
		"text": text, "lang": "zh",
		"ref_wav_b64": refB64, "ref_text": refText,
	}, "4_gpt_sovits.wav")

	t.Logf("预览音频目录: %s", outDir)
}

// wavPCM16ToFloat 解析 16-bit PCM WAV（单声道/双声道），返回单声道 float32 与采样率。
func wavPCM16ToFloat(b []byte) ([]float32, int, error) {
	if len(b) < 44 {
		return nil, 0, fmt.Errorf("wav 过短")
	}
	channels := int(binary.LittleEndian.Uint16(b[22:24]))
	rate := int(binary.LittleEndian.Uint32(b[24:28]))
	bits := int(binary.LittleEndian.Uint16(b[34:36]))
	if channels < 1 || bits != 16 {
		return nil, 0, fmt.Errorf("仅支持 16-bit PCM，实际 %d bit / %d ch", bits, channels)
	}
	// 找 data chunk
	off := 12
	var data []byte
	for off+8 <= len(b) {
		id := string(b[off : off+4])
		size := int(binary.LittleEndian.Uint32(b[off+4 : off+8]))
		body := off + 8
		if body+size > len(b) {
			size = len(b) - body
		}
		if id == "data" {
			data = b[body : body+size]
			break
		}
		off = body + size
	}
	if len(data) == 0 {
		return nil, 0, fmt.Errorf("未找到 data chunk")
	}
	frames := len(data) / (2 * channels)
	out := make([]float32, frames)
	for i := 0; i < frames; i++ {
		var sum float64
		for c := 0; c < channels; c++ {
			v := int16(binary.LittleEndian.Uint16(data[(i*channels+c)*2:]))
			sum += float64(v)
		}
		out[i] = float32(sum / float64(channels) / 32768.0)
	}
	return out, rate, nil
}

func writeWavPCM16(path string, samples []float32, rate int) error {
	data := make([]byte, len(samples)*2)
	for i, s := range samples {
		if s > 1 {
			s = 1
		} else if s < -1 {
			s = -1
		}
		binary.LittleEndian.PutUint16(data[i*2:], uint16(int16(s*32767)))
	}
	hdr := make([]byte, 44)
	copy(hdr[0:4], "RIFF")
	binary.LittleEndian.PutUint32(hdr[4:8], uint32(36+len(data)))
	copy(hdr[8:12], "WAVE")
	copy(hdr[12:16], "fmt ")
	binary.LittleEndian.PutUint32(hdr[16:20], 16)
	binary.LittleEndian.PutUint16(hdr[20:22], 1)
	binary.LittleEndian.PutUint16(hdr[22:24], 1)
	binary.LittleEndian.PutUint32(hdr[24:28], uint32(rate))
	binary.LittleEndian.PutUint32(hdr[28:32], uint32(rate*2))
	binary.LittleEndian.PutUint16(hdr[32:34], 2)
	binary.LittleEndian.PutUint16(hdr[34:36], 16)
	copy(hdr[36:40], "data")
	binary.LittleEndian.PutUint32(hdr[40:44], uint32(len(data)))
	return os.WriteFile(path, append(hdr, data...), 0o644)
}
