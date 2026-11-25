package Musician

// storyboard.go 分镜绘制：把蓝图里的每一幅画面交给宿主注入的绘制链。
//
// 绘制链复用演绎链的静默通道：图片只登记为资源，不推送到聊天，
// 由最终拼出的 MV 页面统一引用。分镜的行号锚点是页面切换画面的唯一依据。

import (
	"context"
	"fmt"
	"strings"

	"LunarSubsystem/LunarHarness/engine/console/logger"
)

// paintedShot 已绘制完成的一幅分镜。
type paintedShot struct {
	// Line 该分镜从第几句歌词正文开始（1 起算）
	Line int
	// Handle 图片资源句柄
	Handle string
	// Alt 无障碍描述
	Alt string
}

// paintShots 顺序绘制全部分镜；部分失败时返回已成功的画面与可读错误。
func paintShots(ctx context.Context, plan mvPlan, folder string) ([]paintedShot, error) {
	if ImageHook == nil {
		return nil, fmt.Errorf("分镜绘制通道未接入")
	}
	painted := make([]paintedShot, 0, len(plan.Shots))
	failures := make([]string, 0)
	prevPrompt := ""
	for i, shot := range plan.Shots {
		if err := ctx.Err(); err != nil {
			return painted, err
		}
		prompt := shot.Prompt
		// 连续性：后一幅把前一帧的画面内容带进提示词，避免同一支 MV 里
		// 角色、服装、光线与场景突然跳变。
		if strings.TrimSpace(prevPrompt) != "" {
			prompt = "延续上一幅分镜的构图、角色、服装、光线与场景，保持同一支 MV 的视觉连续性。\n" +
				"上一幅画面：" + strings.TrimSpace(prevPrompt) + "\n本幅画面：" + prompt
		}
		result, err := ImageHook(ctx, ShotImageRequest{
			Prompt: prompt,
			Style:  shot.Style,
			Folder: folder,
			Index:  i,
		})
		if err != nil {
			logger.Warn(module, "["+roleLabel+"] 第 %d 幅分镜绘制失败: %v", i+1, err)
			failures = append(failures, fmt.Sprintf("第 %d 幅：%v", i+1, err))
			continue
		}
		prevPrompt = shot.Prompt
		handle := strings.TrimSpace(result.Handle)
		if handle == "" {
			msg := fmt.Sprintf("第 %d 幅：绘制链没有返回图片句柄", i+1)
			logger.Warn(module, "["+roleLabel+"] %s", msg)
			failures = append(failures, msg)
			continue
		}
		painted = append(painted, paintedShot{
			Line:   shot.Line,
			Handle: handle,
			Alt:    fmt.Sprintf("《%s》第 %d 句歌词分镜", plan.Title, shot.Line),
		})
	}
	if len(painted) == 0 {
		return nil, fmt.Errorf("所有分镜都未能绘制：%s", strings.Join(failures, "；"))
	}
	if len(failures) > 0 {
		return painted, fmt.Errorf("部分分镜未绘制：%s", strings.Join(failures, "；"))
	}
	return painted, nil
}
