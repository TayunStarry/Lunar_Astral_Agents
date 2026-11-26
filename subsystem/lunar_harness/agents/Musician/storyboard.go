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
//
// 每一帧的绘制上下文固定为「全片人物设定 + 上一帧画面 + 本帧画面」：
// 人设先于分镜确定，后续镜头只沿用同一套外观，不再出现「这帧随便两个女孩、
// 下一帧突然变成月华琉璃」的角色漂移。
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
		result, err := ImageHook(ctx, ShotImageRequest{
			Prompt:   shot.Prompt,
			Style:    shot.Style,
			Cast:     plan.Cast,
			Previous: prevPrompt,
			Folder:   folder,
			Index:    i,
		})
		if err != nil {
			logger.Warn(module, "["+roleLabel+"] 第 %d 幅分镜绘制失败: %v", i+1, err)
			failures = append(failures, fmt.Sprintf("第 %d 幅：%v", i+1, err))
			continue
		}
		handle := strings.TrimSpace(result.Handle)
		if handle == "" {
			msg := fmt.Sprintf("第 %d 幅：绘制链没有返回图片句柄", i+1)
			logger.Warn(module, "["+roleLabel+"] %s", msg)
			failures = append(failures, msg)
			continue
		}
		// 只有真正出图的这一帧才成为下一帧的「上一帧」。
		prevPrompt = shot.Prompt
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
