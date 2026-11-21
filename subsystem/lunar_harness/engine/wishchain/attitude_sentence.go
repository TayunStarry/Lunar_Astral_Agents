package wishchain

// attitude_sentence.go 态度标签 → 一句评价的确定性映射。
//
// 纯函数：不调模型、不访问网络、不改任何状态。链侧直接调用 AttitudeSentence
// 取可渲染文案；无态度数据时返回空串，渲染层据此整行省略。

// AttitudeSentence 返回某用户的单行态度评价。
//
// 读取当前内存中的态度标签（无记录或标签为空时返回空串），再按固定映射成句。
func AttitudeSentence(userName string) string {
	label, ok := AttitudeLabel(userName)
	if !ok {
		return ""
	}
	return attitudeSentenceFor(label)
}

// attitudeSentenceFor 把态度标签映射成一句评价。
//
// 未知标签返回空串：宁可省略一行，也不写出与态度不符的评价。
func attitudeSentenceFor(label string) string {
	switch label {
	case attitudeLabelStrongPositive:
		return "很喜欢这个用户"
	case attitudeLabelPositive:
		return "喜欢这个用户"
	case attitudeLabelNeutral:
		return "不反感这个用户"
	case attitudeLabelNegative:
		return "不太喜欢这个用户"
	case attitudeLabelStrongNegative:
		return "讨厌这个用户"
	default:
		return ""
	}
}
