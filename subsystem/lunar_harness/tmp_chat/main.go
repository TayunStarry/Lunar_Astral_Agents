package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"LunarSubsystem/LunarHarness/engine/selenode/runtime"
)

func main() {
	root := `D:\Lunar_Astral_Agents`
	_ = os.Chdir(root)
	id := "primary_reasoning"
	prompt := "只回复两个字：收到"
	maxTokens := 16
	temp := 0.2
	if len(os.Args) > 1 {
		id = os.Args[1]
	}
	if len(os.Args) > 2 {
		prompt = os.Args[2]
	}
	if len(os.Args) > 3 {
		if n, err := strconv.Atoi(os.Args[3]); err == nil {
			maxTokens = n
		}
	}
	if len(os.Args) > 4 {
		if v, err := strconv.ParseFloat(os.Args[4], 64); err == nil {
			temp = v
		}
	}
	if err := runtime.Init(filepath.Join(root, "local_data/config/models.yaml"),
		filepath.Join(root, "local_data/engine/selenode_runtime.dll")); err != nil {
		panic(err)
	}
	defer runtime.Shutdown()
	req := map[string]any{
		"messages":    []map[string]string{{"role": "user", "content": prompt}},
		"max_tokens":  maxTokens,
		"temperature":  temp,
		"thinking":    false,
	}
	body, _ := json.Marshal(req)
	start := time.Now()
	tokens := 0
	raw, err := runtime.Chat(id, string(body), func(kind, text string) bool {
		if kind == "token" {
			tokens++
		}
		return true
	})
	elapsed := time.Since(start)
	fmt.Printf("chat elapsed=%s err=%v streamed_tokens=%d\nraw=%s\n", elapsed, err, tokens, raw)
}

