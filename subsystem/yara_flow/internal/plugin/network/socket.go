package network

import (
	"fmt"
	"net"
	"time"
)

// ─── 通用 TCP Socket ───
// 提供给 JS 插件使用的基础 TCP 连接能力，不限于任何特定协议

// TCPSocket 封装一个 TCP 连接，提供读写和关闭能力
type TCPSocket struct {
	conn net.Conn
}

// DialTCP 建立 TCP 连接
// host: 目标主机地址
// port: 目标端口
// timeoutSec: 连接超时（秒），0 表示默认 10 秒
func DialTCP(host string, port int, timeoutSec int) (*TCPSocket, error) {
	if timeoutSec <= 0 {
		timeoutSec = 10
	}

	// SSRF 防护：检查目标 IP 是否为内网地址
	if err := checkDangerousIP(host); err != nil {
		return nil, err
	}

	addr := net.JoinHostPort(host, fmt.Sprintf("%d", port))
	conn, err := net.DialTimeout("tcp", addr, time.Duration(timeoutSec)*time.Second)
	if err != nil {
		return nil, fmt.Errorf("TCP dial failed: %w", err)
	}
	return &TCPSocket{conn: conn}, nil
}

// checkDangerousIP 检查主机名是否解析到内网/危险地址（SSRF 防护）
// 禁止连接：本地回环、私有网络、链路本地（含云元数据 169.254.169.254）、未指定地址
// 检查 DNS 解析到的所有 IP，防止第一个 IP 是公网但后续有内网 IP 的绕过攻击
func checkDangerousIP(host string) error {
	ip := net.ParseIP(host)
	if ip == nil {
		// 不是 IP 字面量，解析 DNS
		addrs, err := net.LookupIP(host)
		if err != nil || len(addrs) == 0 {
			return fmt.Errorf("SSRF: cannot resolve host %s: %w", host, err)
		}
		// 检查所有解析到的 IP，防止 DNS 重绑定绕过
		for _, addr := range addrs {
			if addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast() || addr.IsUnspecified() {
				return fmt.Errorf("SSRF: resolved address %s to internal IP %s, blocked", host, addr.String())
			}
		}
		return nil
	}

	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() {
		return fmt.Errorf("SSRF: connection to internal address %s blocked", ip.String())
	}
	return nil
}

// Send 发送字节数据
func (s *TCPSocket) Send(data []byte) error {
	if s.conn == nil {
		return fmt.Errorf("socket is closed")
	}
	_, err := s.conn.Write(data)
	return err
}

// SendString 发送字符串数据
func (s *TCPSocket) SendString(data string) error {
	return s.Send([]byte(data))
}

// SendInts 发送整数数组（每个元素 0-255），方便 goja JS 侧传入字节数组
func (s *TCPSocket) SendInts(data []int) error {
	return s.Send(IntsToBytes(data))
}

// Receive 接收字节数据，单次读取内核缓冲区中当前可用的数据
// timeoutSec: 读取超时（秒），0 表示默认 10 秒
// 注意：TCP 是流式协议，单次 Read 可能拿不到完整响应。
// 如需完整数据，调用方应自行根据协议长度字段循环调用 Receive 补充读取。
func (s *TCPSocket) Receive(timeoutSec int) ([]byte, error) {
	if s.conn == nil {
		return nil, fmt.Errorf("socket is closed")
	}
	if timeoutSec <= 0 {
		timeoutSec = 10
	}
	s.conn.SetReadDeadline(time.Now().Add(time.Duration(timeoutSec) * time.Second))
	buf := make([]byte, 65536)
	n, err := s.conn.Read(buf)
	if err != nil {
		return nil, fmt.Errorf("TCP read failed: %w", err)
	}
	result := make([]byte, n)
	copy(result, buf[:n])
	return result, nil
}

// ReceiveString 接收字符串数据
func (s *TCPSocket) ReceiveString(timeoutSec int) (string, error) {
	data, err := s.Receive(timeoutSec)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// ReceiveInts 接收整数数组（每个元素 0-255），方便 goja JS 侧处理字节数组
func (s *TCPSocket) ReceiveInts(timeoutSec int) ([]int, error) {
	data, err := s.Receive(timeoutSec)
	if err != nil {
		return nil, err
	}
	return BytesToInts(data), nil
}

// SetDeadline 设置读写截止时间
func (s *TCPSocket) SetDeadline(timeoutSec int) error {
	if s.conn == nil {
		return fmt.Errorf("socket is closed")
	}
	return s.conn.SetDeadline(time.Now().Add(time.Duration(timeoutSec) * time.Second))
}

// Close 关闭连接
func (s *TCPSocket) Close() error {
	if s.conn == nil {
		return nil
	}
	err := s.conn.Close()
	s.conn = nil
	return err
}

// ─── 字节数组转换工具 ───
// 整数数组 [0, 255, ...] 是兼容旧插件的表示方式；
// goja 原生支持 Uint8Array/ArrayBuffer，新插件直接用 typed array 或配合 base64 即可。

// BytesToInts 将 []byte 转换为 []int（每个元素 0-255）
func BytesToInts(data []byte) []int {
	result := make([]int, len(data))
	for i, b := range data {
		result[i] = int(b)
	}
	return result
}

// IntsToBytes 将 []int 转换为 []byte，每个元素必须 0-255
func IntsToBytes(data []int) []byte {
	result := make([]byte, len(data))
	for i, v := range data {
		if v < 0 {
			v = 0
		}
		if v > 255 {
			v = 255
		}
		result[i] = byte(v)
	}
	return result
}
