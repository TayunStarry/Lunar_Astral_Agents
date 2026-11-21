// WebSocket 心跳检测
// 通过独立的 WebSocket 连接检测与服务器的连通性，当心跳断开时主动触发 SSE 重连

type HeartbeatCallback = {
  onConnected: () => void
  onDisconnected: () => void
}

class HeartbeatManager {
  private ws: WebSocket | null = null
  private pingTimer: ReturnType<typeof setInterval> | null = null
  private pongTimeout: ReturnType<typeof setTimeout> | null = null
  private reconnectTimer: ReturnType<typeof setTimeout> | null = null
  private closed = false
  private connected = false
  private callbacks: HeartbeatCallback | null = null
  private readonly pingInterval = 30_000 // 30 秒 ping 一次
  private readonly pongTimeoutMs = 10_000 // 10 秒没收到 pong 视为断连
  private readonly reconnectDelay = 5_000 // 断开后 5 秒重连

  start(callbacks: HeartbeatCallback) {
    this.callbacks = callbacks
    this.closed = false
    this.connect()
  }

  /** 重启心跳：先停止再重新开始 */
  restart(callbacks: HeartbeatCallback) {
    this.stop()
    this.start(callbacks)
  }

  stop() {
    this.closed = true
    this.cleanup()
  }

  isConnected() {
    return this.connected
  }

  private connect() {
    if (this.closed) return

    // 清理旧连接
    this.cleanup()

    const token = this.getAuthToken()
    const protocol = window.location.protocol === 'https:' ? 'wss:' : 'ws:'
    const host = window.location.host
    const url = token
      ? `${protocol}//${host}/api/ws/heartbeat?token=${encodeURIComponent(token)}`
      : `${protocol}//${host}/api/ws/heartbeat`

    try {
      this.ws = new WebSocket(url)
    } catch {
      this.scheduleReconnect()
      return
    }

    this.ws.onopen = () => {
      this.connected = true
      this.callbacks?.onConnected()

      // 启动定时 ping，发送后启动 pong 超时检测
      this.pingTimer = setInterval(() => {
        if (this.ws?.readyState === WebSocket.OPEN) {
          this.ws.send('ping')
          // 设置 pong 超时：如果 10 秒内没收到回复，主动断开重连
          this.pongTimeout = setTimeout(() => {
            this.connected = false
            this.callbacks?.onDisconnected()
            // 主动关闭触发 onclose → scheduleReconnect
            if (this.ws) {
              this.ws.close()
            }
          }, this.pongTimeoutMs)
        }
      }, this.pingInterval)
    }

    this.ws.onmessage = () => {
      // 收到 pong 表示连接正常，清除超时
      if (this.pongTimeout) {
        clearTimeout(this.pongTimeout)
        this.pongTimeout = null
      }
    }

    this.ws.onclose = () => {
      this.connected = false
      this.callbacks?.onDisconnected()
      this.scheduleReconnect()
    }

    this.ws.onerror = () => {
      // onerror 之后一定会有 onclose
      this.connected = false
    }
  }

  private scheduleReconnect() {
    if (this.closed) return
    if (this.reconnectTimer) return

    this.reconnectTimer = setTimeout(() => {
      this.reconnectTimer = null
      this.connect()
    }, this.reconnectDelay)
  }

  private cleanup() {
    if (this.pingTimer) {
      clearInterval(this.pingTimer)
      this.pingTimer = null
    }
    if (this.pongTimeout) {
      clearTimeout(this.pongTimeout)
      this.pongTimeout = null
    }
    if (this.reconnectTimer) {
      clearTimeout(this.reconnectTimer)
      this.reconnectTimer = null
    }
    if (this.ws) {
      this.ws.onopen = null
      this.ws.onmessage = null
      this.ws.onclose = null
      this.ws.onerror = null
      if (this.ws.readyState === WebSocket.OPEN || this.ws.readyState === WebSocket.CONNECTING) {
        this.ws.close()
      }
      this.ws = null
    }
    this.connected = false
  }

  private getAuthToken(): string {
    try {
      return localStorage.getItem('yf_auth_token') || ''
    } catch {
      return ''
    }
  }
}

// 全局单例
export const heartbeatManager = new HeartbeatManager()