package desktoppet

// feeding.go 投喂事件的运行时提示：把用户实际投喂的食物与进食结果写进月华的上下文。
//
// 投喂结算发生在食物飞抵月华之后；这里只负责把「谁喂了什么、吃下后怎样」组织成
// 一条内部运行时消息（不写前端记录、不广播），由月华直接回应用户的投喂。
// 月华自己从库存取食或在小卖铺自行购买时，则通过 petstate 的最近进食记录进入
// RuntimeGuidance，在后续回合里保持知道自己吃了什么。

import (
	"fmt"
	"strings"

	"LunarSubsystem/LunarHarness/engine/logger"
	"LunarSubsystem/LunarHarness/engine/petstate"
)

// feedPromptSender 投喂运行时消息发送函数（测试可替换，避免真实网络请求）。
var feedPromptSender = sendFeedingMessage

// buildFeedAgentPrompt 生成用户投喂后的运行时提示。
// foodName 取自本次实际结算的 FeedOutcome，保证提示内容与月华真正吃到的食物一致。
func buildFeedAgentPrompt(userName string, out petstate.FeedOutcome) string {
	name := strings.TrimSpace(userName)
	if name == "" {
		name = "对方"
	}
	label := strings.TrimSpace(out.Food.Label)
	if label == "" {
		label = strings.TrimSpace(out.Food.Kind)
	}
	if label == "" {
		label = "食物"
	}
	verb := "吃了一份"
	done := "吃下了"
	mention := "吃到"
	if out.Food.IsDrink {
		verb = "喝了一杯"
		done = "喝下了"
		mention = "喝到"
	}
	details := []string{fmt.Sprintf("饱食度 %d→%d", out.SatietyBefore, out.SatietyAfter)}
	if out.MoodDelta > 0 {
		details = append(details, fmt.Sprintf("心情+%d", out.MoodDelta))
	} else if out.MoodDelta < 0 {
		details = append(details, fmt.Sprintf("心情%d", out.MoodDelta))
	}
	if out.Overstuffed {
		details = append(details, "有点吃撑了")
	}
	return fmt.Sprintf("## 桌宠投喂\n（这是%s隔着桌宠做出的投喂动作，不是一条文字消息：%s刚才在小卖铺投喂月华%s「%s」，月华已经%s（%s）。请以月华自己的口吻自然回应%s的这次投喂，可以自然提到%s的「%s」和现在的真实感受，不要复述这条提示，不要机械报数值，也不要编造吃到了别的食物。）",
		name, name, verb, label, done, strings.Join(details, "，"), name, mention, label)
}

// dispatchFeedPrompt 异步把投喂提示送进本机消息队列，避免阻塞桌宠节拍。
func dispatchFeedPrompt(prompt string) {
	if strings.TrimSpace(prompt) == "" {
		return
	}
	sender := feedPromptSender
	go func() {
		if err := sender(prompt); err != nil {
			logger.Warn("DesktopPet", "投喂消息发送失败: %v", err)
		}
	}()
}
