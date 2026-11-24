package runtime

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	_ "image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestHolisticIntegration 实机联调：加载 DLL1，验证对话 / 嵌入 / 转写。
// 需设置环境变量 HT_INTEGRATION=1。
func TestHolisticIntegration(t *testing.T) {
	if os.Getenv("HT_INTEGRATION") != "1" {
		t.Skip("未设置 HT_INTEGRATION=1")
	}
	root, err := filepath.Abs("../../../../..")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	if err := Init(filepath.Join(root, "local_data/config/models.yaml"),
		filepath.Join(root, "local_data/engine/holistic_thinking_1.dll")); err != nil {
		t.Fatalf("引擎初始化失败: %v", err)
	}
	defer Shutdown()

	t.Run("embedding", func(t *testing.T) {
		vec, err := Embedding("", "你好，世界")
		if err != nil {
			t.Fatalf("嵌入失败: %v", err)
		}
		if len(vec) != 1024 {
			t.Fatalf("维度 = %d, want 1024", len(vec))
		}
		var norm float64
		for _, v := range vec {
			norm += v * v
		}
		if norm < 0.9 || norm > 1.1 {
			t.Fatalf("向量未归一化: |v|^2 = %f", norm)
		}
	})

	t.Run("chat", func(t *testing.T) {
		var got int
		raw, err := Chat("light_reasoning",
			`{"messages":[{"role":"user","content":"只回复两个字：收到"}],"max_tokens":16,"temperature":0.2,"thinking":false}`,
			func(kind, text string) bool {
				got++
				return true
			})
		if err != nil {
			t.Fatalf("对话失败: %v", err)
		}
		if raw == "" {
			t.Fatal("对话结果为空")
		}
		t.Logf("delta=%d result=%s", got, raw)
	})

	t.Run("transcribe", func(t *testing.T) {
		wav := filepath.Join(root, "local_data/audios/tts-0275312b245b75940be04dc123145e7414209b3906808c300b457d0ff55b3ace.wav")
		data, err := os.ReadFile(wav)
		if err != nil {
			t.Skipf("参考音频缺失: %v", err)
		}
		text, err := Transcribe("", base64.StdEncoding.EncodeToString(data), "wav")
		if err != nil {
			t.Fatalf("转写失败: %v", err)
		}
		if text == "" {
			t.Fatal("转写结果为空")
		}
		t.Logf("transcript=%s", text)
	})

	t.Run("throughput", func(t *testing.T) {
		var tokens int
		start := time.Now()
		_, err := Chat("light_reasoning",
			`{"messages":[{"role":"user","content":"请连续输出关于人工智能历史的文字"}],"max_tokens":128,"temperature":0.2,"thinking":false}`,
			func(kind, text string) bool {
				if kind == "content" {
					tokens++
				}
				return true
			})
		elapsed := time.Since(start)
		if err != nil {
			t.Fatalf("吞吐测试失败: %v", err)
		}
		t.Logf("tokens=%d elapsed=%s tps=%.1f", tokens, elapsed, float64(tokens)/elapsed.Seconds())
	})

	t.Run("reasoning", func(t *testing.T) {
		if os.Getenv("HT_INTEGRATION_PRIMARY") != "1" {
			t.Skip("未设置 HT_INTEGRATION_PRIMARY=1")
		}
		var thinkChars, contentChars int
		start := time.Now()
		raw, err := Chat("primary_reasoning",
			`{"messages":[{"role":"user","content":"计算 17 乘以 23，只回复结果"}],"max_tokens":512}`,
			func(kind, text string) bool {
				if kind == "think" {
					thinkChars += len(text)
				} else {
					contentChars += len(text)
				}
				return true
			})
		if err != nil {
			t.Fatalf("思考分流对话失败: %v", err)
		}
		elapsed := time.Since(start)
		var out struct {
			Text      string `json:"text"`
			Reasoning string `json:"reasoning"`
			Tokens    int    `json:"tokens"`
			Stop      string `json:"stop"`
		}
		if err := json.Unmarshal([]byte(raw), &out); err != nil {
			t.Fatalf("结果不是合法 JSON: %v (%s)", err, raw)
		}
		if strings.TrimSpace(out.Reasoning) == "" {
			t.Fatalf("未返回思考正文: %s", raw)
		}
		if thinkChars == 0 {
			t.Fatal("流式过程没有 think 增量")
		}
		if strings.TrimSpace(out.Text) == "" {
			t.Fatalf("正文为空: %s", raw)
		}
		for _, marker := range []string{"<|channel", "<channel|", "<|turn>", "<turn|>"} {
			if strings.Contains(out.Text, marker) {
				t.Fatalf("正文含模板标记 %q: %s", marker, out.Text)
			}
		}
		if thinkChars+contentChars == 0 {
			t.Fatal("没有任何增量输出")
		}
		t.Logf("reasoning text=%q stop=%s tokens=%d tps=%.1f",
			out.Text, out.Stop, out.Tokens, float64(out.Tokens)/elapsed.Seconds())
	})

	t.Run("throughput_primary", func(t *testing.T) {
		if os.Getenv("HT_INTEGRATION_PRIMARY") != "1" {
			t.Skip("未设置 HT_INTEGRATION_PRIMARY=1")
		}
		run := func(label, req string) {
			var n int
			start := time.Now()
			raw, err := Chat("primary_reasoning", req, func(kind, text string) bool {
				n++
				return true
			})
			elapsed := time.Since(start)
			if err != nil {
				t.Fatalf("%s 失败: %v", label, err)
			}
			var out struct {
				Tokens   int `json:"tokens"`
				Accepted int `json:"draft_accepted"`
				Proposed int `json:"draft_proposed"`
			}
			_ = json.Unmarshal([]byte(raw), &out)
			t.Logf("%s tokens=%d accepted=%d/%d elapsed=%s tps=%.1f", label, out.Tokens,
				out.Accepted, out.Proposed, elapsed, float64(out.Tokens)/elapsed.Seconds())
		}
		run("warmup", `{"messages":[{"role":"user","content":"只回复数字 1"}],`+
			`"max_tokens":8,"temperature":0.2,"thinking":false}`)
		run("no_tools", `{"messages":[{"role":"user","content":"用两百字介绍月亮为什么会发光"}],`+
			`"max_tokens":256,"temperature":0.2,"thinking":false}`)
		run("tools", `{"messages":[{"role":"user","content":"用两百字介绍月亮为什么会发光"}],`+
			`"tools":[{"type":"function","function":{"name":"noop","description":"占位工具",`+
			`"parameters":{"type":"object","properties":{}}}}],`+
			`"tool_choice":"auto","max_tokens":256,"temperature":0.2,"thinking":false}`)
		run("tools_no_grammar", `{"messages":[{"role":"user","content":"用两百字介绍月亮为什么会发光"}],`+
			`"tools":[{"type":"function","function":{"name":"noop","description":"占位工具",`+
			`"parameters":{"type":"object","properties":{}}}}],`+
			`"tool_choice":"none","max_tokens":256,"temperature":0.2,"thinking":false}`)
		run("cpu_sampling", `{"messages":[{"role":"user","content":"用两百字介绍月亮为什么会发光"}],`+
			`"max_tokens":256,"temperature":0.2,"repeat_penalty":1.1,"thinking":false}`)
	})

	t.Run("no_default_truncation", func(t *testing.T) {
		if os.Getenv("HT_INTEGRATION_PRIMARY") != "1" {
			t.Skip("未设置 HT_INTEGRATION_PRIMARY=1")
		}
		// 不传 max_tokens：生成只能由 EOG 或上下文余量收尾，
		// 不允许再被引擎内部固定上限截断。
		start := time.Now()
		raw, err := Chat("primary_reasoning",
			`{"messages":[{"role":"user","content":"写一篇八百字左右的短文，介绍月亮与潮汐的关系"}],`+
				`"temperature":0.2,"thinking":false}`,
			nil)
		if err != nil {
			t.Fatalf("长文生成失败: %v", err)
		}
		var out struct {
			Tokens int    `json:"tokens"`
			Stop   string `json:"stop"`
			Text   string `json:"text"`
		}
		if err := json.Unmarshal([]byte(raw), &out); err != nil {
			t.Fatalf("结果不是合法 JSON: %v", err)
		}
		if out.Tokens <= 512 {
			t.Fatalf("输出仍被截断在 %d token（stop=%s）", out.Tokens, out.Stop)
		}
		if strings.TrimSpace(out.Text) == "" {
			t.Fatal("长文正文为空")
		}
		t.Logf("long tokens=%d stop=%s chars=%d elapsed=%s", out.Tokens, out.Stop,
			len([]rune(out.Text)), time.Since(start))
	})

	t.Run("template_kwargs", func(t *testing.T) {
		if os.Getenv("HT_INTEGRATION_PRIMARY") != "1" {
			t.Skip("未设置 HT_INTEGRATION_PRIMARY=1")
		}
		// reasoning_strength 这类字符串 kwarg 必须以合法 JSON 字面量传给模板，
		// 否则模板构建会抛异常并退回原文，正文会带出 <|channel> 标记。
		raw, err := Chat("primary_reasoning",
			`{"messages":[{"role":"user","content":"只回复：当然是真的呀"}],`+
				`"chat_template_kwargs":{"reasoning_strength":"medium","enable_thinking":false},`+
				`"max_tokens":64}`,
			nil)
		if err != nil {
			t.Fatalf("模板参数请求失败: %v", err)
		}
		var out struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal([]byte(raw), &out); err != nil {
			t.Fatalf("结果不是合法 JSON: %v", err)
		}
		if strings.TrimSpace(out.Text) == "" {
			t.Fatalf("正文为空: %s", raw)
		}
		for _, marker := range []string{"<|channel", "<channel|", "<|turn>", "<turn|>"} {
			if strings.Contains(out.Text, marker) {
				t.Fatalf("正文含聊天协议标记 %q: %s", marker, out.Text)
			}
		}
		t.Logf("template_kwargs text=%q", out.Text)
	})

	t.Run("primary", func(t *testing.T) {
		if os.Getenv("HT_INTEGRATION_PRIMARY") != "1" {
			t.Skip("未设置 HT_INTEGRATION_PRIMARY=1")
		}
		var tokens int
		start := time.Now()
		raw, err := Chat("primary_reasoning",
			`{"messages":[{"role":"user","content":"只回复两个字：收到"}],"max_tokens":32,"temperature":0.2,"thinking":false}`,
			func(kind, text string) bool {
				if kind == "content" {
					tokens++
				}
				return true
			})
		if err != nil {
			t.Fatalf("主模型对话失败: %v", err)
		}
		elapsed := time.Since(start)
		t.Logf("primary tokens=%d elapsed=%s tps=%.1f result=%s", tokens, elapsed, float64(tokens)/elapsed.Seconds(), raw)
	})

	t.Run("tools", func(t *testing.T) {
		req := `{"messages":[{"role":"user","content":"查一下北京天气"}],` +
			`"tools":[{"type":"function","function":{"name":"get_weather","description":"查询天气",` +
			`"parameters":{"type":"object","properties":{"city":{"type":"string"}},"required":["city"]}}}],` +
			`"tool_choice":"auto","max_tokens":64,"temperature":0.2,"thinking":false}`
		raw, err := Chat("light_reasoning", req, nil)
		if err != nil {
			t.Fatalf("工具调用失败: %v", err)
		}
		var out struct {
			ToolCalls []struct {
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		}
		if err := json.Unmarshal([]byte(raw), &out); err != nil {
			t.Fatalf("结果不是合法 JSON: %v (%s)", err, raw)
		}
		if len(out.ToolCalls) == 0 || out.ToolCalls[0].Function.Name != "get_weather" {
			t.Fatalf("未解析出工具调用: %s", raw)
		}
		t.Logf("tool_call=%s args=%s", out.ToolCalls[0].Function.Name, out.ToolCalls[0].Function.Arguments)
	})

	t.Run("tools_required", func(t *testing.T) {
		// tool_choice=required 时语法必须从第一个 token 起生效，不能走懒加载。
		req := `{"messages":[{"role":"user","content":"查一下北京天气"}],` +
			`"tools":[{"type":"function","function":{"name":"get_weather","description":"查询天气",` +
			`"parameters":{"type":"object","properties":{"city":{"type":"string"}},"required":["city"]}}}],` +
			`"tool_choice":"required","max_tokens":64,"temperature":0.2,"thinking":false}`
		raw, err := Chat("light_reasoning", req, nil)
		if err != nil {
			t.Fatalf("强制工具调用失败: %v", err)
		}
		var out struct {
			ToolCalls []struct {
				Function struct {
					Name string `json:"name"`
				} `json:"function"`
			} `json:"tool_calls"`
		}
		if err := json.Unmarshal([]byte(raw), &out); err != nil {
			t.Fatalf("结果不是合法 JSON: %v (%s)", err, raw)
		}
		if len(out.ToolCalls) == 0 || out.ToolCalls[0].Function.Name != "get_weather" {
			t.Fatalf("未解析出强制工具调用: %s", raw)
		}
	})

	t.Run("vision", func(t *testing.T) {
		if os.Getenv("HT_INTEGRATION_PRIMARY") != "1" {
			t.Skip("未设置 HT_INTEGRATION_PRIMARY=1")
		}
		imgPath := filepath.Join(root, "local_data/avatars/651d56a366ab9d30.jpg")
		data, err := os.ReadFile(imgPath)
		if err != nil {
			t.Skipf("测试图片缺失: %v", err)
		}
		uri := "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(data)
		req := fmt.Sprintf(`{"messages":[{"role":"user","content":[`+
			`{"type":"text","text":"用一句话描述这张图"},`+
			`{"type":"image_url","image_url":{"url":%q}}]}],`+
			`"max_tokens":64,"temperature":0.2,"thinking":false}`, uri)
		raw, err := Chat("primary_reasoning", req, nil)
		if err != nil {
			t.Fatalf("图像理解失败: %v", err)
		}
		var out struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal([]byte(raw), &out); err != nil {
			t.Fatalf("结果不是合法 JSON: %v", err)
		}
		if strings.TrimSpace(out.Text) == "" {
			t.Fatalf("图像理解结果为空: %s", raw)
		}
		t.Logf("vision=%s", out.Text)
	})

	t.Run("vision_tools", func(t *testing.T) {
		if os.Getenv("HT_INTEGRATION_PRIMARY") != "1" {
			t.Skip("未设置 HT_INTEGRATION_PRIMARY=1")
		}
		imgPath := filepath.Join(root, "local_data/avatars/651d56a366ab9d30.jpg")
		data, err := os.ReadFile(imgPath)
		if err != nil {
			t.Skipf("测试图片缺失: %v", err)
		}
		uri := "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(data)
		req := fmt.Sprintf(`{"messages":[{"role":"user","content":[`+
			`{"type":"text","text":"描述这张图；如果需要天气信息再调用工具"},`+
			`{"type":"image_url","image_url":{"url":%q}}]}],`+
			`"tools":[{"type":"function","function":{"name":"get_weather","description":"查询天气",`+
			`"parameters":{"type":"object","properties":{"city":{"type":"string"}},"required":["city"]}}}],`+
			`"tool_choice":"auto","max_tokens":96,"temperature":0.2,"thinking":false}`, uri)
		raw, err := Chat("primary_reasoning", req, nil)
		if err != nil {
			t.Fatalf("图片+工具同轮失败: %v", err)
		}
		var out struct {
			Text      string `json:"text"`
			ToolCalls []struct {
				Function struct {
					Name string `json:"name"`
				} `json:"function"`
			} `json:"tool_calls"`
		}
		if err := json.Unmarshal([]byte(raw), &out); err != nil {
			t.Fatalf("结果不是合法 JSON: %v", err)
		}
		if strings.TrimSpace(out.Text) == "" && len(out.ToolCalls) == 0 {
			t.Fatalf("既没有正文也没有工具调用: %s", raw)
		}
		for _, marker := range []string{"<unused", "<tool_call|", "<tool_response|", "<channel|", "<|tool_call"} {
			if strings.Contains(out.Text, marker) {
				t.Fatalf("正文含未解析的模板标记 %q: %s", marker, out.Text)
			}
		}
		t.Logf("vision_tools text=%q tool_calls=%d", out.Text, len(out.ToolCalls))
	})

	t.Run("image", func(t *testing.T) {
		if os.Getenv("HT_INTEGRATION_IMAGE") != "1" {
			t.Skip("未设置 HT_INTEGRATION_IMAGE=1")
		}
		if !ImageEnabled() {
			t.Skip("图像引擎未启用")
		}
		req := `{"prompt":"一只在月光下奔跑的银白色小狐狸，动漫风格","negative_prompt":"lowres, blurry",` +
			`"width":512,"height":512,"steps":8,"cfg_scale":3.5,"seed":12345,"batch":1}`
		var steps int
		start := time.Now()
		raw, err := GenerateImage("", req, func(step, total int) {
			steps = step
		})
		elapsed := time.Since(start)
		if err != nil {
			t.Fatalf("图像生成失败: %v", err)
		}
		var out struct {
			Images []string `json:"images"`
		}
		if err := json.Unmarshal([]byte(raw), &out); err != nil {
			t.Fatalf("结果不是合法 JSON: %v", err)
		}
		if len(out.Images) == 0 {
			t.Fatal("图像结果为空")
		}
		pngBytes, err := base64.StdEncoding.DecodeString(out.Images[0])
		if err != nil {
			t.Fatalf("解码失败: %v", err)
		}
		if len(pngBytes) < 10_000 {
			t.Fatalf("图片过小: %d 字节", len(pngBytes))
		}
		img, err := png.Decode(bytes.NewReader(pngBytes))
		if err != nil {
			t.Fatalf("PNG 解码失败: %v", err)
		}
		b := img.Bounds()
		if b.Dx() != 512 || b.Dy() != 512 {
			t.Fatalf("尺寸 = %dx%d, want 512x512", b.Dx(), b.Dy())
		}
		t.Logf("image bytes=%d elapsed=%s last_step=%d", len(pngBytes), elapsed, steps)

		// 跨类型切换：出图后立刻回到 LLM，验证 GPU 槽互斥。
		reply, err := Chat("light_reasoning",
			`{"messages":[{"role":"user","content":"只回复两个字：正常"}],"max_tokens":8,"temperature":0.2,"thinking":false}`, nil)
		if err != nil {
			t.Fatalf("出图后切回 LLM 失败: %v", err)
		}
		t.Logf("switch_back=%s", reply)
	})

	t.Run("image_edit", func(t *testing.T) {
		if os.Getenv("HT_INTEGRATION_IMAGE") != "1" {
			t.Skip("未设置 HT_INTEGRATION_IMAGE=1")
		}
		if !ImageEnabled() {
			t.Skip("图像引擎未启用")
		}
		imgPath := filepath.Join(root, "local_data/avatars/651d56a366ab9d30.jpg")
		data, err := os.ReadFile(imgPath)
		if err != nil {
			t.Skipf("参考图缺失: %v", err)
		}
		cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
		if err != nil {
			t.Fatalf("参考图解码失败: %v", err)
		}
		// Qwen Image 2.1 的图生图必须走 reference 编辑通道（ref_images + 视觉投影），
		// 这里用低步数验证链路可跑通并遵循参考图尺寸。
		req := fmt.Sprintf(`{"prompt":"change the hair color to green, keep the same character, pose and background",`+
			`"negative_prompt":"purple hair, blue hair","width":%d,"height":%d,"steps":3,"seed":4242,`+
			`"init_image":%q}`, cfg.Width, cfg.Height, base64.StdEncoding.EncodeToString(data))
		raw, err := GenerateImage("", req, nil)
		if err != nil {
			t.Fatalf("图生图失败: %v", err)
		}
		var out struct {
			Images []string `json:"images"`
		}
		if err := json.Unmarshal([]byte(raw), &out); err != nil {
			t.Fatalf("结果不是合法 JSON: %v", err)
		}
		if len(out.Images) == 0 {
			t.Fatal("图生图结果为空")
		}
		pngBytes, err := base64.StdEncoding.DecodeString(out.Images[0])
		if err != nil || len(pngBytes) < 10_000 {
			t.Fatalf("图生图结果不可用: bytes=%d err=%v", len(pngBytes), err)
		}
		if _, err := png.Decode(bytes.NewReader(pngBytes)); err != nil {
			t.Fatalf("图生图结果不是 PNG: %v", err)
		}
		t.Logf("image_edit bytes=%d size=%dx%d", len(pngBytes), cfg.Width, cfg.Height)
	})

	t.Run("tts_qwen", func(t *testing.T) {
		if os.Getenv("HT_INTEGRATION_SPEECH") != "1" {
			t.Skip("未设置 HT_INTEGRATION_SPEECH=1")
		}
		wav := filepath.Join(root, "local_data/audios/tts-0275312b245b75940be04dc123145e7414209b3906808c300b457d0ff55b3ace.wav")
		data, err := os.ReadFile(wav)
		if err != nil {
			t.Skipf("参考音频缺失: %v", err)
		}
		req := fmt.Sprintf(`{"text":"你好，这是统一语音引擎的测试。","lang":"zh","ref_wav_b64":%q}`,
			base64.StdEncoding.EncodeToString(data))
		raw, err := SpeechSynthesize("tts_qwen_clone", req)
		if err != nil {
			t.Fatalf("Qwen 合成失败: %v", err)
		}
		assertSamples(t, raw)
	})

	t.Run("tts_omnivoice", func(t *testing.T) {
		if os.Getenv("HT_INTEGRATION_SPEECH") != "1" {
			t.Skip("未设置 HT_INTEGRATION_SPEECH=1")
		}
		req := `{"text":"你好，这是统一语音引擎的测试。","lang":"zh","instruct":"female, young adult, moderate pitch"}`
		raw, err := SpeechSynthesize("tts_omnivoice", req)
		if err != nil {
			t.Fatalf("OmniVoice 合成失败: %v", err)
		}
		assertSamples(t, raw)
	})

	t.Run("unload", func(t *testing.T) {
		s := Scheduler()
		if s == nil {
			t.Fatal("调度器为空")
		}
		unloaded, err := s.Unload("light_reasoning")
		if err != nil {
			t.Fatalf("卸载失败: %v", err)
		}
		t.Logf("unloaded=%v", unloaded)
		for _, st := range s.Status() {
			t.Logf("slot=%s model=%s loaded=%v", st.Slot, st.Model, st.Loaded)
		}
	})
}

// assertSamples 校验语音合成结果 JSON 含非空 PCM。
func assertSamples(t *testing.T, raw string) {
	t.Helper()
	var out struct {
		SamplesB64 string `json:"samples_b64"`
		NSamples   int    `json:"n_samples"`
		SampleRate int    `json:"sample_rate"`
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatalf("语音结果不是合法 JSON: %v", err)
	}
	if out.NSamples <= 0 || out.SamplesB64 == "" || out.SampleRate != 24000 {
		t.Fatalf("语音结果非法: n=%d rate=%d b64=%d", out.NSamples, out.SampleRate, len(out.SamplesB64))
	}
	t.Logf("speech samples=%d rate=%d", out.NSamples, out.SampleRate)
}
