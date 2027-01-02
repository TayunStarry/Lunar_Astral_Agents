package persona

// fast_ack.go 快速应答：人格调用下级智能体前，先随机拼一句旁白推送出去。
//
// 触发粒度是「本轮工具调用是否命中词库里登记了任务正文的工具」，只看工具名，
// 不解析分支参数；月华与琉璃共用同一套触发机制，各自取自己的开场 / 收尾，
// 正文按工具名从 prompts/fastAck.md 里取。
//
// 同一轮内多次调用（同类或不同类）只推一次，由 fastAckSent 去重；
// 三段各自按概率舍弃（见 variable.go 的 fastAck*Drop），三段全缺时用正文兜底。

// fastAckTaskMemoryRotation 记忆整理占用模型期间的任务键：此时新到的消息要等整理
// 让出模型才能生成回复，先用一句旁白接住，避免长时间没有回应。
const fastAckTaskMemoryRotation = "memory_rotation"

// maybeSendFastAck 人格调用工具前的快速应答（在工具执行前调用）。
func maybeSendFastAck(persona, functionName string) {
	// 判定与置位必须在同一临界区：否则并发调用（多工具同轮执行）会各推一次旁白
	stateMu.Lock()
	if fastAckSent {
		stateMu.Unlock()
		return
	}
	book := fastAckBook()
	actions := ackActionsFor(persona, book, functionName)
	if len(actions) == 0 {
		stateMu.Unlock()
		return
	}
	fastAckSent = true
	text := joinAckPartsFor(persona, book, actions)
	stateMu.Unlock()
	if text == "" {
		return
	}
	audio := synthesizeSpeechFor(persona, cleanTextForTTS(text))
	// 快速应答恒定标记 auto=true：它是执行长任务前的旁白，永远不消费 QQ 的应答份额。
	fastAckPushHook(fastAckSender(persona), "text", text, audio, true)
}

// maybeSendRotationFastAck 后台正在整理记忆时，给刚到的这一轮先推一句旁白。
// hasIncoming=false（空闲唤醒 / 生活事件等非用户侧批次）不推；与工具前的快速应答
// 共用同一套词库和每轮一次的闸门。
func maybeSendRotationFastAck(persona string, hasIncoming bool) {
	if !hasIncoming || !memoryRotationActive() {
		return
	}
	maybeSendFastAck(persona, fastAckTaskMemoryRotation)
}

// maybeSendRotationFastAckForIncoming 消息入队时若小憩正在独占模型，立即先回一句旁白。
// 调度器串行化后对话回合要等小憩结束才启动，因此旁白必须在入队时发出才接得住用户。
func maybeSendRotationFastAckForIncoming(accepted []PostMessage) {
	if len(accepted) == 0 || !memoryRotationActive() {
		return
	}
	incoming := make([]PostMessage, 0, len(accepted))
	for _, message := range accepted {
		if message.Role == RoleUser && !isInternalSource(message.Source) {
			incoming = append(incoming, message)
		}
	}
	if len(incoming) == 0 {
		return
	}
	maybeSendFastAck(RoutePersona(incoming), fastAckTaskMemoryRotation)
}

// fastAckText 按人格与工具名取三段候选并拼装；未登记的工具返回空串。
func fastAckText(persona, functionName string) string {
	book := fastAckBook()
	actions := ackActionsFor(persona, book, functionName)
	if len(actions) == 0 {
		return ""
	}
	return joinAckPartsFor(persona, book, actions)
}

// ackActionsFor 取该人格的任务正文：优先用本人在 fastAck.md 登记的同名任务，未登记才回落到公共池。
func ackActionsFor(persona string, book *ackBook, functionName string) []string {
	if pool := book.personaActions[persona][functionName]; len(pool) > 0 {
		return pool
	}
	return book.actions[functionName]
}

// joinAckPartsFor 按「开场 → 正文 → 收尾」拼装；三段全缺时用正文兜底，绝不出空消息。
func joinAckPartsFor(persona string, book *ackBook, actions []string) string {
	text := joinAckParts([]string{
		pickAckPart(book.openings[persona], fastAckOpeningDrop),
		pickAckPart(actions, fastAckActionDrop),
		pickAckPart(book.endings[persona], fastAckEndingDrop),
	})
	if text == "" {
		text = pickAckText(actions)
	}
	return text
}

// fastAckSender 快速应答的发言者：琉璃旁白要带她的发送者，月华沿用空发送者。
func fastAckSender(persona string) string {
	if persona == PersonaCrystal {
		return personaSpeaker(PersonaCrystal)
	}
	return ""
}

// pickAckPart 按概率舍弃一段；未舍弃时从候选池随机取一条。
func pickAckPart(items []string, dropChance float64) string {
	if len(items) == 0 || randomFloat(0, 1) < dropChance {
		return ""
	}
	return pickAckText(items)
}
