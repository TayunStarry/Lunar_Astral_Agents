package selenodebridge

// variable.go 思考兜底分流使用的标记表与日志模块名。

// transportLogModule 日志模块名（控制台按模块过滤）。
const transportLogModule = "SelenodeTransport"

// thinkOpeners 思考通道的起始标记，命中后标记本身一并剥掉。
//
// 顺序即匹配顺序：短标记是长标记前缀时（assistant 与 assistant\n），
// 先匹配长的才能把模板回显整段剥掉。纯词形标记必须带换行才算命中，
// 避免把「thinking 这个词……」这类正常正文误判成思考。
var thinkOpeners = []string{
	"<|im_start|>assistant",
	"<|channel>thought",
	"assistant\r\n",
	"assistant\n",
	"thinking\r\n",
	"thinking\n",
}

// thinkClosers 思考通道的收尾标记，命中后其后的内容才是正文。
var thinkClosers = []string{
	"\u003c/think\u003e",
	"\u003c/thinking\u003e",
	"\u003c｜end▁of▁thinking｜\u003e",
	"<|end_of_thought|>",
	"<channel|>",
}

// thinkMarkerTail 收尾标记的最大字节长度。
//
// 增量到达时收尾标记可能被切断，缓冲要留住这么长的尾巴才能识别。
var thinkMarkerTail = func() int {
	max := 0
	for _, m := range thinkClosers {
		if len(m) > max {
			max = len(m)
		}
	}
	return max
}()
