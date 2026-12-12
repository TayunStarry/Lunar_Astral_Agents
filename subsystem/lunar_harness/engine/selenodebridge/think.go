package selenodebridge

// think.go 思考通道兜底分流（引用实现）。
//
// 标记表与状态机已迁入 SelenodeRuntime/chat：HTTP 直驱与智能体调用必须用同一套
// 分流规则，否则同一个模型在两条入口上会给出不同的思考 / 正文切分。

import runtimechat "LunarSubsystem/SelenodeRuntime/chat"

// splitThink 把整段混在正文里的思考拆成思考与正文两部分。
func splitThink(text string) (think, content string) {
	return runtimechat.Split(text)
}
