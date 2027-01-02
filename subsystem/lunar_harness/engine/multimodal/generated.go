package multimodal

// generated.go 统一引擎直写产物的登记衔接
//
// 生成与超分产物由统一引擎直接写进 multimedia/generated（图像落 images/），不经过 persistence
// 的写盘观察者，因此不会自动进入句柄体系。这里在「图片创建完成」的当下调用装配层注入的
// 登记钩子（engine/resource 的写入档判重入口），让产物立刻拿到句柄，并与既有实体一起
// 参与「内容哈希 + 后缀」判重。
//
// 判重命中时，本次写入的文件会被句柄体系收回，钩子返回的是实际存活的路径；
// 调用方必须用返回值覆盖自己手上的路径，不得继续引用已被收回的那份。
//
// 用函数钩子而不是直接 import：engine/resource 依赖本包（视觉判定、动图探针），
// 反向 import 会形成循环。

import (
	"path/filepath"
	"strings"
	"time"

	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/logger"
)

// SetGeneratedRegisterHook 注入生成产物登记钩子（装配层调用；传 nil 注销）
func SetGeneratedRegisterHook(hook func(absPath string) (relPath, handle string, err error)) {
	generatedRegisterMu.Lock()
	generatedRegisterHook = hook
	generatedRegisterMu.Unlock()
}

// currentGeneratedRegisterHook 读取当前登记钩子
func currentGeneratedRegisterHook() func(absPath string) (relPath, handle string, err error) {
	generatedRegisterMu.RLock()
	defer generatedRegisterMu.RUnlock()
	return generatedRegisterHook
}

// registerGeneratedOutput 登记刚生成的产物，返回实际存活的绝对路径与句柄。
//
// 未注入钩子（未启用资源库、独立构建）或钩子判定不归资源库管时原样返回，不阻断生成；
// 这类情形只会让产物延后到启动扫描入库，不会留下「半登记」状态（登记是一次性、
// 要么整条句柄写入成功，要么完全不写，见 resource.RegisterPath）。
func registerGeneratedOutput(absPath string) (string, string) {
	hook := currentGeneratedRegisterHook()
	if hook == nil || strings.TrimSpace(absPath) == "" {
		return absPath, ""
	}
	// 登记要读句柄库（SQLite），高峰期偶发写锁冲突会让句柄落空。句柄不是
	// 交付前置条件，但重试一次能把「图片在、编号丢」的概率压到很低。
	var rel, handle string
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		rel, handle, lastErr = hook(absPath)
		if strings.TrimSpace(handle) != "" || lastErr == nil {
			break
		}
		if attempt == 0 {
			time.Sleep(100 * time.Millisecond)
		}
	}
	if strings.TrimSpace(rel) == "" {
		return absPath, handle
	}
	if strings.TrimSpace(handle) == "" {
		if lastErr != nil {
			logger.Warn(LogModuleDraw, "生成产物句柄登记失败（图片仍会正常交付）: %s: %v", absPath, lastErr)
		} else {
			logger.Warn(LogModuleDraw, "生成产物句柄登记未返回句柄（图片仍会正常交付）: %s", absPath)
		}
	}
	return filepath.Join(filepath.Clean(config.LocalDir), filepath.FromSlash(rel)), handle
}
