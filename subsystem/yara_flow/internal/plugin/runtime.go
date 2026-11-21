package plugin

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/dop251/goja"

	"YaraFlow/internal/logger"
	"YaraFlow/internal/plugin/ltp9"
)

// defaultToolTimeoutSeconds 插件工具执行的兜底超时。工具未在 plugin.json 或注册时声明
// timeoutSeconds 时使用该值，防止插件内某个同步调用挂起导致主流程被永久阻塞。
const defaultToolTimeoutSeconds = 300

type GojaRuntime struct {
	sandbox        *Sandbox
	manifest       *PluginManifest
	pluginDir      string
	api            *APIRegistry
	program        *goja.Program
	loaded         bool
	configReloadFn goja.Callable

	// execMu 串行化同一插件内的工具/命令执行（Goja 运行时非线程安全）。
	// 异步工具在后台 goroutine 执行时，避免与主消息循环并发调用同一插件的 JS。
	execMu sync.Mutex

	// broken 标记插件运行时已被超时中断。goja 在被 Interrupt 后不保证状态安全，
	// 因此中断一次后，该插件后续所有工具/命令调用直接拒绝，直到插件被重载。
	broken atomic.Bool

	// ltp9Mode 标记本运行时为 LTP9 宿主 facade 运行时：不再运行 yara.* 脚本沙箱，
	// ExecuteTool/ExecuteCommand/CallFunction 一律委托给 internal/plugin/ltp9 引擎。
	// 由 NewLTP9Runtime 构造，供 PluginManager 聚合 LTP9 插件使用。
	ltp9ID   string
	ltp9Mode bool
}

// NewLTP9Runtime 构造一个 LTP9 宿主 facade 运行时，逻辑上“已加载”（真实加载/执行交给 ltp9 引擎）。
// manifest 为宿主合成的插件清单；ltp9ID 为 ltp9 引擎内插件 ID。
func NewLTP9Runtime(ltp9ID string, manifest *PluginManifest) *GojaRuntime {
	return &GojaRuntime{
		manifest: manifest,
		loaded:   true,
		ltp9ID:   ltp9ID,
		ltp9Mode: true,
	}
}

func NewGojaRuntime(manifest *PluginManifest, pluginDir string, api *APIRegistry) *GojaRuntime {
	timeout := 30 * time.Second
	sandbox := NewSandbox(timeout)

	api.SetSandbox(sandbox)

	return &GojaRuntime{
		sandbox:   sandbox,
		manifest:  manifest,
		pluginDir: pluginDir,
		api:       api,
	}
}

func (r *GojaRuntime) Load() error {
	if r.ltp9Mode {
		// LTP9 facade：真实加载由 ltp9 引擎完成，这里视为已加载。
		return nil
	}
	if r.loaded {
		return fmt.Errorf("plugin %s is already loaded", r.manifest.ID)
	}

	src, err := r.loadMainScript()
	if err != nil {
		return fmt.Errorf("failed to load main script: %w", err)
	}

	program, err := r.sandbox.Compile(r.manifest.Main, src)
	if err != nil {
		return fmt.Errorf("failed to compile script: %w", err)
	}
	r.program = program

	r.sandbox.Set("__pluginId", r.manifest.ID)
	r.sandbox.Set("__pluginDir", r.pluginDir)

	if err := r.executeBootstrap(); err != nil {
		return fmt.Errorf("failed to bootstrap plugin: %w", err)
	}

	r.loaded = true
	logger.Sugar.Infow("[Plugin] loaded successfully", "id", r.manifest.ID)
	return nil
}

func (r *GojaRuntime) loadMainScript() (string, error) {
	mainPath := filepath.Join(r.pluginDir, r.manifest.Main)
	data, err := os.ReadFile(mainPath)
	if err != nil {
		return "", fmt.Errorf("failed to read %s: %w", mainPath, err)
	}
	return string(data), nil
}

func (r *GojaRuntime) executeBootstrap() error {
	if _, err := r.sandbox.RunProgram(r.program); err != nil {
		return err
	}

	r.captureLifecycleFns()

	r.injectPluginLogger()

	initFn := r.sandbox.Get("onLoad")
	if initFn != nil && !goja.IsUndefined(initFn) {
		if callable, ok := goja.AssertFunction(initFn); ok {
			_, err := callable(goja.Undefined())
			if err != nil {
				logger.Sugar.Warnw("[Plugin] onLoad failed", "id", r.manifest.ID, "error", err)
			}
		}
	}

	return nil
}

func (r *GojaRuntime) captureLifecycleFns() {
	if fn := r.sandbox.Get("onConfigUpdate"); fn != nil && !goja.IsUndefined(fn) {
		if callable, ok := goja.AssertFunction(fn); ok {
			r.configReloadFn = callable
		}
	}
}

func (r *GojaRuntime) injectPluginLogger() {
	pluginLogger := map[string]any{
		"info": func(call goja.FunctionCall) goja.Value {
			args := make([]any, len(call.Arguments))
			for i, arg := range call.Arguments {
				args[i] = arg.Export()
			}
			logger.Sugar.Infow("[Plugin] log", "id", r.manifest.ID, "args", args)
			return goja.Undefined()
		},
		"warn": func(call goja.FunctionCall) goja.Value {
			args := make([]any, len(call.Arguments))
			for i, arg := range call.Arguments {
				args[i] = arg.Export()
			}
			logger.Sugar.Warnw("[Plugin] log", "id", r.manifest.ID, "args", args)
			return goja.Undefined()
		},
		"error": func(call goja.FunctionCall) goja.Value {
			args := make([]any, len(call.Arguments))
			for i, arg := range call.Arguments {
				args[i] = arg.Export()
			}
			logger.Sugar.Warnw("[Plugin] ERROR", "id", r.manifest.ID, "args", args)
			return goja.Undefined()
		},
		"debug": func(call goja.FunctionCall) goja.Value {
			args := make([]any, len(call.Arguments))
			for i, arg := range call.Arguments {
				args[i] = arg.Export()
			}
			logger.Sugar.Infow("[Plugin] DEBUG", "id", r.manifest.ID, "args", args)
			return goja.Undefined()
		},
	}
	r.sandbox.Set("__logger", pluginLogger)
}

func (r *GojaRuntime) NotifyConfigReload(scope string, configData map[string]any, version string) {
	if r.configReloadFn == nil {
		return
	}

	vm := r.sandbox.Runtime()
	if vm == nil {
		return
	}

	jsScope := vm.ToValue(scope)
	jsConfig := vm.ToValue(configData)
	jsVersion := vm.ToValue(version)

	_, err := r.configReloadFn(goja.Undefined(), jsScope, jsConfig, jsVersion)
	if err != nil {
		logger.Sugar.Warnw("[Plugin] onConfigUpdate failed", "id", r.manifest.ID, "error", err)
	}
}

// HasConfigUpdate 判断插件是否实现了 onConfigUpdate 生命周期函数。
func (r *GojaRuntime) HasConfigUpdate() bool {
	return r.configReloadFn != nil
}

func (r *GojaRuntime) Unload() error {
	if r.ltp9Mode {
		// LTP9 facade：卸载由 ltp9 引擎（reconcile/removal）完成，这里仅复位本地状态标记。
		r.loaded = false
		return nil
	}
	if !r.loaded {
		return nil
	}

	unloadFn := r.sandbox.Get("onUnload")
	if unloadFn != nil && !goja.IsUndefined(unloadFn) {
		if callable, ok := goja.AssertFunction(unloadFn); ok {
			_, err := callable(goja.Undefined())
			if err != nil {
				logger.Sugar.Warnw("[Plugin] onUnload failed", "id", r.manifest.ID, "error", err)
			}
		}
	}

	r.api.Cleanup()

	r.sandbox.Interrupt()
	r.loaded = false
	r.program = nil

	logger.Sugar.Infow("[Plugin] unloaded", "id", r.manifest.ID)
	return nil
}

func (r *GojaRuntime) Reload() error {
	if err := r.Unload(); err != nil {
		return err
	}
	return r.Load()
}

func (r *GojaRuntime) CallFunction(name string, args ...any) (any, error) {
	if r.ltp9Mode {
		return ltp9.Call(r.ltp9ID, name, args)
	}
	if !r.loaded {
		return nil, fmt.Errorf("plugin %s is not loaded", r.manifest.ID)
	}

	fn := r.sandbox.Get(name)
	if fn == nil || goja.IsUndefined(fn) {
		return nil, fmt.Errorf("function %s not found in plugin %s", name, r.manifest.ID)
	}

	callable, ok := goja.AssertFunction(fn)
	if !ok {
		return nil, fmt.Errorf("%s is not a function in plugin %s", name, r.manifest.ID)
	}

	jsArgs := make([]goja.Value, len(args))
	for i, arg := range args {
		jsArgs[i] = r.sandbox.Runtime().ToValue(arg)
	}

	result, err := callable(goja.Undefined(), jsArgs...)
	if err != nil {
		return nil, fmt.Errorf("plugin %s function %s error: %w", r.manifest.ID, name, err)
	}

	return result.Export(), nil
}

func (r *GojaRuntime) IsLoaded() bool {
	if r.ltp9Mode {
		return ltp9.IsPluginLoaded(r.ltp9ID)
	}
	return r.loaded
}

func (r *GojaRuntime) Manifest() *PluginManifest {
	return r.manifest
}

func (r *GojaRuntime) ID() string {
	return r.manifest.ID
}

func (r *GojaRuntime) API() *APIRegistry {
	if r.ltp9Mode {
		return nil
	}
	return r.api
}

func (r *GojaRuntime) Sandbox() *Sandbox {
	if r.ltp9Mode {
		return nil
	}
	return r.sandbox
}

func (r *GojaRuntime) ExecuteTool(toolName string, params map[string]any, context map[string]any) (result any, err error) {
	if r.ltp9Mode {
		ret, cerr := ltp9.CallToolWithContext(r.ltp9ID, toolName, params, context)
		if cerr != nil {
			return nil, cerr
		}
		return ret, nil
	}
	defer func() {
		if rec := recover(); rec != nil {
			logger.Sugar.Warnw("[Plugin] tool panic", "id", r.manifest.ID, "tool", toolName, "panic", rec)
			result = nil
			err = fmt.Errorf("tool %s panic: %v", toolName, rec)
		}
	}()

	if !r.loaded {
		return nil, fmt.Errorf("plugin %s is not loaded", r.manifest.ID)
	}

	handler, ok := r.api.GetToolHandler(toolName)
	if !ok {
		return nil, fmt.Errorf("tool handler not found: %s", toolName)
	}

	if r.sandbox == nil {
		return nil, fmt.Errorf("sandbox is nil for plugin %s", r.manifest.ID)
	}

	// 串行化同一插件的执行（Goja 非线程安全），异步工具后台 goroutine 与主循环并发时避免竞态
	r.execMu.Lock()
	defer r.execMu.Unlock()

	vm := r.sandbox.Runtime()
	if vm == nil {
		return nil, fmt.Errorf("runtime is nil for plugin %s", r.manifest.ID)
	}

	// 工具执行超时兜底：插件JS内某个同步调用（如外部HTTP、LLM）挂起时，
	// 超过工具声明/默认超时后触发 goja 中断并标记 broken，避免永久阻塞主流程
	// 和同群后续消息处理。中断后 VM 状态不再安全，该插件此后被拒直到重载。
	if r.broken.Load() {
		return nil, fmt.Errorf("plugin %s runtime interrupted by previous timeout; reload required", r.manifest.ID)
	}
	timeout := r.toolTimeout(toolName)
	timer := time.AfterFunc(timeout, func() {
		r.broken.Store(true)
		vm.Interrupt(fmt.Sprintf("plugin tool %s timed out after %v", toolName, timeout))
	})

	jsParams := vm.ToValue(params)
	jsContext := vm.ToValue(context)
	execResult, execErr := handler(goja.Undefined(), jsParams, jsContext)
	timer.Stop()

	if execErr != nil {
		return nil, fmt.Errorf("plugin %s tool %s error: %w", r.manifest.ID, toolName, execErr)
	}

	return execResult.Export(), nil
}

// toolTimeout 返回指定工具的执行超时：优先取工具声明的 timeoutSeconds，未声明用默认兜底。
func (r *GojaRuntime) toolTimeout(toolName string) time.Duration {
	if r.api != nil {
		for _, e := range r.api.GetToolDefinitions() {
			if e.Definition.Name == toolName && e.Definition.TimeoutSeconds > 0 {
				return time.Duration(e.Definition.TimeoutSeconds) * time.Second
			}
		}
	}
	return defaultToolTimeoutSeconds * time.Second
}

func (r *GojaRuntime) ExecuteCommand(cmdName string, match map[string]string, platform string, groupID string, senderID string) (cmdResult string, err error) {
	if r.ltp9Mode {
		defer func() {
			if rec := recover(); rec != nil {
				logger.Sugar.Warnw("[Plugin] command panic", "id", r.ltp9ID, "cmd", cmdName, "panic", rec)
				cmdResult = ""
				err = fmt.Errorf("command %s panic: %v", cmdName, rec)
			}
		}()
		// 还原命令文本：优先用捕获组重建完整文本，否则用命令名本身。
		text := cmdName
		if match != nil && match["0"] != "" {
			text = match["0"]
		}
		context := map[string]any{
			"platform": platform,
			"groupId":  groupID,
			"userId":   senderID,
			"match":    match,
		}
		ret, cerr := ltp9.Command(r.ltp9ID, text, context)
		if cerr != nil {
			return "", cerr
		}
		return fmt.Sprintf("%v", ret), nil
	}
	defer func() {
		if rec := recover(); rec != nil {
			logger.Sugar.Warnw("[Plugin] command panic", "id", r.manifest.ID, "cmd", cmdName, "panic", rec)
			cmdResult = ""
			err = fmt.Errorf("command %s panic: %v", cmdName, rec)
		}
	}()

	if !r.loaded {
		return "", fmt.Errorf("plugin %s is not loaded", r.manifest.ID)
	}

	id := r.manifest.ID + "." + cmdName
	handler, ok := r.api.GetCommandHandler(id)
	if !ok {
		return "", fmt.Errorf("command handler not found: %s", cmdName)
	}

	if r.sandbox == nil {
		return "", fmt.Errorf("sandbox is nil for plugin %s", r.manifest.ID)
	}

	// 串行化同一插件的执行（Goja 非线程安全）
	r.execMu.Lock()
	defer r.execMu.Unlock()

	vm := r.sandbox.Runtime()
	if vm == nil {
		return "", fmt.Errorf("runtime is nil for plugin %s", r.manifest.ID)
	}

	jsMatch := vm.ToValue(match)
	jsContext := vm.ToValue(map[string]any{
		"platform": platform,
		"groupId":  groupID,
	})
	execResult, execErr := handler(goja.Undefined(), jsMatch, jsContext)
	if execErr != nil {
		return "", fmt.Errorf("plugin %s command %s error: %w", r.manifest.ID, cmdName, execErr)
	}

	return execResult.String(), nil
}
