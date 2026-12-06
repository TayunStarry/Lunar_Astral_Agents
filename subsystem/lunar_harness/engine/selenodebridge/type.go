package selenodebridge

// type.go 思考兜底分流的状态类型。

// thinkStream 按标记把可能混进正文的思考拆回 think / content 两个通道。
//
// 判定只在流开头进行：原生解析器正常工作是先给 think，此时立即转直通；
// 只有正文以思考起始标记起头时才缓冲到收尾标记。
type thinkStream struct {
	// emit 输出增量（kind = think / content）
	emit func(kind, text string)
	// buf 尚未判定归属的缓冲
	buf string
	// thinking 是否已确认处于思考通道
	thinking bool
	// decided 是否已判定完毕（此后所有增量直通）
	decided bool
}
