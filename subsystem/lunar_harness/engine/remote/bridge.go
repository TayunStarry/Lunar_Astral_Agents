package remote

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"LunarSubsystem/LunarHarness/engine/console/logger"

	"github.com/gorilla/websocket"
)

// Start 按配置启动远程桥接（非阻塞）；地址或密钥为空时直接返回（不启用）。
func Start(cfg Config) {
	cfg.RelayURL = strings.TrimSpace(cfg.RelayURL)
	cfg.Key = strings.TrimSpace(cfg.Key)
	if cfg.RelayURL == "" || cfg.Key == "" {
		return
	}
	if cfg.Target == "" {
		logger.Error(LoggerModule, "远程桥接未启动：缺少本机目标地址")
		return
	}

	bridge, err := newBridge(cfg)
	if err != nil {
		logger.Error(LoggerModule, "远程桥接未启动：%v", err)
		return
	}

	activeMu.Lock()
	if active != nil {
		activeMu.Unlock()
		logger.Warn(LoggerModule, "远程桥接已在运行，忽略重复启动")
		return
	}
	active = bridge
	activeMu.Unlock()

	bridge.wg.Add(1)
	go func() {
		defer bridge.wg.Done()
		bridge.run()
	}()
	logger.Info(LoggerModule, "远程桥接已启动：房间 %s，中转 %s", bridge.room, bridge.relayURL)
}

// Stop 停止远程桥接并关闭全部隧道连接。
func Stop() {
	activeMu.Lock()
	bridge := active
	active = nil
	activeMu.Unlock()
	if bridge == nil {
		return
	}
	bridge.close("进程退出")
	bridge.wg.Wait()
}

// Available 远程桥接当前是否已加入中转（可承载语音等下行数据）。
func Available() bool {
	activeMu.Lock()
	bridge := active
	activeMu.Unlock()
	return bridge != nil && bridge.joined.Load()
}

func newBridge(cfg Config) (*Bridge, error) {
	relayURL, err := normalizeRelayURL(cfg.RelayURL)
	if err != nil {
		return nil, err
	}
	room, aead, err := deriveKeys(cfg.Key)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Bridge{
		cfg:      cfg,
		relayURL: relayURL,
		room:     room,
		aead:     aead,
		ctx:      ctx,
		cancel:   cancel,
		streams:  make(map[string]*stream),
	}, nil
}

// normalizeRelayURL 统一成 ws/wss 地址，并在缺省路径时补上 /relay/ws。
func normalizeRelayURL(raw string) (string, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return "", errors.New("远程桥接地址为空")
	}
	if !strings.Contains(value, "://") {
		value = "wss://" + value
	}
	parsed, err := url.Parse(value)
	if err != nil {
		return "", fmt.Errorf("远程桥接地址无法解析: %w", err)
	}
	switch strings.ToLower(parsed.Scheme) {
	case "https", "wss":
		parsed.Scheme = "wss"
	case "http", "ws":
		parsed.Scheme = "ws"
	default:
		return "", fmt.Errorf("远程桥接地址协议不支持: %s", parsed.Scheme)
	}
	if parsed.Host == "" {
		return "", errors.New("远程桥接地址缺少主机名")
	}
	if parsed.Path == "" || parsed.Path == "/" {
		parsed.Path = relayPath
	} else if strings.HasSuffix(parsed.Path, "/") {
		// 中继按精确路径匹配 /relay/ws，容忍用户多写一个尾斜杠
		parsed.Path = strings.TrimSuffix(parsed.Path, "/")
	}
	return parsed.String(), nil
}

// run 维持长连接：断线指数退避重连，连接期间所有隧道流在断开时一并结束。
// 网关按 15 分钟寿命轮换连接属于计划内下线，走日志降级与快速重连，不进入指数退避。
func (b *Bridge) run() {
	backoff := reconnectMin
	for {
		joined, rotated, err := b.serve()
		if b.ctx.Err() != nil {
			return
		}
		b.dropStreams()
		delay := backoff
		if rotated {
			backoff = reconnectMin
			delay = relayRotateReconnect
		} else if joined {
			backoff = reconnectMin
			delay = backoff
		}
		delay = withJitter(delay)
		if rotated {
			logger.Info(LoggerModule, "远程桥接连接轮换（网关连接寿命上限）：%v（%s 后重连）", err, delay)
		} else {
			logger.Warn(LoggerModule, "远程桥接连接中断：%v（%s 后重连）", err, delay)
		}
		timer := time.NewTimer(delay)
		select {
		case <-b.ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		if !rotated {
			backoff *= 2
			if backoff > reconnectMax {
				backoff = reconnectMax
			}
		}
	}
}

// withJitter 在延迟上加入 ±20% 抖动，避免多条连接在同一时刻一起重连。
func withJitter(delay time.Duration) time.Duration {
	spread := int64(delay / 5)
	if spread <= 0 {
		return delay
	}
	jittered := int64(delay) + rand.Int64N(2*spread) - spread
	if jittered < 0 {
		return 0
	}
	return time.Duration(jittered)
}

// serve 建立一次中继连接并处理下行帧，直到连接失效。
// 返回值 rotated 表示本次断开属于计划内轮换（本地主动切换、网关 1001 going away 或正常关闭）。
func (b *Bridge) serve() (joined bool, rotated bool, err error) {
	dialer := websocket.Dialer{
		HandshakeTimeout: relayDialTimeout,
		ReadBufferSize:   64 * 1024,
		WriteBufferSize:  64 * 1024,
	}
	conn, _, err := dialer.DialContext(b.ctx, b.relayURL, nil)
	if err != nil {
		return false, false, err
	}
	conn.SetReadLimit(relayMaxPayload)
	b.setConn(conn)
	defer func() {
		b.clearConn(conn)
		_ = conn.Close()
	}()

	b.joined.Store(false)
	if err := b.writeRelay(map[string]any{"t": "join", "room": b.room, "role": "server"}); err != nil {
		return false, false, err
	}

	// 每条连接独立的轮换标记：避免上一条连接的轮换动作误伤新连接的断开归因。
	var rotate atomic.Bool
	stopPing := make(chan struct{})
	defer close(stopPing)
	go b.pingLoop(conn, stopPing)

	stopRotate := make(chan struct{})
	defer close(stopRotate)
	go b.rotateLoop(conn, &rotate, stopRotate)

	for {
		_ = conn.SetReadDeadline(time.Now().Add(relayReadTimeout))
		_, data, err := conn.ReadMessage()
		if err != nil {
			return b.joined.Load(), rotate.Load() || isPlannedClose(err), err
		}
		b.handleFrame(data)
	}
}

// isPlannedClose 判断连接是否由网关按策略轮换关闭（1001 going away 或正常关闭）。
func isPlannedClose(err error) bool {
	var closeErr *websocket.CloseError
	if !errors.As(err, &closeErr) {
		return false
	}
	return closeErr.Code == websocket.CloseGoingAway || closeErr.Code == websocket.CloseNormalClosure
}

// rotateLoop 在连接接近网关寿命上限时主动轮换：空闲立即切换，有活跃隧道流则等流结束。
func (b *Bridge) rotateLoop(conn *websocket.Conn, rotate *atomic.Bool, stop <-chan struct{}) {
	timer := time.NewTimer(relayRotateAfter)
	defer timer.Stop()
	select {
	case <-stop:
		return
	case <-b.ctx.Done():
		return
	case <-timer.C:
	}

	// 宽限期内等待活跃隧道流自然结束；到期仍有流则强制切换，避免被网关以 1001 打断。
	deadline := time.NewTimer(relayRotateGrace)
	defer deadline.Stop()
	ticker := time.NewTicker(relayRotatePoll)
	defer ticker.Stop()
	for b.hasStreams() {
		select {
		case <-stop:
			return
		case <-b.ctx.Done():
			return
		case <-deadline.C:
			b.rotateConn(conn, rotate)
			return
		case <-ticker.C:
		}
	}
	b.rotateConn(conn, rotate)
}

// rotateConn 主动关闭中继连接：发正常关闭帧，让读循环退出并进入快速重连。
func (b *Bridge) rotateConn(conn *websocket.Conn, rotate *atomic.Bool) {
	rotate.Store(true)
	_ = conn.WriteControl(
		websocket.CloseMessage,
		websocket.FormatCloseMessage(websocket.CloseNormalClosure, "rotate"),
		time.Now().Add(relayWriteTimeout),
	)
	_ = conn.Close()
}

// pingLoop 定时发送文本心跳；中继回 pong 的同时也刷新读超时。
func (b *Bridge) pingLoop(conn *websocket.Conn, stop <-chan struct{}) {
	ticker := time.NewTicker(relayPingInterval)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-b.ctx.Done():
			return
		case <-ticker.C:
			if err := b.writeRelay(map[string]any{"t": "ping"}); err != nil {
				// 写失败说明连接已失效，关闭底层连接让读循环退出并进入重连
				_ = conn.Close()
				return
			}
		}
	}
}

func (b *Bridge) setConn(conn *websocket.Conn) {
	b.writeMu.Lock()
	b.conn = conn
	b.writeMu.Unlock()
}

func (b *Bridge) clearConn(conn *websocket.Conn) {
	b.writeMu.Lock()
	if b.conn == conn {
		b.conn = nil
	}
	b.writeMu.Unlock()
}

// writeRelay 串行写入一帧 JSON（gorilla 连接不支持并发写）。
func (b *Bridge) writeRelay(value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	b.writeMu.Lock()
	defer b.writeMu.Unlock()
	conn := b.conn
	if conn == nil {
		return errors.New("远程桥接未连接")
	}
	if err := conn.SetWriteDeadline(time.Now().Add(relayWriteTimeout)); err != nil {
		return err
	}
	return conn.WriteMessage(websocket.TextMessage, data)
}

// handleFrame 处理中继下行帧。
func (b *Bridge) handleFrame(data []byte) {
	var frame relayFrame
	if err := json.Unmarshal(data, &frame); err != nil {
		logger.Warn(LoggerModule, "中继帧解析失败：%v", err)
		return
	}
	switch frame.T {
	case "joined":
		b.joined.Store(true)
		var online onlineState
		_ = json.Unmarshal(frame.Online, &online)
		logger.Info(LoggerModule, "已加入远程中转房间 %s（电脑端在线=%v 手机端在线=%v）",
			frame.Room, online.Server, online.Client)
	case "peer":
		var online bool
		_ = json.Unmarshal(frame.Online, &online)
		logger.Info(LoggerModule, "远程桥接对端状态：%s online=%v", frame.Role, online)
	case "msg":
		b.handleEnvelope(frame.Envelope)
	case "error":
		logger.Warn(LoggerModule, "远程中转返回错误：%s", frame.Error)
	}
}

// handleEnvelope 只接受手机端（client）发来的信封，解密后交给隧道处理。
func (b *Bridge) handleEnvelope(raw json.RawMessage) {
	if len(raw) == 0 {
		return
	}
	var env envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		logger.Warn(LoggerModule, "远程信封解析失败：%v", err)
		return
	}
	if env.From != "client" {
		return
	}
	plain, err := b.open(&env)
	if err != nil {
		logger.Warn(LoggerModule, "远程信封解密失败：%v", err)
		return
	}
	var frame tunnelFrame
	if err := json.Unmarshal(plain, &frame); err != nil {
		logger.Warn(LoggerModule, "远程隧道帧解析失败：%v", err)
		return
	}
	b.handleTunnel(&frame)
}

// close 取消上下文、断开中继并结束全部隧道。
func (b *Bridge) close(reason string) {
	b.cancel()
	b.writeMu.Lock()
	conn := b.conn
	b.conn = nil
	b.writeMu.Unlock()
	if conn != nil {
		_ = conn.Close()
	}
	b.dropStreams()
	logger.Info(LoggerModule, "远程桥接已停止（%s）", reason)
}
