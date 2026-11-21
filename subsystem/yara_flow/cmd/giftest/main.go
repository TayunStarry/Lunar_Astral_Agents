package main

import (
	"fmt"
	"os"

	"YaraFlow/internal/llm"
	"YaraFlow/internal/processor/tool"
)

// giftest 对比两种 GIF 动图喂给 VLM 的方式：
//
//	A. 拼接条带（当前线上行为）：PreprocessImage 把抽帧横向拼成一条带，再进 AnalyzeImage
//	B. 抽帧多图（新方案）：ExtractAnimationFrames 抽出多张关键帧，同一次请求内喂多张图，再进 AnalyzeImages
//
// 用法：giftest <图片文件>
func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: giftest <image-file>")
		os.Exit(1)
	}
	src := os.Args[1]

	data, err := os.ReadFile(src)
	if err != nil {
		fmt.Fprintln(os.Stderr, "read:", err)
		os.Exit(1)
	}

	// 加载 VLM 配置
	if err := llm.LoadConfig(); err != nil {
		fmt.Fprintln(os.Stderr, "load llm config:", err)
		os.Exit(1)
	}
	modelCfg, provider, err := llm.GetModelConfig("vlm")
	if err != nil {
		fmt.Fprintln(os.Stderr, "get vlm model:", err)
		os.Exit(1)
	}

	vp := llm.NewOpenAIVisionProvider(llm.VisionConfig{
		BaseURL:    provider.BaseURL,
		APIKey:     provider.APIKey,
		Model:      modelCfg.ModelIdentifier,
		Timeout:    120,
		MaxRetries: 1,
	})
	fmt.Printf("== 模型：%s (%s)\n\n", modelCfg.ModelIdentifier, provider.BaseURL)

	visionRules := "请用中文描述图片内容。如有文字请概括。留意主题和直观感受。输出一段平文本，最多100字，不要分点。"

	// A. 拼接条带
	concat, err := tool.PreprocessImage(data)
	if err != nil {
		fmt.Fprintln(os.Stderr, "preprocess:", err)
	} else {
		fmt.Printf("--- A. 拼接条带 (%d bytes) ---\n", len(concat))
		resA, errA := vp.AnalyzeImage(concat, visionRules)
		if errA != nil {
			fmt.Println("ERR:", errA)
		} else {
			fmt.Println(resA)
		}
		fmt.Println()
	}

	// B. 抽帧多图
	frames, err := tool.ExtractAnimationFrames(data)
	if err != nil {
		fmt.Fprintln(os.Stderr, "extract frames:", err)
		os.Exit(1)
	}
	fmt.Printf("--- B. 抽帧多图 (%d 张) ---\n", len(frames))
	resB, errB := vp.AnalyzeImages(frames, visionRules)
	if errB != nil {
		fmt.Println("ERR:", errB)
	} else {
		fmt.Println(resB)
	}
	fmt.Println()

	if len(frames) == 1 {
		fmt.Println("说明：该图为静态图，两条路径输入相同（单张图），结果应基本一致。")
	}
}
