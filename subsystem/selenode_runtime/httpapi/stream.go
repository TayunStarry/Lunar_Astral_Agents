package httpapi

// stream.go 对话补全与文本补全的 SSE 流式输出（/agent/chat/completions 与
// /agent/completions 共用同一套写出与终止语义）。
//
// 事件形态与 OpenAI v1 一致：每帧一行 data:，以空行分隔，末帧 data: [DONE]；
// 对话补全的正文走 delta.content，思考走 delta.reasoning_content（DeepSeek 风格扩展），
// 工具调用走 delta.tool_calls；文本补全的正文走 choices[].text。
// 收尾顺序固定为「finish_reason 帧 → usage 帧（需要时）→ kv_cache 帧（需要时）→ [DONE]」，
// finish 帧只可能在生成返回之后写出，因此不会出现「模型还没生成完就先报结束」。
//
// 终止语义（与 OpenAI 服务端对齐，三条流共用 classifyStreamEnd）：
//   - 正常结束：finish_reason + 可选 usage + [DONE]；
//   - 客户端断开：不写任何收尾帧，直接让引擎停止生成；
//   - 推理失败：写一帧 {"error":{...}} 后关闭，不发 [DONE]（OpenAI 的错误帧形态）；
//   - 空闲超过 streamIdleTimeout：按 finish_reason=length 收尾（引擎确实被我们截断了，
//     报 stop 会是谎报），客户端仍然拿到合法的结束帧。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"LunarSubsystem/SelenodeRuntime/host"
)

// 流式节拍与空闲上限（变量形式，用例可以把时间压到毫秒级）。
var (
	// streamHeartbeatInterval 空转保活帧的间隔。预填充期间一个字节都不发时，
	// 客户端（Trae / OpenAI SDK）的读超时会把连接判死，长上下文首 token 前的等待
	// 必须靠注释帧续命（SSE 注释以 ":" 开头，任何标准解析器都会忽略）。
	streamHeartbeatInterval = 15 * time.Second
	// streamIdleTimeout 连续这么久没有任何增量就按上限截断收尾。
	// 这是「无输出」上限而不是「总时长」上限：长输出只要还在吐字就永远不会被它打断。
	streamIdleTimeout = waitTimeout
)

// sseSink SSE 写出器：响应头、帧写入、保活帧与写失败标记集中在一处。
//
// 保活帧与增量帧可能同时写，所有写出口共用一把锁，帧不会互相插进对方中间；
// 三条流（chat / completions）共用它，收尾行为不可能分叉。
type sseSink struct {
	w      http.ResponseWriter
	ctrl   *http.ResponseController
	mu     sync.Mutex
	failed atomic.Bool
}

// newSSESink 写好 SSE 响应头并返回写出器（响应头必须在首帧之前固定）。
func newSSESink(w http.ResponseWriter) *sseSink {
	header := w.Header()
	header.Set("Content-Type", "text/event-stream; charset=utf-8")
	header.Set("Cache-Control", "no-cache")
	header.Set("Connection", "keep-alive")
	// 反向代理（含宿主自身的前端静态层）不要缓冲，否则前端只能等整段生成完。
	header.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	return &sseSink{w: w, ctrl: http.NewResponseController(w)}
}

// writeRaw 写一段原始帧并立即冲刷。
func (s *sseSink) writeRaw(frame string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := io.WriteString(s.w, frame); err != nil {
		return err
	}
	return s.flushLocked()
}

// writeData 写一帧 data: {...}。
func (s *sseSink) writeData(payload string) error {
	return s.writeRaw("data: " + payload + "\n\n")
}

// flushLocked 冲刷缓冲（调用方持有锁）。
//
// 不支持 Flush 的 Writer（测试里的假 Writer、被中间件包裹的响应）不算失败：
// 帧已经写进底层缓冲，只是没有立即推送。
func (s *sseSink) flushLocked() error {
	if err := s.ctrl.Flush(); err != nil && !errors.Is(err, http.ErrNotSupported) {
		return err
	}
	return nil
}

// keepAlive 启动保活协程并返回停止函数（幂等）。
//
// 只在「等引擎」期间发注释帧，收尾前必须停掉，否则注释会跑到 [DONE] 后面。
func (s *sseSink) keepAlive(interval time.Duration) func() {
	if interval <= 0 {
		return func() {}
	}
	stop := make(chan struct{})
	done := make(chan struct{})
	var once sync.Once
	go func() {
		defer close(done)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				if s.writeRaw(": keep-alive\n\n") != nil {
					s.failed.Store(true)
					return
				}
			}
		}
	}()
	return func() {
		once.Do(func() {
			close(stop)
			<-done
		})
	}
}

// sseTerminal 一次流式生成的终止形态。
type sseTerminal int

const (
	// sseNormal 正常生成结束：写 finish_reason（+ usage / kv_cache）与 [DONE]。
	sseNormal sseTerminal = iota
	// sseIdle 被空闲看门狗截断：按 length 收尾，仍然给客户端一个合法结束。
	sseIdle
	// sseSilent 客户端已经走了（或调用方主动取消）：一帧都不补。
	sseSilent
	// sseError 推理失败：写 error 帧后关闭，不发 finish、不发 [DONE]。
	sseError
)

// classifyStreamEnd 判定终止形态；chat 与 completions 共用这一份判据。
func classifyStreamEnd(err error, ctx context.Context, idleFired bool) sseTerminal {
	if err == nil {
		return sseNormal
	}
	if idleFired {
		return sseIdle
	}
	if ctx.Err() != nil {
		return sseSilent
	}
	return sseError
}

// writeStreamError 写 OpenAI 形态的流内错误帧并结束（不发 [DONE]）。
//
// 状态码已经随响应头发出去了（SSE 一旦开流就改不了），错误类型只能写在帧里；
// 但「请求写错了」与「服务端坏了」必须区分开——客户端的流内错误处理同样按
// type 决定重试还是改请求。
func writeStreamError(sink *sseSink, cause error) {
	body := map[string]any{
		"message": cause.Error(),
		"type":    "server_error",
		"code":    "engine_error",
	}
	if failure := classifyEngineFailure(cause, ""); failure != nil {
		body["type"] = "invalid_request_error"
		body["code"] = failure.Code
		body["message"] = failure.Message
		if failure.Param != "" {
			body["param"] = failure.Param
		}
	}
	payload, err := json.Marshal(map[string]any{"error": body})
	if err != nil {
		return
	}
	_ = sink.writeData(string(payload))
}

// chunkDelta 流式增量（role / content / reasoning_content / tool_calls）。
//
// content 与 reasoning_content 用指针：首帧必须显式给 "content":""（OpenAI 的首帧
// 形态），普通增量帧则完全省略该字段——omitempty 的零值区分不了这两种意图。
type chunkDelta struct {
	Role      string          `json:"role,omitempty"`
	Content   *string         `json:"content,omitempty"`
	Reasoning *string         `json:"reasoning_content,omitempty"`
	ToolCalls []toolCallDelta `json:"tool_calls,omitempty"`
}

// toolCallDelta 工具调用的流式片段（OpenAI 形态）。
type toolCallDelta struct {
	Index    int                   `json:"index"`
	ID       string                `json:"id,omitempty"`
	Type     string                `json:"type,omitempty"`
	Function toolFunctionCallDelta `json:"function"`
}

// toolFunctionCallDelta 工具调用的函数名与参数（参数是 JSON 字符串）。
type toolFunctionCallDelta struct {
	Name      string `json:"name,omitempty"`
	Arguments string `json:"arguments"`
}

// chunkChoice 流式单条选项；finish_reason 用指针保持 null 字段存在，
// logprobs 恒为 null（本引擎不返回对数概率，字段本身是 OpenAI 的固定形状）。
type chunkChoice struct {
	Index        int        `json:"index"`
	Delta        chunkDelta `json:"delta"`
	Logprobs     any        `json:"logprobs"`
	FinishReason *string    `json:"finish_reason"`
}

// chatChunk 流式帧
type chatChunk struct {
	ID      string         `json:"id"`
	Object  string         `json:"object"`
	Created int64          `json:"created"`
	Model   string         `json:"model"`
	Choices []chunkChoice  `json:"choices"`
	Usage   *chatUsage     `json:"usage,omitempty"`
	KVCache *kvCacheOutput `json:"kv_cache,omitempty"`
}

// streamChat 执行一次流式推理并写出 SSE。
//
// cancel 用于空闲看门狗；ctx 由调用方创建（流式路径不设总时长上限，只有空闲上限）。
// usage 帧遵循 OpenAI 标准：只有请求带 stream_options.include_usage 时才补最后一帧；
// kv_cache 输出是扩展，需要时同样单独补一帧（choices 为空）。
func streamChat(ctx context.Context, cancel context.CancelFunc, w http.ResponseWriter, req host.DirectRequest,
	resolution kvResolution, includeKV bool, model string, includeUsage bool) {
	sink := newSSESink(w)

	id := "chatcmpl-" + newID()
	created := time.Now().Unix()
	emit := func(chunk chatChunk) error {
		chunk.ID, chunk.Object, chunk.Created, chunk.Model = id, "chat.completion.chunk", created, model
		encoded, err := json.Marshal(chunk)
		if err != nil {
			return err
		}
		return sink.writeData(string(encoded))
	}

	// 首帧带 role 与空 content：OpenAI 客户端按它建消息条目。
	empty := ""
	if err := emit(chatChunk{Choices: []chunkChoice{{
		Index: 0,
		Delta: chunkDelta{Role: "assistant", Content: &empty},
	}}}); err != nil {
		return
	}

	// 空闲看门狗：连续 streamIdleTimeout 没有任何增量就截断，避免连接无限挂着。
	// 它只看「有没有新内容」，因此长输出本身不会被总时长掐掉。
	var idleFired atomic.Bool
	idle := time.AfterFunc(streamIdleTimeout, func() {
		idleFired.Store(true)
		if cancel != nil {
			cancel()
		}
	})
	defer idle.Stop()

	stopHeartbeat := sink.keepAlive(streamHeartbeatInterval)
	defer stopHeartbeat()

	role := host.RoleNetwork
	result, err := directStream(ctx, req, func(kind, text string) bool {
		idle.Reset(streamIdleTimeout)
		if text == "" {
			return !sink.failed.Load()
		}
		host.LiveDelta(role, kind, text)
		delta := chunkDelta{}
		if kind == "think" {
			delta.Reasoning = &text
		} else {
			delta.Content = &text
		}
		if writeErr := emit(chatChunk{Choices: []chunkChoice{{Index: 0, Delta: delta}}}); writeErr != nil {
			sink.failed.Store(true)
			return false
		}
		return true
	})
	// 先停掉保活与看门狗，再写收尾帧：注释帧绝不出现在 [DONE] 之后。
	stopHeartbeat()
	idle.Stop()

	if sink.failed.Load() {
		// 对端已经走了：不再写帧，也不把它当成推理失败上报。
		return
	}
	switch classifyStreamEnd(err, ctx, idleFired.Load()) {
	case sseSilent:
		// 客户端断开（或调用方主动取消）：一帧都不补，连接直接结束。
		return
	case sseIdle:
		// 我们自己的空闲上限截断：内容确实被截断了，按 length 收尾，
		// 让客户端拿到一次合法的结束（而不是无声断流）。
		finish := "length"
		if emitErr := emit(chatChunk{Choices: []chunkChoice{{Index: 0, Delta: chunkDelta{}, FinishReason: &finish}}}); emitErr != nil {
			return
		}
		if includeUsage {
			if usage := usageOf(result); usage != nil {
				if emitErr := emit(chatChunk{Choices: []chunkChoice{}, Usage: usage}); emitErr != nil {
					return
				}
			}
		}
		_ = sink.writeData("[DONE]")
		return
	case sseError:
		writeStreamError(sink, err)
		return
	}

	// 工具调用：原生只在生成结束时给全量参数，这里按 OpenAI 形态逐条补帧，
	// 保证「finish_reason=tool_calls」时客户端手里有完整参数。
	for _, call := range decodeToolCalls(result.ToolCalls) {
		delta := chunkDelta{ToolCalls: []toolCallDelta{call}}
		if err := emit(chatChunk{Choices: []chunkChoice{{Index: 0, Delta: delta}}}); err != nil {
			return
		}
	}

	finish := finishReasonOf(result)
	if err := emit(chatChunk{Choices: []chunkChoice{{Index: 0, Delta: chunkDelta{}, FinishReason: &finish}}}); err != nil {
		return
	}
	usage := usageOf(result)
	var kvOut *kvCacheOutput
	if includeKV {
		kvOut = kvCaches.Promote(resolution, resolution.Messages, result)
	}
	// 计量与缓存凭据各占一帧（choices 为空）：计量按 OpenAI 只在 include_usage 时给。
	if includeUsage && usage != nil {
		if err := emit(chatChunk{Choices: []chunkChoice{}, Usage: usage}); err != nil {
			return
		}
	}
	if kvOut != nil {
		if err := emit(chatChunk{Choices: []chunkChoice{}, KVCache: kvOut}); err != nil {
			return
		}
	}
	_ = sink.writeData("[DONE]")
}

// decodeToolCalls 把直驱结果里的 tool_calls 拆成流式片段。
//
// 参数为空时补 "{}"：OpenAI 客户端会把它当 JSON 解析，空串会解析失败。
func decodeToolCalls(raw json.RawMessage) []toolCallDelta {
	if len(raw) == 0 {
		return nil
	}
	var calls []struct {
		ID       string `json:"id"`
		Type     string `json:"type"`
		Function struct {
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		} `json:"function"`
	}
	if err := json.Unmarshal(raw, &calls); err != nil {
		return nil
	}
	out := make([]toolCallDelta, 0, len(calls))
	for index, call := range calls {
		id := call.ID
		if id == "" {
			id = fmt.Sprintf("call_%d", index)
		}
		typ := call.Type
		if typ == "" {
			typ = "function"
		}
		args := call.Function.Arguments
		if strings.TrimSpace(args) == "" {
			args = "{}"
		}
		out = append(out, toolCallDelta{
			Index: index,
			ID:    id,
			Type:  typ,
			Function: toolFunctionCallDelta{
				Name:      call.Function.Name,
				Arguments: args,
			},
		})
	}
	return out
}
