package multimodal

import (
	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/logger"
	"LunarSubsystem/LunarHarness/engine/sound"
	"LunarSubsystem/LunarHarness/engine/taskprogress"
	"LunarSubsystem/LunarHarness/protocol/agentbase"
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// 产品产出统一根目录与分类子目录（相对 local_data，与 Art Studio / 音乐模块保持一致）：
//   - multimedia/generated/images       图像（文生图 / 图生图 / 超分）
//   - multimedia/generated/music        单曲与配音
//   - multimedia/generated/videos       视频成片
//   - multimedia/generated/mv/<作品名>/  音乐 MV 作品目录
//   - multimedia/generated/performances/<作品名>/ 演出作品目录
const (
	generatedRoot         = "multimedia/generated"
	generatedImagesSubdir = "images"
)

// StartTaskProcessor 启动任务处理协程
func StartTaskProcessor() {
	go func() {
		for task := range TaskQueue {
			ProcessTask(task)
		}
	}()
}

// normalizeOutputSubdir 归一化输出子目录（相对 multimedia/generated）：
// 允许单层作品目录或多层分类路径（如 mv/<作品名>），逐段去掉 Windows 非法字符；
// 含 .. 等越级段时返回空串，由调用方回退到默认的图像产出目录。
func normalizeOutputSubdir(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	raw = strings.ReplaceAll(raw, "\\", "/")
	segments := strings.Split(raw, "/")
	cleaned := make([]string, 0, len(segments))
	for _, segment := range segments {
		segment = strings.TrimSpace(segment)
		if segment == "" || segment == "." {
			continue
		}
		if segment == ".." {
			return ""
		}
		segment = strings.Map(func(r rune) rune {
			switch r {
			case '<', '>', ':', '"', '/', '\\', '|', '?', '*':
				return -1
			}
			if r < 0x20 {
				return -1
			}
			return r
		}, segment)
		segment = strings.Trim(segment, " .")
		if segment == "" || segment == "." || segment == ".." {
			continue
		}
		cleaned = append(cleaned, segment)
	}
	return strings.Join(cleaned, "/")
}

// CreateGenerateTask 创建生成任务
func CreateGenerateTask(prompt, negativePrompt string, batchSize, width, height, steps int, strength, cfgScale float64, seed int64, initImg string, allowSuperResolution bool, outputSubdir string) (*GenerateTask, int) {
	taskID := fmt.Sprintf("task_%d", time.Now().UnixNano())
	task := &GenerateTask{
		ID:                   taskID,
		Prompt:               prompt,
		NegativePrompt:       negativePrompt,
		BatchSize:            batchSize,
		Width:                width,
		Height:               height,
		Strength:             strength,
		Steps:                steps,
		Seed:                 seed,
		CfgScale:             cfgScale,
		InitImg:              initImg,
		AllowSuperResolution: allowSuperResolution,
		OutputSubdir:         outputSubdir,
		CreatedAt:            time.Now(),
		Status:               "queued",
	}

	// 存储任务状态
	TaskStatusMu.Lock()
	TaskStatus[taskID] = task
	TaskStatusMu.Unlock()

	// 将任务加入队列
	select {
	case TaskQueue <- *task:
		return task, len(TaskQueue)
	default:
		return nil, -1
	}
}

// ProcessTask 处理单个任务：统一推理引擎进程内出图（含批量与超分）。
func ProcessTask(task GenerateTask) {
	taskID := task.ID

	// 更新任务状态为运行中
	TaskStatusMu.Lock()
	task.Status = "running"
	TaskStatus[taskID] = &task
	TaskStatusMu.Unlock()
	logger.Info(LogModuleDraw, "开始处理任务: %s", taskID)
	taskprogress.Begin(imageTaskKey(taskID), imageTaskLabel(task.Prompt))

	// 构建输出文件名
	timestamp := time.Now().Format("20060102_150405")
	outputFilename := fmt.Sprintf("%s.png", timestamp)
	// 统一产出规范：默认图像落在 multimedia/generated/images；
	// 传入 OutputSubdir（如 MV 分镜的 mv/<作品名>）时落对应作品子目录。
	baseDir := filepath.Join(config.LocalDir, filepath.FromSlash(generatedRoot))
	outputDir := filepath.Join(baseDir, generatedImagesSubdir)
	if subdir := normalizeOutputSubdir(task.OutputSubdir); subdir != "" {
		outputDir = filepath.Join(baseDir, filepath.FromSlash(subdir))
	}
	outputPath := filepath.Join(outputDir, outputFilename)
	if err := os.MkdirAll(outputDir, 0755); err != nil {
		finishImageTask(&task, err, nil)
		return
	}

	// 归一化请求参数：尺寸对齐到 32 的倍数（Qwen-Image 系列为 16× VAE 压缩 + 2×2 patch，
	// 官方要求宽高可被 32 整除）；步数 0 表示由引擎按模型配置补齐。
	width, height := normalizeImageSide(task.Width), normalizeImageSide(task.Height)
	steps := task.Steps
	if steps < 0 {
		steps = 0
	}
	if steps > 150 {
		steps = 150
	}
	if width != task.Width || height != task.Height {
		logger.Info(LogModuleDraw, "尺寸归一化: %dx%d -> %dx%d (32 的倍数)", task.Width, task.Height, width, height)
	}
	task.Width, task.Height, task.Steps = width, height, steps

	// 随机种子：请求未指定（<=0）时生成一个并回写任务。
	// 引擎默认种子固定，不显式传参会导致每次构图完全一致，这里统一改成"随机且可复现"。
	if task.Seed <= 0 {
		task.Seed = time.Now().UnixNano() & 0x7FFFFFFF
		if task.Seed == 0 {
			task.Seed = 1
		}
	}

	if !agentbase.NativeImageEnabled() {
		finishImageTask(&task, fmt.Errorf("统一推理引擎未启用图像生成"), nil)
		return
	}
	resultPaths, err := generateImageNative(task, width, height, steps, outputPath, func(step, total int) {
		taskprogress.Report(imageTaskKey(taskID), "扩散生成", step, total)
	})
	finishImageTask(&task, err, resultPaths)
}

// finishImageTask 收尾：登记产物、写回任务状态并通知等待方。
func finishImageTask(task *GenerateTask, err error, resultPaths []string) {
	outputPath := ""
	if err == nil {
		if len(resultPaths) == 0 {
			err = fmt.Errorf("图像结果为空")
		} else {
			// 图片创建完成：立即登记句柄（写入档判重），产物在生成的当下就进入资源库，
			// 不必等下次启动扫描。判定为重复时写入件已被收回，路径改写为实际存活路径。
			for _, path := range resultPaths {
				registered, handle := registerGeneratedOutput(path)
				task.ResultPaths = append(task.ResultPaths, registered)
				task.Handles = append(task.Handles, handle)
			}
			outputPath = task.ResultPaths[0]
			task.Handle = task.Handles[0]
		}
	}

	TaskStatusMu.Lock()
	if err != nil {
		logger.Error(LogModuleDraw, "任务[%s]执行失败: %v", task.ID, err)
		task.Status = "failed"
		task.Error = err.Error()
	} else {
		logger.Info(LogModuleDraw, "生成结果: ./%s", outputPath)
		task.Status = "completed"
		task.ResultPath = outputPath
	}
	TaskStatus[task.ID] = task
	TaskStatusMu.Unlock()

	if err != nil {
		taskprogress.Fail(imageTaskKey(task.ID), err.Error())
	} else {
		taskprogress.End(imageTaskKey(task.ID))
	}

	// 图像产出完成：由 Go 层统一播放完成提示音（与前端无关，带节流）
	if err == nil {
		sound.Notify()
	}

	NotifyWaitClients(task.ID, task)
}

// NotifyWaitClients 通知等待的客户端任务完成
func NotifyWaitClients(taskID string, task *GenerateTask) {
	WaitClientsMu.RLock()
	ch, exists := WaitClients[taskID]
	WaitClientsMu.RUnlock()

	if exists {
		ch <- task
		close(ch)

		WaitClientsMu.Lock()
		delete(WaitClients, taskID)
		WaitClientsMu.Unlock()
	}
}

// GetTaskStatus 获取任务状态
func GetTaskStatus(taskID string) (*GenerateTask, bool) {
	TaskStatusMu.RLock()
	defer TaskStatusMu.RUnlock()
	task, exists := TaskStatus[taskID]
	return task, exists
}

// RegisterWaitClient 注册等待客户端
func RegisterWaitClient(taskID string) chan *GenerateTask {
	ch := make(chan *GenerateTask, 1)
	WaitClientsMu.Lock()
	WaitClients[taskID] = ch
	WaitClientsMu.Unlock()
	return ch
}

// RemoveWaitClient 移除等待客户端
func RemoveWaitClient(taskID string) {
	WaitClientsMu.Lock()
	delete(WaitClients, taskID)
	WaitClientsMu.Unlock()
}

// GenerateImage 生成图片并等待完成，返回图片路径和base64编码
func GenerateImage(prompt, negativePrompt string, batchSize, width, height, steps int, strength, cfgScale float64, seed int64, initImg string, allowSuperResolution bool, outputSubdir string) (map[string]any, error) {
	// 验证参数
	if prompt == "" {
		return nil, fmt.Errorf("提示词不能为空")
	}

	// 创建任务
	task, _ := CreateGenerateTask(prompt, negativePrompt, batchSize, width, height, steps, strength, cfgScale, seed, initImg, allowSuperResolution, outputSubdir)

	if task == nil {
		return nil, fmt.Errorf("任务队列已满")
	}

	// 注册等待客户端
	ch := RegisterWaitClient(task.ID)

	// 任务可能在注册等待者之前就已结束（早期失败或极快完成），此时完成通知会被错过。
	// 先查一次终态，避免调用方永久阻塞在等待通道上。
	var completedTask *GenerateTask
	if done, ok := GetTaskStatus(task.ID); ok && (done.Status == "completed" || done.Status == "failed") {
		RemoveWaitClient(task.ID)
		completedTask = done
	} else {
		completedTask = <-ch
	}

	// 检查任务状态
	if completedTask.Status == "failed" {
		return nil, fmt.Errorf("任务执行失败: %s", completedTask.Error)
	}

	// 读取生成的图片文件
	imageData, err := os.ReadFile(completedTask.ResultPath)
	if err != nil {
		return nil, fmt.Errorf("读取图片文件失败: %v", err)
	}

	// 生成base64编码
	base64Data := base64.StdEncoding.EncodeToString(imageData)

	// 构造返回结果：尺寸与种子回传任务归一化后的实际值（尺寸对齐后的边长、随机种子），
	// 便于调用方复现同一张图（原先回传的是请求原值，未指定时为 0）。
	result := map[string]any{
		"path":   completedTask.ResultPath,
		"handle": completedTask.Handle,
		"base64": base64Data,
		"width":  completedTask.Width,
		"height": completedTask.Height,
		"seed":   completedTask.Seed,
	}
	if len(completedTask.ResultPaths) > 1 {
		result["paths"] = completedTask.ResultPaths
		result["handles"] = completedTask.Handles
	}

	return result, nil
}

// UpscaleImage 对已有图片执行超分辨率放大（统一引擎进程内 4x）
// 放大结果写入多媒体生成目录并返回 base64 与尺寸
func UpscaleImage(imageData []byte) (map[string]any, error) {
	if len(imageData) == 0 {
		return nil, fmt.Errorf("图片数据为空")
	}
	if !agentbase.NativeImageUpscaleEnabled() {
		return nil, fmt.Errorf("统一推理引擎未启用图像放大")
	}
	// 输出写入统一图像产出目录 multimedia/generated/images
	imagesDir := filepath.Join(config.LocalDir, filepath.FromSlash(generatedRoot), generatedImagesSubdir)
	os.MkdirAll(imagesDir, 0755)
	outputPath := filepath.Join(imagesDir, fmt.Sprintf("upscale_%s.png", time.Now().Format("20060102_150405")))
	return upscaleImageNative(imageData, outputPath)
}

// upscaleImageNative 用统一引擎放大并落盘，返回 base64 与尺寸。
func upscaleImageNative(imageData []byte, outputPath string) (map[string]any, error) {
	png, err := upscaleNative(imageData)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(outputPath), 0755); err != nil {
		return nil, err
	}
	if err := os.WriteFile(outputPath, png, 0644); err != nil {
		return nil, fmt.Errorf("写入超分结果失败: %v", err)
	}

	// 解码尺寸（仅读取头部信息，不整图解码）
	width, height := 0, 0
	if cfg, _, decErr := image.DecodeConfig(bytes.NewReader(png)); decErr != nil {
		logger.Warn(LogModuleDraw, "超分结果尺寸解码失败: %v", decErr)
	} else {
		width, height = cfg.Width, cfg.Height
	}

	// 图片创建完成：立即登记句柄（写入档判重）；判定为重复时写入件让位，
	// 这里改用实际存活路径与句柄返回。登记放在读完字节之后，避免读到已被收回的文件。
	outputPath, handle := registerGeneratedOutput(outputPath)

	logger.Info(LogModuleDraw, "图像超分完成: %s (%dx%d)", outputPath, width, height)
	sound.Notify()
	return map[string]any{
		"path":   outputPath,
		"handle": handle,
		"base64": base64.StdEncoding.EncodeToString(png),
		"width":  width,
		"height": height,
	}, nil
}

// normalizeImageSide 把请求边长归一化为 32 的倍数。
// 依据：Qwen-Image 2.1 为 16× VAE 压缩 + 2×2 patch 的 DiT，官方要求宽高可被 32 整除；
// 官方 2K 比例（如 3:2 的 2528×1696）也是 32 的倍数而非 64，因此这里按 32 对齐而不是 64。
// 调用方未指定（<=0）时使用默认边长 1024。
func normalizeImageSide(side int) int {
	const minSide, maxSide, align = 256, 2816, 32
	if side <= 0 {
		side = 1024
	}
	if side < minSide {
		side = minSide
	}
	if side > maxSide {
		side = maxSide
	}
	side = min((side+align/2)/align*align, maxSide)
	return side
}
