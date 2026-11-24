package remote

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"

	"LunarSubsystem/LunarHarness/engine/console/logger"
)

// handleTunnel 处理手机端发来的隧道帧。
//
// 同一房间允许多台手机同时在线（中继按房间广播），帧里必须带 CID；
// 服务端以 "cid/sid" 区分流，响应帧也带 CID，由对应手机处理，其余设备忽略。
func (b *Bridge) handleTunnel(frame *tunnelFrame) {
	if frame.CID == "" {
		return
	}
	switch frame.K {
	case "hello":
		// 同一台设备重连后旧流已失效，先清理该 CID 的残留流
		b.dropStreamsFor(frame.CID)
	case "open":
		b.openStream(frame.CID, frame.SID)
	case "data":
		stream := b.findStream(frame.CID, frame.SID)
		if stream == nil {
			b.sendReset(frame.CID, frame.SID)
			return
		}
		chunk, err := base64.RawURLEncoding.DecodeString(frame.B)
		if err != nil {
			b.sendReset(frame.CID, frame.SID)
			return
		}
		select {
		case stream.incoming <- chunk:
		default:
			// 接收方未按信用窗口发送，直接重置该连接，避免无界堆积
			logger.Warn(LoggerModule, "远程隧道流 %s/%d 接收缓冲已满，重置连接", frame.CID, frame.SID)
			b.sendReset(frame.CID, frame.SID)
		}
	case "fin":
		// 手机端只在整条连接结束时发送 fin（正常收完响应或主动中断），
		// 这里直接结束本机连接；readLoop 若正卡在信用窗口上也会被唤醒退出。
		if stream := b.findStream(frame.CID, frame.SID); stream != nil {
			stream.closeAll()
		}
	case "ack":
		if stream := b.findStream(frame.CID, frame.SID); stream != nil {
			stream.credit.add(frame.N)
		}
	case "rst":
		if stream := b.findStream(frame.CID, frame.SID); stream != nil {
			stream.closeAll()
		}
	}
}

// openStream 为一条隧道流连接本机 HTTP 服务，并启动双向转发。
func (b *Bridge) openStream(cid string, id uint64) {
	dialer := net.Dialer{Timeout: localDialTimeout}
	conn, err := dialer.DialContext(b.ctx, "tcp", b.cfg.Target)
	if err != nil {
		logger.Warn(LoggerModule, "远程隧道连接本机服务失败：%v", err)
		b.sendReset(cid, id)
		return
	}

	stream := &stream{
		bridge:   b,
		cid:      cid,
		id:       id,
		conn:     conn,
		incoming: make(chan []byte, incomingDepth),
		credit:   newCredit(streamWindow),
		done:     make(chan struct{}),
	}

	key := streamKey(cid, id)
	b.streamsMu.Lock()
	if _, exists := b.streams[key]; exists {
		b.streamsMu.Unlock()
		_ = conn.Close()
		b.sendReset(cid, id)
		return
	}
	b.streams[key] = stream
	b.streamsMu.Unlock()

	go stream.writeLoop()
	go stream.readLoop()
}

func streamKey(cid string, id uint64) string {
	return cid + "/" + strconv.FormatUint(id, 10)
}

func (b *Bridge) findStream(cid string, id uint64) *stream {
	b.streamsMu.Lock()
	defer b.streamsMu.Unlock()
	return b.streams[streamKey(cid, id)]
}

func (b *Bridge) removeStream(cid string, id uint64) {
	b.streamsMu.Lock()
	delete(b.streams, streamKey(cid, id))
	b.streamsMu.Unlock()
}

// hasStreams 当前是否存在活跃隧道流（连接轮换时用于判断能否立即切换）。
func (b *Bridge) hasStreams() bool {
	b.streamsMu.Lock()
	defer b.streamsMu.Unlock()
	return len(b.streams) > 0
}

// dropStreams 结束全部隧道流（中继断开或进程退出）。
func (b *Bridge) dropStreams() {
	b.streamsMu.Lock()
	streams := make([]*stream, 0, len(b.streams))
	for _, item := range b.streams {
		streams = append(streams, item)
	}
	b.streams = make(map[string]*stream)
	b.streamsMu.Unlock()
	for _, item := range streams {
		item.closeAll()
	}
}

// dropStreamsFor 结束指定手机连接标识下的全部隧道流。
func (b *Bridge) dropStreamsFor(cid string) {
	prefix := cid + "/"
	b.streamsMu.Lock()
	streams := make([]*stream, 0)
	for key, item := range b.streams {
		if strings.HasPrefix(key, prefix) {
			streams = append(streams, item)
			delete(b.streams, key)
		}
	}
	b.streamsMu.Unlock()
	for _, item := range streams {
		item.closeAll()
	}
}

// sendTunnel 加密并发送一帧隧道消息。
func (b *Bridge) sendTunnel(frame tunnelFrame) bool {
	plain, err := json.Marshal(frame)
	if err != nil {
		return false
	}
	env, err := b.seal("server", plain)
	if err != nil {
		logger.Warn(LoggerModule, "远程信封加密失败：%v", err)
		return false
	}
	if err := b.writeRelay(map[string]any{"t": "msg", "envelope": env}); err != nil {
		return false
	}
	return true
}

func (b *Bridge) sendReset(cid string, id uint64) {
	b.sendTunnel(tunnelFrame{K: "rst", CID: cid, SID: id})
}

// readLoop 本机服务 → 中继：按信用窗口切片发送。
func (s *stream) readLoop() {
	buffer := make([]byte, chunkBytes)
	for {
		count, err := s.conn.Read(buffer)
		if count > 0 {
			if !s.credit.take(int64(count)) {
				return
			}
			chunk := make([]byte, count)
			copy(chunk, buffer[:count])
			if !s.bridge.sendTunnel(tunnelFrame{
				K:   "data",
				CID: s.cid,
				SID: s.id,
				B:   base64.RawURLEncoding.EncodeToString(chunk),
			}) {
				s.closeAll()
				return
			}
		}
		if err == nil {
			continue
		}
		if !errors.Is(err, io.EOF) && !errors.Is(err, net.ErrClosed) {
			logger.Warn(LoggerModule, "远程隧道流 %s/%d 读取本机服务失败：%v", s.cid, s.id, err)
		}
		s.bridge.sendTunnel(tunnelFrame{K: "fin", CID: s.cid, SID: s.id})
		s.closeAll()
		return
	}
}

// writeLoop 中继 → 本机服务：按顺序写入并回 ack 释放对方信用窗口。
func (s *stream) writeLoop() {
	for {
		select {
		case <-s.done:
			return
		case chunk := <-s.incoming:
			if _, err := s.conn.Write(chunk); err != nil {
				logger.Warn(LoggerModule, "远程隧道流 %s/%d 写入本机服务失败：%v", s.cid, s.id, err)
				s.bridge.sendReset(s.cid, s.id)
				s.closeAll()
				return
			}
			s.bridge.sendTunnel(tunnelFrame{K: "ack", CID: s.cid, SID: s.id, N: int64(len(chunk))})
		}
	}
}

func (s *stream) closeAll() {
	s.closeOnce.Do(func() {
		close(s.done)
		s.credit.close()
		_ = s.conn.Close()
		s.bridge.removeStream(s.cid, s.id)
	})
}

func newCredit(window int64) *credit {
	item := &credit{window: window}
	item.cond = sync.NewCond(&item.mu)
	return item
}

// take 申请 n 字节信用；窗口不足时阻塞，连接关闭后返回 false。
func (c *credit) take(n int64) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for c.window < n && !c.closed {
		c.cond.Wait()
	}
	if c.closed {
		return false
	}
	c.window -= n
	return true
}

func (c *credit) add(n int64) {
	if n <= 0 {
		return
	}
	c.mu.Lock()
	c.window += n
	c.cond.Broadcast()
	c.mu.Unlock()
}

func (c *credit) close() {
	c.mu.Lock()
	c.closed = true
	c.cond.Broadcast()
	c.mu.Unlock()
}
