package runtime

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	_ "image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestSelenodeIntegration 实机联调：加载 DLL1，验证对话 / 嵌入 / 转写。
// 需设置环境变量 HT_INTEGRATION=1。
func TestSelenodeIntegration(t *testing.T) {
	if os.Getenv("HT_INTEGRATION") != "1" {
		t.Skip("未设置 HT_INTEGRATION=1")
	}
	root := repoRoot(t)
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	dllPath := os.Getenv("HT_INTEGRATION_DLL")
	if dllPath == "" {
		dllPath = filepath.Join(root, "local_data/engine/selenode_runtime.dll")
	}
	if err := Init(filepath.Join(root, "local_data/config/models.yaml"), dllPath); err != nil {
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
		// 回归：输入超过旧默认 n_batch(2048) 时仍应一次编码成功。
		long := strings.Repeat("月光穿过云层落在海面，远处灯塔缓慢旋转。", 130)
		vec, err = Embedding("", long)
		if err != nil {
			t.Fatalf("长文本嵌入失败: %v", err)
		}
		if len(vec) != 1024 {
			t.Fatalf("长文本维度 = %d, want 1024", len(vec))
		}
	})

	t.Run("chat", func(t *testing.T) {
		var got int
		raw, err := Chat("default_reasoning",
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
		wav := filepath.Join(root, "environment/test/tests/selenode/tts_samples/clone_verify.wav")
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
		_, err := Chat("default_reasoning",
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
		raw, err := Chat("default_reasoning",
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
			raw, err := Chat("default_reasoning", req, func(kind, text string) bool {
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

	t.Run("kv_prefix_cache", func(t *testing.T) {
		if os.Getenv("HT_INTEGRATION_PRIMARY") != "1" {
			t.Skip("未设置 HT_INTEGRATION_PRIMARY=1")
		}
		// 同一智能体的系统提示词稳定；切换到另一个 cache_key 再切回，
		// 第二次应命中前缀快照，只解码后缀。档位 1（热点子智能体）才会跨 key 保留。
		sysA := "你是一个严谨的测试助手。以下是长期稳定的规则说明，请务必遵守：" +
			strings.Repeat("规则条目：回答保持简洁，不要展开无关内容。", 80)
		sysB := "你是另一个测试助手。以下是另一套长期稳定的规则说明：" +
			strings.Repeat("规则条目：只输出数字，不要解释。", 80)
		ask := func(t *testing.T, key, system, user string, priority int) (cached, prompt int, prefill, first float64) {
			t.Helper()
			payload, err := json.Marshal(map[string]any{
				"cache_key":      key,
				"cache_priority": priority,
				"messages": []map[string]string{
					{"role": "system", "content": system},
					{"role": "user", "content": user},
				},
				"max_tokens":  8,
				"temperature": 0.2,
				"thinking":    false,
			})
			if err != nil {
				t.Fatalf("构造请求失败: %v", err)
			}
			modelID := os.Getenv("HT_INTEGRATION_CHAT_MODEL")
			if modelID == "" {
				modelID = "default_reasoning"
			}
			raw, err := Chat(modelID, string(payload), nil)
			if err != nil {
				t.Fatalf("对话失败: %v", err)
			}
			var out struct {
				Prompt  int     `json:"prompt_tokens"`
				Cached  int     `json:"cached_tokens"`
				Prefill float64 `json:"prefill_ms"`
				First   float64 `json:"first_token_ms"`
			}
			if err := json.Unmarshal([]byte(raw), &out); err != nil {
				t.Fatalf("结果不是合法 JSON: %v (%s)", err, raw)
			}
			return out.Cached, out.Prompt, out.Prefill, out.First
		}

		cachedA1, promptA1, prefillA1, firstA1 := ask(t, "kv_agent_a", sysA, "只回复数字 1", 1)
		cachedB1, _, prefillB1, _ := ask(t, "kv_agent_b", sysB, "只回复数字 2", 1)
		cachedA2, promptA2, prefillA2, firstA2 := ask(t, "kv_agent_a", sysA, "只回复数字 1", 1)

		t.Logf("A1 cached=%d/%d prefill=%.1fms first=%.1fms", cachedA1, promptA1, prefillA1, firstA1)
		t.Logf("B1 cached=%d prefill=%.1fms", cachedB1, prefillB1)
		t.Logf("A2 cached=%d/%d prefill=%.1fms first=%.1fms", cachedA2, promptA2, prefillA2, firstA2)

		if cachedA1 != 0 || cachedB1 != 0 {
			t.Fatalf("首次请求不应命中前缀缓存: A1=%d B1=%d", cachedA1, cachedB1)
		}
		if cachedA2 <= 0 {
			t.Fatalf("切回智能体后未命中前缀缓存: cached=%d/%d", cachedA2, promptA2)
		}

		// 档位 0（一次性智能体）：只在同一轮连续调用内复用现场 seq，
		// 换 key 即丢，再回来必须重新 prefill。
		cold1, coldPrompt1, _, _ := ask(t, "kv_agent_cold", sysA, "只回复数字 4", 0)
		ask(t, "kv_agent_a", sysA, "只回复数字 1", 1) // 切走：触发冷 key 丢弃与热点 key 落盘
		cold2, coldPrompt2, _, _ := ask(t, "kv_agent_cold", sysA, "只回复数字 4", 0)
		t.Logf("cold1 cached=%d/%d cold2 cached=%d/%d", cold1, coldPrompt1, cold2, coldPrompt2)
		if cold1 != 0 || cold2 != 0 {
			t.Fatalf("档位 0 的智能体不应跨 key 命中: cold1=%d cold2=%d", cold1, cold2)
		}
		if cachedA2 < promptA2/2 {
			t.Fatalf("命中长度过短: cached=%d prompt=%d", cachedA2, promptA2)
		}
		if prefillA2 >= prefillA1 {
			t.Fatalf("命中后预填充未变快: A1=%.1fms A2=%.1fms", prefillA1, prefillA2)
		}
	})

	// 模型卸载（切到绘图/音乐等占用同一槽位的模型时会发生）后，同一智能体的
	// 上下文快照应寄存并在重新装载时恢复，而不是从零 prefill。
	t.Run("kv_survives_unload", func(t *testing.T) {
		if os.Getenv("HT_INTEGRATION_PRIMARY") != "1" {
			t.Skip("未设置 HT_INTEGRATION_PRIMARY=1")
		}
		s := Scheduler()
		if s == nil {
			t.Fatal("调度器未初始化")
		}
		sys := "你是一个跨模型切换的测试助手。以下是长期稳定的规则说明：" +
			strings.Repeat("规则条目：回答保持简洁，不要展开无关内容。", 80)
		payload, err := json.Marshal(map[string]any{
			"cache_key":      "kv_reload_a",
			"cache_priority": 1,
			"messages": []map[string]string{
				{"role": "system", "content": sys},
				{"role": "user", "content": "只回复数字 3"},
			},
			"max_tokens":  8,
			"temperature": 0.2,
			"thinking":    false,
		})
		if err != nil {
			t.Fatalf("构造请求失败: %v", err)
		}
		ask := func(t *testing.T) (cached, prompt int) {
			t.Helper()
			modelID := os.Getenv("HT_INTEGRATION_CHAT_MODEL")
			if modelID == "" {
				modelID = "default_reasoning"
			}
			raw, err := Chat(modelID, string(payload), nil)
			if err != nil {
				t.Fatalf("对话失败: %v", err)
			}
			var out struct {
				Prompt int `json:"prompt_tokens"`
				Cached int `json:"cached_tokens"`
			}
			if err := json.Unmarshal([]byte(raw), &out); err != nil {
				t.Fatalf("结果不是合法 JSON: %v (%s)", err, raw)
			}
			return out.Cached, out.Prompt
		}

		// 先确保主模型处于卸载后的冷状态。
		if _, err := s.Unload("default_reasoning"); err != nil {
			t.Fatalf("卸载模型失败: %v", err)
		}
		cached1, prompt1 := ask(t)
		if cached1 != 0 {
			t.Fatalf("卸载后首次请求不应命中: cached=%d/%d", cached1, prompt1)
		}

		if _, err := s.Unload("default_reasoning"); err != nil {
			t.Fatalf("第二次卸载模型失败: %v", err)
		}
		cached2, prompt2 := ask(t)
		t.Logf("unload1 cached=%d/%d unload2 cached=%d/%d", cached1, prompt1, cached2, prompt2)
		if cached2 <= 0 {
			t.Fatalf("重新装载后未恢复上下文快照: cached=%d/%d", cached2, prompt2)
		}
		if cached2 < prompt2-1 {
			t.Fatalf("恢复的上下文过短: cached=%d prompt=%d", cached2, prompt2)
		}
	})

	// 图片以「内容哈希 + 真实位置」入键：同一张图片可以复用整个历史（含图片块），
	// 只有最后一个键需要重算以获得 logits。
	t.Run("kv_vision_prefix", func(t *testing.T) {
		if os.Getenv("HT_INTEGRATION_PRIMARY") != "1" {
			t.Skip("未设置 HT_INTEGRATION_PRIMARY=1")
		}
		imgPath := filepath.Join(root, "local_data/avatars/651d56a366ab9d30.jpg")
		data, err := os.ReadFile(imgPath)
		if err != nil {
			t.Skipf("测试图片缺失: %v", err)
		}
		uri := "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(data)
		// 每次运行用独立标识，避免上一次联调落盘的快照让「首次不应命中」误判。
		cacheKey := fmt.Sprintf("kv_vision_agent_%d", time.Now().UnixNano())
		payload, err := json.Marshal(map[string]any{
			"cache_key":      cacheKey,
			"cache_priority": 1,
			"messages": []map[string]any{{
				"role": "user",
				"content": []map[string]any{
					{"type": "text", "text": "用一句话描述这张图"},
					{"type": "image_url", "image_url": map[string]string{"url": uri}},
				},
			}},
			"max_tokens":  32,
			"temperature": 0.2,
			"thinking":    false,
		})
		if err != nil {
			t.Fatalf("构造请求失败: %v", err)
		}
		ask := func(t *testing.T) (cached, prompt int, prefill float64, text string) {
			t.Helper()
			raw, err := Chat("default_reasoning", string(payload), nil)
			if err != nil {
				t.Fatalf("图像理解失败: %v", err)
			}
			var out struct {
				Text    string  `json:"text"`
				Prompt  int     `json:"prompt_tokens"`
				Cached  int     `json:"cached_tokens"`
				Prefill float64 `json:"prefill_ms"`
			}
			if err := json.Unmarshal([]byte(raw), &out); err != nil {
				t.Fatalf("结果不是合法 JSON: %v (%s)", err, raw)
			}
			return out.Cached, out.Prompt, out.Prefill, strings.TrimSpace(out.Text)
		}

		cached1, prompt1, prefill1, text1 := ask(t)
		cached2, prompt2, prefill2, text2 := ask(t)
		t.Logf("vision1 cached=%d/%d prefill=%.1fms text=%q", cached1, prompt1, prefill1, text1)
		t.Logf("vision2 cached=%d/%d prefill=%.1fms text=%q", cached2, prompt2, prefill2, text2)

		if text1 == "" || text2 == "" {
			t.Fatalf("图像理解正文为空: %q / %q", text1, text2)
		}
		if cached1 != 0 {
			t.Fatalf("首次图片请求不应命中: cached=%d/%d", cached1, prompt1)
		}
		if cached2 <= 0 {
			t.Fatalf("再次图片请求未复用历史: cached=%d/%d", cached2, prompt2)
		}
		if cached2 >= prompt2 {
			t.Fatalf("全量命中仍应重算最后一个键: cached=%d prompt=%d", cached2, prompt2)
		}
		// qwen4exp 的 MTP 投机窗口会重算末尾几个 token（实测 53 token 的 prompt 复用 50 个），
		// 允许窗口内的少量重算，其余含图历史必须整段复用。
		if cached2 < prompt2-4 {
			t.Fatalf("含图历史未整段复用: cached=%d prompt=%d", cached2, prompt2)
		}
	})

	t.Run("no_default_truncation", func(t *testing.T) {
		if os.Getenv("HT_INTEGRATION_PRIMARY") != "1" {
			t.Skip("未设置 HT_INTEGRATION_PRIMARY=1")
		}
		// 不传 max_tokens：生成只能由 EOG 或上下文余量收尾，
		// 不允许再被引擎内部固定上限截断。
		start := time.Now()
		raw, err := Chat("default_reasoning",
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
		raw, err := Chat("default_reasoning",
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
		raw, err := Chat("default_reasoning",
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
		raw, err := Chat("default_reasoning", req, nil)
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
		raw, err := Chat("default_reasoning", req, nil)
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
		raw, err := Chat("default_reasoning", req, nil)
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
		raw, err := Chat("default_reasoning", req, nil)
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
		t.Logf("image sha256=%x", sha256.Sum256(pngBytes))

		// 超分：验证 ht_image_upscale 在同一图像槽位上可独立执行。
		upReq, _ := json.Marshal(map[string]any{"image": base64.StdEncoding.EncodeToString(pngBytes)})
		upRaw, err := UpscaleImage("", string(upReq))
		if err != nil {
			t.Fatalf("超分失败: %v", err)
		}
		var upOut struct {
			Images []string `json:"images"`
			Width  int      `json:"width"`
			Height int      `json:"height"`
		}
		if err := json.Unmarshal([]byte(upRaw), &upOut); err != nil || len(upOut.Images) == 0 {
			t.Fatalf("超分结果非法: err=%v raw=%s", err, upRaw)
		}
		upBytes, err := base64.StdEncoding.DecodeString(upOut.Images[0])
		if err != nil {
			t.Fatalf("超分结果解码失败: %v", err)
		}
		if _, err := png.Decode(bytes.NewReader(upBytes)); err != nil {
			t.Fatalf("超分结果不是 PNG: %v", err)
		}
		t.Logf("upscale bytes=%d size=%dx%d sha256=%x", len(upBytes), upOut.Width, upOut.Height,
			sha256.Sum256(upBytes))

		// 跨类型切换：出图后立刻回到 LLM，验证 GPU 槽互斥。
		reply, err := Chat("default_reasoning",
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

	t.Run("image_pixel_paths", func(t *testing.T) {
		if os.Getenv("HT_INTEGRATION_IMAGE") != "1" {
			t.Skip("未设置 HT_INTEGRATION_IMAGE=1")
		}
		if !ImageEnabled() {
			t.Skip("图像引擎未启用")
		}
		// 句柄机制引入前的历史实现已无从复核，这里用当前实现作为对照：
		// 生成/放大入口直接读取原图字节，本身就是「不叠印、不限边」的形态。
		// 参考图故意取长边 1152（大于视觉理解默认 1024），同一 ref+seed 跑两次，
		// 两次 sha256 必须一致且输出尺寸跟随参考图，证明没有走媒体层定档。
		const refWidth, refHeight = 1152, 640
		ref := image.NewRGBA(image.Rect(0, 0, refWidth, refHeight))
		for i := range ref.Pix {
			ref.Pix[i] = byte((i*37 + (i/4)*11) & 0xff)
		}
		for i := 3; i < len(ref.Pix); i += 4 {
			ref.Pix[i] = 0xff
		}
		refBuf := &bytes.Buffer{}
		if err := png.Encode(refBuf, ref); err != nil {
			t.Fatalf("构造参考图失败: %v", err)
		}
		const seed = 20261203
		runEdit := func() []byte {
			req := fmt.Sprintf(`{"prompt":"keep the composition, shift the palette to teal",`+
				`"width":%d,"height":%d,"steps":2,"seed":%d,"init_image":%q}`,
				refWidth, refHeight, seed, base64.StdEncoding.EncodeToString(refBuf.Bytes()))
			raw, err := GenerateImage("", req, nil)
			if err != nil {
				t.Fatalf("图生图失败: %v", err)
			}
			var out struct {
				Images []string `json:"images"`
			}
			if err := json.Unmarshal([]byte(raw), &out); err != nil || len(out.Images) == 0 {
				t.Fatalf("图生图结果非法: err=%v raw=%s", err, raw)
			}
			pix, err := base64.StdEncoding.DecodeString(out.Images[0])
			if err != nil {
				t.Fatalf("图生图结果解码失败: %v", err)
			}
			return pix
		}
		edit1 := runEdit()
		edit2 := runEdit()
		cfg, _, err := image.DecodeConfig(bytes.NewReader(edit1))
		if err != nil {
			t.Fatalf("图生图结果不是图片: %v", err)
		}
		if cfg.Width != refWidth || cfg.Height != refHeight {
			t.Fatalf("图生图输出尺寸应跟随参考图 %dx%d，实得 %dx%d",
				refWidth, refHeight, cfg.Width, cfg.Height)
		}
		h1, h2 := sha256.Sum256(edit1), sha256.Sum256(edit2)
		if h1 != h2 {
			t.Fatalf("同一参考图与 seed 的图生图 sha256 不一致: %x vs %x", h1, h2)
		}
		t.Logf("pixel_paths img2img ref=%dx%d seed=%d sha256=%x", refWidth, refHeight, seed, h1)

		base64Edit := base64.StdEncoding.EncodeToString(edit1)
		runUpscale := func() ([]byte, int, int) {
			raw, err := UpscaleImage("", fmt.Sprintf(`{"image":%q}`, base64Edit))
			if err != nil {
				t.Fatalf("放大失败: %v", err)
			}
			var out struct {
				Images []string `json:"images"`
				Width  int      `json:"width"`
				Height int      `json:"height"`
			}
			if err := json.Unmarshal([]byte(raw), &out); err != nil || len(out.Images) == 0 {
				t.Fatalf("放大结果非法: err=%v raw=%s", err, raw)
			}
			pix, err := base64.StdEncoding.DecodeString(out.Images[0])
			if err != nil {
				t.Fatalf("放大结果解码失败: %v", err)
			}
			return pix, out.Width, out.Height
		}
		up1, w1, hgt1 := runUpscale()
		up2, w2, hgt2 := runUpscale()
		if w1 != refWidth*4 || hgt1 != refHeight*4 || w2 != w1 || hgt2 != hgt1 {
			t.Fatalf("4x 放大尺寸不符: %dx%d / %dx%d，want %dx%d",
				w1, hgt1, w2, hgt2, refWidth*4, refHeight*4)
		}
		u1, u2 := sha256.Sum256(up1), sha256.Sum256(up2)
		if u1 != u2 {
			t.Fatalf("同一输入的 4x 放大 sha256 不一致: %x vs %x", u1, u2)
		}
		t.Logf("pixel_paths upscale in=%dx%d out=%dx%d sha256=%x", refWidth, refHeight, w1, hgt1, u1)
	})

	t.Run("video", func(t *testing.T) {
		if os.Getenv("HT_INTEGRATION_VIDEO") != "1" {
			t.Skip("未设置 HT_INTEGRATION_VIDEO=1")
		}
		if !ImageEnabled() {
			t.Skip("图像引擎未启用")
		}
		model := os.Getenv("HT_INTEGRATION_VIDEO_MODEL")
		if model == "" {
			model = "minimax-h3"
		}
		prompt := os.Getenv("HT_INTEGRATION_VIDEO_PROMPT")
		if prompt == "" {
			prompt = "清晨的金色阳光穿过薄雾照进安静的木屋，一只橘猫从窗台轻轻跳下，镜头缓慢推近，伴有窗外的鸟鸣和轻柔的风声。"
		}
		width, height := envInt("HT_INTEGRATION_VIDEO_WIDTH", 1344), envInt("HT_INTEGRATION_VIDEO_HEIGHT", 768)
		frames, steps := envInt("HT_INTEGRATION_VIDEO_FRAMES", 124), envInt("HT_INTEGRATION_VIDEO_STEPS", 20)
		body := map[string]any{
			"prompt": prompt, "width": width, "height": height,
			"frames": frames, "steps": steps, "seed": envInt("HT_INTEGRATION_VIDEO_SEED", 20261229),
		}
		if path := os.Getenv("HT_INTEGRATION_VIDEO_INIT"); path != "" {
			img, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("读取首帧失败: %v", err)
			}
			body["init_image"] = base64.StdEncoding.EncodeToString(img)
		}
		if path := os.Getenv("HT_INTEGRATION_VIDEO_END"); path != "" {
			img, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("读取尾帧失败: %v", err)
			}
			body["end_image"] = base64.StdEncoding.EncodeToString(img)
		}
		if v := os.Getenv("HT_INTEGRATION_VIDEO_SAMPLER"); v != "" {
			body["sampler"] = v
		}
		if v := os.Getenv("HT_INTEGRATION_VIDEO_SCHEDULER"); v != "" {
			body["scheduler"] = v
		}
		if v := os.Getenv("HT_INTEGRATION_VIDEO_REF_IMAGES"); v != "" {
			var refs []string
			for _, path := range strings.Split(v, ";") {
				path = strings.TrimSpace(path)
				if path == "" {
					continue
				}
				img, err := os.ReadFile(path)
				if err != nil {
					t.Fatalf("读取参考图失败: %v", err)
				}
				refs = append(refs, base64.StdEncoding.EncodeToString(img))
			}
			if len(refs) > 0 {
				body["ref_images"] = refs
			}
		}
		if v := os.Getenv("HT_INTEGRATION_VIDEO_REF_AUDIOS"); v != "" {
			var refs []string
			for _, path := range strings.Split(v, ";") {
				path = strings.TrimSpace(path)
				if path != "" {
					refs = append(refs, path)
				}
			}
			if len(refs) > 0 {
				body["ref_audios"] = refs
			}
		}
		if v := os.Getenv("HT_INTEGRATION_VIDEO_REF_VIDEOS"); v != "" {
			var refs []string
			for _, path := range strings.Split(v, ";") {
				path = strings.TrimSpace(path)
				if path != "" {
					refs = append(refs, path)
				}
			}
			if len(refs) > 0 {
				body["ref_videos"] = refs
			}
		}
		if os.Getenv("HT_INTEGRATION_VIDEO_HIRES") == "1" {
			hires := map[string]any{
				"enabled":            true,
				"upscaler":           os.Getenv("HT_INTEGRATION_VIDEO_HIRES_UPSCALER"),
				"scale":              envFloat("HT_INTEGRATION_VIDEO_HIRES_SCALE", 2.0),
				"denoising_strength": envFloat("HT_INTEGRATION_VIDEO_HIRES_DENOISE", 0.4),
				"steps":              envInt("HT_INTEGRATION_VIDEO_HIRES_STEPS", 8),
			}
			if hires["upscaler"] == "" {
				hires["upscaler"] = "latent"
			}
			if v := os.Getenv("HT_INTEGRATION_VIDEO_HIRES_MODEL"); v != "" {
				hires["model_path"] = v
			}
			if v := envInt("HT_INTEGRATION_VIDEO_HIRES_TW", 0); v > 0 {
				hires["target_width"] = v
			}
			if v := envInt("HT_INTEGRATION_VIDEO_HIRES_TH", 0); v > 0 {
				hires["target_height"] = v
			}
			body["hires"] = hires
		}
		req, _ := json.Marshal(body)
		var lastStep, lastTotal int
		start := time.Now()
		raw, err := GenerateImage(model, string(req), func(step, total int) {
			lastStep, lastTotal = step, total
			t.Logf("video progress %d/%d (%s)", step, total, time.Since(start).Round(time.Second))
		})
		elapsed := time.Since(start)
		if err != nil {
			t.Fatalf("视频生成失败: %v", err)
		}
		var out struct {
			VideoB64 string `json:"video_b64"`
			Mime     string `json:"mime"`
			Width    int    `json:"width"`
			Height   int    `json:"height"`
			Frames   int    `json:"frames"`
			FPS      int    `json:"fps"`
			HasAudio bool   `json:"has_audio"`
			Seed     int64  `json:"seed"`
		}
		if err := json.Unmarshal([]byte(raw), &out); err != nil {
			t.Fatalf("视频结果不是合法 JSON: %v", err)
		}
		if out.VideoB64 == "" {
			t.Fatalf("视频结果为空: %s", raw)
		}
		avi, err := base64.StdEncoding.DecodeString(out.VideoB64)
		if err != nil {
			t.Fatalf("视频 base64 解码失败: %v", err)
		}
		if len(avi) < 100_000 || string(avi[0:4]) != "RIFF" || string(avi[8:12]) != "AVI " {
			t.Fatalf("视频结果不是有效 AVI: bytes=%d", len(avi))
		}
		if out.Width <= 0 || out.Height <= 0 || out.Frames < 5 || out.FPS <= 0 {
			t.Fatalf("视频元数据非法: %+v", out)
		}
		t.Logf("video bytes=%d %dx%d frames=%d fps=%d audio=%v elapsed=%s last_step=%d/%d sha256=%x",
			len(avi), out.Width, out.Height, out.Frames, out.FPS, out.HasAudio, elapsed, lastStep, lastTotal, sha256.Sum256(avi[:min(len(avi), 1<<20)]))
		if path := os.Getenv("HT_INTEGRATION_VIDEO_OUT"); path != "" {
			if err := os.WriteFile(path, avi, 0o644); err != nil {
				t.Fatalf("写出视频失败: %v", err)
			}
			t.Logf("video saved: %s", path)
		}
	})

	t.Run("tts_qwen", func(t *testing.T) {
		if os.Getenv("HT_INTEGRATION_SPEECH") != "1" {
			t.Skip("未设置 HT_INTEGRATION_SPEECH=1")
		}
		wav := filepath.Join(root, "environment/test/tests/selenode/tts_samples/clone_verify.wav")
		data, err := os.ReadFile(wav)
		if err != nil {
			t.Skipf("参考音频缺失: %v", err)
		}
		req := fmt.Sprintf(`{"text":"你好，这是统一语音引擎的测试。","lang":"zh","ref_wav_b64":%q}`,
			base64.StdEncoding.EncodeToString(data))
		raw, err := SpeechSynthesize("default_voice", req)
		if err != nil {
			t.Fatalf("Qwen 合成失败: %v", err)
		}
		assertSamples(t, raw, 12)
	})

	t.Run("omnivoice-base", func(t *testing.T) {
		if os.Getenv("HT_INTEGRATION_SPEECH") != "1" {
			t.Skip("未设置 HT_INTEGRATION_SPEECH=1")
		}
		req := `{"text":"你好，这是统一语音引擎的测试。","lang":"zh","instruct":"female, young adult, moderate pitch"}`
		raw, err := SpeechSynthesize("omnivoice-base", req)
		if err != nil {
			t.Fatalf("OmniVoice 合成失败: %v", err)
		}
		assertSamples(t, raw, 20)
	})

	t.Run("unload", func(t *testing.T) {
		s := Scheduler()
		if s == nil {
			t.Fatal("调度器为空")
		}
		unloaded, err := s.Unload("default_reasoning")
		if err != nil {
			t.Fatalf("卸载失败: %v", err)
		}
		t.Logf("unloaded=%v", unloaded)
		for _, st := range s.Status() {
			t.Logf("slot=%s model=%s loaded=%v", st.Slot, st.Model, st.Loaded)
		}
	})
}

// envInt 读取整数环境变量；缺省或非法时返回 fallback。
func envInt(key string, fallback int) int {
	if v, err := strconv.Atoi(strings.TrimSpace(os.Getenv(key))); err == nil && v > 0 {
		return v
	}
	return fallback
}

// envFloat 读取浮点环境变量；缺省或非法时返回 fallback。
func envFloat(key string, fallback float64) float64 {
	if v, err := strconv.ParseFloat(strings.TrimSpace(os.Getenv(key)), 64); err == nil && v > 0 {
		return v
	}
	return fallback
}

// assertSamples 校验语音合成结果 JSON 含非空 PCM，并限制短句的合理时长。
func assertSamples(t *testing.T, raw string, maxSeconds float64) {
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
	sec := float64(out.NSamples) / float64(out.SampleRate)
	if sec > maxSeconds {
		t.Fatalf("语音时长失控：%.2fs > %.0fs（疑似未在 EOS 停止）", sec, maxSeconds)
	}
	t.Logf("speech samples=%d rate=%d duration=%.2fs", out.NSamples, out.SampleRate, sec)
}
