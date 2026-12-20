package persistence

// observer.go 落盘观察者：把底层文件原语的动作转告资源句柄系统
//
// 依赖方向 persistence ← engine/resource：本包只定义接口与转发函数，
// resource 在 Init 成功后注册 observer 实现。
// 未注册时（单元测试、极早期启动）全部退化为空操作，不影响文件操作本身。

import (
	"LunarSubsystem/LunarHarness/engine/pathutil"
)

// SetResourceObserver 注册资源句柄观察者（由 engine/resource 调用）
func SetResourceObserver(obs ResourceObserver) {
	resourceObserver = obs
}

// NotifyWrite 写盘完成后通知句柄系统；返回最终保留路径与句柄
//
// canonicalRel 为空表示未登记（路径不在三棵内容仓库树内或登记失败），
// 调用方应继续使用自己写入的路径。
func NotifyWrite(rel string) (canonicalRel, handle string) {
	rel = pathutil.NormalizeRel(rel)
	if resourceObserver == nil {
		return rel, ""
	}
	return resourceObserver.AfterWrite(rel)
}

// NotifyMove 移动 / 改名完成后通知句柄系统
func NotifyMove(oldRel, newRel string) {
	oldRel, newRel = pathutil.NormalizeRel(oldRel), pathutil.NormalizeRel(newRel)
	if resourceObserver == nil || oldRel == "" || newRel == "" || oldRel == newRel {
		return
	}
	resourceObserver.AfterMove(oldRel, newRel)
}

// NotifyDelete 删除完成后通知句柄系统（实体丢、句柄清）
func NotifyDelete(rel string) {
	rel = pathutil.NormalizeRel(rel)
	if resourceObserver == nil || rel == "" {
		return
	}
	resourceObserver.AfterDelete(rel)
}

// NotifyRead 读取命中后通知句柄系统（续期 / 清理失效映射）
func NotifyRead(rel string) {
	rel = pathutil.NormalizeRel(rel)
	if resourceObserver == nil || rel == "" {
		return
	}
	resourceObserver.AfterRead(rel)
}

// LookupHandle 按路径查询句柄映射（只读，供文件列表展示）
func LookupHandle(rel string) (FileHandle, bool) {
	if resourceObserver == nil {
		return FileHandle{}, false
	}
	return resourceObserver.Lookup(pathutil.NormalizeRel(rel))
}
