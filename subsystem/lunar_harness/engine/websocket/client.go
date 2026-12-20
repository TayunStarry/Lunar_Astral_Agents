package websocket

// client.go WebSocket 升级握手、请求通道解析与客户端读写协程。

import (
	"net/http"
	"strings"
	"sync"
	"time"

	"LunarSubsystem/LunarHarness/engine/logger"
	"github.com/gorilla/websocket"
)

// ==================== 连接生命周期 ====================

// HandleWebSocket 处理 WebSocket 升级请求，升级后启动读写协程
func (h *Hub) HandleWebSocket(w http.ResponseWriter, r *http.Request) {
	conn, err := Upgrader.Upgrade(w, r, nil)
	if err != nil {
		logger.Error("StudioHub", "WebSocket 升级失败: %v", err)
		return
	}

	client := &WSClient{
		Conn:    conn,
		Send:    make(chan []byte, SendBuffer),
		Done:    make(chan struct{}),
		bus:     subscribeBus(r),
		channel: requestChannel(r),
	}
	h.Register <- client

	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); client.writePump() }()
	go func() { defer wg.Done(); client.readPump(h) }()
	wg.Wait()
}

// subscribeBus 解析连接的引擎总线订阅声明。
// 默认**不订阅**：只有显式声明 bus=1/true/yes/on 的连接才接收原始总线帧。
// 默认不订阅是安全取向——消息终端前端把无法识别的帧当内容渲染，
// 必须由总线参与者（引擎 iframe、工作室面板、琉璃桌面）自行声明订阅。
func subscribeBus(r *http.Request) bool {
	switch strings.ToLower(strings.TrimSpace(r.URL.Query().Get(BusParam))) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

// RequestChannel 导出频道解析（缺省为 DefaultBusChannel）
func RequestChannel(r *http.Request) string {
	return requestChannel(r)
}

// requestChannel 解析连接的频道声明，缺省为 DefaultBusChannel
func requestChannel(r *http.Request) string {
	if channel := strings.TrimSpace(r.URL.Query().Get(ChannelParam)); channel != "" {
		return channel
	}
	return DefaultBusChannel
}

// shutdown 幂等关闭客户端：关闭 Done 信号并断开底层连接
func (c *WSClient) shutdown() {
	c.once.Do(func() {
		close(c.Done)
		c.Conn.Close()
	})
}

// writePump 写协程：消费 Send 通道写入连接，并定时发心跳 ping
func (c *WSClient) writePump() {
	ticker := time.NewTicker(PingPeriod)
	defer ticker.Stop()
	for {
		select {
		case message := <-c.Send:
			c.Conn.SetWriteDeadline(time.Now().Add(WriteWait))
			if err := c.Conn.WriteMessage(websocket.TextMessage, message); err != nil {
				c.shutdown()
				return
			}
		case <-ticker.C:
			c.Conn.SetWriteDeadline(time.Now().Add(WriteWait))
			if err := c.Conn.WriteMessage(websocket.PingMessage, nil); err != nil {
				c.shutdown()
				return
			}
		case <-c.Done:
			return
		}
	}
}

// readPump 读协程：读取上行消息 → 原始广播 + 入站分发；收到 pong 刷新读超时
func (c *WSClient) readPump(h *Hub) {
	defer func() {
		h.Unregister <- c
		c.shutdown()
	}()

	c.Conn.SetReadLimit(MaxMessage)
	c.Conn.SetPongHandler(func(string) error {
		c.Conn.SetReadDeadline(time.Now().Add(PongWait))
		return nil
	})
	c.Conn.SetReadDeadline(time.Now().Add(PongWait))

	for {
		_, message, err := c.Conn.ReadMessage()
		if err != nil {
			// 关闭页面、刷新或窗口跨断点跳转（桌面页 ↔ 移动页）时，浏览器往往直接断开
			// 连接而不带关闭状态（1005），或让 TCP 被异常关闭（1006）。这些都属于正常
			// 下线，断开计数已由 Unregister 统一记录；若按故障记 ERROR 会误播失败音效。
			if websocket.IsUnexpectedCloseError(err,
				websocket.CloseNormalClosure, websocket.CloseGoingAway,
				websocket.CloseNoStatusReceived, websocket.CloseAbnormalClosure) {
				logger.Error("StudioHub", "WebSocket 读取错误: %v", err)
			}
			return
		}
		// 控制帧（ping/pong）由 gorilla 内部处理，不会走到这里；仅数据帧继续进总线。
		// 总线回流只服务总线参与者（bus=1）：引擎/工作室面板之间的帧按发送方频道投递，
		// 消息终端等 bus=0 连接不参与总线互投。
		if c.bus {
			h.Bus <- BusFrame{Channel: c.channel, Data: message}
			continue
		}
		// 非总线连接（资源库前端等）的上行消息是结构化命令：交给装配层注入的
		// 处理器，并用同一条连接回执，避免命令与回执跨 HTTP / WS 两套通道。
		if ClientMessageHandler != nil {
			payload := append([]byte(nil), message...)
			ClientMessageHandler(ClientMessage{
				Channel: c.channel,
				Data:    payload,
				Send: func(raw []byte) {
					if len(raw) == 0 {
						return
					}
					select {
					case c.Send <- raw:
					case <-c.Done:
					}
				},
			})
		}
	}
}
