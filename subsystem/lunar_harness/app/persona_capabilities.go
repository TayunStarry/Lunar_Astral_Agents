package app

// persona_capabilities.go 装配层把观影能力接给月华的工具层。
//
// 观影是人格主动调用的工具，由 Dialogue 包声明函数变量、由这里注入实现
// （agents 不 import chain）：琉璃在聊天里点名，月华在自己的回合里看完，
// 并把结果作为工具结果带回来说给琉璃听。

import (
	"context"

	"LunarSubsystem/LunarHarness/agents/Dialogue"
	"LunarSubsystem/LunarHarness/agents/Watch"
	"LunarSubsystem/LunarHarness/chain/persona"
)

// wirePersonaCapabilities 注入人格工具体系需要的跨层能力。
func wirePersonaCapabilities() {
	Dialogue.WatchRound = watchRoundCapability
	Dialogue.WatchHandle = watchHandleCapability
}

// watchRoundCapability 月华的观影：搜索后随机看一条视频的随机一分钟，把切片描述作为工具结果带回。
//
// 调用时会自动打开页面播放；月华看完后的第一句发言由 Watch.CommentOnSpeech 回传为视频评论。
// 超时由观影链路自己兜住（autoWatchTimeout），这里只保证回合上下文可以取消。
func watchRoundCapability(ctx context.Context, instruction string) (string, error) {
	result, err := Watch.Run(ctx, instruction)
	if err != nil {
		return "", err
	}
	// 看过的视频自动以 @V 句柄推送一张卡片到聊天；前端按网络句柄解析标题并渲染。
	persona.PushResourceCard(result.Handle)
	return result.Text(), nil
}

// watchHandleCapability 按已有视频句柄取观看结果：已看过的直接回填缓存描述，
// 不再搜索 B 站；尚无描述时才走标准观看流程。
func watchHandleCapability(ctx context.Context, handle string) (string, error) {
	result, err := Watch.WatchHandle(ctx, handle)
	if err != nil {
		return "", err
	}
	return result.Text(), nil
}
