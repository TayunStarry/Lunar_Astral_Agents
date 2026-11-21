package plugin

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/dop251/goja"

	"YaraFlow/internal/logger"
)

type Sandbox struct {
	vm          *goja.Runtime
	timeout     time.Duration
	mu          sync.RWMutex
	interrupted bool
	// interruptCh 在沙箱被中断（超时/手动中断）时 close，供阻塞中的原生调用
	// （如 yara.time.sleep）感知中断并立即返回，避免占用 Go 侧无法被 goja Interrupt 打断
	interruptCh chan struct{}
}

func NewSandbox(timeout time.Duration) *Sandbox {
	vm := goja.New()
	s := &Sandbox{
		vm:          vm,
		timeout:     timeout,
		interruptCh: make(chan struct{}),
	}

	s.setupGlobals()
	return s
}

// InterruptCh 返回沙箱中断通知通道（中断后已 close）
func (s *Sandbox) InterruptCh() <-chan struct{} {
	return s.interruptCh
}

func (s *Sandbox) setupGlobals() {
	s.vm.Set("console", map[string]any{
		"log": func(call goja.FunctionCall) goja.Value {
			args := make([]any, len(call.Arguments))
			for i, arg := range call.Arguments {
				args[i] = arg.Export()
			}
			logger.Sugar.Infow("[JS]", "args", args)
			return goja.Undefined()
		},
		"warn": func(call goja.FunctionCall) goja.Value {
			args := make([]any, len(call.Arguments))
			for i, arg := range call.Arguments {
				args[i] = arg.Export()
			}
			logger.Sugar.Warnw("[JS]", "args", args)
			return goja.Undefined()
		},
		"error": func(call goja.FunctionCall) goja.Value {
			args := make([]any, len(call.Arguments))
			for i, arg := range call.Arguments {
				args[i] = arg.Export()
			}
			logger.Sugar.Warnw("[JS]", "args", args)
			return goja.Undefined()
		},
		"debug": func(call goja.FunctionCall) goja.Value {
			args := make([]any, len(call.Arguments))
			for i, arg := range call.Arguments {
				args[i] = arg.Export()
			}
			logger.Sugar.Infow("[JS]", "args", args)
			return goja.Undefined()
		},
	})

	s.vm.Set("setTimeout", func(call goja.FunctionCall) goja.Value {
		panic(s.vm.NewTypeError("setTimeout is not available in plugin sandbox"))
	})
	s.vm.Set("setInterval", func(call goja.FunctionCall) goja.Value {
		panic(s.vm.NewTypeError("setInterval is not available in plugin sandbox"))
	})

	// 注入事件/Hook 点常量对象，插件可直接用 YaraEvents.ON_MESSAGE / YaraHooks.CHAT_RECEIVE_BEFORE_PROCESS，
	// 无需记忆裸字符串（与 plugins/yara.d.ts 的声明保持一致，可配合 IDE 自动补全）
	s.vm.Set("YaraEvents", map[string]any{
		"ON_START":               "ON_START",
		"ON_STOP":                "ON_STOP",
		"ON_MESSAGE_PRE_PROCESS": "ON_MESSAGE_PRE_PROCESS",
		"ON_MESSAGE":             "ON_MESSAGE",
		"ON_PLAN":                "ON_PLAN",
		"POST_LLM":               "POST_LLM",
		"AFTER_LLM":              "AFTER_LLM",
		"POST_SEND_PRE_PROCESS":  "POST_SEND_PRE_PROCESS",
		"POST_SEND":              "POST_SEND",
		"AFTER_SEND":             "AFTER_SEND",
	})
	s.vm.Set("YaraHooks", map[string]any{
		"CHAT_RECEIVE_BEFORE_PROCESS":            "chat.receive.before_process",
		"CHAT_RECEIVE_AFTER_PROCESS":             "chat.receive.after_process",
		"CHAT_COMMAND_BEFORE_EXECUTE":            "chat.command.before_execute",
		"CHAT_COMMAND_AFTER_EXECUTE":             "chat.command.after_execute",
		"EMOJI_CHAT_BEFORE_SELECT":               "emoji.chat.before_select",
		"EMOJI_CHAT_AFTER_SELECT":                "emoji.chat.after_select",
		"EMOJI_REGISTER_AFTER_BUILD_DESCRIPTION": "emoji.register.after_build_description",
		"EMOJI_REGISTER_AFTER_BUILD_EMOTION":     "emoji.register.after_build_emotion",
		"SEND_SERVICE_AFTER_BUILD_MESSAGE":       "send_service.after_build_message",
		"SEND_SERVICE_BEFORE_SEND":               "send_service.before_send",
		"SEND_SERVICE_AFTER_SEND":                "send_service.after_send",
		"CHAT_PLANNER_BEFORE_REQUEST":            "chat.planner.before_request",
		"CHAT_PLANNER_AFTER_RESPONSE":            "chat.planner.after_response",
		"CHAT_REPLYER_BEFORE_REQUEST":            "chat.replyer.before_request",
		"CHAT_REPLYER_BEFORE_MODEL_REQUEST":      "chat.replyer.before_model_request",
		"CHAT_REPLYER_AFTER_RESPONSE":            "chat.replyer.after_response",
		"JARGON_QUERY_BEFORE_SEARCH":             "jargon.query.before_search",
		"JARGON_QUERY_AFTER_SEARCH":              "jargon.query.after_search",
		"JARGON_EXTRACT_BEFORE_PERSIST":          "jargon.extract.before_persist",
		"JARGON_INFERENCE_BEFORE_FINALIZE":       "jargon.inference.before_finalize",
		"EXPRESSION_SELECT_BEFORE_SELECT":        "expression.select.before_select",
		"EXPRESSION_SELECT_AFTER_SELECTION":      "expression.select.after_selection",
		"EXPRESSION_LEARN_AFTER_EXTRACT":         "expression.learn.after_extract",
		"EXPRESSION_LEARN_BEFORE_UPSERT":         "expression.learn.before_upsert",
	})
}

func (s *Sandbox) RunString(script string) (goja.Value, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.interrupted {
		return nil, fmt.Errorf("sandbox has been interrupted")
	}

	ctx, cancel := context.WithTimeout(context.Background(), s.timeout)
	defer cancel()

	resultChan := make(chan struct {
		val goja.Value
		err error
	}, 1)

	go func() {
		defer func() { recover() }()
		val, err := s.vm.RunString(script)
		select {
		case resultChan <- struct {
			val goja.Value
			err error
		}{val, err}:
		default:
		}
	}()

	select {
	case result := <-resultChan:
		return result.val, result.err
	case <-ctx.Done():
		s.notifyInterruptLocked()
		return nil, fmt.Errorf("script execution timed out after %v", s.timeout)
	}
}

func (s *Sandbox) RunProgram(program *goja.Program) (goja.Value, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.interrupted {
		return nil, fmt.Errorf("sandbox has been interrupted")
	}

	ctx, cancel := context.WithTimeout(context.Background(), s.timeout)
	defer cancel()

	resultChan := make(chan struct {
		val goja.Value
		err error
	}, 1)

	go func() {
		defer func() { recover() }()
		val, err := s.vm.RunProgram(program)
		select {
		case resultChan <- struct {
			val goja.Value
			err error
		}{val, err}:
		default:
		}
	}()

	select {
	case result := <-resultChan:
		return result.val, result.err
	case <-ctx.Done():
		s.notifyInterruptLocked()
		return nil, fmt.Errorf("script execution timed out after %v", s.timeout)
	}
}

func (s *Sandbox) Compile(name, src string) (*goja.Program, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return goja.Compile(name, src, false)
}

func (s *Sandbox) Set(name string, value any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.vm.Set(name, value)
}

func (s *Sandbox) Get(name string) goja.Value {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.vm.Get(name)
}

func (s *Sandbox) Runtime() *goja.Runtime {
	return s.vm
}

func (s *Sandbox) Interrupt() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.notifyInterruptLocked()
}

// notifyInterruptLocked 设置中断标志、通知阻塞中的原生调用（如 sleep）立即返回，并中断 JS 执行。
// 调用方必须已持有 s.mu。
func (s *Sandbox) notifyInterruptLocked() {
	if s.interrupted {
		return
	}
	s.interrupted = true
	close(s.interruptCh)
	s.vm.Interrupt("execution timeout")
}
