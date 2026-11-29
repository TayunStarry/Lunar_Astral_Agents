package app

// persona_capabilities.go 装配层把观影 / 论坛 / 演绎能力接给月华的工具层。
//
// 这些能力全部是人格主动调用的工具，由 Dialogue 包声明函数变量、由这里注入实现
// （agents 不 import chain）。观影同样如此：琉璃在聊天里点名，月华在自己的回合里看完，
// 并把结果作为工具结果带回来说给琉璃听。

import (
	"context"
	"strings"
	"time"

	"LunarSubsystem/LunarHarness/agents/Dialogue"
	"LunarSubsystem/LunarHarness/agents/MutualForum"
	"LunarSubsystem/LunarHarness/agents/Storyboard"
	"LunarSubsystem/LunarHarness/agents/Watch"
	"LunarSubsystem/LunarHarness/chain/persona"
)

const (
	// forumRoundTimeout 论坛单轮工具调用超时
	forumRoundTimeout = 10 * time.Minute
)

// wirePersonaCapabilities 注入人格工具体系需要的跨层能力。
func wirePersonaCapabilities() {
	Dialogue.ForumRound = forumRoundCapability
	Dialogue.SubmitStoryboard = submitStoryboardCapability
	Dialogue.WatchRound = watchRoundCapability
}

// forumRoundCapability 互助论坛：按自然语言逛论坛、发帖或回帖。
func forumRoundCapability(instruction string, _ []string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), forumRoundTimeout)
	defer cancel()
	return MutualForum.RunRound(ctx, instruction, "")
}

// submitStoryboardCapability 提交演绎任务：受理即返回，任务由 Tick 体系推进。
func submitStoryboardCapability(instruction string, handles []string) (string, error) {
	req := Storyboard.SubmitRequest{Text: strings.TrimSpace(instruction)}
	if len(handles) > 0 {
		req.Handle = strings.TrimSpace(handles[0])
	}
	view, err := Storyboard.SubmitTask(req)
	if err != nil {
		return "", err
	}
	title := strings.TrimSpace(view.Title)
	if title == "" {
		return "演绎任务已受理，后台会逐镜绘制", nil
	}
	return "演绎任务已受理：" + title + "，后台会逐镜绘制", nil
}

// watchRoundCapability 月华的观影：同步看完，把片子、句柄与观感作为工具结果带回。
//
// 顺手登记一张片子卡片，挂在她接下来说的那句话上：用户点卡片就落在她看的那一段。
// 超时由观影链路自己兜住（autoWatchTimeout），这里只保证回合上下文可以取消。
func watchRoundCapability(ctx context.Context, instruction string) (string, error) {
	result, err := Watch.Run(ctx, instruction)
	if err != nil {
		return "", err
	}
	persona.SetPendingBiliCard(result.WatchedLink(), result.Title)
	return result.Text(), nil
}
