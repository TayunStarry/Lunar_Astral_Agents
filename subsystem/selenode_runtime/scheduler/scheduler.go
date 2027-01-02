// Package scheduler 负责统一引擎的模型装载槽位与轮换。
//
// 槽位约束（同一时间）：
//   - gpu_generate：整套生成模型只允许一个（LLM / VLM / 音乐 / 图像互斥）
//   - cpu_tool：先验路由工具模型常驻（仅 CPU），集中承接嵌入、ASR、人声分离与路由
//   - cpu_align：歌词强制对齐模型（仅 CPU），空闲按 idle_unload_seconds 回收
//   - tts：语音合成模型
//
// 并发契约（改这里之前先读这一段）：
//
//	槽位内部有两类互不相干的同步原语，职责必须严格分开：
//	  1. gate（执行令牌，容量 1）——串行化「一次推理的全程独占」与「装载 / 卸载 / 换出」。
//	     推理期间它一直被持有，可能持续几分钟。
//	  2. stateMu（状态快照锁）——只保护「谁在位、句柄、时间戳」，临界区是几条赋值。
//
//	观测（Status / Peek / Snapshot）只允许碰 stateMu，绝不允许等 gate：
//	它们被 TUI 每帧渲染与 HTTP 状态端点调用，一旦等推理结束，整个控制台与接口面
//	都会在一次生成期间失去响应（历史缺陷：View 每帧读槽位状态，推理期间界面卡死）。
//
//	控制指令（加载 / 卸载模型）分两种语义：
//	  - Acquire / Unload / UnloadSlot：阻塞到拿到 gate，供链内必须完成的流程使用；
//	  - TryAcquire / TryUnload / TryUnloadSlot：限时等待，超时返回 ErrSlotBusy，
//	    供 HTTP / TUI 这类必须立刻给出回执的控制面使用。
//
//	不同槽位之间没有任何共享锁：在 A 槽推理时，B 槽的装载 / 卸载 / 推理照常进行。
package scheduler

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	hconfig "LunarSubsystem/SelenodeRuntime/config"
	"LunarSubsystem/SelenodeRuntime/host"
	"LunarSubsystem/SelenodeRuntime/native"
)

// schedulerModule 日志模块名（控制台按模块过滤）。
const schedulerModule = "SelenodeScheduler"

// 显存观测与等待参数（装载前后使用）。
const (
	// vramStableMiB 两次采样间空闲显存增长不超过该值即认为释放完成。
	vramStableMiB = 32
	// vramWaitStep / vramWaitMax 等待显存归还的轮询间隔与上限。
	vramWaitStep = 100 * time.Millisecond
	// 卸载大模型后驱动回收要花时间（十几 GiB 的专家缓存是逐块归还的），
	// 3 秒往往还没腾空：这时装载新模型，放不下的层会被搬到共享内存，
	// 甚至卡死在驱动调用里，整个进程跟着失去响应。
	vramWaitMax = 30 * time.Second
	// loadTimeout 单次原生装载的上限。原生侧若卡在显存分配或驱动调用里，
	// 句柄永远回不来；不设上限会把调度线程一起吸进去，整条对话链失去响应。
	loadTimeout = 3 * time.Minute
)

// state 单个槽位的装载状态
type state struct {
	modelID  string
	handle   native.Handle
	loadedAt time.Time
	lastUsed time.Time
	// vramMiB 装载瞬间的显存增量；loadFreeMiB 为装载前驱动空闲显存。
	// 图像/音乐等模型在首次推理时才懒加载权重，单次装载增量会是 0，
	// 因此槽位状态还会用 loadFreeMiB 与当前空闲显存的差值持续校正。
	vramMiB     int
	loadFreeMiB int
}

// slot 一个槽位的执行通道与状态快照。
//
// 两把锁的职责见包注释：gate 管「谁在跑」，stateMu 管「谁能被看到」。
// 加锁顺序只能是 gate → stateMu；任何只读路径都不允许反向，也不允许在观测里等 gate。
type slot struct {
	// gate 执行令牌（容量 1）：持有者要么在推理，要么在装载 / 卸载。
	gate chan struct{}
	// stateMu 只保护 state 与 blocked 的短临界区。
	stateMu sync.RWMutex
	state   state
	// blocked 上一次装载超时未返回时的原因。原生线程还卡在里面，
	// 再发装载只会在同一台卡上叠加第二份分配，必须拒绝并让用户重启。
	blocked string
}

// newSlot 创建空槽位。
func newSlot() *slot { return &slot{gate: make(chan struct{}, 1)} }

// acquireGate 取执行令牌。wait < 0 表示一直等；wait == 0 表示只试一次；
// 其余为限时等待，超时返回 false。
func (sl *slot) acquireGate(wait time.Duration) bool {
	if wait < 0 {
		sl.gate <- struct{}{}
		return true
	}
	if wait == 0 {
		select {
		case sl.gate <- struct{}{}:
			return true
		default:
			return false
		}
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case sl.gate <- struct{}{}:
		return true
	case <-timer.C:
		return false
	}
}

// releaseGate 归还执行令牌（只允许持有者调用）。
func (sl *slot) releaseGate() { <-sl.gate }

// snapshot 读状态快照（只碰 stateMu，永不等待推理）。
func (sl *slot) snapshot() (state, string) {
	sl.stateMu.RLock()
	defer sl.stateMu.RUnlock()
	return sl.state, sl.blocked
}

// setState 写入状态快照（不碰 blocked：封锁只能由显式卸载或新一次装载结果改变）。
func (sl *slot) setState(st state) {
	sl.stateMu.Lock()
	sl.state = st
	sl.stateMu.Unlock()
}

// clearState 清空状态快照。
func (sl *slot) clearState() {
	sl.stateMu.Lock()
	sl.state = state{}
	sl.stateMu.Unlock()
}

// setBlocked 记录「装载超时、原生层卡住」的封锁原因；空串表示解除封锁。
func (sl *slot) setBlocked(reason string) {
	sl.stateMu.Lock()
	sl.blocked = reason
	sl.stateMu.Unlock()
}

// touch 刷新最近使用时间。
func (sl *slot) touch() {
	sl.stateMu.Lock()
	sl.state.lastUsed = time.Now()
	sl.stateMu.Unlock()
}

// Library 调度器需要的最小原生库能力面（*native.Library 直接满足）。
//
// 抽成接口是为了让「推理进行中，状态查询 / 其它槽位装载卸载不被阻塞」这条契约
// 能用可控的替身在测试里验证，不必依赖真实 DLL 与权重。
type Library interface {
	LoadModel(id, paramsJSON string) (native.Handle, error)
	UnloadModel(h native.Handle) error
	BackendInfo() (string, error)
}

// Scheduler 原生多模型调度器。
type Scheduler struct {
	lib    Library
	models map[string]hconfig.Model
	// aliases 物理模型 id → 运行期装载键（引用它的用途名）：mapping 未引用的
	// 备用模型直接以物理 id 为键，不在此表。调用方传 models.id 时按此归一。
	aliases map[string]string

	slotsMu sync.Mutex
	slots   map[string]*slot
	// idleDone 在空闲卸载协程退出后关闭；Shutdown 先关 stop 再等它，
	// 避免释放原生库后协程还在调用 UnloadModel。
	idleDone chan struct{}
	// snapshot 槽位状态快照（后台刷新，观测方只读，永不等待推理）。
	snapshot atomic.Pointer[[]SlotStatus]
	// snapshotDone 在快照刷新协程退出后关闭。
	snapshotDone chan struct{}
}

// New 创建调度器（lib 可为 nil，此时所有装载会返回明确错误）。
// 全部推理能力（文本 / 图像 / 语音 / 音乐 / 对齐 / 人声分离）都在 lib。
func New(f *hconfig.File, lib Library) (*Scheduler, error) {
	if f == nil {
		return nil, fmt.Errorf("模型配置为空")
	}
	// 只装载「用途」条目（mapping 解析后的生效配置）与未被引用的备用模型：
	// 同一份权重经不同用途绑定不会出现两条装载键，避免重复装载。
	active := f.ActiveModels()
	models := make(map[string]hconfig.Model, len(active))
	for _, m := range active {
		models[m.ID] = m
	}
	// 物理 id 别名：同一权重被多个用途绑定时取书写顺序的第一个用途名，
	// 与 runtime.ModelKey 的口径一致；备用模型的物理 id 本身就是装载键。
	aliases := make(map[string]string, len(active))
	for _, m := range active {
		if m.Base == "" || m.Base == m.ID {
			continue
		}
		if _, isKey := models[m.Base]; isKey {
			continue
		}
		if _, seen := aliases[m.Base]; !seen {
			aliases[m.Base] = m.ID
		}
	}
	s := &Scheduler{
		lib:     lib,
		models:  models,
		aliases: aliases,
		slots:   make(map[string]*slot),
	}
	// 先落一份初始快照：控制台首帧就要看到真实的在位情况，不能等第一次刷新。
	s.refreshSnapshot()
	return s, nil
}

// Models 返回全部模型配置。
func (s *Scheduler) Models() map[string]hconfig.Model { return s.models }

// Model 按 id 取配置；mapping 用途名与 models.id 物理名都认。
func (s *Scheduler) Model(id string) (hconfig.Model, bool) {
	m, ok := s.models[s.resolveID(id)]
	return m, ok
}

// resolveID 把调用方给的模型名归一成调度器内部装载键：
// mapping 用途名原样返回，models.id 物理名映射到引用它的用途名。
func (s *Scheduler) resolveID(id string) string {
	if canonical, ok := s.aliases[id]; ok {
		return canonical
	}
	return id
}

func (s *Scheduler) slotFor(name string) *slot {
	s.slotsMu.Lock()
	defer s.slotsMu.Unlock()
	sl, ok := s.slots[name]
	if !ok {
		sl = newSlot()
		s.slots[name] = sl
	}
	return sl
}

// ErrSlotBusy 槽位正被一次推理或装载占用，限时等待内没拿到执行令牌。
//
// 控制面（HTTP / TUI）遇到它应当立刻回执「稍后重试」，而不是把调用方挂在推理上。
var ErrSlotBusy = errors.New("槽位正在执行推理")

// slotBusyError 组装一个可判断（errors.Is）的槽位忙错误。
func slotBusyError(slotName, modelID string) error {
	if modelID == "" {
		return fmt.Errorf("%w：槽位 %s", ErrSlotBusy, slotName)
	}
	return fmt.Errorf("%w：槽位 %s（%s）", ErrSlotBusy, slotName, modelID)
}

// Acquire 获取指定模型的独占使用句柄；必要时加载或切换。
// 返回的 release 必须在推理结束后调用。
func (s *Scheduler) Acquire(modelID string) (native.Handle, func(), error) {
	return s.acquire(modelID, -1)
}

// TryAcquire 在 wait 内获取独占句柄；槽位正忙时返回 ErrSlotBusy 而不是一直等。
//
// 供 HTTP / TUI 这类必须立刻给出回执的控制面使用：推理可能持续几分钟，
// 让控制指令一直挂在 gate 上，就等于把接口面绑死在推理时长上。
func (s *Scheduler) TryAcquire(modelID string, wait time.Duration) (native.Handle, func(), error) {
	return s.acquire(modelID, wait)
}

// acquire 取执行令牌并保证目标模型在位（wait < 0 表示一直等）。
func (s *Scheduler) acquire(modelID string, wait time.Duration) (native.Handle, func(), error) {
	modelID = s.resolveID(modelID)
	m, ok := s.models[modelID]
	if !ok {
		return 0, nil, fmt.Errorf("模型未在 models.yaml 中定义: %s", modelID)
	}
	sl := s.slotFor(m.Slot)
	if !sl.acquireGate(wait) {
		return 0, nil, slotBusyError(m.Slot, modelID)
	}
	st, blocked := sl.snapshot()
	if blocked != "" {
		sl.releaseGate()
		return 0, nil, fmt.Errorf("模型槽 %s 不可用：%s", m.Slot, blocked)
	}

	lib := s.lib
	if st.modelID != modelID || st.handle == 0 {
		if st.handle != 0 {
			if lib != nil {
				if err := lib.UnloadModel(st.handle); err != nil {
					sl.releaseGate()
					return 0, nil, fmt.Errorf("卸载模型 %s 失败: %w", st.modelID, err)
				}
			}
			sl.clearState()
			st = state{}
		}
		// 切换模型前把显存真正腾空：语音槽（TTS）走独立槽位，不随
		// gpu_generate 切换自动释放，留着会白占显存；卸完再等显存归还驱动。
		// 显存没还回来就装载，放不下的层会被 WDDM 搬到共享内存，推理速度掉数倍。
		if m.Slot == hconfig.SlotGPUGenerate {
			s.unloadTTSSlotBestEffort()
			// 按模型自己的显存预算等待腾空：图像模型是 10 GiB 级别的整块装载，
			// 上一轮文本模型的专家缓存不还回来，它就只能挤进共享内存或卡死。
			if err := s.waitVRAMRelease("装载 "+modelID, m.VRAM.MaxGiB*1024); err != nil {
				sl.releaseGate()
				return 0, nil, err
			}
		}
		if lib == nil {
			sl.releaseGate()
			return 0, nil, fmt.Errorf("原生推理库未加载，无法加载模型 %s", modelID)
		}
		params, err := ParamsJSON(m)
		if err != nil {
			sl.releaseGate()
			return 0, nil, err
		}
		beforeFree, _ := s.gpuFreeMiB()
		h, err := s.loadWithTimeout(modelID, params)
		if err != nil {
			if errors.Is(err, errLoadTimeout) {
				reason := fmt.Sprintf("装载 %s 超时（%s），原生层卡在初始化，需重启月枢", modelID, loadTimeout)
				sl.setBlocked(reason)
				host.Error(schedulerModule, "%s", reason)
			}
			sl.releaseGate()
			return 0, nil, fmt.Errorf("加载模型 %s 失败: %w", modelID, err)
		}
		afterFree, _ := s.gpuFreeMiB()
		vramMiB := 0
		if beforeFree >= 0 && afterFree >= 0 && beforeFree > afterFree {
			vramMiB = beforeFree - afterFree
		}
		st = state{modelID: modelID, handle: h, loadedAt: time.Now(), lastUsed: time.Now(), vramMiB: vramMiB, loadFreeMiB: beforeFree}
		sl.setState(st)
		if m.Slot == hconfig.SlotGPUGenerate {
			s.reportVRAM(modelID)
		}
	} else {
		sl.touch()
	}

	h := st.handle
	var once sync.Once
	release := func() {
		once.Do(func() {
			sl.touch()
			sl.releaseGate()
		})
	}
	return h, release, nil
}

// errLoadTimeout 原生装载超过 loadTimeout 未返回。
var errLoadTimeout = errors.New("原生装载超时")

// loadWithTimeout 在独立协程里执行原生装载，超时即放弃等待。
//
// 原生装载是同步 C 调用：卡在显存分配里时既不返回也不报错，
// 调用它的调度线程会一直挂着，TUI 随即失去响应。放到协程里跑，
// 至少让调度侧能拿到错误、把槽位标记为不可用并继续服务其它链路。
func (s *Scheduler) loadWithTimeout(modelID, params string) (native.Handle, error) {
	type result struct {
		h   native.Handle
		err error
	}
	done := make(chan result, 1)
	go func() {
		h, err := s.lib.LoadModel(modelID, params)
		done <- result{h: h, err: err}
	}()
	select {
	case r := <-done:
		return r.h, r.err
	case <-time.After(loadTimeout):
		return 0, fmt.Errorf("%w：%s 超过 %s 未完成", errLoadTimeout, modelID, loadTimeout)
	}
}

// gpuFreeMiB 读取当前 GPU 设备的空闲/总显存（MiB）；查询不可用时返回 -1。
//
// 数字来自后端设备探测（CUDA 走 cudaMemGetInfo），是驱动侧的实时值，
// 用来判断上一位模型是否真的把显存还回去了。
func (s *Scheduler) gpuFreeMiB() (int, int) {
	if s.lib == nil {
		return -1, 0
	}
	raw, err := s.lib.BackendInfo()
	if err != nil || raw == "" {
		return -1, 0
	}
	type device struct {
		Free  int `json:"memory_free_mib"`
		Total int `json:"memory_total_mib"`
	}
	var info struct {
		CUDA struct {
			Devices []device `json:"devices"`
		} `json:"cuda"`
	}
	if err := json.Unmarshal([]byte(raw), &info); err != nil {
		return -1, 0
	}
	devices := info.CUDA.Devices
	free, total := 0, 0
	for _, d := range devices {
		free += d.Free
		total += d.Total
	}
	if total <= 0 {
		return -1, 0
	}
	return free, total
}

// waitVRAMRelease 等上一位模型的显存真正归还驱动后再装载。
//
// 判定只建立在实测数字上（cudaMemGetInfo 的当场值），拿不到数字就什么都不做：
//
//   - 有显存预算（模型声明了 vram.max_gib）：等到空闲显存 ≥ 预算再装。
//     塞不进去的层会被 WDDM 搬到共享内存，解码速度掉数倍，宁可让这次装载明确失败。
//   - 没有预算（文本模型的常规情况）：按「增长停滞」判释放完成。
//     卸载是同步归还，实测卸载后 0ms 空闲显存即回到基线，这一支基本在一次采样内放行；
//     空闲停在 0 不算完成——那是上一位模型还没交还显存，必须继续等。
func (s *Scheduler) waitVRAMRelease(reason string, needMiB int) error {
	prev := -1
	started := time.Now()
	deadline := started.Add(vramWaitMax)
	for {
		free, total := s.gpuFreeMiB()
		if free < 0 {
			// 没有可用的观测值：不做任何判定，直接继续装载。
			return nil
		}
		ready := needMiB > 0 && free >= needMiB
		if !ready && needMiB <= 0 && prev >= 0 && free > 0 && free <= prev+vramStableMiB {
			ready = true
		}
		if ready {
			// 只把「超过一个采样步」的等待说出来：单步停顿是采样节奏本身，
			// 冷装载（没有上一位模型要等）不该在日志里被描述成一次等待。
			if waited := time.Since(started); waited >= 2*vramWaitStep {
				host.Info(schedulerModule, "显存已就绪：空闲 %d/%d MiB（%s），等待 %s",
					free, total, reason, waited.Round(10*time.Millisecond))
			} else {
				host.Info(schedulerModule, "显存已就绪：空闲 %d/%d MiB（%s）", free, total, reason)
			}
			return nil
		}
		if time.Now().After(deadline) {
			host.Warn(schedulerModule, "等待显存释放超时，空闲 %d/%d MiB（%s）", free, total, reason)
			if needMiB > 0 && free < needMiB {
				// 空间不够就不要再往显卡里塞：装载会卡在驱动里，
				// 把整条对话链一起拖死。返回错误让任务失败，进程仍可用。
				return fmt.Errorf("显存不足：空闲 %d MiB，装载 %s 需要 %d MiB", free, reason, needMiB)
			}
			return nil
		}
		prev = free
		time.Sleep(vramWaitStep)
	}
}

// reportVRAM 记录装载后的显存余量，便于事后对照日志排查换出/换入。
func (s *Scheduler) reportVRAM(modelID string) {
	free, total := s.gpuFreeMiB()
	if free < 0 {
		return
	}
	host.Info(schedulerModule, "已装载 %s，空闲显存 %d/%d MiB", modelID, free, total)
}

// Peek 返回已加载模型的句柄；未加载时返回 false，不会触发装载。
//
// 供状态查询这类零副作用的观测使用：查询在位模型不能把闲置卸载的模型
// 重新拉回显存（否则状态轮询会让闲置卸载形同虚设），也不能等推理结束。
func (s *Scheduler) Peek(modelID string) (native.Handle, bool) {
	modelID = s.resolveID(modelID)
	m, ok := s.models[modelID]
	if !ok {
		return 0, false
	}
	sl := s.slotFor(m.Slot)
	st, _ := sl.snapshot()
	if st.modelID != modelID || st.handle == 0 {
		return 0, false
	}
	return st.handle, true
}

// Unload 卸载指定模型（若已装载）。槽位正在推理时等待其结束。
func (s *Scheduler) Unload(modelID string) (bool, error) {
	return s.unload(modelID, -1)
}

// TryUnload 限时卸载指定模型；槽位正忙时返回 ErrSlotBusy。
func (s *Scheduler) TryUnload(modelID string, wait time.Duration) (bool, error) {
	return s.unload(modelID, wait)
}

func (s *Scheduler) unload(modelID string, wait time.Duration) (bool, error) {
	modelID = s.resolveID(modelID)
	m, ok := s.models[modelID]
	if !ok {
		return false, fmt.Errorf("模型未定义: %s", modelID)
	}
	sl := s.slotFor(m.Slot)
	if !sl.acquireGate(wait) {
		return false, slotBusyError(m.Slot, modelID)
	}
	defer sl.releaseGate()
	st, _ := sl.snapshot()
	if st.modelID != modelID || st.handle == 0 {
		return false, nil
	}
	if lib := s.lib; lib != nil {
		if err := lib.UnloadModel(st.handle); err != nil {
			return false, err
		}
	}
	sl.clearState()
	return true, nil
}

// UnloadSlot 卸载指定槽位当前模型。槽位正在推理时等待其结束。
func (s *Scheduler) UnloadSlot(slotName string) (string, error) {
	return s.unloadSlot(slotName, -1)
}

// TryUnloadSlot 限时卸载指定槽位当前模型；槽位正忙时返回 ErrSlotBusy。
func (s *Scheduler) TryUnloadSlot(slotName string, wait time.Duration) (string, error) {
	return s.unloadSlot(slotName, wait)
}

func (s *Scheduler) unloadSlot(slotName string, wait time.Duration) (string, error) {
	sl := s.slotFor(slotName)
	if !sl.acquireGate(wait) {
		return "", slotBusyError(slotName, "")
	}
	defer sl.releaseGate()
	// 显式卸载视为重置该槽位：清掉装载超时留下的封锁，允许下一次重新装载。
	sl.setBlocked("")
	st, _ := sl.snapshot()
	if st.handle == 0 {
		return "", nil
	}
	if lib := s.lib; lib != nil {
		if err := lib.UnloadModel(st.handle); err != nil {
			return st.modelID, err
		}
	}
	sl.clearState()
	return st.modelID, nil
}

// unloadTTSSlotBestEffort 在装载绘图 / 音乐模型前顺手清空语音槽。
//
// 用非阻塞取令牌而不是无限等待：语音正在合成时不强行打断（也无法安全卸载），
// 让这次切换先继续，下一次再释放。返回被卸载的模型 id，未卸载时为空。
func (s *Scheduler) unloadTTSSlotBestEffort() string {
	sl := s.slotFor(hconfig.SlotTTS)
	if !sl.acquireGate(0) {
		return ""
	}
	defer sl.releaseGate()
	st, _ := sl.snapshot()
	if st.handle == 0 {
		return ""
	}
	if lib := s.lib; lib != nil {
		if err := lib.UnloadModel(st.handle); err != nil {
			return ""
		}
	}
	sl.clearState()
	return st.modelID
}

// EnsureFreeVRAM 释放 GPU 生成槽（供画图等场景使用）。
func (s *Scheduler) EnsureFreeVRAM() (string, error) {
	return s.UnloadSlot(hconfig.SlotGPUGenerate)
}

// SlotStatus 单个槽位状态快照。
type SlotStatus struct {
	Slot     string `json:"slot"`
	Model    string `json:"model"`
	Loaded   bool   `json:"loaded"`
	VRAMMiB  int    `json:"vram_mib,omitempty"`
	LoadedAt string `json:"loaded_at,omitempty"`
	LastUsed string `json:"last_used,omitempty"`
}

// Status 返回全部槽位状态。
//
// 只读状态快照（stateMu），绝不等推理结束：这个函数被控制台每帧渲染与
// HTTP 状态端点调用，一旦等推理，整个控制台与接口面都会在一次生成期间失去响应。
func (s *Scheduler) Status() []SlotStatus {
	names := []string{hconfig.SlotGPUGenerate, hconfig.SlotCPUTool,
		hconfig.SlotTTS, hconfig.SlotCPUAlign}
	out := make([]SlotStatus, 0, len(names))
	currentFree := -1
	currentFreeRead := false
	for _, name := range names {
		sl := s.slotFor(name)
		st, _ := sl.snapshot()
		vramMiB := st.vramMiB
		// gpu_generate / tts 模型的权重可能在首次推理时懒加载：
		// 用「装载前空闲显存 - 当前空闲显存」动态补足，空闲/CPU 槽位保持 0。
		if st.handle != 0 && st.loadFreeMiB >= 0 && (name == hconfig.SlotGPUGenerate || name == hconfig.SlotTTS) {
			if !currentFreeRead {
				currentFree, _ = s.gpuFreeMiB()
				currentFreeRead = true
			}
			if currentFree >= 0 && st.loadFreeMiB > currentFree {
				if dynamic := st.loadFreeMiB - currentFree; dynamic > vramMiB {
					vramMiB = dynamic
				}
			}
		}
		item := SlotStatus{Slot: name, Model: st.modelID, Loaded: st.handle != 0, VRAMMiB: vramMiB}
		if !st.loadedAt.IsZero() {
			item.LoadedAt = st.loadedAt.Format(time.RFC3339)
		}
		if !st.lastUsed.IsZero() {
			item.LastUsed = st.lastUsed.Format(time.RFC3339)
		}
		out = append(out, item)
	}
	return out
}

// snapshotInterval 槽位状态快照的刷新节拍。
//
// 200ms 与控制台 Tick 同量级：既够界面「实时」，又不至于把观测压力传导给推理线程。
const snapshotInterval = 200 * time.Millisecond

// Snapshot 返回最近一次刷新的槽位状态快照（只读切片，永不等待推理）。
//
// 控制台渲染与 HTTP 状态端点都走这里：读的是一份已经组装好的不可变切片，
// 即便将来 Status 内部再多做什么，渲染帧也不会被推理时长拖住。
// 调用方不得改写返回的切片或其中元素。
func (s *Scheduler) Snapshot() []SlotStatus {
	if p := s.snapshot.Load(); p != nil {
		return *p
	}
	return s.Status()
}

// refreshSnapshot 重建快照并发布。
func (s *Scheduler) refreshSnapshot() {
	status := s.Status()
	s.snapshot.Store(&status)
}

// StartSnapshotRefresher 启动槽位状态快照的后台刷新。
//
// 与空闲卸载共用同一个 stop 通道：宿主关掉它，两个协程各自收尾。
func (s *Scheduler) StartSnapshotRefresher(stop <-chan struct{}) {
	s.snapshotDone = make(chan struct{})
	go func() {
		defer close(s.snapshotDone)
		ticker := time.NewTicker(snapshotInterval)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				s.refreshSnapshot()
			}
		}
	}()
}

// StopSnapshotRefresher 等待快照刷新协程退出（调用方须先关闭 stop 通道）。
func (s *Scheduler) StopSnapshotRefresher() {
	if s.snapshotDone != nil {
		<-s.snapshotDone
		s.snapshotDone = nil
	}
}

// StartIdleUnloader 按各模型的 idle_unload_seconds 定期卸载空闲槽位。
func (s *Scheduler) StartIdleUnloader(stop <-chan struct{}) {
	s.idleDone = make(chan struct{})
	go func() {
		defer close(s.idleDone)
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				s.unloadIdle()
			}
		}
	}()
}

// StopIdleUnloader 等待空闲卸载协程退出。调用方必须先关闭传给
// StartIdleUnloader 的 stop 通道，再调用本方法，最后才能释放原生库。
func (s *Scheduler) StopIdleUnloader() {
	if s.idleDone != nil {
		<-s.idleDone
		s.idleDone = nil
	}
}

// unloadIdle 回收空闲超时的槽位。
//
// 逐个槽位非阻塞取令牌：某个槽位正在推理就跳过它，绝不为回收空闲模型
// 去等一次生成结束（那会把维护协程拖进推理时长里）。
func (s *Scheduler) unloadIdle() {
	for _, name := range []string{hconfig.SlotGPUGenerate, hconfig.SlotTTS, hconfig.SlotCPUAlign} {
		s.unloadIdleSlot(name)
	}
}

// unloadIdleSlot 尝试回收单个槽位。
func (s *Scheduler) unloadIdleSlot(name string) {
	sl := s.slotFor(name)
	if !sl.acquireGate(0) {
		return
	}
	defer sl.releaseGate()
	st, _ := sl.snapshot()
	if st.modelID == "" || st.handle == 0 {
		return
	}
	m, ok := s.models[st.modelID]
	if !ok || m.IdleUnloadSeconds <= 0 || time.Since(st.lastUsed) < time.Duration(m.IdleUnloadSeconds)*time.Second {
		return
	}
	if lib := s.lib; lib != nil {
		if err := lib.UnloadModel(st.handle); err != nil {
			// 卸载失败时保留槽位状态与句柄，让下一轮空闲回收重试，避免句柄丢失后显存无法回收。
			host.Warn(schedulerModule, "空闲卸载 %s 失败: %v", st.modelID, err)
			return
		}
	}
	sl.clearState()
}

// ParamsJSON 把模型配置编码为原生层加载参数。
//
// 这里不再下发 KV 快照的内存预算：预算只有一份，来自 kvstore 策略（ram_mib），
// 由 kvcache 在引擎启动时统一下发；每个模型各自带一份上限会让「这台机器一共能用
// 多少 KV」永远算不清。
func ParamsJSON(m hconfig.Model) (string, error) {
	normalize := true
	if m.Normalize != nil {
		normalize = *m.Normalize
	}
	p := map[string]any{
		"model_path":         m.Model,
		"mmproj_path":        m.MMProj,
		"audio_mmproj_path":  m.AudioMMProj,
		"audio_adapter_path": m.AudioAdapter,
		"reverse_path":       m.ReversePath,
		"draft_path":         m.Draft,
		"ctx":                m.Ctx,
		"ngl":                m.NGL,
		"n_cpu_moe":          m.NCPUMoE,
		"expert_profile":     m.ExpertProfile,
		"engram_path":        m.EngramPath,
		"experts_path":       m.ExpertsPath,
		"mtp_path":           m.MTPPath,
		"expert_vram_mb":     m.ExpertVRAMMB,
		"backend":            hconfig.BackendForSlot(m.Slot),
		"flash_attn":         m.FlashAttn,
		"kv_k":               m.KVCache.K,
		"kv_v":               m.KVCache.V,
		"n_batch":            m.Batch.NBatch,
		"n_ubatch":           m.Batch.NUbatch,
		"threads":            m.Threads,
		"embedding":          m.Embedding,
		"pooling":            m.Pooling,
		"normalize":          normalize,

		// 采样默认值：请求里没写的字段由原生回落到这里。
		"sampling": map[string]any{
			"temperature":       m.Sampling.Temperature,
			"top_p":             m.Sampling.TopP,
			"top_k":             m.Sampling.TopK,
			"min_p":             m.Sampling.MinP,
			"repeat_penalty":    m.Sampling.RepeatPenalty,
			"presence_penalty":  m.Sampling.PresencePenalty,
			"frequency_penalty": m.Sampling.FrequencyPenalty,
		},

		"spec_draft_max": m.SpecDraftMax,
		"spec_sampled":   m.SpecSampled,
		// 注意：跨轮 KV 快照仅由人格智能体（cache_priority >= 1）写入；
		// 非人格 / 一次性请求默认 priority=0，由通道侧以 ckpt=0 禁止会话缓存驻留与 SSD 溢出。
		// 图像生成专属
		"vae":       m.VAE,
		"audio_vae": m.AudioVAE,
		"clip_l":    m.ClipL,
		"t5xxl":   m.T5XXL,
		"llm":     m.LLM,
		"upscale": m.Upscale,
		"steps":   m.Steps,
		"cfg":     m.CFGScale,
		"sampler": m.Sampler,
		"vram": map[string]any{
			"max_gib":     m.VRAM.MaxGiB,
			"offload_cpu": m.VRAM.OffloadCPU,
			"vae_decode":  m.VRAM.VAEDecode,
		},
	}
	// 原生侧按 kind 分派到主库内的能力分支。
	switch m.Kind {
	case hconfig.KindImage:
		p["kind"] = "image"
	case hconfig.KindTTS:
		p["kind"] = "tts"
	case hconfig.KindMusic:
		p["kind"] = "music"
	case hconfig.KindAlign:
		p["kind"] = "align"
	case hconfig.KindTool:
		// 多模型工具槽：只有人声分离是独立的原生能力分支；嵌入/ASR 都走文本通道。
		if m.ToolRole == hconfig.ToolRoleSeparate {
			p["kind"] = "separate"
		} else {
			p["kind"] = "text"
		}
	default:
		p["kind"] = "text"
	}
	// 留空时不表态，让原生沿用默认值（seed 默认随机）。
	if m.Sampling.Seed > 0 {
		p["seed"] = m.Sampling.Seed
	}

	// 语音模型：原生层只接收 model_dir 下的文件名；目录由 model 路径派生，
	// 不再在配置里重复声明。
	if m.Kind == hconfig.KindTTS {
		p["engine"] = m.Engine
		p["model_dir"] = filepath.Dir(m.Model)
		p["model"] = filepath.Base(m.Model)
		if m.Codec != "" {
			p["codec"] = filepath.Base(m.Codec)
		}
		p["voice_design"] = m.VoiceDesign
		p["use_fa"] = m.UseFA
		p["clamp_fp16"] = m.ClampFP16
	}

	// 音乐模型（minimaxmusic.cpp）：五件 GGUF 各自单独给文件名，
	// 目录由主干 model 的路径派生。
	if m.Kind == hconfig.KindMusic && m.Engine == hconfig.EngineMiniMaxMusic {
		p["engine"] = m.Engine
		p["model_dir"] = filepath.Dir(m.Model)
		p["model"] = filepath.Base(m.Model)
		p["depth"] = filepath.Base(m.Depth)
		p["cond"] = filepath.Base(m.Cond)
		p["dit"] = filepath.Base(m.Dit)
		p["vocoder"] = filepath.Base(m.Vocoder)
		p["steps"] = m.Steps
		p["duration"] = m.Duration
		p["lm_cfg"] = m.LmCfg
		p["lm_top_k"] = m.LmTopK
		p["dit_cfg"] = m.DitCfg
		p["peak_clip"] = m.PeakClip
		p["max_batch"] = m.MaxBatch
		p["use_fa"] = m.UseFA
		p["keep_loaded"] = m.KeepLoaded
	}
	// qwen4exp 通道（qwen4 的唯一实现）：引擎编在主库里，原生侧只保留模板与分词，
	// 权重产物路径与开关原样下发。pack 缺省时也下发 PLE 与开关：manifest 由原生侧
	// 按主干分片就地生成，配置只描述 GGUF。
	if m.Pack != "" {
		p["pack"] = m.Pack
	}
	if m.Pack != "" || m.PLE != "" {
		// 只下发显式写过的开关：空值会覆盖原生侧的默认（"auto" 等），
		// 而那正是 manifest 缺省与投机窗口缺省所依赖的。
		p["ple"] = m.PLE
		if m.EngramPlacement != "" {
			p["engram_placement"] = m.EngramPlacement
		}
		if m.EngramRowCache > 0 {
			p["engram_row_cache"] = m.EngramRowCache
		}
		if m.ExpertCacheMode != "" {
			p["expert_cache_mode"] = m.ExpertCacheMode
		}
		if m.PrefillMode != "" {
			p["prefill_mode"] = m.PrefillMode
		}
		if m.SpecWindow > 0 {
			p["spec_window"] = m.SpecWindow
		}
	}

	// 歌词对齐 / 人声分离（主库 selenode_runtime.dll）的 kind 已由上方 switch 分派，
	// model_path 与其它模型共用同一字段，无需重复赋值。
	b, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	return string(b), nil
}
