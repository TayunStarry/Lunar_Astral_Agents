package app

// ai_server.go 纯 AI 服务模式：只装配统一推理引擎与模型服务端点。
//
// 与主程序共用同一个可执行文件，由 -ai-server 切换：不启动人格、生活、分镜、
// 前端与记忆库，只做三件事——装载引擎、监听推理端点、在控制台展示服务指标。
//
// 为什么合并而不是两个 exe：端点、宿主端口与推理实现本来就同源，独立 exe 只是
// 把同一份装配再写一遍；合并后模型清单、DLL 目录与端口配置只有一份来源，也不用
// 再维护一套编译期开关（-tags selenode_standalone）。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/logger"
	persistencehttp "LunarSubsystem/LunarHarness/engine/persistence/httpapi"
	"LunarSubsystem/LunarHarness/engine/resource"
	"LunarSubsystem/LunarHarness/engine/logbuf"
	runtimechat "LunarSubsystem/SelenodeRuntime/chat"
	"LunarSubsystem/SelenodeRuntime/host"
	selenodeapi "LunarSubsystem/SelenodeRuntime/httpapi"
	"LunarSubsystem/SelenodeRuntime/httpserve"
	"LunarSubsystem/SelenodeRuntime/runtime"
)

// aiServerStatusInterval 控制台指标缓存的刷新节拍。
//
// 1 秒与「运行实况」的采样同量级：显存是实时读数（cudaMemGetInfo），没必要
// 每秒多次去问原生库；渲染路径只读缓存，不会因为这一次探测而停帧。
const aiServerStatusInterval = time.Second

// RunAIServer 以纯 AI 服务模式运行，阻塞直到控制台退出（或无终端时收到中断信号）。
// ln 是 main 在装配前独占绑定的实例监听器：与服务端共用同一次 bind。
func RunAIServer(ln net.Listener) error {
	wireAIServerPorts()

	dllPath := filepath.Join(config.SelenodeEngineDir, config.SelenodeCoreDLL)
	if err := runtime.Init(config.SelenodeModelsPath, dllPath); err != nil {
		return fmt.Errorf("统一推理引擎初始化失败: %w", err)
	}
	defer runtime.Shutdown()

	startAIServerStatus()
	defer stopAIServerStatus()

	srv := &http.Server{
		Handler:           aiServerHandler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("Selenode", "模型服务运行失败: %v", err)
		}
	}()
	logger.Info("Selenode", "纯 AI 服务模式已启动：%s（模型服务端点 /agent/*）", aiServerURL())

	runErr := RunAstralDeck(AstralOptionsFromConfig())
	if runErr != nil {
		// 无控制台环境（服务 / 计划任务）：界面不可用不代表服务要停。
		// 明确降级为「只服务、不画界面」，监控照常通过 HTTP 指标端点完成。
		logger.Warn("Selenode", "Astral Deck 控制台不可用：模型服务继续无界面运行，按 Ctrl+C 停止（%v）", runErr)
		runErr = nil
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		<-ctx.Done()
		stop()
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		logger.Warn("Selenode", "模型服务关闭: %v", err)
	}
	logger.Info("Selenode", "纯 AI 服务模式已停止")
	return runErr
}

// aiServerHandler 装配纯服务模式的路由。
//
// 推理端点仍是引擎自带的那一份（/agent/*），额外只挂 /file/read/：入站媒体信封落盘后
// 模型拿到的是本机视觉引用 http://host:port/file/read/<仓库路径>，这条地址在纯服务
// 模式下必须真实可读，否则引擎取不到原图，模型只能对着「看不见的图」作答。
func aiServerHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/file/read/", persistencehttp.ReadHandler)
	mux.Handle("/", httpserve.Handler())
	return mux
}

// wireAIServerPorts 注入纯服务模式需要的宿主端口。
//
// 只接日志、实况与直驱：任务进度、媒体句柄登记属于资源库与前端，纯服务模式没有
// 这两套机制，不注入时对应调用按设计退化为空操作。
//
// 但入站媒体信封必须接：纯服务模式正是第三方接入面，第三方发图只会得到 OpenAI
// 形态的 image_url / input_image / Anthropic image.source；不接这条链路，两种运行
// 模式对同一份请求的处理就会分叉，「图没进来却不报错」正是从这里漏出去的。
func wireAIServerPorts() {
	host.SetLogger(runtimeLogSink{})
	host.SetLiveSink(runtimeLiveSink{})
	host.SetDirectChat(meteredDirectChat)
	host.SetDirectStream(meteredDirectStream)
	wireInboundMediaEnvelopes()
}

// wireInboundMediaEnvelopes 接上入站媒体信封链路（校验 → 落盘 → 字节校验 → 清洗）。
//
// 信封落盘依赖统一句柄库；纯服务模式此前不初始化它，这里补上。句柄库不可用时
// 仍然接线：媒体会因为「未生成可用句柄」被明确拒绝，而不是被静默丢给模型。
func wireInboundMediaEnvelopes() {
	selenodeapi.PrepareMessagesFunc = prepareAgentMessages
	if err := resource.Init(config.ArchiveDBPath); err != nil {
		logger.Warn("Selenode", "统一句柄库初始化失败，含媒体的外部请求将被明确拒绝: %v", err)
	}
}

// meteredDirectChat 非流式直驱：原样转给运行时自带实现，并记一笔本进程的调用计量。
//
// 非流式拿不到「首 token 时刻」，因此整段耗时算作生成耗时、预填充耗时记为 0：
// 宁可少一个输入速度样本，也不拿整段耗时冒充预填充速度。
func meteredDirectChat(ctx context.Context, req host.DirectRequest) (host.DirectResult, error) {
	start := time.Now()
	result, err := runtimechat.Direct(ctx, req)
	if err != nil {
		return result, err
	}
	aiServerMeterState.record(result, 0, time.Since(start))
	return result, nil
}

// meteredDirectStream 流式直驱：以「首 token 时刻」切分预填充与生成两段耗时。
func meteredDirectStream(ctx context.Context, req host.DirectRequest, onDelta host.DirectDeltaFunc) (host.DirectResult, error) {
	start := time.Now()
	var firstAt time.Time
	wrapped := func(kind, text string) bool {
		if firstAt.IsZero() {
			firstAt = time.Now()
		}
		if onDelta == nil {
			return true
		}
		return onDelta(kind, text)
	}
	result, err := runtimechat.Stream(ctx, req, wrapped)
	if err != nil {
		return result, err
	}
	end := time.Now()
	if firstAt.IsZero() {
		// 没有任何增量（例如纯工具调用）：整段都算生成，不虚构首 token。
		aiServerMeterState.record(result, 0, end.Sub(start))
		return result, nil
	}
	aiServerMeterState.record(result, firstAt.Sub(start), end.Sub(firstAt))
	return result, nil
}

// ==== 本进程计量 ====
//
// 纯服务模式的用量只属于这一次运行：不读也不写主控制台的持久化计量文件，
// 否则一边跑服务一边把人格侧的累计值覆盖掉。

// aiServerMeter 纯服务模式的模型调用计量
type aiServerMeter struct {
	mu    sync.Mutex
	stats logbuf.ModelCallStats
}

// aiServerMeterState 进程级计量实例
var aiServerMeterState = &aiServerMeter{}

// record 入账一次已完成的调用。
//
// 没有 usage 的调用只计次数（UnmeteredCalls），不摊进 token / 速度 / 命中率：
// 按字符估出来的 token 与拿整轮耗时顶替的速度都不是引擎实测。
func (m *aiServerMeter) record(result host.DirectResult, prefill, generation time.Duration) {
	prompt := int64(result.PromptTokens)
	completion := int64(result.CompletionTokens)
	cached := int64(result.CachedTokens)

	m.mu.Lock()
	defer m.mu.Unlock()
	stats := &m.stats
	if prompt == 0 && completion == 0 {
		stats.UnmeteredCalls++
		return
	}
	stats.Calls++
	stats.PromptTokens += prompt
	stats.CompletionTokens += completion
	stats.CachedPromptTokens += cached
	if prompt > stats.MaxPromptTokens {
		stats.MaxPromptTokens = prompt
	}
	if completion > stats.MaxCompletionTokens {
		stats.MaxCompletionTokens = completion
	}
	if prefill > 0 {
		stats.PromptNanos += int64(prefill)
		// 命中前缀不再解码：输入速度的分子只算实际预填充的 token。
		if decoded := prompt - cached; decoded > 0 {
			stats.PrefillTokens += decoded
		}
	}
	stats.GenerationNanos += int64(generation)
	stats.LastCallAt = time.Now()
	stats.LastDuration = generation
	stats.LastCompletion = completion
}

// snapshot 返回计量副本（渲染路径只读副本）
func (m *aiServerMeter) snapshot() logbuf.ModelCallStats {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.stats
}

// ==== 状态缓存 ====

var (
	// aiServerStatusCache 最近一次刷新的服务状态（渲染路径只读它）
	aiServerStatusCache atomic.Pointer[logbuf.AIServerStatus]
	// aiServerStatusMu 保护刷新协程的启停
	aiServerStatusMu sync.Mutex
	// aiServerStatusStop 停止刷新协程的通道（未启动时为 nil）
	aiServerStatusStop chan struct{}
)

// startAIServerStatus 建立首份快照并启动刷新协程（重复调用为空操作）。
func startAIServerStatus() {
	aiServerStatusMu.Lock()
	defer aiServerStatusMu.Unlock()
	if aiServerStatusStop != nil {
		return
	}
	stop := make(chan struct{})
	aiServerStatusStop = stop
	// 先同步落一份：控制台首帧就有内容，而不是先显示一屏「未知」。
	initial := readAIServerStatus()
	aiServerStatusCache.Store(&initial)
	logbuf.SetAIServerStatusHook(func() logbuf.AIServerStatus {
		if p := aiServerStatusCache.Load(); p != nil {
			return *p
		}
		return logbuf.AIServerStatus{}
	})
	go func() {
		ticker := time.NewTicker(aiServerStatusInterval)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				next := readAIServerStatus()
				aiServerStatusCache.Store(&next)
			}
		}
	}()
}

// stopAIServerStatus 停止刷新协程并清空钩子。
func stopAIServerStatus() {
	aiServerStatusMu.Lock()
	defer aiServerStatusMu.Unlock()
	if aiServerStatusStop != nil {
		close(aiServerStatusStop)
		aiServerStatusStop = nil
	}
	logbuf.SetAIServerStatusHook(nil)
}

// readAIServerStatus 实时组装一次服务状态（只在刷新协程与首帧里调用）。
func readAIServerStatus() logbuf.AIServerStatus {
	status := logbuf.AIServerStatus{
		Addr:   aiServerURL(),
		Models: len(runtime.Models()),
		Stats:  aiServerMeterState.snapshot(),
	}
	if raw := runtime.BackendSummary(); raw != "" {
		var info struct {
			Selected string `json:"selected"`
		}
		if json.Unmarshal([]byte(raw), &info) == nil {
			status.Backend = info.Selected
		}
	}
	for _, slot := range runtime.SlotSnapshot() {
		status.Slots = append(status.Slots, logbuf.RuntimeSlot{
			Slot:   slot.Slot,
			Model:  slot.Model,
			Loaded: slot.Loaded,
		})
	}
	// 显存：BackendInfo 是实时读数（cudaMemGetInfo），取第一块 CUDA 设备。
	if raw := runtime.BackendInfo(); raw != "" {
		var info struct {
			CUDA struct {
				Devices []struct {
					FreeMiB  float64 `json:"memory_free_mib"`
					TotalMiB float64 `json:"memory_total_mib"`
				} `json:"devices"`
			} `json:"cuda"`
		}
		if json.Unmarshal([]byte(raw), &info) == nil && len(info.CUDA.Devices) > 0 {
			device := info.CUDA.Devices[0]
			status.VRAMTotalMB = device.TotalMiB
			status.VRAMUsedMB = device.TotalMiB - device.FreeMiB
		}
	}
	return status
}

// aiServerURL 对外展示的服务地址（与监听绑定口径一致）
func aiServerURL() string {
	hostName := "127.0.0.1"
	if config.AllowLAN {
		hostName = "localhost"
	}
	return fmt.Sprintf("http://%s:%d", hostName, config.BasicPort)
}
