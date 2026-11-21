package remote

import (
	"context"
	"crypto/cipher"
	"encoding/json"
	"net"
	"sync"
	"sync/atomic"

	"github.com/gorilla/websocket"
)

// Config 远程桥接启动参数。
type Config struct {
	// RelayURL 公网中转地址（http/https/ws/wss 均可，缺省补 wss 与 /relay/ws）。
	RelayURL string
	// Key 身份密钥：同时派生房间号与端到端加密密钥。
	Key string
	// Target 本机 HTTP 服务地址（如 127.0.0.1:36789）。
	Target string
}

// envelope 中转消息信封（与中继、移动端逐字段一致）。
type envelope struct {
	V    int    `json:"v"`
	Room string `json:"room"`
	From string `json:"from"`
	TS   int64  `json:"ts"`
	ID   string `json:"id"`
	IV   string `json:"iv"`
	Env  string `json:"env"`
}

// relayFrame 中继下行帧；Online 保留原始 JSON：joined 是对象、peer 是布尔值。
type relayFrame struct {
	T        string          `json:"t"`
	Room     string          `json:"room,omitempty"`
	Seq      uint64          `json:"seq,omitempty"`
	Online   json.RawMessage `json:"online,omitempty"`
	Role     string          `json:"role,omitempty"`
	Error    string          `json:"error,omitempty"`
	Envelope json.RawMessage `json:"envelope,omitempty"`
}

// onlineState joined 帧里的在线状态。
type onlineState struct {
	Server bool `json:"server"`
	Client bool `json:"client"`
}

// tunnelFrame 信封明文的隧道帧。
type tunnelFrame struct {
	// K 帧类型：hello / open / data / fin / ack / rst。
	K string `json:"k"`
	// CID 手机端连接标识：同一房间允许多台设备，响应只由对应设备处理。
	CID string `json:"cid,omitempty"`
	// SID 隧道流标识（手机端分配，在单个 CID 内唯一）。
	SID uint64 `json:"sid"`
	// B base64url 编码的分片正文（data 帧）。
	B string `json:"b,omitempty"`
	// N 信用字节数（ack 帧）。
	N int64 `json:"n,omitempty"`
}

// Bridge 一条指向公网中继的长连接。
type Bridge struct {
	cfg      Config
	relayURL string
	room     string
	aead     cipher.AEAD
	ctx      context.Context
	cancel   context.CancelFunc
	wg       sync.WaitGroup

	writeMu sync.Mutex
	conn    *websocket.Conn
	joined  atomic.Bool

	streamsMu sync.Mutex
	// streams 以 "cid/sid" 为键：同一房间可能同时有多台手机，流标识只在各自连接内唯一。
	streams map[string]*stream
}

// stream 一条被隧道到本机 HTTP 服务的 TCP 连接。
type stream struct {
	bridge *Bridge
	cid    string
	id     uint64
	conn   net.Conn
	// incoming 远端分片队列；nil 表示远端已发送 fin（顺序保证在 data 之后）。
	incoming  chan []byte
	credit    *credit
	done      chan struct{}
	closeOnce sync.Once
}

// credit 发送信用窗口：窗口耗尽时阻塞发送，接收方 ack 后释放。
type credit struct {
	mu     sync.Mutex
	cond   *sync.Cond
	window int64
	closed bool
}
