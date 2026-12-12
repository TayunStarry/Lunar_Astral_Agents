package host

// live.go 推理实况端口。
//
// TUI 的「推理实况」屏必须显示**所有**推理请求：既有智能体内部调用（由宿主经
// protocol/agentbase 上报），也有外部 HTTP 调用（引擎自己产生）。HTTP 调用不携带
// 智能体 ID，所以这里给出统一的缺省角色标签「网络请求」，由引擎侧的 HTTP 面在
// 请求开始时登记一条轮次，并随生成把增量推过去。
//
// 端口只做展示：它不参与 KV 快照的匹配与关联，也不参与模型计量。宿主未注入时
// 全部为空操作，独立编译的引擎由自带的控制台实现注入。

import "sync"

// RoleNetwork 外部 HTTP 调用的缺省角色标签。
//
// HTTP 请求没有智能体 ID：为这类请求统一分配「网络请求」条目，并且不为它们
// 匹配 / 关联任何 KV 快照（引擎侧也只在客户端显式携带 KV 缓存句柄时才给它一个
// 一次性的上下文键）。
const RoleNetwork = "网络请求"

// LiveSink 推理实况接收端。
type LiveSink interface {
	// Begin 登记一轮推理开始（同角色再次 Begin 表示新起一轮）
	Begin(role string)
	// Model 上报本轮实测模型
	Model(role, model string)
	// Delta 推送增量（kind = think / content）
	Delta(role, kind, text string)
	// End 标记本轮结束
	End(role string)
}

var (
	liveMu   sync.RWMutex
	liveSink LiveSink
)

// SetLiveSink 注入推理实况接收端；传 nil 表示不展示。
func SetLiveSink(s LiveSink) {
	liveMu.Lock()
	liveSink = s
	liveMu.Unlock()
}

// currentLiveSink 读取已注入的实况接收端（持锁取值，调用方在锁外使用）。
func currentLiveSink() LiveSink {
	liveMu.RLock()
	defer liveMu.RUnlock()
	return liveSink
}

// LiveBegin 登记一轮推理开始（未注入时为空操作）。
func LiveBegin(role string) {
	if s := currentLiveSink(); s != nil && role != "" {
		s.Begin(role)
	}
}

// LiveModel 上报本轮实测模型（未注入时为空操作）。
func LiveModel(role, model string) {
	if s := currentLiveSink(); s != nil && role != "" {
		s.Model(role, model)
	}
}

// LiveDelta 推送增量（未注入时为空操作）。
func LiveDelta(role, kind, text string) {
	if s := currentLiveSink(); s != nil && role != "" && text != "" {
		s.Delta(role, kind, text)
	}
}

// LiveEnd 标记一轮结束（未注入时为空操作）。
func LiveEnd(role string) {
	if s := currentLiveSink(); s != nil && role != "" {
		s.End(role)
	}
}
