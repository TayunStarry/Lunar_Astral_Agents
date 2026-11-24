package remote

import (
	"sync"
	"time"
)

// LoggerModule 远程桥接统一日志模块名。
const LoggerModule = "RemoteLink"

// ==== 加密与房间派生（与中继自测页、移动端保持逐字节一致） ====

const (
	// hkdfSalt HKDF 提取阶段的固定盐。
	hkdfSalt = "lunar-remote-link-v1"
	// hkdfInfoRoom 派生房间号的 HKDF 上下文。
	hkdfInfoRoom = "room"
	// hkdfInfoEnc 派生加密密钥的 HKDF 上下文。
	hkdfInfoEnc = "enc"
	// roomBytes 房间号原始字节数（base64url 后固定 22 字符）。
	roomBytes = 16
	// encKeyBytes AES-256 密钥长度。
	encKeyBytes = 32
	// gcmNonceSize GCM 随机 nonce 长度。
	gcmNonceSize = 12
	// aadPrefix 附加认证数据前缀，绑定房间 / 方向 / 时间戳。
	aadPrefix = "lrl1"
)

// ==== 中继连接 ====

const (
	// relayPath 中继 WebSocket 端点路径。
	relayPath = "/relay/ws"
	// relayDialTimeout 建立中继连接的超时。
	relayDialTimeout = 10 * time.Second
	// relayWriteTimeout 单次中继写入超时。
	relayWriteTimeout = 10 * time.Second
	// relayReadTimeout 读取超时：中继每 25 秒回一次 pong，超过该时长视为连接失效。
	relayReadTimeout = 75 * time.Second
	// relayPingInterval 文本心跳间隔。
	relayPingInterval = 25 * time.Second
	// relayMaxPayload 中继单帧上限（中继侧 600 KB）。
	relayMaxPayload = 600 * 1024
	// reconnectMin / reconnectMax 断线重连退避区间。
	reconnectMin = time.Second
	reconnectMax = 30 * time.Second
	// relayRotateAfter 主动轮换起点：公网网关对单条连接限制 15 分钟寿命，提前在此时间后开始轮换。
	relayRotateAfter = 14 * time.Minute
	// relayRotateGrace 轮换宽限：等待活跃隧道流结束的最长时间，用完即强制切换。
	relayRotateGrace = 45 * time.Second
	// relayRotatePoll 轮换时检查活跃隧道流的间隔。
	relayRotatePoll = 500 * time.Millisecond
	// relayRotateReconnect 主动轮换后的重连延迟，避开网关回收旧连接的瞬间。
	relayRotateReconnect = 200 * time.Millisecond
)

// ==== 隧道多路复用 ====

const (
	// chunkBytes 单个数据帧承载的原始字节数。
	chunkBytes = 16 * 1024
	// streamWindow 单条隧道的发送信用窗口（接收方回 ack 后释放）。
	streamWindow = 1 << 20
	// incomingDepth 单条隧道待写入本机服务的分片队列深度。
	incomingDepth = 128
	// localDialTimeout 连接本机 HTTP 服务的超时。
	localDialTimeout = 5 * time.Second
)

var (
	// activeMu 保护 active。
	activeMu sync.Mutex
	// active 当前运行的远程桥接实例（为空表示未启用）。
	active *Bridge
)
