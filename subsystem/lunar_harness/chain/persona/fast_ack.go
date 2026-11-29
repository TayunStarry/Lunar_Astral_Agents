package persona

// fast_ack.go 快速应答：人格调用下级智能体前，先随机拼一句旁白推送出去。
//
// 触发粒度是「本轮工具调用是否命中词库里登记了任务正文的工具」，只看工具名，
// 不解析分支参数；月华与琉璃共用同一套触发机制，各自取自己的开场 / 收尾，
// 正文按工具名从 prompts/fastAck.md 里取。
//
// 同一轮内多次调用（同类或不同类）只推一次，由 fastAckSent 去重；
// 三段各自按概率舍弃（见 variable.go 的 fastAck*Drop），三段全缺时用正文兜底。

// maybeSendFastAck 人格调用工具前的快速应答（在工具执行前调用）。
func maybeSendFastAck(persona, functionName string) {
	// 判定与置位必须在同一临界区：否则并发调用（多工具同轮执行）会各推一次旁白
	stateMu.Lock()
	if fastAckSent {
		stateMu.Unlock()
		return
	}
	book := fastAckBook()
	actions := book.actions[functionName]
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

// fastAckText 按人格与工具名取三段候选并拼装；未登记的工具返回空串。
func fastAckText(persona, functionName string) string {
	book := fastAckBook()
	actions := book.actions[functionName]
	if len(actions) == 0 {
		return ""
	}
	return joinAckPartsFor(persona, book, actions)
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
