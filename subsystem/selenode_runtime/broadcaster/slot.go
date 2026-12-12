package broadcaster

import (
	"context"
	"fmt"
	"strings"
	"time"

	"LunarSubsystem/SelenodeRuntime/host"
	"LunarSubsystem/SelenodeRuntime/speech"
)

// ==== 引擎槽位：单载生命周期（Broadcaster 核心） ====
//
// 槽位语义：
//   - 单载：任一时刻至多一个 TTS 模型处于加载状态——即「被本次调用选中的模型」；
//     目标引擎与在位引擎不同时，先卸载在位模型再加载目标模型；
//   - 切换序列：等待在位合成完毕（slotLockCh 串行化天然保证）→ 卸载在位模型 →
//     加载目标模型 → 执行本次调用；
//   - 实际装载与闲置卸载由统一推理引擎的 scheduler（slot: tts）负责；
//   - 观测：槽位状态经原子变量暴露给 /broadcaster/status，观测零锁且无副作用。

// resolveEngine 解析本次调用使用的引擎：请求 engine 覆写值优先，
// 空或非法取值回退 models.yaml 的 voice_cloning 用途。
func resolveEngine(override string) string {
	switch strings.ToLower(strings.TrimSpace(override)) {
	case "qwen", "clone", "qwenclone":
		return EngineQwen
	case "qwendesign", "design", "voicedesign":
		return EngineQwenDesign
	case "omnivoice", "omni":
		return EngineOmniVoice
	}
	return speech.DefaultEngineName()
}

// currentEngine 读取在位引擎名（"" = 空槽）
func currentEngine() string {
	if name, ok := slotEngineName.Load().(string); ok {
		return name
	}
	return ""
}

// setSlot 在 slotLockCh 保护内写入槽位可见状态（引擎名 + 状态机）
func setSlot(engine string, state int32) {
	slotEngineName.Store(engine)
	slotStateVal.Store(state)
}

// Activate 显式激活引擎：把槽位切换到指定引擎并等待加载完成（预加载）。
// 已在位时幂等；其它引擎在位时执行卸载→加载切换。
func Activate(engine string) error {
	lockSlot()
	defer unlockSlot()
	return ensureSlot(engine)
}

// Release 显式卸载在位引擎（幂等：空槽为空操作）
func Release() error {
	lockSlot()
	defer unlockSlot()
	return unloadSlot()
}

func lockSlot() {
	slotLockCh <- struct{}{}
}

func unlockSlot() {
	<-slotLockCh
}

// lockSlotContext 等待槽位；ctx 取消时不再排队。获取与取消同时发生时优先
// 检查 ctx，若已经取得信号量则立即释放，避免把可用槽位留在占用状态。
func lockSlotContext(ctx context.Context) error {
	select {
	case slotLockCh <- struct{}{}:
		if err := ctx.Err(); err != nil {
			unlockSlot()
			return err
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// ensureSlot 槽位对齐：目标引擎已在位直接返回；否则卸载在位引擎并加载目标引擎。
// 须持有 slotLockCh。
func ensureSlot(engine string) error {
	// 维护态：不加载任何引擎（合成入口与专属能力端点共用此守卫）
	if Paused() {
		return fmt.Errorf("%s", errMaintenanceMessage)
	}
	if currentEngine() == engine {
		return nil
	}
	if old := currentEngine(); old != "" {
		setSlot(old, int32(stateUnloading))
		if err := speech.Release(old); err != nil {
			setSlot("", int32(stateUnloaded))
			return fmt.Errorf("卸载 %s 引擎失败: %w", old, err)
		}
	}
	setSlot("", int32(stateLoading))
	if err := speech.Ensure(engine); err != nil {
		setSlot("", int32(stateUnloaded))
		return err
	}
	setSlot(engine, int32(stateReady))
	n := switchCount.Add(1)
	host.Info(logModule, "%s 引擎已加载（槽位切换累计 %d 次）", engine, n)
	return nil
}

// unloadSlot 卸载在位引擎并清空槽位（幂等）。须持有 slotLockCh。
func unloadSlot() error {
	engine := currentEngine()
	if engine == "" {
		return nil
	}
	setSlot(engine, int32(stateUnloading))
	if err := speech.Release(engine); err != nil {
		setSlot(engine, int32(stateReady))
		return fmt.Errorf("卸载 %s 引擎失败: %w", engine, err)
	}
	setSlot("", int32(stateUnloaded))
	host.Info(logModule, "%s 引擎已卸载（槽位空闲，下次调用时重新加载）", engine)
	return nil
}

// Snapshot 槽位观测快照（零锁：仅读原子变量，不触碰引擎与槽位锁）
func Snapshot() SlotSnapshot {
	engine := currentEngine()
	snap := SlotSnapshot{
		Engine:        engine,
		State:         SlotState(stateNames[slotStateVal.Load()]),
		DefaultEngine: speech.DefaultEngineName(),
		SwitchCount:   switchCount.Load(),
	}
	if engine == EngineOmniVoice {
		snap.Version = speech.Version(engine)
	}
	return snap
}

// stateNames 槽位状态枚举 → 设计语言状态名
var stateNames = map[int32]SlotState{
	stateUnloaded:     SlotUnloaded,
	stateLoading:      SlotLoading,
	stateReady:        SlotReady,
	stateSynthesizing: SlotSynthesizing,
	stateUnloading:    SlotUnloading,
}

// nowUnix 当前 unix 秒
func nowUnix() int64 { return time.Now().Unix() }
