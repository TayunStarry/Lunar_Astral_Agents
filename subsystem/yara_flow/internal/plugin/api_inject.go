package plugin

import (
	"fmt"

	"github.com/dop251/goja"

	"YaraFlow/internal/bus"
	"YaraFlow/internal/chat"
	"YaraFlow/internal/hook"
	"YaraFlow/internal/logger"
	"YaraFlow/internal/platform"
)

// ─── 共享类型定义 ───

type toolDefEntry struct {
	Name       string
	Definition ToolDef
}

type eventHandlerEntry struct {
	Name             string
	Description      string
	EventType        string
	InterceptMessage bool
	Weight           int
	Handler          goja.Callable
}

type llmProviderEntry struct {
	ClientType  string
	Name        string
	Description string
	Version     string
	Handler     goja.Callable
}

type apiEntry struct {
	Name        string
	Description string
	Version     string
	Public      bool
	Handler     goja.Callable
}

type eventSubEntry struct {
	Topic    string
	Callback goja.Callable
	Adapter  *jsEventAdapter
}

type hookEntry struct {
	HookType hook.HookType
	Handler  hook.HookHandler
}

type cmdDefEntry struct {
	Name     string
	Pattern  string
	PluginID string
}

// ─── APIRegistry 协调器 ───

// APIRegistry 是 API 注入的协调器，负责管理和调用各个注入器
type APIRegistry struct {
	ctx       *InjectorContext
	injectors []APIInjector
}

// NewAPIRegistry 创建 API 注册表并初始化所有内置注入器
func NewAPIRegistry(sandbox *Sandbox, pluginID string, pluginDir string, manifest *PluginManifest) *APIRegistry {
	ctx := NewInjectorContext(sandbox, pluginID, pluginDir, manifest)

	registry := &APIRegistry{
		ctx:       ctx,
		injectors: make([]APIInjector, 0),
	}

	// 注册所有内置注入器
	registry.registerBuiltinInjectors()

	return registry
}

// registerBuiltinInjectors 注册所有内置 API 注入器
func (api *APIRegistry) registerBuiltinInjectors() {
	api.injectors = append(api.injectors,
		NewEventInjector(api.ctx),
		NewHookInjector(api.ctx),
		NewCommandInjector(api.ctx),
		NewMessageInjector(api.ctx),
		NewLoggerInjector(api.ctx),
		NewToolInjector(api.ctx),
		NewFileInjector(api.ctx),
		NewEncodingInjector(api.ctx),
		NewCryptoInjector(api.ctx),
		NewEventHandlerInjector(api.ctx),
		NewLLMProviderInjector(api.ctx),
		NewAPIRegisterInjector(api.ctx),
		NewConfigFileInjector(api.ctx),
		NewModelAccessInjector(api.ctx),
		NewHTTPInjector(api.ctx),
		NewAsyncTaskInjector(api.ctx),
		NewDatabaseInjector(api.ctx),
		NewEmojiInjector(api.ctx),
		NewKnowledgeInjector(api.ctx),
		NewNetworkInjector(api.ctx),
		NewPlatformInjector(api.ctx),
		NewTimeInjector(api.ctx),
		NewImageInjector(api.ctx),
	)
}

// Inject 注入所有已注册的 API
func (api *APIRegistry) Inject() error {
	for _, injector := range api.injectors {
		if err := injector.Inject(); err != nil {
			return fmt.Errorf("failed to inject %s API: %w", injector.APIName(), err)
		}
	}
	return nil
}

// ─── Setter 方法（委托给 InjectorContext） ───

func (api *APIRegistry) SetSandbox(s *Sandbox) {
	api.ctx.SetSandbox(s)
}

func (api *APIRegistry) SetCrossPluginAPICallFn(fn func(string, map[string]any) (any, error)) {
	api.ctx.SetCrossPluginAPICallFn(fn)
}

func (api *APIRegistry) SetCommandProcessor(cp CommandRegistrar) {
	api.ctx.SetCommandProcessor(cp)
}

// SetImageCacheFn 注入图片缓存读取回调，供 yara.image.getCached 使用
func (api *APIRegistry) SetImageCacheFn(fn func(string) (string, error)) {
	api.ctx.SetImageCacheFn(fn)
}

func (api *APIRegistry) SetSendMessageFn(fn func(platform.Message) error) {
	api.ctx.SetSendMessageFn(fn)
}

// SetSession 设置当前会话，插件发消息时用于记录到聊天历史
func (api *APIRegistry) SetSession(session *chat.ChatSession) {
	api.ctx.SetSession(session)
}

// ClearSession 清除当前会话引用
func (api *APIRegistry) ClearSession() {
	api.ctx.ClearSession()
}

// ─── Getter 方法（委托给 InjectorContext） ───

func (api *APIRegistry) GetCommandHandler(name string) (goja.Callable, bool) {
	return api.ctx.GetCommandHandler(name)
}

func (api *APIRegistry) GetToolHandler(name string) (goja.Callable, bool) {
	return api.ctx.GetToolHandler(name)
}

func (api *APIRegistry) GetToolDefinitions() []toolDefEntry {
	return api.ctx.GetToolDefinitions()
}

func (api *APIRegistry) GetEventHandlerEntries() []eventHandlerEntry {
	return api.ctx.GetEventHandlerEntries()
}

func (api *APIRegistry) GetLLMProviderEntries() []llmProviderEntry {
	return api.ctx.GetLLMProviderEntries()
}

func (api *APIRegistry) GetAPIEntries() []apiEntry {
	return api.ctx.GetAPIEntries()
}

func (api *APIRegistry) GetAPIHandler(name string) (goja.Callable, bool) {
	return api.ctx.GetAPIHandler(name)
}

func (api *APIRegistry) GetLLMProviderHandler(clientType string) (goja.Callable, bool) {
	return api.ctx.GetLLMProviderHandler(clientType)
}

func (api *APIRegistry) GetEventHandlerByName(name string) (goja.Callable, bool) {
	return api.ctx.GetEventHandlerByName(name)
}

// Cleanup 清理插件注册的所有资源
func (api *APIRegistry) Cleanup() {
	api.ctx.Cleanup()
}

// ─── jsEventAdapter ───

type jsEventAdapter struct {
	ctx      *InjectorContext
	callback goja.Callable
	topic    string
}

func (a *jsEventAdapter) HandleEvent(event bus.Event) {
	defer func() {
		if r := recover(); r != nil {
			logger.Sugar.Warnw("[Plugin] event handler panic", "id", a.ctx.pluginID, "topic", a.topic, "panic", r)
		}
	}()

	a.ctx.mu.RLock()
	vm, err := a.ctx.sandboxSafe()
	a.ctx.mu.RUnlock()

	if err != nil {
		logger.Sugar.Debugw("[Plugin] skip event", "id", a.ctx.pluginID, "error", err, "topic", a.topic)
		return
	}

	var jsPayload goja.Value
	if event.Payload == nil {
		jsPayload = goja.Null()
	} else {
		jsPayload = vm.ToValue(event.Payload)
	}
	_, cbErr := a.callback(goja.Undefined(), jsPayload)
	if cbErr != nil {
		logger.Sugar.Warnw("[Plugin] event handler error", "id", a.ctx.pluginID, "topic", a.topic, "error", cbErr)
	}
}

// ─── 工具函数 ───

func jsifyMessage(_ *goja.Runtime, msg *platform.Message) map[string]any {
	if msg == nil {
		return nil
	}

	return map[string]any{
		"id":         msg.ID,
		"senderId":   msg.SenderID,
		"senderName": msg.SenderName,
		"groupId":    msg.GroupID,
		"content":    msg.Content,
		"isAtMe":     msg.IsAtMe,
		"hasImage":   msg.HasImage,
		"timestamp":  msg.Timestamp,
		"platform":   msg.Platform,
	}
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// argToBytes 将 goja 参数转换为 []byte
// 支持：
//   - Uint8Array 等 typed array（goja 原生支持，导出为 []byte）
//   - ArrayBuffer（如 new Uint8Array([...]).buffer，导出为 goja.ArrayBuffer）
//   - 整数数组（如 [0xFE, 0x01, ...]，兼容旧插件）
//   - 字符串（UTF-8 文本）
//
// 二进制数据推荐用 Uint8Array/ArrayBuffer 或配合 yara.encoding.base64Decode，无需手写整数数组
func argToBytes(arg goja.Value) []byte {
	switch v := arg.Export().(type) {
	case []byte: // Uint8Array / Uint8ClampedArray 等
		return v
	case goja.ArrayBuffer: // ArrayBuffer
		return v.Bytes()
	case []any: // 兼容旧插件：整数数组（如 [0xFE, 0x01, ...]）
		result := make([]byte, len(v))
		for i, n := range v {
			var val int
			switch t := n.(type) {
			case int64:
				val = int(t)
			case float64:
				val = int(t)
			default:
				val = 0
			}
			if val < 0 {
				val = 0
			}
			if val > 255 {
				val = 255
			}
			result[i] = byte(val)
		}
		return result
	default:
		// 默认作为字符串（UTF-8 文本）
		return []byte(arg.String())
	}
}
