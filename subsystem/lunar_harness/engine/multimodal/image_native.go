package multimodal

// image_native.go 统一推理引擎的图像生成分支：进程内出图，批量与超分同样在进程内完成。

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/taskprogress"
	"LunarSubsystem/LunarHarness/protocol/agentbase"
)

// generateImageNative 调用统一引擎完成一次文生图/图生图，返回逐张落盘的路径。
// batch>1 时按顺序写入 outPath、outPath_2、outPath_3……；
// 需要超分时对每张图调用 ht_image_upscale，不再启动外部进程。
func generateImageNative(task GenerateTask, width, height, steps int, outPath string, onProgress func(step, total int)) ([]string, error) {
	batch := task.BatchSize
	if batch < 1 {
		batch = 1
	}
	req := map[string]any{
		"prompt":          task.Prompt,
		"negative_prompt": task.NegativePrompt,
		"width":           width,
		"height":          height,
		"steps":           steps,
		"cfg_scale":       task.CfgScale,
		"seed":            task.Seed,
		"batch":           batch,
	}
	if task.InitImg != "" && task.InitImg != "null" {
		initPath := filepath.Join(config.LocalDir, task.InitImg)
		data, err := os.ReadFile(initPath)
		if err != nil {
			return nil, fmt.Errorf("读取参考图失败: %w", err)
		}
		req["init_image"] = base64.StdEncoding.EncodeToString(data)
		req["strength"] = task.Strength
	}
	body, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}

	raw, err := agentbase.GenerateImage(context.Background(), string(body), onProgress)
	if err != nil {
		return nil, err
	}
	var out struct {
		Images []string `json:"images"`
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, fmt.Errorf("解析图像结果失败: %w", err)
	}
	if len(out.Images) == 0 {
		return nil, fmt.Errorf("图像结果为空")
	}

	paths := make([]string, 0, len(out.Images))
	for i, encoded := range out.Images {
		png, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			return nil, fmt.Errorf("解码图像失败: %w", err)
		}
		if task.AllowSuperResolution {
			taskprogress.SetPercent(imageTaskKey(task.ID), "超分辨率重建", 96)
			png, err = upscaleNative(png)
			if err != nil {
				return nil, err
			}
		}
		path := batchOutputPath(outPath, i)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return nil, err
		}
		if err := os.WriteFile(path, png, 0o644); err != nil {
			return nil, err
		}
		paths = append(paths, path)
	}
	return paths, nil
}

// upscaleNative 通过统一引擎放大一张 PNG，返回放大后的 PNG 字节。
func upscaleNative(png []byte) ([]byte, error) {
	req, err := json.Marshal(map[string]string{
		"image": base64.StdEncoding.EncodeToString(png),
	})
	if err != nil {
		return nil, err
	}
	raw, err := agentbase.UpscaleImage(context.Background(), string(req))
	if err != nil {
		return nil, fmt.Errorf("超分失败: %w", err)
	}
	var out struct {
		Images []string `json:"images"`
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, fmt.Errorf("解析超分结果失败: %w", err)
	}
	if len(out.Images) == 0 {
		return nil, fmt.Errorf("超分结果为空")
	}
	return base64.StdEncoding.DecodeString(out.Images[0])
}

// batchOutputPath 第 i 张图（0 基）的落盘路径：首张沿用原路径，其余追加序号。
func batchOutputPath(base string, i int) string {
	if i == 0 {
		return base
	}
	ext := filepath.Ext(base)
	return fmt.Sprintf("%s_%d%s", strings.TrimSuffix(base, ext), i+1, ext)
}

func imageTaskKey(taskID string) string { return "image:" + taskID }

// shortImageLabel 为进度列表生成简短可读的绘画标题。
func shortImageLabel(prompt string) string {
	clean := strings.Join(strings.Fields(prompt), " ")
	runes := []rune(clean)
	if len(runes) == 0 {
		return "等待提示词"
	}
	if len(runes) > 24 {
		return string(runes[:24]) + "…"
	}
	return clean
}
