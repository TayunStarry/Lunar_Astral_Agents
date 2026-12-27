package runtime

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPR10ProbeChatSpeed(t *testing.T) {
	root := `D:\Lunar_Astral_Agents`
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
	if err := Init(filepath.Join(root, "local_data/config/models.yaml"), filepath.Join(root, "local_data/engine/selenode_runtime.dll")); err != nil {
		t.Fatalf("init: %v", err)
	}
	defer Shutdown()
	data, err := os.ReadFile(filepath.Join(root, `pr10_data/images_640/0000.jpg`))
	if err != nil {
		// fallback to known resized path
		data, err = os.ReadFile(filepath.Join(root, `environment/training/projects/priori_routing/pr10_data/images_640/0400.jpg`))
		if err != nil { t.Fatal(err) }
	}
	prompt := "请用一句40-70字的中文客观描述这张图片的主体、外观、动作、环境场景与风格；有清晰可读的文字请引用关键文字，不推测看不到的信息。"
	baseMsgs := []any{map[string]any{"role": "user", "content": []any{
		map[string]any{"type": "text", "text": prompt},
		map[string]any{"type": "image_url", "image_url": map[string]any{"url": "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(data)}},
	}}}
	mk := func(extra map[string]any) string {
		m := map[string]any{
			"messages": baseMsgs, "thinking": false, "max_tokens": 72, "temperature": 0.0,
			"top_p": 1.0, "top_k": 1, "repeat_penalty": 1.05,
			"cache_key": "pr10-probe-cache", "cache_priority": 0,
		}
		for k, v := range extra { m[k] = v }
		b, _ := json.Marshal(m)
		return string(b)
	}
	t0 := time.Now()
	raw, err := Chat("default_tool", mk(nil), nil)
	if err != nil { t.Fatalf("caption: %v", err) }
	var out struct{ Text string `json:"text"` }
	_ = json.Unmarshal([]byte(raw), &out)
	t.Logf("caption elapsed=%v text=%q", time.Since(t0), out.Text)

	t0 = time.Now()
	raw2, err := Chat("default_tool", mk(map[string]any{"max_tokens": 1, "return_token_hidden": true}), nil)
	if err != nil { t.Fatalf("hidden: %v", err) }
	var o2 struct{ Width int `json:"token_hidden_width"`; B64 string `json:"token_hidden_b64"`; Text string `json:"text"` }
	_ = json.Unmarshal([]byte(raw2), &o2)
	t.Logf("hidden-after-caption elapsed=%v width=%d b64len=%d text=%q", time.Since(t0), o2.Width, len(o2.B64), o2.Text)
}