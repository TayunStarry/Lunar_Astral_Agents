package ltp9

// ==== engine.* 能力实现（Go 侧，接入宿主或插桩占位） ====

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"YaraFlow/internal/logger"
	ltp9codec "YaraFlow/internal/plugin/ltp9codec"
	"github.com/dop251/goja"
)

// ==== 广播 engine.signal / frontEvent.signal ====

// 异步结果通报的协议标记：引擎给宿主 outbound 的通报加上 NotifyKindKey，
// 值恒为 NotifyKindAsyncResult。该标记由引擎（宿主侧代码）写入，插件无法伪造；
// 宿主据此区分"插件后台任务结果通报"与普通的前端事件广播（两者共用同一条 outbound 出口）。
const (
	NotifyKindKey         = "notifyKind"
	NotifyKindAsyncResult = "async_result"
)

// withNotifyExt 给对象型通报补上引擎标记：去掉插件侧原有的 notify 键，写入 NotifyKindKey。
// 非对象负载原样返回（不会命中通报协议，宿主按无用广播忽略）。
func withNotifyExt(payload any) any {
	m, ok := payload.(map[string]any)
	if !ok {
		return payload
	}
	out := make(map[string]any, len(m)+1)
	for k, v := range m {
		if k == "notify" {
			continue
		}
		out[k] = v
	}
	out[NotifyKindKey] = NotifyKindAsyncResult
	return out
}

// engineBroadcast 广播一条通报：转发给宿主 outbound（携带来源插件 ID），
// 并派发给各插件的 frontEvent.signal 订阅器。pluginID 为空表示宿主自身发起。
func engineBroadcast(pluginID, target string, payload any) {
	outboundMu.RLock()
	outbound := outboundFn
	outboundMu.RUnlock()
	if outbound != nil {
		outbound(pluginID, target, withNotifyExt(payload))
	}
	if Engine == nil {
		return
	}
	for _, p := range Engine.snapshotPlugins() {
		if target != "__all__" && target != p.ID {
			continue
		}
		p.mu.Lock()
		cbs := append([]*eventSub(nil), p.frontSignal...)
		p.mu.Unlock()
		for _, cb := range cbs {
			go p.loop.RunOnLoop(func(vm *goja.Runtime) {
				if f, ok := goja.AssertFunction(cb.handler); ok {
					arg := vm.ToValue(payload)
					f(goja.Undefined(), arg)
				}
			})
		}
	}
}

// ==== 事件发布 engine.event.publish ====

// publishDispatchSem 同时派发中的 publish 事件上限：插件互激 re-publish（A→B→A…）时
// 兜底防止 goroutine 与 CPU 无限爆炸；满载后丢弃本次派发并告警。
var publishDispatchSem = make(chan struct{}, 256)

// enginePublish 插件在事件总线上主动发起事件：派发给其它插件的订阅器，并转发给宿主 outbound 供外部客户端消费。
// 异步分发（fire-and-forget）：publish 自身不阻塞；跳过发起插件自身订阅器，避免回调内自锁/自循环。
func enginePublish(from *plugin, topic string, payload any) {
	// 转发给宿主 outbound（外部客户端经 /ws 订阅消费）
	outboundMu.RLock()
	outbound := outboundFn
	outboundMu.RUnlock()
	if outbound != nil {
		outbound(from.ID, topic, withNotifyExt(payload))
	}
	if Engine == nil {
		return
	}
	// 派发给其它插件的订阅器（在各自 loop 内执行，不占用发起插件的 loop）
	for _, q := range Engine.snapshotPlugins() {
		if q == from {
			continue
		}
		select {
		case publishDispatchSem <- struct{}{}:
		default:
			logger.Sugar.Warnw("事件发布派发并发已达上限，丢弃一次派发", "topic", topic, "target", q.ID)
			continue
		}
		go func(q *plugin) {
			defer func() { <-publishDispatchSem }()
			q.fireEvent(topic, payload)
		}(q)
	}
}

// ==== 表情包 engine.emoji（allow-memory） ====
// 原实现复用项目记忆库 stickers 集合，本移植未接入该外围，
// 保留函数签名与 allow-memory 门控，统一返回「未接入」占位错误（宿主可按需注入真实实现）。

func engineEmojiSearch(query string, limit int) (any, error) {
	return rwResult{Success: false, Error: "未接入表情包(stickers 集合，宿主未注入记忆库)"}, nil
}

func engineEmojiStore(image string) (any, error) {
	return rwResult{Success: false, Error: "未接入表情包(stickers 集合，宿主未注入记忆库)"}, nil
}

func engineEmojiRandom(query string) (any, error) {
	return rwResult{Success: false, Error: "未接入表情包(stickers 集合，宿主未注入记忆库)"}, nil
}

// ==== 跨包调用 engine.call ====

func engineCall(id, fnName string, args []any) (any, error) {
	if Engine == nil {
		return nil, fmt.Errorf("%s 包拒绝响应", id)
	}
	p := Engine.pluginFor(id)
	if p == nil {
		return nil, fmt.Errorf("%s 包拒绝响应", id)
	}
	return p.callExport(fnName, args)
}

// ==== 前端智能体 engine.agent（注入的真实通道） ====

func engineAgent(id, text string) (any, error) {
	outboundMu.RLock()
	inv := agentInvoker
	outboundMu.RUnlock()
	if inv == nil {
		return nil, fmt.Errorf("%s 包拒绝响应", id)
	}
	return inv(id, text)
}

// ==== 加解密 engine.encoder / engine.decoder（复用 ltp9codec） ====

func engineEncode(key, content string) (string, error) {
	outs, err := ltp9codec.EncodeFilesWithKeyString([]ltp9codec.FileData{{Name: "m", Data: []byte(content)}}, key)
	if err != nil {
		return "", err
	}
	return string(outs[0].Data), nil
}

func engineDecode(key, cipher string) (string, error) {
	outs, err := ltp9codec.DecodeFilesWithKeyString([]ltp9codec.FileData{{Name: "m", Data: []byte(cipher)}}, key)
	if err != nil {
		return "", err
	}
	if len(outs) == 0 {
		return "", fmt.Errorf("解码结果为空")
	}
	return string(outs[0].Data), nil
}

// ==== 文件 engine.file（路径限定插件数据目录） ====

// scopedPath 把插件给定的相对路径约束在插件数据目录内。
// 用 filepath.Rel 判定越界（前缀 HasPrefix 会放行 "data" 同前缀的兄弟目录，如 ../database/）；
// 绝对路径与含盘符/UNC 前缀的输入（Windows 下 Join 会拼出越界路径）直接拒绝。
func scopedPath(p *plugin, path string) (string, error) {
	if filepath.IsAbs(path) || filepath.VolumeName(path) != "" {
		return "", fmt.Errorf("路径越界: %s", path)
	}
	clean := filepath.Clean(filepath.Join(p.DataDir, path))
	rel, rerr := filepath.Rel(p.DataDir, clean)
	if rerr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return "", fmt.Errorf("路径越界: %s", path)
	}
	_ = os.MkdirAll(filepath.Dir(clean), 0755)
	return clean, nil
}

func fileWrite(p *plugin, path, data string) (any, error) {
	real, err := scopedPath(p, path)
	if err != nil {
		return rwResult{Success: false, Error: err.Error()}, nil
	}
	if werr := os.WriteFile(real, []byte(data), 0644); werr != nil {
		return rwResult{Success: false, Error: werr.Error()}, nil
	}
	return rwResult{Success: true}, nil
}

func fileRead(p *plugin, path string) (any, error) {
	real, err := scopedPath(p, path)
	if err != nil {
		return rwResult{Success: false, Error: err.Error()}, nil
	}
	b, rerr := os.ReadFile(real)
	if rerr != nil {
		return rwResult{Success: false, Error: rerr.Error()}, nil
	}
	return rwResult{Success: true, Text: string(b)}, nil
}

func fileDelete(p *plugin, path string) (any, error) {
	real, err := scopedPath(p, path)
	if err != nil {
		return rwResult{Success: false, Error: err.Error()}, nil
	}
	if derr := os.Remove(real); derr != nil {
		return rwResult{Success: false, Error: derr.Error()}, nil
	}
	return rwResult{Success: true}, nil
}

// ==== 记忆库 engine.memory（allow-memory） ====
// 原实现接入项目记忆库，本移植未接入该外围，保留函数签名与 allow-memory 门控，
// 统一返回「未接入」占位错误（宿主可按需注入真实实现）。

const ltp9MemoryCollection = "ltp9_memory"

func memoryStore(v map[string]any) (any, error) {
	return rwResult{Success: false, Error: "未接入记忆库(host 未注入)"}, nil
}

func memorySearch(v map[string]any) (any, error) {
	return rwResult{Success: false, Error: "未接入记忆库(host 未注入)"}, nil
}

// ==== 数据库 engine.database（allow-database） ====
// 原实现接入 SQLite 数据库，本移植未接入该外围，
// 保留函数签名与 allow-database 门控，统一返回「未接入」占位错误。

func databaseQuery(q string, params []any) (any, error) {
	return rwResult{Success: false, Error: "未接入数据库(host 未注入)"}, nil
}

func databaseExec(q string, params []any) (any, error) {
	return rwResult{Success: false, Error: "未接入数据库(host 未注入)"}, nil
}
