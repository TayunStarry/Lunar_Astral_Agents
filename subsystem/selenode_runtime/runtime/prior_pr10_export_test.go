package runtime

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestPR10ExportCaptions exports concise detailed Chinese captions for every
// image under local_data/multimedia via the local runtime tool model, using
// 640px JPEG derivatives to keep vision prefill fast. Resumable.
func TestPR10ExportCaptions(t *testing.T) {
	if os.Getenv("PR10_CAPTION_EXPORT") != "1" {
		t.Skip("未设置 PR10_CAPTION_EXPORT=1")
	}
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
	dataDir := filepath.Join(root, "environment/training/projects/priori_routing/pr10_data")
	outDir := filepath.Join(dataDir, "runtime_export")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	indexPath := filepath.Join(dataDir, "images_index.json")
	var index []struct {
		Idx  int    `json:"idx"`
		Rel  string `json:"rel"`
		Jpg  string `json:"jpg"`
	}
	rawIdx, err := os.ReadFile(indexPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(rawIdx, &index); err != nil {
		t.Fatal(err)
	}
	outPath := filepath.Join(outDir, "captions_all.jsonl")
	done := map[string]bool{}
	if entries, err := os.ReadDir(outDir); err == nil {
		for _, e := range entries {
			if !strings.HasPrefix(e.Name(), "shard_") && e.Name() != "captions_all.jsonl" {
				continue
			}
			if !strings.HasSuffix(e.Name(), ".jsonl") {
				continue
			}
			raw, err := os.ReadFile(filepath.Join(outDir, e.Name()))
			if err != nil {
				continue
			}
			sc := bufio.NewScanner(strings.NewReader(string(raw)))
			sc.Buffer(make([]byte, 1024*1024), 1024*1024)
			for sc.Scan() {
				var rec struct {
					Rel string `json:"rel"`
				}
				if json.Unmarshal(sc.Bytes(), &rec) == nil && rec.Rel != "" {
					done[rec.Rel] = true
				}
			}
		}
	}
	shardIdx, _ := strconv.Atoi(os.Getenv("PR10_SHARD_INDEX"))
	shardTotal, _ := strconv.Atoi(os.Getenv("PR10_SHARD_TOTAL"))
	if shardTotal <= 0 {
		shardTotal = 1
	}
	var mine []int
	for i, item := range index {
		if i%shardTotal != shardIdx || done[item.Rel] {
			continue
		}
		mine = append(mine, i)
	}
	t.Logf("shard %d/%d total_images=%d todo=%d done=%d", shardIdx, shardTotal, len(index), len(mine), len(done))
	if len(mine) == 0 {
		return
	}
	if err := Init(filepath.Join(root, "local_data/config/models.yaml"), filepath.Join(root, "local_data/engine/selenode_runtime.dll")); err != nil {
		t.Fatalf("init: %v", err)
	}
	defer Shutdown()

	f, err := os.OpenFile(outPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	enc := json.NewEncoder(f)
	enc.SetEscapeHTML(false)

	prompt := "请用一句40-70字的中文客观描述这张图片的主体、外观、动作、环境场景与风格；有清晰可读的文字请引用关键文字，不推测看不到的信息。"
	start := time.Now()
	for i, idx := range mine {
		item := index[idx]
		full := filepath.Join(dataDir, "images_640", item.Jpg)
		data, err := os.ReadFile(full)
		if err != nil {
			t.Fatalf("read %s: %v", full, err)
		}
		payload, _ := json.Marshal(map[string]any{
			"messages": []any{map[string]any{"role": "user", "content": []any{
				map[string]any{"type": "text", "text": prompt},
				map[string]any{"type": "image_url", "image_url": map[string]any{
					"url": "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(data),
				}},
			}}},
			"thinking": false, "max_tokens": 72, "temperature": 0.0, "top_p": 1.0, "top_k": 1, "repeat_penalty": 1.05,
			"cache_key": "pr10-caption-" + strconv.Itoa(shardIdx), "cache_priority": 0,
		})
		t0 := time.Now()
		raw, err := Chat("default_tool", string(payload), nil)
		if err != nil {
			t.Logf("caption failed %s: %v", item.Rel, err)
			continue
		}
		var out struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal([]byte(raw), &out); err != nil {
			t.Logf("parse failed %s: %v", item.Rel, err)
			continue
		}
		rec := map[string]any{"rel": item.Rel, "idx": idx, "caption": strings.TrimSpace(out.Text), "ms": time.Since(t0).Milliseconds()}
		if err := enc.Encode(rec); err != nil {
			t.Fatal(err)
		}
		if (i+1)%10 == 0 || i == 0 {
			t.Logf("shard %d: %d/%d elapsed=%.0fs last=%s %dms", shardIdx, i+1, len(mine), time.Since(start).Seconds(), item.Rel, time.Since(t0).Milliseconds())
		}
	}
	t.Logf("shard %d finished %d images in %.0fs", shardIdx, len(mine), time.Since(start).Seconds())
}