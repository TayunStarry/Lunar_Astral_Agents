package agentbase

// interrupt.go 人工强制中断当前模型推理。
//
// 推理实况屏的 c 键调用这里：取消全部进行中的模型请求，
// Stream 内部检测到「人工重启」标记后会用同一份请求重新执行推理。

import (
	"context"
	"sort"
)

// registerActiveModelCall 登记一次进行中的模型调用。
func registerActiveModelCall(role string, cancel context.CancelFunc) *activeModelCall {
	call := &activeModelCall{
		id:     activeCallSeq.Add(1),
		role:   role,
		cancel: cancel,
	}
	activeCallMu.Lock()
	activeCalls[call.id] = call
	activeCallMu.Unlock()
	return call
}

// unregisterActiveModelCall 注销已结束的模型调用。
func unregisterActiveModelCall(call *activeModelCall) {
	if call == nil {
		return
	}
	activeCallMu.Lock()
	delete(activeCalls, call.id)
	activeCallMu.Unlock()
}

// InterruptAll 中断全部进行中的模型调用，并要求它们在原请求上重新执行。
// 返回被中断的角色标签（去重、按登记顺序）。
//
// 为什么不是只挑一条：模型服务可能同时挂着多条请求，真正疯狂输出的未必是
// 最后登记的那一条；紧急中止时全部取消最可靠，各调用会各自重新推理。
func InterruptAll() []string {
	activeCallMu.Lock()
	calls := make([]*activeModelCall, 0, len(activeCalls))
	for _, call := range activeCalls {
		calls = append(calls, call)
	}
	for _, call := range calls {
		call.restarted.Store(true)
	}
	activeCallMu.Unlock()

	sort.Slice(calls, func(i, j int) bool { return calls[i].id < calls[j].id })
	roles := make([]string, 0, len(calls))
	seen := make(map[string]bool, len(calls))
	for _, call := range calls {
		call.cancel()
		if call.role != "" && !seen[call.role] {
			seen[call.role] = true
			roles = append(roles, call.role)
		}
	}
	return roles
}

// ActiveModelRole 返回最近开始的模型调用角色（仅用于状态展示）。
func ActiveModelRole() (string, bool) {
	activeCallMu.Lock()
	defer activeCallMu.Unlock()
	var newest *activeModelCall
	for _, call := range activeCalls {
		if newest == nil || call.id > newest.id {
			newest = call
		}
	}
	if newest == nil {
		return "", false
	}
	return newest.role, true
}

// restartRequested 判断本次尝试是否被人工要求重启。
func (c *activeModelCall) restartRequested() bool {
	return c != nil && c.restarted.Load()
}
